package apple

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/micromdm/plist"
	"github.com/smallstep/pkcs7"

	"forestmdm/internal/core"
)

type ipaSpec struct {
	id, version, build string
	allDevices         bool
	devices            []string
	expires            time.Time
}

// testIPA builds a minimal .ipa: an Info.plist and a signed provisioning profile.
func testIPA(t *testing.T, s ipaSpec) []byte {
	t.Helper()
	if s.expires.IsZero() {
		s.expires = time.Now().Add(365 * 24 * time.Hour)
	}
	info, err := plist.Marshal(dict{"CFBundleIdentifier": s.id, "CFBundleDisplayName": "Test Kiosk", "CFBundleShortVersionString": s.version,
		"CFBundleVersion": s.build, "MinimumOSVersion": "17.0", "UIDeviceFamily": []int{1, 2}})
	check(t, err)
	profile := dict{"Name": "Test Profile", "TeamName": "Example Test Team", "TeamIdentifier": []string{"TEAM000001"}, "ExpirationDate": s.expires,
		"Entitlements": dict{"get-task-allow": false}}
	if s.allDevices {
		profile["ProvisionsAllDevices"] = true
	}
	if len(s.devices) > 0 {
		profile["ProvisionedDevices"] = s.devices
	}
	content, err := plist.Marshal(profile)
	check(t, err)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	check(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test signer"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	check(t, err)
	cert, err := x509.ParseCertificate(der)
	check(t, err)
	sd, err := pkcs7.NewSignedData(content)
	check(t, err)
	check(t, sd.AddSigner(cert, key, pkcs7.SignerInfoConfig{}))
	signed, err := sd.Finish()
	check(t, err)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{"Payload/Test.app/Info.plist": info, "Payload/Test.app/embedded.mobileprovision": signed, "Payload/Test.app/Test": bytes.Repeat([]byte("x"), 64<<10)} {
		w, err := z.Create(name)
		check(t, err)
		_, err = w.Write(data)
		check(t, err)
	}
	check(t, z.Close())
	return buf.Bytes()
}

type uploaded struct {
	App     core.App
	Version core.AppVersion
}

func (h *harness) upload(name string, data []byte, want int) uploaded {
	h.t.Helper()
	var out uploaded
	raw := h.request("POST", "/api/v1/apps/upload?filename="+url.QueryEscape(name), data, "", want)
	if want == 200 {
		check(h.t, json.Unmarshal(raw, &out))
	}
	return out
}

// enrolled returns a supervised iPad through its first inventory.
func (h *harness) enrolled(udid string) (*simulator, string) {
	d := h.device(udid)
	d.auth(200)
	d.update(200)
	info := d.next(wire{}, nil, deviceInfo)
	sec := d.next(info, dict{"QueryResponses": dict{"DeviceName": "Test tablet", "SerialNumber": "SER-0003", "ProductName": "iPad17,1", "ModelName": "iPad", "OSVersion": "26.0", "IsSupervised": true}}, securityInfo)
	list := d.next(sec, dict{"SecurityInfo": dict{"PasscodePresent": true}}, appList)
	d.next(list, dict{"InstalledApplicationList": []dict{}}, "")
	var devices struct{ Items []core.Device }
	h.api("GET", "/devices", nil, &devices)
	for _, dev := range devices.Items {
		for _, l := range dev.Channels {
			if l.ExternalID == udid {
				return d, dev.ID
			}
		}
	}
	h.t.Fatal("device not enrolled")
	return nil, ""
}

func TestAppLibrary(t *testing.T) {
	saved := appChecks
	appChecks = []time.Duration{0, 0}
	t.Cleanup(func() { appChecks = saved })
	h := boot(t)

	// What MDM cannot install is refused with the reason.
	h.upload("Store.ipa", testIPA(t, ipaSpec{id: "test.example.store", version: "1.0", build: "1"}), 422)
	h.upload("Old.ipa", testIPA(t, ipaSpec{id: "test.example.old", version: "1.0", build: "1", allDevices: true, expires: time.Now().Add(-time.Hour)}), 422)
	h.upload("Note.txt", []byte("not an app"), 422)
	h.upload("Broken.ipa", []byte("not a zip"), 422)

	first := h.upload("Kiosk.ipa", testIPA(t, ipaSpec{id: "test.example.kiosk", version: "1.0", build: "7", allDevices: true}), 200)
	if first.App.Identifier != "test.example.kiosk" || first.Version.Label != "1.0 (7)" || first.Version.Signing.Distribution != "enterprise" || len(first.App.Platforms) != 2 {
		t.Fatalf("%+v", first)
	}
	h.upload("Kiosk.ipa", testIPA(t, ipaSpec{id: "test.example.kiosk", version: "1.0", build: "7", allDevices: true}), 409)

	d, deviceID := h.enrolled("DEVICE-APPS")
	var policy core.Policy
	h.api("POST", "/policies", dict{"name": "Kiosk", "group_ids": []string{"all"}, "spec": dict{
		"apps":  dict{"required": []dict{{"app_id": first.App.ID}}},
		"kiosk": dict{"enabled": true, "apps": []dict{{"app_id": first.App.ID}}},
	}}, &policy)
	if ref := policy.Spec.Kiosk.Apps[0]; ref.ID != "test.example.kiosk" || ref.Platform != core.IOS {
		t.Fatalf("library app not resolved: %+v", ref)
	}

	install := d.next(wire{}, nil, "InstallApplication")
	manifestURL, _ := install.Command["ManifestURL"].(string)
	if !strings.HasPrefix(manifestURL, "https://forest.example.test/mdm/apple/apps/"+first.Version.ID+"/") {
		t.Fatal(manifestURL)
	}
	u, _ := url.Parse(manifestURL)
	var manifest struct {
		Items []struct {
			Assets []struct {
				Kind string `plist:"kind"`
				URL  string `plist:"url"`
			} `plist:"assets"`
			Metadata map[string]string `plist:"metadata"`
		} `plist:"items"`
	}
	check(t, plist.Unmarshal(h.request("GET", u.Path, nil, "", 200), &manifest))
	if manifest.Items[0].Metadata["bundle-identifier"] != "test.example.kiosk" {
		t.Fatal(manifest)
	}
	file, _ := url.Parse(manifest.Items[0].Assets[0].URL)
	data := testIPAFile(h, file.Path)
	if len(data) != int(first.Version.Size) {
		t.Fatalf("downloaded %d bytes of %d", len(data), first.Version.Size)
	}
	// Ranges work across chunk boundaries, and a wrong token gets nothing.
	r := httptest.NewRequest("GET", file.Path, nil)
	r.Header.Set("Range", "bytes=10-19")
	w := httptest.NewRecorder()
	h.server.ServeHTTP(w, r)
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[10:20]) {
		t.Fatal("range request", w.Code)
	}
	h.request("GET", strings.Replace(file.Path, first.Version.ID+"/", first.Version.ID+"/0", 1), nil, "", 404)
	h.request("GET", strings.Replace(u.Path, first.Version.ID+"/", first.Version.ID+"/0", 1), nil, "", 404)

	// Accepted: Forest asks for the version, then sends the kiosk profile.
	checkCmd := d.next(install, dict{"State": "Installing"}, appList)
	if ids, _ := checkCmd.Command["Identifiers"].([]any); len(ids) != 1 || ids[0] != "test.example.kiosk" {
		t.Fatal(checkCmd.Command)
	}
	profile := d.next(checkCmd, dict{"InstalledApplicationList": []dict{{"Identifier": "test.example.kiosk", "Name": "Test Kiosk", "ShortVersion": "1.0", "Version": "7"}}}, "InstallProfile")
	if !bytes.Contains(profile.Command["Payload"].([]byte), []byte("com.apple.app.lock")) {
		t.Fatal("kiosk profile missing")
	}
	d.next(profile, nil, "")
	var installs struct{ Items []core.AppInstall }
	h.api("GET", "/apps/"+first.App.ID+"/installs", nil, &installs)
	if len(installs.Items) != 1 || installs.Items[0].Status != core.AppInstalled || installs.Items[0].VersionID != first.Version.ID {
		t.Fatalf("%+v", installs)
	}

	// A new upload moves the device to it.
	pushes := len(h.push.calls)
	second := h.upload("Kiosk.ipa", testIPA(t, ipaSpec{id: "test.example.kiosk", version: "1.1", build: "8", allDevices: true}), 200)
	if second.App.ID != first.App.ID || len(h.push.calls) != pushes+1 {
		t.Fatal("new version did not wake the device")
	}
	update := d.next(wire{}, nil, "InstallApplication")
	if !strings.Contains(update.Command["ManifestURL"].(string), second.Version.ID) {
		t.Fatal("update sent the old version")
	}
	checkCmd = d.next(update, nil, appList)
	// Still the old version: Forest checks again until it shows up.
	checkCmd = d.next(checkCmd, dict{"InstalledApplicationList": []dict{{"Identifier": "test.example.kiosk", "ShortVersion": "1.0", "Version": "7"}}}, appList)
	d.next(checkCmd, dict{"InstalledApplicationList": []dict{{"Identifier": "test.example.kiosk", "ShortVersion": "1.1", "Version": "8"}}}, "")
	h.api("GET", "/devices/"+deviceID+"/apps", nil, &installs)
	if len(installs.Items) != 1 || installs.Items[0].Status != core.AppInstalled || installs.Items[0].VersionID != second.Version.ID {
		t.Fatalf("%+v", installs)
	}
	var sw struct{ Items []core.Software }
	h.api("GET", "/devices/"+deviceID+"/software", nil, &sw)
	if len(sw.Items) != 1 || sw.Items[0].Version != "1.1 (8)" {
		t.Fatal(sw)
	}

	// Deleting is refused while a policy uses the app or pins the version.
	h.request("DELETE", "/api/v1/apps/"+first.App.ID, nil, "", 409)
	h.api("PATCH", "/policies/"+policy.ID, dict{"spec": dict{"apps": dict{"required": []dict{{"app_id": first.App.ID, "version_id": first.Version.ID}}}}}, &policy)
	h.request("DELETE", "/api/v1/apps/"+first.App.ID+"/versions/"+first.Version.ID, nil, "", 409)
	h.request("DELETE", "/api/v1/apps/"+first.App.ID+"/versions/"+second.Version.ID, nil, "", 204)
	var x core.App
	h.api("GET", "/apps/"+first.App.ID, nil, &x)
	if len(x.Versions) != 1 || x.Latest.ID != first.Version.ID {
		t.Fatalf("%+v", x)
	}
	h.request("DELETE", "/api/v1/policies/"+policy.ID, nil, "", 204)
	h.request("DELETE", "/api/v1/apps/"+first.App.ID, nil, "", 204)
	var list struct{ Items []core.App }
	h.api("GET", "/apps", nil, &list)
	if len(list.Items) != 0 {
		t.Fatal(list)
	}
	var blobs int
	check(t, h.a.Store.QueryRow(t.Context(), `SELECT COUNT(*) FROM blob_chunks`).Scan(&blobs))
	if blobs != 0 {
		t.Fatalf("%d chunks left after deleting the app", blobs)
	}
}

func testIPAFile(h *harness, path string) []byte { return h.request("GET", path, nil, "", 200) }

func TestAdHocAppNeedsDevice(t *testing.T) {
	h := boot(t)
	x := h.upload("Kiosk.ipa", testIPA(t, ipaSpec{id: "test.example.adhoc", version: "2.0", build: "2.0", devices: []string{"OTHER-DEVICE"}}), 200)
	if x.Version.Signing.Distribution != "ad_hoc" || x.Version.Label != "2.0" {
		t.Fatalf("%+v", x.Version)
	}
	d, deviceID := h.enrolled("DEVICE-ADHOC")
	h.api("POST", "/policies", dict{"name": "Ad hoc", "group_ids": []string{"all"}, "spec": dict{"apps": dict{"required": []dict{{"app_id": x.App.ID}}}}}, nil)
	// Nothing is sent: the device would refuse a build that does not list it.
	d.next(wire{}, nil, "")
	var installs struct{ Items []core.AppInstall }
	h.api("GET", "/devices/"+deviceID+"/apps", nil, &installs)
	if len(installs.Items) != 1 || installs.Items[0].Status != core.AppFailed || !strings.Contains(installs.Items[0].Detail, "DEVICE-ADHOC") {
		t.Fatalf("%+v", installs)
	}
}

func TestAppUploadFromURLStaysPublic(t *testing.T) {
	h := boot(t)
	// Over MCP the file comes from a link; links to the server's own network are refused.
	for _, link := range []string{"http://example.test/app.ipa", "https://127.0.0.1/app.ipa", "https://[::1]/app.ipa", "https://10.0.0.1/app.ipa"} {
		h.request("POST", "/api/v1/apps/upload?source_url="+url.QueryEscape(link), nil, "", 422)
	}
}
