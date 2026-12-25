package apple

import (
	"bytes"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectBeforeRead(t *testing.T) {
	h := boot(t)
	oversized := strings.Repeat("x", 17<<20)
	for _, path := range []string{"/mdm/apple/checkin", "/mdm/apple/connect"} {
		for _, sig := range []string{"", "bad!", "YWJj"} {
			body := strings.NewReader(oversized)
			r := httptest.NewRequest("PUT", path, body)
			r.Header.Set("Mdm-Signature", sig)
			w := httptest.NewRecorder()
			h.server.ServeHTTP(w, r)
			if body.Len() != len(oversized) || w.Code != 403 {
				t.Errorf("%s rejected malformed signature with status %d after reading %d bytes", path, w.Code, len(oversized)-body.Len())
			}
		}
	}
}

func TestSignedBodyLimits(t *testing.T) {
	h := boot(t)
	d := h.device("TEST-LIMIT")
	d.auth(200)
	d.update(200)
	raw := bytes.Repeat([]byte("x"), 1<<20+1)
	for path, limit := range map[string]int{"/mdm/apple/checkin": 1 << 20, "/mdm/apple/connect": 16 << 20} {
		body := bytes.NewReader(raw)
		r := httptest.NewRequest("PUT", path, body)
		r.Header.Set("Mdm-Signature", d.sign(raw))
		r.ContentLength = int64(limit + 1)
		w := httptest.NewRecorder()
		h.server.ServeHTTP(w, r)
		if w.Code != 413 || body.Len() != len(raw) {
			t.Errorf("%s returned %d after reading %d bytes of a declared oversized body", path, w.Code, len(raw)-body.Len())
		}
		// A chunked request can omit Content-Length. Enforce the same cap
		// during the read, before verifying the detached signature.
		r = httptest.NewRequest("PUT", path, strings.NewReader(strings.Repeat("x", limit+1)))
		r.ContentLength = -1
		r.Header.Set("Mdm-Signature", d.sign(raw))
		w = httptest.NewRecorder()
		h.server.ServeHTTP(w, r)
		if w.Code != 413 {
			t.Errorf("%s returned %d for oversized stream", path, w.Code)
		}
	}
	// The same device may send a large inventory on the command endpoint.
	info := d.next(wire{}, nil, deviceInfo)
	sec := d.next(info, dict{"QueryResponses": dict{}}, securityInfo)
	apps := d.next(sec, dict{"SecurityInfo": dict{}}, appList)
	d.next(apps, dict{"InstalledApplicationList": []dict{}, "Padding": raw}, "")
}

// Use a separate CMS implementation and literal XML for a request from an
// active identity. No device traffic, keys or credentials leave this test.
func TestOpenSSLCheckin(t *testing.T) {
	openssl, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("openssl unavailable")
	}
	h := boot(t)
	d := h.device("TEST-CMS")
	d.auth(200)
	d.update(200)
	dir := t.TempDir()
	key, cert := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem")
	check(t, os.WriteFile(key, privatePEM(d.key), 0600))
	check(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d.cert.Raw}), 0600))
	send := func(path, fields string) []byte {
		body := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>UDID</key><string>TEST-CMS</string>` + fields + `</dict></plist>`)
		cmd := exec.CommandContext(t.Context(), openssl, "smime", "-sign", "-binary", "-signer", cert, "-inkey", key, "-md", "sha256", "-outform", "DER")
		cmd.Stdin = bytes.NewReader(body)
		der, err := cmd.Output()
		check(t, err)
		return h.request("PUT", "/mdm/apple/"+path, body, base64.StdEncoding.EncodeToString(der), 200)
	}
	send("checkin", `<key>MessageType</key><string>Authenticate</string><key>Topic</key><string>`+topic+`</string>`)
	d.uses(1)
	response := send("connect", `<key>Status</key><string>Idle</string>`)
	var doc struct {
		XMLName xml.Name `xml:"plist"`
		Command struct {
			Keys   []string `xml:"key"`
			Values []string `xml:"string"`
		} `xml:"dict>dict"`
	}
	check(t, xml.Unmarshal(response, &doc))
	if len(doc.Command.Values) != 1 || doc.Command.Values[0] != "DeviceInformation" {
		t.Fatal("expected an XML inventory command", doc.Command.Keys)
	}
}
