package android_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"forestmdm/internal/core"
	"forestmdm/internal/testapk"
)

type uploaded struct {
	App     core.App
	Version core.AppVersion
}

func (h *harness) upload(name string, data []byte) uploaded {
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
	if resp.StatusCode != 200 {
		h.t.Fatalf("upload %s: %d %s", name, resp.StatusCode, raw)
	}
	var out uploaded
	if err := json.Unmarshal(raw, &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *harness) installs(appID string) map[string]core.AppInstall {
	h.t.Helper()
	var page struct{ Items []core.AppInstall }
	h.must("GET", "/api/v1/apps/"+appID+"/installs", nil, &page)
	out := map[string]core.AppInstall{}
	for _, i := range page.Items {
		out[i.DeviceID] = i
	}
	return out
}

// appEntry finds an app in a generated Android policy.
func appEntry(p obj, pkg string) obj {
	list, _ := p["applications"].([]any)
	for _, a := range list {
		if m, _ := a.(obj); m["packageName"] == pkg {
			return m
		}
	}
	return nil
}

// TestLibraryApps follows a library APK onto an Android Enterprise device:
// refused while no companion app is set up, then compiled into the policy as
// a CUSTOM app with the companion app's managed configuration, reported from
// Google's application reports, pinned as the kiosk app once installed, and
// updated when a new build is uploaded.
func TestLibraryApps(t *testing.T) {
	h := newHarness(t)
	h.connect()
	name := h.phone("dev1", obj{})
	h.sync()
	dev := h.devices()[0]
	pn := policyOf(dev.ID)
	workName := h.phone("dev2", obj{"managementMode": "PROFILE_OWNER", "ownership": "PERSONALLY_OWNED"})
	h.sync()
	var work deviceView
	for _, d := range h.devices() {
		if d.ID != dev.ID {
			work = d
		}
	}

	signer := testapk.NewSigner("Example Release")
	build := func(code int, version string) []byte {
		return testapk.Build(testapk.Spec{Package: "test.example.kiosk", VersionCode: code, VersionName: version, MinSDK: 26, Label: "Test Kiosk", Signer: signer})
	}
	v1 := h.upload("kiosk.apk", build(14, "1.4"))
	var pol core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Kiosk", "priority": 5, "group_ids": []string{"all"}, "spec": map[string]any{
		"apps":  map[string]any{"required": []map[string]any{{"app_id": v1.App.ID}}},
		"kiosk": map[string]any{"enabled": true, "apps": []map[string]any{{"app_id": v1.App.ID}}},
	}}, &pol)
	h.sync()

	// Without a companion app the policy says what to do, and so does the app.
	if p := h.g.policy(pn); appEntry(p, "test.example.kiosk") != nil {
		t.Fatalf("a library app went into the policy without a companion app: %v", p["applications"])
	}
	h.g.applies(name)
	h.sync()
	if s := h.policyStatus(pol.ID)[dev.ID]; s.Status != core.PolicyFailed || !strings.Contains(s.Detail, "companion app") {
		t.Fatalf("policy without companion: %+v", s)
	}
	if i := h.installs(v1.App.ID)[dev.ID]; i.Status != core.AppFailed || !strings.Contains(i.Detail, "companion app") {
		t.Fatalf("install without companion: %+v", i)
	}

	// A package name is checked.
	var e apiError
	if code := h.do("PUT", "/api/v1/android/companion", map[string]string{"package": "not a package"}, h.token, &e); code != 400 && code != 422 {
		t.Fatalf("bad companion package: %d", code)
	}
	var st struct {
		CompanionPackage string `json:"companion_package"`
	}
	if _, states := h.guide(); states["companion"] == "done" {
		t.Fatal("the companion step is done before a package was set")
	}
	h.must("PUT", "/api/v1/android/companion", map[string]string{"package": "test.example.companion"}, &st)
	if st.CompanionPackage != "test.example.companion" {
		t.Fatalf("status: %+v", st)
	}
	// The setup guide shows it, with the form prefilled for changing it.
	g, states := h.guide()
	if states["companion"] != "done" {
		t.Fatalf("companion step: %v", states)
	}
	prefilled := false
	for _, step := range g.Steps {
		for _, b := range step.Blocks {
			if b.Form != nil && b.Form.Operation == "android.companion.set" && b.Form.Method == "PUT" &&
				len(b.Form.Fields) == 1 && b.Form.Fields[0].Default == "test.example.companion" {
				prefilled = true
			}
		}
	}
	if !prefilled {
		t.Fatal("the companion form is not prefilled with the package")
	}
	h.sync()

	p := h.g.policy(pn)
	cert := sha256.Sum256(signer.Cert.Raw)
	app := appEntry(p, "test.example.kiosk")
	if app["installType"] != "CUSTOM" || app["roles"] != nil ||
		app["signingKeyCerts"].([]any)[0].(obj)["signingKeyCertFingerprintSha256"] != base64.StdEncoding.EncodeToString(cert[:]) ||
		app["customAppConfig"].(obj)["userUninstallSettings"] != "DISALLOW_UNINSTALL_BY_USER" {
		t.Fatalf("custom app entry: %v", app)
	}
	comp := appEntry(p, "test.example.companion")
	if comp["installType"] != "FORCE_INSTALLED" || comp["roles"].([]any)[0].(obj)["roleType"] != "COMPANION_APP" {
		t.Fatalf("companion entry: %v", comp)
	}
	var queue []struct {
		Package     string `json:"package"`
		VersionCode int64  `json:"version_code"`
		URL         string `json:"url"`
		SHA256      string `json:"sha256"`
		Size        int64  `json:"size"`
	}
	if err := json.Unmarshal([]byte(comp["managedConfiguration"].(obj)["apps"].(string)), &queue); err != nil || len(queue) != 1 {
		t.Fatalf("companion configuration: %v %v", comp["managedConfiguration"], err)
	}
	q := queue[0]
	if q.Package != "test.example.kiosk" || q.VersionCode != 14 || q.SHA256 != v1.Version.SHA256 || q.Size != v1.Version.Size {
		t.Fatalf("queue entry: %+v", q)
	}
	if b, code := fetch(t, q.URL); code != 200 || len(b) != int(v1.Version.Size) {
		t.Fatalf("download from the companion configuration: %d, %d bytes", code, len(b))
	}

	// A work profile gets no custom apps, and says why.
	if p := h.g.policy(policyOf(work.ID)); appEntry(p, "test.example.kiosk") != nil || appEntry(p, "test.example.companion") != nil {
		t.Fatalf("a work profile got custom apps: %v", p["applications"])
	}
	h.g.applies(workName)
	h.sync()
	if i := h.installs(v1.App.ID)[work.ID]; i.Status != core.AppFailed || !strings.Contains(i.Detail, "work profile") {
		t.Fatalf("work profile install: %+v", i)
	}
	if s := h.policyStatus(pol.ID)[work.ID]; s.Status != core.PolicyFailed || !strings.Contains(s.Detail, "fully managed") {
		t.Fatalf("work profile policy: %+v", s)
	}

	// The kiosk waits for the app; the app is being installed.
	h.g.applies(name)
	h.sync()
	if s := h.policyStatus(pol.ID)[dev.ID]; s.Status != core.PolicyPending || !strings.Contains(s.Detail, "kiosk mode starts once") {
		t.Fatalf("policy before install: %+v", s)
	}
	if i := h.installs(v1.App.ID)[dev.ID]; i.Status != core.AppInstalling || i.VersionID != v1.Version.ID {
		t.Fatalf("install before report: %+v", i)
	}

	// The device reports the app: it is installed, and the kiosk role follows.
	reports := func(code int) []obj {
		return []obj{
			{"packageName": "com.example.mail", "versionName": "1.2.3", "versionCode": 1, "state": "INSTALLED", "applicationSource": "INSTALLED_FROM_PLAY_STORE"},
			{"packageName": "test.example.kiosk", "displayName": "Test Kiosk", "versionName": "x", "versionCode": code, "state": "INSTALLED", "applicationSource": "CUSTOM"},
		}
	}
	h.g.set(name, obj{"applicationReports": reports(14)})
	h.sync()
	if i := h.installs(v1.App.ID)[dev.ID]; i.Status != core.AppInstalled {
		t.Fatalf("install after report: %+v", i)
	}
	if roles, _ := appEntry(h.g.policy(pn), "test.example.kiosk")["roles"].([]any); len(roles) != 1 || roles[0].(obj)["roleType"] != "KIOSK" {
		t.Fatalf("kiosk role after install: %v", appEntry(h.g.policy(pn), "test.example.kiosk"))
	}
	h.g.applies(name)
	h.sync()
	if s := h.policyStatus(pol.ID)[dev.ID]; s.Status != core.PolicyApplied {
		t.Fatalf("policy after install: %+v", s)
	}

	// A new build: the companion is told, the device installs it.
	v2 := h.upload("kiosk.apk", build(15, "1.5"))
	h.sync()
	comp = appEntry(h.g.policy(pn), "test.example.companion")
	if !strings.Contains(comp["managedConfiguration"].(obj)["apps"].(string), `"version_code":15`) {
		t.Fatalf("update not passed on: %v", comp["managedConfiguration"])
	}
	if i := h.installs(v1.App.ID)[dev.ID]; i.Status != core.AppInstalling || i.VersionID != v2.Version.ID {
		t.Fatalf("install of the update: %+v", i)
	}
	h.g.set(name, obj{"applicationReports": reports(15)})
	h.sync()
	if i := h.installs(v1.App.ID)[dev.ID]; i.Status != core.AppInstalled || i.VersionID != v2.Version.ID {
		t.Fatalf("update installed: %+v", i)
	}

	// Pinning the older build cannot downgrade: that is said plainly.
	h.must("PATCH", "/api/v1/policies/"+pol.ID, map[string]any{"spec": map[string]any{
		"apps": map[string]any{"required": []map[string]any{{"app_id": v1.App.ID, "version_id": v1.Version.ID}}},
	}}, nil)
	h.sync()
	if i := h.installs(v1.App.ID)[dev.ID]; i.Status != core.AppFailed || !strings.Contains(i.Detail, "newer build") {
		t.Fatalf("pinned older build: %+v", i)
	}
	if app := appEntry(h.g.policy(pn), "test.example.kiosk"); app["roles"] != nil {
		t.Fatalf("kiosk role kept without a kiosk: %v", app)
	}
}

func fetch(t *testing.T, u string) ([]byte, int) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b, resp.StatusCode
}
