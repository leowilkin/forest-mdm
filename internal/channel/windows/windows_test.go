package windows_test

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"forestmdm/internal/api"
	"forestmdm/internal/app"
	"forestmdm/internal/channel/windows"
	"forestmdm/internal/core"
)

const (
	base       = "https://mdm.example.test"
	discovery  = "/EnrollmentServer/Discovery.svc"
	policy     = "/EnrollmentServer/Policy.svc"
	enrollment = "/EnrollmentServer/Enrollment.svc"
	management = "/ManagementServer/MDM.svc"
)

var b64 = base64.StdEncoding

type harness struct {
	t       *testing.T
	servers [2]http.Handler
	current int
	cookie  *http.Cookie
	token   core.EnrollmentToken
}

func boot(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, DatabaseURL: "sqlite:" + filepath.Join(dir, "test.db"), SetupCode: "TEST-CODE", PublicURL: base, Dev: true}
	// Optional isolated PostgreSQL runs use the same schema on both
	// replicas and a fresh schema per test, including the setup wizard.
	if pg := os.Getenv("FOREST_TEST_DATABASE_URL"); pg != "" {
		u, err := url.Parse(pg)
		if err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("pgx", pg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		schema := "windows_test_" + app.NewSecret(8)
		if _, err = db.Exec("CREATE SCHEMA " + schema); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
				t.Error(err)
			}
		})
		params := u.Query()
		params.Set("search_path", schema)
		u.RawQuery = params.Encode()
		cfg.DatabaseURL = u.String()
	}
	h := &harness{t: t}
	for i := range h.servers {
		a, err := app.New(t.Context(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		ch := windows.New()
		a.AddChannel(ch)
		h.servers[i] = api.New(a)
		if err = ch.Start(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	h.api("POST", "/setup/admin", map[string]string{"name": "Admin", "email": "admin@example.test", "password": "test only passphrase", "setup_code": "test-code"}, nil)
	var guide app.Guide
	h.api("GET", "/setup/guides/windows", nil, &guide)
	if guide.State == "ready" {
		t.Fatal("ready before configuration")
	}
	var ready struct{ Ready bool }
	h.api("POST", "/windows/settings", map[string]any{"enabled": true, "domain": "example.test", "poll_minutes": 30}, &ready)
	if !ready.Ready {
		t.Fatal("channel not ready")
	}
	h.api("POST", "/enrollment-tokens", map[string]any{"name": "Test", "max_uses": 2}, &h.token)
	var methods struct{ Methods []app.EnrollmentMethod }
	h.api("GET", "/enroll/"+h.token.Secret, nil, &methods)
	if len(methods.Methods) != 1 || methods.Methods[0].Channel != "windows" {
		t.Fatal("missing enrollment method")
	}
	var password, link bool
	for _, block := range methods.Methods[0].Blocks {
		if block.Kind == "copy" && block.Value == h.token.Secret {
			password = true
		}
		if strings.HasPrefix(block.URL, "ms-device-enrollment:?mode=mdm") && !strings.Contains(block.URL, h.token.Secret) {
			link = true
		}
	}
	if !password || !link {
		t.Fatal("missing password or deep link")
	}
	return h
}

// Run the real HTTP handler, alternating replicas at each request. No
// listener, network requests, DNS or shared in-memory session state.
func (h *harness) request(method, path, body string, code int) string {
	h.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if strings.HasPrefix(path, "/api/") {
		if h.cookie != nil {
			r.AddCookie(h.cookie)
		}
		r.Header.Set("X-Forest-Request", "1")
		r.Header.Set("Content-Type", "application/json")
	} else if path == management {
		r.Header.Set("Content-Type", "application/vnd.syncml.dm+xml")
	} else {
		r.Header.Set("Content-Type", "application/soap+xml")
	}
	w := httptest.NewRecorder()
	h.servers[h.current].ServeHTTP(w, r)
	h.current = 1 - h.current
	if w.Code != code {
		h.t.Fatalf("%s %s returned %d, want %d", method, path, w.Code, code)
	}
	if (path == policy || path == enrollment || path == management) && code == 200 && w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
		h.t.Fatal("missing fixed response length")
	}
	for _, c := range w.Result().Cookies() {
		h.cookie = c
	}
	return w.Body.String()
}
func (h *harness) api(method, path string, in, out any) {
	h.t.Helper()
	var body string
	if in != nil {
		data, _ := json.Marshal(in)
		body = string(data)
	}
	code := 200
	if method == "DELETE" {
		code = 204
	}
	result := h.request(method, "/api/v1"+path, body, code)
	if out != nil {
		if err := json.Unmarshal([]byte(result), out); err != nil {
			h.t.Fatal(err)
		}
	}
}
func soap(password, body string) string {
	return `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:o="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"><s:Header><a:MessageID>urn:uuid:00000000-0000-4000-8000-000000000001</a:MessageID><o:Security><o:UsernameToken><o:Username>pc@example.test</o:Username><o:Password>` + password + `</o:Password></o:UsernameToken></o:Security></s:Header><s:Body>` + body + `</s:Body></s:Envelope>`
}
func enrollmentBody(source, csr string) string {
	return `<RequestSecurityToken xmlns="http://docs.oasis-open.org/ws-sx/ws-trust/200512"><o:BinarySecurityToken ValueType="http://schemas.microsoft.com/windows/pki/2009/01/enrollment#PKCS10">` + csr + `</o:BinarySecurityToken><AdditionalContext xmlns="http://schemas.xmlsoap.org/ws/2006/12/authorization"><ContextItem Name="DeviceID"><Value>` + source + `</Value></ContextItem><ContextItem Name="EnrollmentType"><Value>Device</Value></ContextItem><ContextItem Name="HWDevID"><Value>TEST-HARDWARE</Value></ContextItem></AdditionalContext></RequestSecurityToken>`
}

type pc struct {
	source, user, password, device, ca string
}

func (h *harness) enroll(source string) pc {
	t := h.t
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.CertificateRequest{}
	if source == "TEST-PC-B" {
		// Simulate the non-standard PrintableString seen on Windows.
		name := pkix.RDNSequence{{pkix.AttributeTypeAndValue{Type: asn1.ObjectIdentifier{2, 5, 4, 3}, Value: asn1.RawValue{Tag: asn1.TagPrintableString, Bytes: []byte("test!pc")}}}}
		template.RawSubject, err = asn1.Marshal(name)
		if err != nil {
			t.Fatal(err)
		}
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, template, key)
	if err != nil {
		t.Fatal(err)
	}
	body := enrollmentBody(source, b64.EncodeToString(csr))
	h.request("POST", enrollment, soap("wrong", body), 403)
	csr[len(csr)-1] ^= 1
	h.request("POST", enrollment, soap(h.token.Secret, enrollmentBody(source, b64.EncodeToString(csr))), 400)
	raw := h.request("POST", enrollment, soap(h.token.Secret, body), 200)
	var response struct {
		Payload string `xml:"Body>RequestSecurityTokenResponseCollection>RequestSecurityTokenResponse>RequestedSecurityToken>BinarySecurityToken"`
	}
	if err = xml.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatal(err)
	}
	doc, err := b64.DecodeString(response.Payload)
	if err != nil || !strings.Contains(string(doc), base+management) || !strings.Contains(string(doc), `name="IntervalForRemainingScheduledRetries" value="30"`) {
		t.Fatal("invalid provisioning document")
	}
	client := pc{source: source}
	var certs []*x509.Certificate
	dec := xml.NewDecoder(strings.NewReader(string(doc)))
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "parm" {
			continue
		}
		attrs := map[string]string{}
		for _, a := range start.Attr {
			attrs[a.Name.Local] = a.Value
		}
		v := attrs["value"]
		switch attrs["name"] {
		case "EncodedCertificate":
			der, err := b64.DecodeString(v)
			if err != nil {
				t.Fatal(err)
			}
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				t.Fatal(err)
			}
			certs = append(certs, cert)
		case "AAUTHNAME":
			client.user = v
		case "AAUTHSECRET":
			client.password = v
		}
	}
	if len(certs) != 2 || !certs[0].IsCA || certs[1].IsCA || certs[1].Subject.CommonName != source || !key.PublicKey.Equal(certs[1].PublicKey) {
		t.Fatal("invalid identity")
	}
	roots := x509.NewCertPool()
	roots.AddCert(certs[0])
	if _, err = certs[1].Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatal(err)
	}
	client.ca = string(certs[0].Raw)
	if client.user != fmt.Sprintf("%x", sha256.Sum256(certs[1].Raw)) || client.password == "" || client.password == h.token.Secret {
		t.Fatal("invalid APPSRV credential")
	}
	var devices struct{ Items []core.Device }
	h.api("GET", "/devices?channel=windows", nil, &devices)
	for _, d := range devices.Items {
		if d.Channels[0].ExternalID == source {
			client.device = d.ID
		}
	}
	if client.device == "" {
		t.Fatal("missing device")
	}
	return client
}

type operation struct {
	Children []operation `xml:",any"`
	XMLName  xml.Name
	ID       string `xml:"CmdID"`
	Data     string `xml:"Data"`
	URI      string `xml:"Item>Target>LocURI"`
	Value    string `xml:"Item>Data"`
	Nonce    string `xml:"Chal>Meta>NextNonce"`
}
type reply struct {
	Msg  int `xml:"SyncHdr>MsgID"`
	Body struct {
		Ops []operation `xml:",any"`
	} `xml:"SyncBody"`
}

func (r reply) find(uri string) operation {
	for _, op := range r.Body.Ops {
		if op.URI == uri {
			return op
		}
	}
	return operation{}
}
func syncML(source string, sid, msg int, cred, body string) string {
	return fmt.Sprintf(`<SyncML xmlns="SYNCML:SYNCML1.2"><SyncHdr><VerDTD>1.2</VerDTD><VerProto>DM/1.2</VerProto><SessionID>%d</SessionID><MsgID>%d</MsgID><Target><LocURI>%s</LocURI></Target><Source><LocURI>%s</LocURI></Source>%s</SyncHdr><SyncBody>%s<Final/></SyncBody></SyncML>`, sid, msg, base+management, source, cred, body)
}
func (h *harness) sync(request string) reply {
	h.t.Helper()
	body := h.request("POST", management, request, 200)
	var r reply
	if err := xml.Unmarshal([]byte(body), &r); err != nil || len(r.Body.Ops) < 2 {
		h.t.Fatalf("invalid SyncML response: %v", err)
	}
	return r
}
func (p pc) cred(r reply) string {
	nonce, _ := b64.DecodeString(r.Body.Ops[0].Nonce)
	key := md5.Sum([]byte(p.user + ":" + p.password))
	digest := md5.Sum([]byte(b64.EncodeToString(key[:]) + ":" + string(nonce)))
	return `<Cred><Meta><Format xmlns="syncml:metinf">b64</Format><Type xmlns="syncml:metinf">syncml:auth-md5</Type></Meta><Data>` + b64.EncodeToString(digest[:]) + `</Data></Cred>`
}
func (h *harness) start(p pc, sid int) (string, reply) {
	challenge := h.sync(syncML(p.source, sid, 1, "", ""))
	if challenge.Body.Ops[0].Data != "407" || len(challenge.Body.Ops) != 2 {
		h.t.Fatal("missing challenge or work disclosed")
	}
	cred := p.cred(challenge)
	request := syncML(p.source, sid, 2, cred, "<Alert><CmdID>1</CmdID><Data>1201</Data></Alert>")
	r := h.sync(request)
	if r.Body.Ops[0].Data != "200" {
		h.t.Fatal("authentication failed")
	}
	again := h.sync(request)
	if len(again.Body.Ops) != len(r.Body.Ops) {
		h.t.Fatal("retry lost work")
	}
	return cred, r
}
func answer(r reply, values map[string]string, failed string) string {
	var sb strings.Builder
	ops := r.Body.Ops
	for _, op := range r.Body.Ops {
		if op.XMLName.Local == "Atomic" {
			for _, child := range op.Children {
				if child.XMLName.Local == "Replace" || child.XMLName.Local == "Delete" {
					ops = append(ops, child)
				}
			}
		}
	}
	for i, op := range ops {
		kind := op.XMLName.Local
		if kind == "Final" || kind == "Status" {
			continue
		}
		code := 200
		v, found := values[op.URI]
		if kind == "Get" && !found {
			code = 404
		}
		if failed != "" && op.URI == failed {
			code = 500
		}
		fmt.Fprintf(&sb, "<Status><CmdID>%d</CmdID><MsgRef>%d</MsgRef><CmdRef>%s</CmdRef><Cmd>%s</Cmd><Data>%d</Data></Status>", 2*i, r.Msg, op.ID, kind, code)
		if kind == "Get" && found {
			fmt.Fprintf(&sb, "<Results><CmdID>%d</CmdID><MsgRef>%d</MsgRef><CmdRef>%s</CmdRef><Item><Source><LocURI>%s</LocURI></Source><Data>%s</Data></Item></Results>", 2*i+1, r.Msg, op.ID, op.URI, v)
		}
	}
	return sb.String()
}

func TestEnrollmentAndIdentity(t *testing.T) {
	h := boot(t)
	for _, path := range []string{discovery, policy, enrollment, management} {
		h.request("POST", path, "<bad", 400)
	}
	h.request("GET", discovery, "", 200)
	discover := soap("", `<Discover xmlns="http://schemas.microsoft.com/windows/management/2012/01/enrollment"><request><EmailAddress>any@example.test</EmailAddress></request></Discover>`)
	h.request("POST", discovery, strings.ReplaceAll(discover, "example.test", "wrong.test"), 400)
	r := h.request("POST", discovery, discover, 200)
	for _, want := range []string{"OnPremise", base + policy, base + enrollment, "<a:RelatesTo>urn:uuid:"} {
		if !strings.Contains(r, want) {
			t.Fatal("missing discovery field", want)
		}
	}
	h.request("POST", policy, soap("bad", "<GetPolicies/>"), 403)
	xcep := h.request("POST", policy, soap(h.token.Secret, "<GetPolicies/>"), 200)
	if !strings.Contains(xcep, "<minimalKeyLength>2048") || !strings.Contains(xcep, "2.16.840.1.101.3.4.2.1") {
		t.Fatal("missing XCEP policy")
	}
	a := h.enroll("TEST-PC-A")
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	csr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	h.request("POST", enrollment, soap(h.token.Secret, enrollmentBody(a.source, b64.EncodeToString(csr))), 409)
	b := h.enroll("TEST-PC-B")
	if a.device == b.device || a.ca != b.ca || a.password == b.password {
		t.Fatal("enrollment isolation or CA persistence failed")
	}
	var tokens struct{ Items []core.EnrollmentToken }
	h.api("GET", "/enrollment-tokens", nil, &tokens)
	if len(tokens.Items) != 1 || tokens.Items[0].Uses != 2 {
		t.Fatal("incorrect token usage")
	}
	h.request("POST", policy, soap(h.token.Secret, "<GetPolicies/>"), 403)
	challenge := h.sync(syncML(a.source, 1, 1, "", ""))
	wrong := h.sync(syncML(a.source, 1, 2, b.cred(challenge), "<Replace><CmdID>1</CmdID><Item><Source><LocURI>./DevInfo/Mod</LocURI></Source><Data>foreign</Data></Item></Replace>"))
	if wrong.Body.Ops[0].Data != "401" || len(wrong.Body.Ops) != 2 {
		t.Fatal("B could act as A")
	}
	var device core.Device
	h.api("GET", "/devices/"+a.device, nil, &device)
	if device.Model != "" {
		t.Fatal("accepted unauthenticated inventory")
	}
	cred, work := h.start(a, 2)
	bogus := h.sync(syncML(a.source, 2, 3, b.cred(challenge), ""))
	if bogus.Body.Ops[0].Data != "401" {
		t.Fatal("accepted wrong credentials mid-session")
	}
	good := h.sync(syncML(a.source, 2, 3, cred, answer(work, nil, "")))
	if good.Body.Ops[0].Data != "200" {
		t.Fatal("unauthenticated request reset active session")
	}
	replay := h.sync(syncML(a.source, 3, 1, cred, ""))
	if replay.Body.Ops[0].Data != "407" {
		t.Fatal("accepted cross-session replay")
	}
}

func TestBoundEnrollment(t *testing.T) {
	h := boot(t)
	a := h.enroll("TEST-ORIGINAL")
	h.api("POST", "/enrollment-tokens", map[string]string{"device_id": a.device}, &h.token)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	h.request("POST", policy, soap(h.token.Secret, "<GetPolicies/>"), 200)
	conflict := h.request("POST", enrollment, soap(h.token.Secret, enrollmentBody("TEST-SECOND", b64.EncodeToString(csr))), 409)
	if !strings.Contains(conflict, "already connected") {
		t.Fatal("missing enrollment conflict message")
	}
	cred, _ := h.start(a, 1)
	h.sync(syncML(a.source, 1, 3, cred, `<Alert><CmdID>1</CmdID><Data>1226</Data><Item><Meta><Type xmlns="syncml:metinf">com.microsoft:mdm.unenrollment.userrequest</Type></Meta></Item></Alert>`))
	b := h.enroll("TEST-SECOND")
	if b.device != a.device {
		t.Fatal("bound token did not attach to the requested record")
	}
	h.request("POST", policy, soap(h.token.Secret, "<GetPolicies/>"), 403)
}
