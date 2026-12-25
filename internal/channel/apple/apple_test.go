package apple

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/micromdm/nanomdm/mdm"
	"github.com/micromdm/plist"
	"github.com/smallstep/pkcs7"
	"github.com/smallstep/scep"
	"github.com/smallstep/scep/x509util"

	"forestmdm/internal/api"
	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/testdb"
)

const topic = "com.apple.mgmt.External.test"

type fakePush struct{ calls []mdm.Push }

func (f *fakePush) Send(ctx context.Context, cert tls.Certificate, p mdm.Push) error {
	f.calls = append(f.calls, p)
	return nil
}

type harness struct {
	t      *testing.T
	a      *app.App
	c      *channel
	server http.Handler
	cookie *http.Cookie
	push   fakePush
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func boot(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	a, err := app.New(t.Context(), app.Config{DataDir: dir, DatabaseURL: testdb.URL(t), PublicURL: "https://forest.example.test", SetupCode: "TEST-CODE", Dev: true}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	check(t, err)
	t.Cleanup(func() { a.Close() })
	h := &harness{t: t, a: a, c: New().(*channel)}
	h.c.sender = &h.push
	a.AddChannel(h.c)
	srv := api.New(a)
	srv.Registry.Authorize = nil // Simulate completed step-up in protocol fixtures.
	h.server = srv
	check(t, h.c.Start(t.Context(), a))
	h.api("POST", "/setup/admin", dict{"setup_code": "test-code", "email": "admin@example.test", "name": "Admin", "password": "correct horse battery"}, nil)
	var state status
	h.api("POST", "/apple/csr", dict{}, &state)
	if !state.CSRReady || state.CAFingerprint == "" || state.Valid {
		t.Fatal(state)
	}
	csr, _ := pem.Decode(h.request("GET", "/api/v1/apple/csr", nil, "", 200))
	if csr == nil {
		t.Fatal("missing CSR")
	}
	req, err := x509.ParseCertificateRequest(csr.Bytes)
	check(t, err)
	check(t, req.CheckSignature())
	issuer, err := rsa.GenerateKey(rand.Reader, 2048)
	check(t, err)
	cert := pushPEM(t, issuer, req.PublicKey, topic)
	h.api("POST", "/apple/push-certificate", dict{"certificate": cert}, &state)
	if !state.Valid || state.Topic != topic || !state.RenewSoon || state.CSRReady {
		t.Fatal(state)
	}
	return h
}

func pushPEM(t *testing.T, issuer *rsa.PrivateKey, pub any, name string) string {
	template := &x509.Certificate{Subject: pkix.Name{ExtraNames: []pkix.AttributeTypeAndValue{{Type: asn1.ObjectIdentifier{0, 9, 2342, 19200300, 100, 1, 1}, Value: name}}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, issuer)
	check(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// Exercise the real mux and authentication in process with no listener.
func (h *harness) request(method, path string, data []byte, sig string, want int) []byte {
	h.t.Helper()
	r := httptest.NewRequest(method, path, bytes.NewReader(data))
	if strings.HasPrefix(path, "/api/") {
		if h.cookie != nil {
			r.AddCookie(h.cookie)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Forest-Request", "1")
	}
	if sig != "" {
		r.Header.Set("Mdm-Signature", sig)
	}
	w := httptest.NewRecorder()
	h.server.ServeHTTP(w, r)
	if w.Code != want {
		h.t.Fatalf("%s %s status %d want %d, %s", method, r.URL.Path, w.Code, want, w.Body.String())
	}
	if cookies := w.Result().Cookies(); len(cookies) > 0 {
		h.cookie = cookies[0]
	}
	return w.Body.Bytes()
}

func (h *harness) api(method, path string, in, out any) {
	h.t.Helper()
	var data []byte
	if in != nil {
		var err error
		data, err = json.Marshal(in)
		check(h.t, err)
	}
	raw := h.request(method, "/api/v1"+path, data, "", 200)
	if out != nil {
		check(h.t, json.Unmarshal(raw, out))
	}
}

type simulator struct {
	*harness
	udid  string
	cert  *x509.Certificate
	key   *rsa.PrivateKey
	token core.EnrollmentToken
	url   string
}

func (h *harness) device(udid string) *simulator {
	return h.deviceFor(udid, "")
}

func (h *harness) deviceFor(udid, target string) *simulator {
	t := h.t
	d := &simulator{harness: h, udid: udid}
	h.api("POST", "/enrollment-tokens", dict{"name": "test", "max_uses": 1, "device_id": target}, &d.token)
	var info struct{ Methods []app.EnrollmentMethod }
	h.api("GET", "/enroll/"+d.token.Secret, nil, &info)
	if len(info.Methods) != 2 {
		t.Fatal("no Apple methods")
	}
	for _, b := range info.Methods[0].Blocks {
		if b.Kind == app.BlockDownload {
			d.url = b.URL
		}
	}
	raw := h.request("GET", d.url, nil, "", 200)
	var profile struct{ PayloadContent []dict }
	check(t, plist.Unmarshal(raw, &profile))
	s := profile.PayloadContent[0]["PayloadContent"].(dict)
	m := profile.PayloadContent[1]
	if m["SignMessage"] != true || m["IdentityCertificateUUID"] != profile.PayloadContent[0]["PayloadUUID"] || m["Topic"] != topic || bytes.Contains(raw, []byte(d.token.Secret)) {
		t.Fatal("incorrect profile")
	}
	d.requestIdentity(s["URL"].(string), s["Challenge"].(string), scep.SUCCESS)
	return d
}

func (d *simulator) requestIdentity(path, challenge string, want scep.PKIStatus) {
	h, t := d.harness, d.t
	ca, err := x509.ParseCertificate(h.request("GET", path+"?operation=GetCACert", nil, "", 200))
	check(t, err)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	check(t, err)
	d.key = key
	template := &x509.Certificate{Subject: pkix.Name{CommonName: "Test device"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	check(t, err)
	signer, err := x509.ParseCertificate(der)
	check(t, err)
	csrDER, err := x509util.CreateCertificateRequest(rand.Reader, &x509util.CertificateRequest{CertificateRequest: x509.CertificateRequest{Subject: template.Subject}, ChallengePassword: challenge}, key)
	check(t, err)
	csr, err := x509.ParseCertificateRequest(csrDER)
	check(t, err)
	msg, err := scep.NewCSRRequest(csr, &scep.PKIMessage{MessageType: scep.PKCSReq, Recipients: []*x509.Certificate{ca}, SignerCert: signer, SignerKey: key})
	check(t, err)
	reply, err := scep.ParsePKIMessage(h.request("POST", path+"?operation=PKIOperation", msg.Raw, "", 200), scep.WithCACerts([]*x509.Certificate{ca}))
	check(t, err)
	if reply.PKIStatus != want {
		t.Fatalf("SCEP status %s want %s", reply.PKIStatus, want)
	}
	if want != scep.SUCCESS {
		return
	}
	check(t, reply.DecryptPKIEnvelope(signer, key))
	d.cert = reply.Certificate
	check(t, d.cert.CheckSignatureFrom(ca))
}

func (d *simulator) sign(raw []byte) string {
	sd, err := pkcs7.NewSignedData(raw)
	check(d.t, err)
	sd.SetDigestAlgorithm(pkcs7.OIDDigestAlgorithmSHA256)
	check(d.t, sd.AddSigner(d.cert, d.key, pkcs7.SignerInfoConfig{}))
	sd.Detach()
	der, err := sd.Finish()
	check(d.t, err)
	return base64.StdEncoding.EncodeToString(der)
}

func (d *simulator) send(v dict, status int) []byte {
	d.t.Helper()
	v["UDID"] = d.udid
	path := "/mdm/apple/connect"
	if v["MessageType"] != nil {
		path = "/mdm/apple/checkin"
		v["Topic"] = topic
	}
	raw, err := plist.Marshal(v)
	check(d.t, err)
	return d.request("PUT", path, raw, d.sign(raw), status)
}
func (d *simulator) auth(code int) {
	d.send(dict{"MessageType": "Authenticate", "ProductName": "iPad17,1", "SerialNumber": "SER-0001"}, code)
}
func (d *simulator) update(code int) {
	d.send(dict{"MessageType": "TokenUpdate", "Token": []byte{1, 2, 3}, "PushMagic": "push-test", "UnlockToken": []byte("unlock-test")}, code)
}
func (d *simulator) uses(want int) {
	tok, err := d.a.Store.EnrollmentToken(d.t.Context(), d.token.ID)
	check(d.t, err)
	if tok.Uses != want {
		d.t.Fatalf("token uses %d want %d", tok.Uses, want)
	}
}

type wire struct {
	CommandUUID string
	Command     dict
}

func (d *simulator) next(prev wire, fields dict, want string) wire {
	d.t.Helper()
	if fields == nil {
		fields = dict{}
	}
	if prev.CommandUUID == "" {
		fields["Status"] = "Idle"
	} else {
		fields["CommandUUID"] = prev.CommandUUID
		if fields["Status"] == nil {
			fields["Status"] = "Acknowledged"
		}
	}
	raw := d.send(fields, 200)
	var got wire
	if want == "" && len(raw) == 0 {
		return got
	}
	check(d.t, plist.Unmarshal(raw, &got))
	if got.Command["RequestType"] != want {
		d.t.Fatalf("got %v want %s", got.Command["RequestType"], want)
	}
	return got
}

func TestManagement(t *testing.T) {
	h := boot(t)
	d := h.device("DEVICE-A")
	d.update(403)
	d.auth(200)
	d.uses(0)
	d.update(200)
	// The pending SCEP row is gone. The bound identity may authenticate
	// again without consuming another enrollment or restarting inventory.
	d.auth(200)
	d.update(200)
	d.uses(1)
	if len(h.push.calls) != 2 || h.push.calls[0].PushMagic != "push-test" {
		t.Fatal("missing push")
	}
	var devices struct{ Items []core.Device }
	h.api("GET", "/devices", nil, &devices)
	if len(devices.Items) != 1 || devices.Items[0].Platform != core.IPadOS {
		t.Fatal(devices)
	}
	path := "/devices/" + devices.Items[0].ID
	var policy core.Policy
	h.api("POST", "/policies", dict{"name": "Baseline", "group_ids": []string{"all"}, "spec": dict{"passcode": dict{"required": true, "min_length": 6}}}, &policy)
	info := d.next(wire{}, nil, deviceInfo)
	sec := d.next(info, dict{"QueryResponses": dict{"DeviceName": "Test tablet", "SerialNumber": "SER-0002", "ProductName": "iPad17,1", "ModelName": "iPad", "OSVersion": "26.0", "BuildVersion": "TEST", "DeviceCapacity": 128.0, "AvailableDeviceCapacity": 60.0, "BatteryLevel": 0.71, "IsSupervised": true, "WiFiMAC": "02:00:00:00:00:01", "ServiceSubscriptions": []dict{{"IMEI": "TEST-IMEI"}}}}, securityInfo)
	if retry := d.next(info, nil, securityInfo); retry.CommandUUID != sec.CommandUUID {
		t.Fatal("duplicate response advanced inventory")
	}
	apps := d.next(sec, dict{"SecurityInfo": dict{"PasscodePresent": true}}, appList)
	install := d.next(apps, dict{"InstalledApplicationList": []dict{{"Name": "Test App", "Identifier": "test.example.app", "ShortVersion": "1.1"}}}, "InstallProfile")
	var installed dict
	check(t, plist.Unmarshal(install.Command["Payload"].([]byte), &installed))
	if installed["PayloadIdentifier"] != policyIdentifier(policy.ID) {
		t.Fatal("wrong policy")
	}
	d.next(install, nil, "")
	var device core.Device
	h.api("GET", path, nil, &device)
	f := device.Facts
	if device.Serial != "SER-0002" || device.OSVersion != "26.0" || f.OSBuild != "TEST" || !supervised(&device) || f.PasscodeSet == nil || !*f.PasscodeSet || f.IMEI != "TEST-IMEI" || f.DiskTotalBytes != 128000000000 || f.BatteryPercent == nil || *f.BatteryPercent != 71 || len(f.MACAddresses) != 1 {
		t.Fatalf("%+v", device)
	}
	var sw struct{ Items []core.Software }
	h.api("GET", path+"/software", nil, &sw)
	if len(sw.Items) != 1 || sw.Items[0].BundleID != "test.example.app" {
		t.Fatal(sw)
	}
	var compliance struct{ Policies []core.PolicyStatus }
	h.api("GET", path+"/compliance", nil, &compliance)
	if len(compliance.Policies) != 1 || compliance.Policies[0].Status != core.PolicyApplied {
		t.Fatal(compliance)
	}
	testCredential := app.NewSecret(12)
	h.api("PATCH", "/policies/"+policy.ID, dict{"spec": dict{"wifi": []dict{{"ssid": "Test", "security": "wpa2", "password": testCredential}}}}, &policy)
	replacement := d.next(wire{}, nil, "InstallProfile")
	if !bytes.Contains(replacement.Command["Payload"].([]byte), []byte(testCredential)) {
		t.Fatal("missing Wi-Fi credential")
	}
	d.next(replacement, dict{"Status": "Error", "ErrorChain": []dict{{"ErrorCode": 42, "LocalizedDescription": testCredential}}}, "")
	h.api("GET", path+"/compliance", nil, &compliance)
	if compliance.Policies[0].Status != core.PolicyFailed || compliance.Policies[0].Version != policy.Version || strings.Contains(compliance.Policies[0].Detail, testCredential) {
		t.Fatal("incorrect policy failure")
	}
	var cmd core.Command
	h.api("POST", path+"/commands", dict{"type": "clear_passcode"}, &cmd)
	clear := d.next(wire{}, nil, "ClearPasscode")
	if string(clear.Command["UnlockToken"].([]byte)) != "unlock-test" {
		t.Fatal("unlock token missing")
	}
	d.next(clear, dict{"Status": "NotNow"}, "")
	again := d.next(wire{}, nil, "ClearPasscode")
	if again.CommandUUID != clear.CommandUUID {
		t.Fatal("UUID changed on retry")
	}
	d.next(again, nil, "")
	h.api("GET", "/commands/"+cmd.ID, nil, &cmd)
	if cmd.Status != core.CmdSucceeded || bytes.Contains(cmd.Result, []byte("unlock")) {
		t.Fatal(cmd)
	}
	h.request("DELETE", "/api/v1/policies/"+policy.ID, nil, "", 204)
	remove := d.next(wire{}, nil, "RemoveProfile")
	if remove.Command["Identifier"] != installed["PayloadIdentifier"] {
		t.Fatal("removed wrong profile")
	}
	d.next(remove, nil, "")
	n := len(h.push.calls)
	now := time.Now().Add(25 * time.Hour)
	check(t, h.c.sweep(t.Context(), now))
	check(t, h.c.sweep(t.Context(), now))
	if len(h.push.calls) != n+1 {
		t.Fatal("duplicate or missing periodic wake")
	}
	d.next(wire{}, nil, deviceInfo)
	d.send(dict{"MessageType": "CheckOut"}, 200)
	h.api("GET", path, nil, &device)
	if device.Status != core.DeviceUnenrolled {
		t.Fatal(device.Status)
	}
	d.send(dict{"Status": "Idle"}, 403)
}

func TestIdentityBinding(t *testing.T) {
	h := boot(t)
	a := h.device("DEVICE-A")
	a.auth(200)
	a.update(200)
	b := h.device("DEVICE-B")
	b.auth(200)
	b.update(200)
	target := b.next(wire{}, nil, deviceInfo)
	a.udid = b.udid
	a.auth(403)
	a.update(403)
	a.send(dict{"Status": "Idle"}, 403)
	a.send(dict{"Status": "Acknowledged", "CommandUUID": target.CommandUUID, "QueryResponses": dict{"DeviceName": "wrong"}}, 403)
	a.send(dict{"MessageType": "CheckOut"}, 403)
	raw, err := plist.Marshal(dict{"UDID": b.udid, "Status": "Idle"})
	check(t, err)
	h.request("PUT", "/mdm/apple/connect", raw, "", 403)
	h.request("PUT", "/mdm/apple/checkin", raw, "", 403)
	if retry := b.next(wire{}, nil, deviceInfo); retry.CommandUUID != target.CommandUUID {
		t.Fatal("another device advanced the queue")
	}
	h.request("PUT", "/mdm/apple/connect", raw, b.sign([]byte("other")), 403)
	// A self-signed certificate with the device public key and subject must
	// still fail Forest CA verification.
	outsider := *b
	clone := *b.cert
	clone.SignatureAlgorithm = x509.SHA256WithRSA
	der, err := x509.CreateCertificate(rand.Reader, &clone, &clone, &b.key.PublicKey, b.key)
	check(t, err)
	outsider.cert, err = x509.ParseCertificate(der)
	check(t, err)
	h.request("PUT", "/mdm/apple/connect", raw, outsider.sign(raw), 403)
	replacement := h.device(b.udid)
	replacement.auth(409)
	replacement.update(403)
	replacement.uses(0)
	b.send(dict{"MessageType": "CheckOut"}, 200)
	replacement.auth(200)
	replacement.update(200)
	replacement.uses(1)
	b.send(dict{"Status": "Idle"}, 403)
	revoked := h.device("DEVICE-C")
	revoked.auth(200)
	h.api("POST", "/enrollment-tokens/"+revoked.token.ID+"/revoke", dict{}, nil)
	h.request("GET", revoked.url, nil, "", 403)
	revoked.update(403)
	revoked.uses(0)
}

func TestMacAndReplica(t *testing.T) {
	h := boot(t)
	d := h.device("DEVICE-MAC")
	d.send(dict{"MessageType": "Authenticate", "ModelName": "MacBook", "SerialNumber": "SER-0003"}, 200)
	d.update(200)
	link, err := h.a.Store.ChannelLink(t.Context(), ID, d.udid)
	check(t, err)
	if bytes.Contains(link.State, []byte("push-test")) {
		t.Fatal("unencrypted state")
	}
	path := "/devices/" + link.DeviceID
	d.send(dict{"MessageType": "UserAuthenticate", "UserID": "USER-A"}, 410)
	d.send(dict{"MessageType": "TokenUpdate", "UserID": "USER-A", "PushMagic": "user-only", "Token": []byte{4}}, 200)
	if body := d.send(dict{"Status": "Idle", "UserID": "USER-A"}, 200); len(body) != 0 {
		t.Fatal("user channel received device commands")
	}
	cmd := d.next(wire{}, nil, deviceInfo)
	cmd = d.next(cmd, dict{"QueryResponses": dict{"ProductName": "Mac17,1", "OSVersion": "26.0"}}, securityInfo)
	cmd = d.next(cmd, dict{"SecurityInfo": dict{"FDE_Enabled": true, "FirewallSettings": dict{"FirewallEnabled": false}}}, appList)
	d.next(cmd, dict{"InstalledApplicationList": []dict{}}, "")
	var device core.Device
	h.api("GET", path, nil, &device)
	if device.Platform != core.MacOS || device.Facts.DiskEncrypted == nil || !*device.Facts.DiskEncrypted || device.Facts.FirewallEnabled == nil || *device.Facts.FirewallEnabled {
		t.Fatal(device.Facts)
	}
	var lock core.Command
	h.api("POST", path+"/commands", dict{"type": "lock"}, &lock)
	msg := d.next(wire{}, nil, "DeviceLock")
	pin := msg.Command["PIN"].(string)
	if len(pin) != 6 {
		t.Fatal("invalid PIN")
	}
	// Continue on a second process's equivalent app and database connection.
	other, err := app.New(t.Context(), h.a.Config, h.a.Log)
	check(t, err)
	t.Cleanup(func() { other.Close() })
	replica := New().(*channel)
	replica.sender = &h.push
	other.AddChannel(replica)
	srv := api.New(other)
	srv.Registry.Authorize = nil // Simulate completed step-up in protocol fixtures.
	h.server = srv
	check(t, replica.Start(t.Context(), other))
	retried := d.next(wire{}, nil, "DeviceLock")
	if msg.CommandUUID != retried.CommandUUID || pin != retried.Command["PIN"] {
		t.Fatal("lost pending command")
	}
	d.next(retried, nil, "")
	h.api("GET", "/commands/"+lock.ID, nil, &lock)
	var result dict
	check(t, json.Unmarshal(lock.Result, &result))
	if result["pin"] != pin || lock.Status != core.CmdSucceeded {
		t.Fatal("missing PIN")
	}
	var refresh core.Command
	h.api("POST", path+"/commands", dict{"type": "refresh"}, &refresh)
	cmd = d.next(wire{}, nil, deviceInfo)
	cmd = d.next(cmd, dict{"QueryResponses": dict{"OSVersion": "26.1"}}, securityInfo)
	cmd = d.next(cmd, dict{"SecurityInfo": dict{"FDE_Enabled": true}}, appList)
	d.next(cmd, dict{"InstalledApplicationList": []dict{}}, "")
	h.api("GET", "/commands/"+refresh.ID, nil, &refresh)
	if refresh.Status != core.CmdSucceeded {
		t.Fatal(refresh.Status)
	}
	var leave core.Command
	h.api("POST", path+"/commands", dict{"type": "unenroll"}, &leave)
	msg = d.next(wire{}, nil, "RemoveProfile")
	if msg.Command["Identifier"] != enrollmentID {
		t.Fatal("wrong profile")
	}
	var queued core.Command
	h.api("POST", path+"/commands", dict{"type": "wipe"}, &queued)
	d.send(dict{"MessageType": "CheckOut"}, 200)
	h.api("GET", "/commands/"+queued.ID, nil, &queued)
	if queued.Status != core.CmdCanceled {
		t.Fatal("queued wipe survived check-out")
	}
	h.api("GET", "/commands/"+leave.ID, nil, &leave)
	if leave.Status != core.CmdSucceeded {
		t.Fatal(leave.Status)
	}
}

func TestGuideCSR(t *testing.T) {
	h := boot(t)
	h.api("POST", "/apple/csr", dict{}, nil)
	want := h.request("GET", "/api/v1/apple/csr", nil, "", 200)
	var guide app.Guide
	h.api("GET", "/setup/guides/apple", nil, &guide)
	copied := func(g *app.Guide) string {
		for _, step := range g.Steps {
			if step.ID == "certificate" {
				for _, b := range step.Blocks {
					if b.Kind == app.BlockCopy {
						return b.Value
					}
				}
			}
		}
		return ""
	}
	if len(want) == 0 || copied(&guide) != string(want) {
		t.Fatal("copy field must match the downloaded CSR")
	}
	viewer, err := h.c.Guide(op.WithActor(t.Context(), &op.Actor{Role: op.Viewer}))
	check(t, err)
	if copied(viewer) != "" {
		t.Fatal("viewer received the admin-only CSR")
	}
}

func TestRenewal(t *testing.T) {
	h := boot(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	check(t, err)
	input := dict{"certificate": pushPEM(t, key, &key.PublicKey, topic), "key": string(privatePEM(key))}
	h.api("POST", "/apple/push-certificate", input, nil)
	input["certificate"] = pushPEM(t, key, &key.PublicKey, topic+".changed")
	b, err := json.Marshal(input)
	check(t, err)
	h.request("POST", "/api/v1/apple/push-certificate", b, "", 409)
	var guide app.Guide
	h.api("GET", "/setup/guides/apple", nil, &guide)
	if guide.Steps[2].State != app.StepDone || guide.Steps[3].State != app.StepCurrent || !strings.Contains(guide.Steps[2].Blocks[0].Text, topic) {
		t.Fatal(guide)
	}
}

func TestDeviceBoundLink(t *testing.T) {
	h := boot(t)
	target, err := h.a.Enroll(t.Context(), app.EnrollRequest{Channel: "test", ExternalID: "TEST-INSTALL", Platform: core.IPadOS})
	check(t, err)
	wrong := h.deviceFor("TEST-WRONG", target.ID)
	wrong.send(dict{"MessageType": "Authenticate", "ProductName": "iPhone17,1"}, 200)
	if msg := wrong.send(dict{"MessageType": "TokenUpdate", "Token": []byte{1}, "PushMagic": "example"}, 409); !bytes.Contains(msg, []byte("ipados")) {
		t.Fatal("missing platform guidance")
	}
	wrong.uses(0)
	d := h.deviceFor("TEST-TABLET", target.ID)
	d.auth(200)
	d.update(200)
	d.uses(1)
	var device core.Device
	h.api("GET", "/devices/"+target.ID, nil, &device)
	if len(device.Channels) != 2 {
		t.Fatal("lost target device during enrollment")
	}
	duplicate := h.deviceFor("TEST-SECOND", target.ID)
	duplicate.auth(200)
	duplicate.update(409)
	duplicate.uses(0)
}

func TestSCEPChallenge(t *testing.T) {
	h := boot(t)
	d := &simulator{harness: h, udid: "TEST-SCEP"}
	h.api("POST", "/enrollment-tokens", dict{"name": "test", "max_uses": 1}, &d.token)
	raw := h.request("GET", "/mdm/apple/enroll/forest.mobileconfig?token="+d.token.Secret, nil, "", 200)
	var profile struct{ PayloadContent []dict }
	check(t, plist.Unmarshal(raw, &profile))
	fields := profile.PayloadContent[0]["PayloadContent"].(dict)
	challenge := fields["Challenge"].(string)
	path := fields["URL"].(string)
	d.requestIdentity(path, challenge+"x", scep.FAILURE)
	d.requestIdentity(path, challenge, scep.SUCCESS)
	other := &simulator{harness: h}
	other.requestIdentity(path, challenge, scep.FAILURE)
	d.uses(0)
	d.auth(200)
	d.update(200)
	d.uses(1)
	other.requestIdentity(path, challenge, scep.FAILURE)
}
