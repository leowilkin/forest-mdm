package api_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/app"
	"forestmdm/internal/channel/agent"
	"forestmdm/internal/core"
	"forestmdm/internal/testapk"
)

type uploadResult struct {
	App     core.App
	Version core.AppVersion
}

func (h *harness) uploadApp(name string, data []byte) (uploadResult, int, string) {
	h.t.Helper()
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/v1/apps/upload?filename="+url.QueryEscape(name), bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out uploadResult
	if resp.StatusCode == 200 {
		if err := json.Unmarshal(raw, &out); err != nil {
			h.t.Fatal(err)
		}
	}
	return out, resp.StatusCode, string(raw)
}

func get(t *testing.T, u string) ([]byte, int) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b, resp.StatusCode
}

// TestAndroidAgent drives the Android agent's side of the protocol: the QR
// code that sets a device up, enrollment, library apps with updates, and
// install reports.
func TestAndroidAgent(t *testing.T) {
	h := newHarness(t)
	h.setup()

	var tok struct{ ID, Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "tablets"}, &tok)
	methods := func() []app.EnrollmentMethod {
		var info struct{ Methods []app.EnrollmentMethod }
		h.do("GET", "/api/v1/enroll/"+tok.Secret, nil, "", &info)
		return info.Methods
	}
	for _, m := range methods() {
		if m.ID == "agent-android" {
			t.Fatal("the Android method is offered without an Android agent build")
		}
	}

	// The server's Android agent build.
	agentSigner := testapk.NewSigner("Example Agent Signer")
	agentAPK := testapk.Build(testapk.Spec{Package: "test.example.agent", VersionCode: 1, Label: "Forest", Signer: agentSigner})
	if err := os.MkdirAll(h.app.Config.AgentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.app.Config.AgentDir, agent.AndroidAPK), agentAPK, 0o644); err != nil {
		t.Fatal(err)
	}
	var qr string
	for _, m := range methods() {
		if m.ID == "agent-android" {
			for _, b := range m.Blocks {
				if b.Kind == app.BlockQR {
					qr = b.Value
				}
			}
		}
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(qr), &payload); err != nil {
		t.Fatalf("QR payload %q: %v", qr, err)
	}
	sum := sha256.Sum256(agentSigner.Cert.Raw)
	extras, _ := payload["android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE"].(map[string]any)
	if payload["android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME"] != "test.example.agent/.AdminReceiver" ||
		payload["android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM"] != base64.RawURLEncoding.EncodeToString(sum[:]) ||
		extras["forest_token"] != tok.Secret || extras["forest_server"] != h.srv.URL {
		t.Fatalf("QR payload: %v", payload)
	}
	dl, _ := payload["android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION"].(string)
	if b, code := get(t, dl); code != 200 || !bytes.Equal(b, agentAPK) {
		t.Fatalf("agent download: %d, %d bytes", code, len(b))
	}

	// The device enrolls with the token from the QR code.
	ag := &agentClient{h: h, installID: "android-install-1"}
	if code := ag.enroll(tok.Secret, core.Android, "tablet"); code != 200 {
		t.Fatalf("enroll: %d", code)
	}
	var dev struct {
		Platform          core.Platform
		SupportedCommands []string `json:"supported_commands"`
	}
	h.must("GET", "/api/v1/devices/"+ag.deviceID, nil, &dev)
	if dev.Platform != core.Android || !slices.Contains(dev.SupportedCommands, core.CmdWipe) || slices.Contains(dev.SupportedCommands, core.CmdRunScript) {
		t.Fatalf("device: %+v", dev)
	}

	// A kiosk app in the library, required by a policy for Android devices.
	signer := testapk.NewSigner("Example Release")
	kiosk := func(code int, name string, s *testapk.Signer) []byte {
		return testapk.Build(testapk.Spec{Package: "test.example.kiosk", VersionCode: code, VersionName: name, MinSDK: 26, Label: "Test Kiosk", Signer: s})
	}
	v1APK := kiosk(14, "1.4", signer)
	first, code, body := h.uploadApp("kiosk.apk", v1APK)
	if code != 200 || first.App.Kind != core.AppKindAPK || first.App.Name != "Test Kiosk" || first.Version.Label != "1.4 (14)" ||
		!slices.Equal(first.App.Platforms, []core.Platform{core.Android}) || first.Version.MinOS != "26" {
		t.Fatalf("upload: %d %s", code, body)
	}
	var group core.Group
	h.must("POST", "/api/v1/groups", map[string]any{"name": "Tablets", "rule": map[string]any{"platforms": []string{"android"}}}, &group)
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Kiosk", "group_ids": []string{group.ID}, "spec": map[string]any{
		"apps":         map[string]any{"required": []map[string]any{{"app_id": first.App.ID}}},
		"kiosk":        map[string]any{"enabled": true, "apps": []map[string]any{{"app_id": first.App.ID}}},
		"restrictions": map[string]any{"camera": false},
		"firewall":     map[string]any{"enabled": true},
	}}, nil)

	resp, code := ag.checkin(agent.CheckinRequest{})
	if code != 200 || resp.Policies == nil || len(*resp.Policies) != 1 || resp.Apps == nil || len(*resp.Apps) != 1 {
		t.Fatalf("checkin: %d %+v", code, resp)
	}
	settings := (*resp.Policies)[0].Settings
	slices.Sort(settings)
	if !slices.Equal(settings, []string{"apps", "kiosk", "restrictions.camera"}) {
		t.Fatalf("settings sent to the Android agent: %v", settings)
	}
	a := (*resp.Apps)[0]
	if a.ID != first.App.ID || a.Package != "test.example.kiosk" || a.VersionID != first.Version.ID || a.VersionCode != 14 ||
		a.MinSDK != 26 || a.SHA256 != first.Version.SHA256 || a.Size != int64(len(v1APK)) || a.CertSHA256 != first.Version.Signing.CertSHA256 {
		t.Fatalf("app: %+v", a)
	}
	if b, code := get(t, a.URL); code != 200 || !bytes.Equal(b, v1APK) {
		t.Fatalf("app download: %d", code)
	}

	// Nothing changed: the same hash brings no apps.
	again, _ := ag.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash,
		Apps: []wire.AppReport{{ID: a.ID, VersionID: a.VersionID, Status: core.AppInstalled}, {ID: a.ID, VersionID: "gone", Status: core.AppFailed}}})
	if again.Apps != nil || again.Policies != nil || again.PolicyHash != resp.PolicyHash {
		t.Fatalf("unchanged checkin: %+v", again)
	}
	var installs struct{ Items []core.AppInstall }
	h.must("GET", "/api/v1/apps/"+first.App.ID+"/installs", nil, &installs)
	if len(installs.Items) != 1 || installs.Items[0].Status != core.AppInstalled || installs.Items[0].VersionID != first.Version.ID {
		t.Fatalf("installs: %+v", installs)
	}

	// Uploads Android would refuse as updates are refused here.
	if _, code, body := h.uploadApp("kiosk.apk", kiosk(15, "1.5", testapk.NewSigner("Someone Else"))); code != 409 || !strings.Contains(body, "different certificate") {
		t.Fatalf("other signer: %d %s", code, body)
	}
	if _, code, _ := h.uploadApp("kiosk.apk", v1APK); code != 409 {
		t.Fatalf("same version again: %d", code)
	}
	if _, code, body := h.uploadApp("kiosk.aab", v1APK); code != 422 || !strings.Contains(body, "App Bundle") {
		t.Fatalf("aab: %d %s", code, body)
	}

	// A new version reaches the device at its next check-in.
	second, code, body := h.uploadApp("kiosk-1.5.apk", kiosk(15, "1.5", signer))
	if code != 200 || second.App.ID != first.App.ID {
		t.Fatalf("second upload: %d %s", code, body)
	}
	resp2, _ := ag.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash})
	if resp2.Apps == nil || len(*resp2.Apps) != 1 || (*resp2.Apps)[0].VersionID != second.Version.ID || (*resp2.Apps)[0].VersionCode != 15 || resp2.PolicyHash == resp.PolicyHash {
		t.Fatalf("update: %+v", resp2)
	}

	// A computer on the same channel is never sent apps.
	pc := &agentClient{h: h, installID: "linux-install-1"}
	pc.enroll(tok.Secret, core.Linux, "box")
	if r, _ := pc.checkin(agent.CheckinRequest{}); r.Apps != nil {
		t.Fatalf("a Linux agent was sent apps: %+v", r.Apps)
	}
}
