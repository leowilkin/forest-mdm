package android_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"forestmdm/internal/api"
	"forestmdm/internal/app"
	"forestmdm/internal/channel/android"
	"forestmdm/internal/core"
	"forestmdm/internal/testdb"
)

// harness boots the real server with the Android channel pointed at a fake
// Google. Set FOREST_TEST_DATABASE_URL to run on PostgreSQL.
type harness struct {
	t      *testing.T
	app    *app.App
	srv    *httptest.Server
	g      *fakeGoogle
	ch     *android.Channel
	client *http.Client
	token  string
	cfg    app.Config
	link   string // id of the enrollment link phone() enrolls with
}

// replica boots a second server on the same database, talking to the same
// fake Google: its own app, its own store connections and its own channel
// instance, as a second replica of the deployment would have.
func (h *harness) replica(tune ...func(*android.Options)) *harness {
	h.t.Helper()
	a, err := app.New(context.Background(), h.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		h.t.Fatal(err)
	}
	o := android.Options{Endpoint: h.g.srv.URL, TokenURL: h.g.srv.URL + "/token", SyncInterval: -1}
	for _, f := range tune {
		f(&o)
	}
	ch := android.NewWith(o)
	a.AddChannel(ch)
	s := api.New(a)
	s.Registry.Authorize = nil // Simulate completed step-up in protocol fixtures.
	if err := ch.Start(context.Background(), a); err != nil {
		h.t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	h.t.Cleanup(func() { srv.Close(); a.Close() })
	return &harness{t: h.t, app: a, srv: srv, g: h.g, ch: ch, client: h.client, token: h.token, cfg: h.cfg}
}

// phone adds a device that enrolled with a working Forest enrollment link,
// the way Forest's own QR code enrolls one.
func (h *harness) phone(id string, fields obj) string {
	h.t.Helper()
	if h.link == "" {
		h.link, _ = h.enrollmentLink(map[string]any{"name": "test phones"})
	}
	f := obj{"enrollmentTokenData": tokenData(h.link)}
	for k, v := range fields {
		f[k] = v
	}
	return h.g.addDevice(id, f)
}

// at formats a moment the way Google reports enrollment times.
func at(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }

func newHarness(t *testing.T, tune ...func(*android.Options)) *harness {
	t.Helper()
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, DatabaseURL: testdb.URL(t), SetupCode: "TEST-CODE", AgentDir: filepath.Join(dir, "agents"), Dev: true}
	a, err := app.New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	g := newFakeGoogle(t)
	// The background loop is off: tests call SyncNow so nothing depends on timing.
	o := android.Options{Endpoint: g.srv.URL, TokenURL: g.srv.URL + "/token", SyncInterval: -1}
	for _, f := range tune {
		f(&o)
	}
	ch := android.NewWith(o)
	a.AddChannel(ch)
	s := api.New(a)
	s.Registry.Authorize = nil // Simulate completed step-up in protocol fixtures.
	if err := ch.Start(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	jar, _ := cookiejar.New(nil)
	h := &harness{t: t, app: a, srv: srv, g: g, ch: ch, client: &http.Client{Jar: jar}, cfg: cfg}
	t.Cleanup(func() { srv.Close(); a.Close() })

	admin := map[string]string{"setup_code": "test-code", "email": "admin@example.test", "name": "Admin", "password": "correct horse battery"}
	if code := h.do("POST", "/api/v1/setup/admin", admin, "cookie", nil); code != 200 {
		t.Fatalf("create admin: %d", code)
	}
	var tok struct{ Token string }
	if code := h.do("POST", "/api/v1/api-tokens", map[string]any{"name": "test", "role": "admin"}, "cookie", &tok); code != 200 {
		t.Fatalf("create api token: %d", code)
	}
	h.token = tok.Token
	h.must("PATCH", "/api/v1/settings", map[string]string{"org_name": "Test Org", "public_url": h.srv.URL}, nil)
	return h
}

func (h *harness) do(method, path string, body any, auth string, out any) int {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, rd)
	client := http.DefaultClient
	switch auth {
	case "":
	case "cookie":
		client = h.client
		req.Header.Set("X-Forest-Request", "1")
	default:
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	resp, err := client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("%s %s: bad JSON %q: %v", method, path, raw, err)
		}
	}
	if resp.StatusCode >= 500 {
		h.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, raw)
	}
	return resp.StatusCode
}

func (h *harness) must(method, path string, body any, out any) {
	h.t.Helper()
	var raw json.RawMessage
	if code := h.do(method, path, body, h.token, &raw); code >= 300 {
		h.t.Fatalf("%s %s: status %d: %s", method, path, code, raw)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

type apiError struct {
	Error struct{ Code, Message string }
}

// connect uploads a key and binds the enterprise through signup + callback.
func (h *harness) connect() {
	h.t.Helper()
	h.must("POST", "/api/v1/android/service-account", map[string]string{"key": serviceAccountKey(h.t)}, nil)
	var su struct{ URL string }
	h.must("POST", "/api/v1/android/enterprise/signup", map[string]string{}, &su)
	var cb string
	h.g.with(func() { cb = h.g.signups[len(h.g.signups)-1]["callbackUrl"] })
	resp, err := http.Get(cb + "&enterpriseToken=good-enterprise-token")
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		h.t.Fatalf("signup callback: %d", resp.StatusCode)
	}
}

func (h *harness) sync() android.SyncResult {
	h.t.Helper()
	var res android.SyncResult
	h.must("POST", "/api/v1/android/sync", nil, &res)
	return res
}

func (h *harness) guide() (app.Guide, map[string]string) {
	h.t.Helper()
	var g app.Guide
	h.must("GET", "/api/v1/setup/guides/android", nil, &g)
	states := map[string]string{}
	for _, s := range g.Steps {
		states[s.ID] = s.State
	}
	return g, states
}

type deviceView struct {
	ID        string
	Name      string
	Status    string
	Serial    string
	Model     string
	Platform  string
	OSVersion string `json:"os_version"`
	Compliant *bool
	Facts     core.Facts
	Channels  []core.DeviceChannel
	Commands  []string `json:"supported_commands"`
}

func (h *harness) devices() []deviceView {
	h.t.Helper()
	var page struct{ Items []deviceView }
	h.must("GET", "/api/v1/devices", nil, &page)
	return page.Items
}

func (h *harness) device(id string) deviceView {
	h.t.Helper()
	var d deviceView
	h.must("GET", "/api/v1/devices/"+id, nil, &d)
	return d
}

func (h *harness) enrollmentLink(body map[string]any) (id, secret string) {
	h.t.Helper()
	var tok struct{ ID, Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", body, &tok)
	return tok.ID, tok.Secret
}

func (h *harness) methods(secret string) (bool, map[string]app.EnrollmentMethod) {
	h.t.Helper()
	var info struct {
		Valid   bool
		Methods []app.EnrollmentMethod
	}
	h.do("GET", "/api/v1/enroll/"+secret, nil, "", &info)
	out := map[string]app.EnrollmentMethod{}
	for _, m := range info.Methods {
		out[m.ID] = m
	}
	return info.Valid, out
}

func tokenData(forestTokenID string) string {
	return `{"forest_token":"` + forestTokenID + `","mode":"managed"}`
}

// ninetyDays is how Google writes a 90 day duration.
var ninetyDays = strconv.Itoa(90*24*60*60) + "s"

func policyOf(deviceID string) string { return fakeEnterprise + "/policies/forest-" + deviceID }

func (h *harness) command(deviceID, typ string, payload any) core.Command {
	h.t.Helper()
	var cmd core.Command
	h.must("POST", "/api/v1/devices/"+deviceID+"/commands", map[string]any{"type": typ, "payload": payload}, &cmd)
	h.must("GET", "/api/v1/commands/"+cmd.ID, nil, &cmd)
	return cmd
}

func (h *harness) policyStatus(policyID string) map[string]core.PolicyStatus {
	h.t.Helper()
	var page struct{ Items []core.PolicyStatus }
	h.must("GET", "/api/v1/policies/"+policyID+"/status", nil, &page)
	out := map[string]core.PolicyStatus{}
	for _, s := range page.Items {
		if s.Channel == android.ID {
			out[s.DeviceID] = s
		}
	}
	return out
}

// ---- setup: key, signup, callback, guide ----

func TestSetupFromZero(t *testing.T) {
	h := newHarness(t)

	g, states := h.guide()
	if g.State != "in_progress" || states["before"] != "done" || states["project"] != "current" || states["enterprise"] != "todo" {
		t.Fatalf("fresh guide: %s %v", g.State, states)
	}
	if _, ms := h.methods("nope"); len(ms) != 0 {
		t.Fatal("enrollment methods before setup")
	}

	// The key is checked before it is saved.
	var e apiError
	if code := h.do("POST", "/api/v1/android/service-account", map[string]string{"key": "not json"}, h.token, &e); code != 422 {
		t.Fatalf("garbage key: want 422, got %d", code)
	}
	if code := h.do("POST", "/api/v1/android/service-account", map[string]string{"key": `{"type":"authorized_user"}`}, h.token, &e); code != 422 || !strings.Contains(e.Error.Message, "not a service account key") {
		t.Fatalf("wrong key type: %d %+v", code, e)
	}
	key := serviceAccountKey(t)
	h.g.with(func() { h.g.apiDisabled = true })
	if code := h.do("POST", "/api/v1/android/service-account", map[string]string{"key": key}, h.token, &e); code != 409 || e.Error.Code != "google_api_disabled" || !strings.Contains(e.Error.Message, fakeProject) {
		t.Fatalf("API disabled: %d %+v", code, e)
	}
	if h.app.Setting(context.Background(), "android.service_account_key") != "" {
		t.Fatal("a key that failed its check was stored")
	}
	h.g.with(func() { h.g.apiDisabled = false })
	var viewer struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "ro", "role": "viewer"}, &viewer)
	if code := h.do("POST", "/api/v1/android/service-account", map[string]string{"key": key}, viewer.Token, nil); code != 403 {
		t.Fatalf("viewer uploading a key: want 403, got %d", code)
	}

	var raw json.RawMessage
	h.must("POST", "/api/v1/android/service-account", map[string]string{"key": key}, &raw)
	var st android.Status
	_ = json.Unmarshal(raw, &st)
	if st.ProjectID != fakeProject || st.ServiceAccount != fakeAccount || st.KeyWorks == nil || !*st.KeyWorks || st.Ready {
		t.Fatalf("status after upload: %+v", st)
	}
	if strings.Contains(string(raw), "PRIVATE KEY") {
		t.Fatal("the upload response contains the private key")
	}
	// Encrypted at rest, and the token endpoint named inside the key file is not used.
	stored, secret, err := h.app.Store.Setting(context.Background(), "android.service_account_key")
	if err != nil || !secret || strings.Contains(stored, "PRIVATE KEY") || strings.Contains(stored, fakeProject) {
		t.Fatalf("key at rest: secret=%v err=%v", secret, err)
	}
	if h.g.tokenRequests == 0 {
		t.Fatal("no access token was requested from the configured token endpoint")
	}
	h.must("GET", "/api/v1/android/status", nil, &raw)
	if strings.Contains(string(raw), "PRIVATE KEY") {
		t.Fatal("android.status contains the private key")
	}

	g, states = h.guide()
	if states["key"] != "done" || states["service_account"] != "done" || states["enterprise"] != "current" || states["enroll"] != "todo" {
		t.Fatalf("guide after key: %v", states)
	}
	form := false
	for _, s := range g.Steps {
		for _, b := range s.Blocks {
			if b.Form != nil && b.Form.Operation == "android.key.upload" {
				form = b.Form.Method == "POST" && b.Form.Path == "/api/v1/android/service-account" && b.Form.Fields[0].Type == "file" && b.Form.Fields[0].Name == "key"
			}
		}
	}
	if !form {
		t.Fatal("the guide has no file form for android.key.upload")
	}

	// Signup: Google gets a callback on this server, with an unguessable state.
	var su struct{ URL string }
	h.must("POST", "/api/v1/android/enterprise/signup", map[string]string{"display_name": "Test Org Devices", "admin_email": "owner@example.test"}, &su)
	sent := h.g.signups[0]
	cb, err := url.Parse(sent["callbackUrl"])
	if err != nil || !strings.HasPrefix(sent["callbackUrl"], h.srv.URL+"/android/signup/callback?state=") || len(cb.Query().Get("state")) < 32 {
		t.Fatalf("callback url: %q", sent["callbackUrl"])
	}
	if sent["projectId"] != fakeProject || sent["adminEmail"] != "owner@example.test" || !strings.HasPrefix(su.URL, "https://signup.example.test/") {
		t.Fatalf("signup: %v %q", sent, su.URL)
	}
	h.must("GET", "/api/v1/android/status", nil, &st)
	if !st.SignupPending {
		t.Fatal("signup should be pending")
	}

	get := func(u string) (int, string) {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	// Anyone can reach the callback, so it does nothing without the right state.
	if code, _ := get(h.srv.URL + "/android/signup/callback?enterpriseToken=good-enterprise-token"); code != 400 {
		t.Fatalf("callback without state: want 400, got %d", code)
	}
	if code, _ := get(h.srv.URL + "/android/signup/callback?state=" + strings.Repeat("0", 32) + "&enterpriseToken=good-enterprise-token"); code != 400 {
		t.Fatalf("callback with a wrong state: want 400, got %d", code)
	}
	if len(h.g.created) != 0 {
		t.Fatal("an unauthenticated callback reached Google")
	}
	if code, body := get(sent["callbackUrl"] + "&enterpriseToken=bad"); code != 400 || !strings.Contains(body, "could not be connected") {
		t.Fatalf("callback with a token Google rejects: %d", code)
	}
	code, body := get(sent["callbackUrl"] + "&enterpriseToken=good-enterprise-token")
	if code != 200 || !strings.Contains(body, "Android Enterprise is connected") {
		t.Fatalf("callback: %d %s", code, body)
	}
	made := h.g.created[len(h.g.created)-1]
	if made["projectId"] != fakeProject || made["signupUrlName"] != "signupUrls/S1" || made["enterpriseToken"] != "good-enterprise-token" || made["displayName"] != "Test Org Devices" {
		t.Fatalf("enterprises.create: %v", made)
	}
	// The link is single use.
	if code, _ := get(sent["callbackUrl"] + "&enterpriseToken=good-enterprise-token"); code != 200 || len(h.g.created) != 2 {
		t.Fatalf("second callback: %d, %d creates", code, len(h.g.created))
	}

	h.must("GET", "/api/v1/android/status", nil, &st)
	if !st.Ready || st.Enterprise != fakeEnterprise || st.EnterpriseName != "Test Org Devices" || st.SignupPending {
		t.Fatalf("status after signup: %+v", st)
	}
	// New devices start on a policy that turns the status reports on.
	def := h.g.policy(fakeEnterprise + "/policies/forest-default")
	if rep, _ := def["statusReportingSettings"].(obj); rep["applicationReportsEnabled"] != true || rep["deviceSettingsEnabled"] != true || rep["softwareInfoEnabled"] != true {
		t.Fatalf("default policy: %v", def)
	}
	g, states = h.guide()
	if states["enterprise"] != "done" || states["enroll"] != "current" || g.State != "in_progress" {
		t.Fatalf("guide after signup: %s %v", g.State, states)
	}
	if code := h.do("POST", "/api/v1/android/enterprise/signup", map[string]string{}, h.token, nil); code != 409 {
		t.Fatalf("second signup: want 409, got %d", code)
	}

	// Every android operation is in the API reference and is an MCP tool.
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Tool        string `json:"x-mcp-tool"`
		}
	}
	h.do("GET", "/api/v1/openapi.json", nil, "", &doc)
	tools := map[string]bool{}
	for _, item := range doc.Paths {
		for _, o := range item {
			tools[o.Tool] = true
		}
	}
	for _, want := range []string{"android_status", "android_key_upload", "android_key_delete", "android_enterprise_signup", "android_enterprise_complete",
		"android_enterprise_adopt", "android_enterprise_unbind", "android_sync"} {
		if !tools[want] {
			t.Errorf("missing operation / MCP tool %s", want)
		}
	}

	// The channel lists only setting keys and commands the core knows.
	info := h.ch.Info()
	for _, s := range info.Settings[core.Android] {
		if !contains(core.PolicySettings, s) {
			t.Errorf("unknown setting key %q", s)
		}
	}
	for _, c := range info.Commands[core.Android] {
		if !contains(core.CommandTypes, c) {
			t.Errorf("unknown command type %q", c)
		}
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func TestCompleteByHandAndAdopt(t *testing.T) {
	h := newHarness(t)
	h.must("POST", "/api/v1/android/service-account", map[string]string{"key": serviceAccountKey(t)}, nil)
	if code := h.do("POST", "/api/v1/android/enterprise/complete", map[string]string{"enterprise_token": "good-enterprise-token"}, h.token, nil); code != 409 {
		t.Fatalf("complete without a signup: want 409, got %d", code)
	}
	h.must("POST", "/api/v1/android/enterprise/signup", map[string]string{}, nil)
	var st android.Status
	h.must("POST", "/api/v1/android/enterprise/complete", map[string]string{"enterprise_token": "good-enterprise-token"}, &st)
	if !st.Ready || st.Enterprise != fakeEnterprise || st.EnterpriseName != "Test Org" {
		t.Fatalf("complete by hand: %+v", st)
	}

	// A second server on the same project finds the enterprise and adopts it.
	h2 := newHarness(t)
	h2.g.with(func() {
		h2.g.enterprise = obj{"name": fakeEnterprise, "enterpriseDisplayName": "Test Org"}
		h2.g.existing = []obj{h2.g.enterprise}
	})
	h2.must("POST", "/api/v1/android/service-account", map[string]string{"key": serviceAccountKey(t)}, &st)
	if len(st.AvailableEnterprises) != 1 || st.AvailableEnterprises[0].Name != fakeEnterprise {
		t.Fatalf("available enterprises: %+v", st.AvailableEnterprises)
	}
	if code := h2.do("POST", "/api/v1/android/enterprise/adopt", map[string]string{"name": "LC00test"}, h2.token, nil); code != 422 {
		t.Fatalf("adopt with a malformed name: want 422, got %d", code)
	}
	h2.must("POST", "/api/v1/android/enterprise/adopt", map[string]string{"name": fakeEnterprise}, &st)
	if !st.Ready || st.Enterprise != fakeEnterprise {
		t.Fatalf("adopt: %+v", st)
	}
	// The key cannot be removed, or swapped for another project's, while connected.
	if code := h2.do("DELETE", "/api/v1/android/service-account", nil, h2.token, nil); code != 409 {
		t.Fatalf("delete key while connected: want 409, got %d", code)
	}
	other := strings.ReplaceAll(serviceAccountKey(t), fakeProject, "another-project")
	if code := h2.do("POST", "/api/v1/android/service-account", map[string]string{"key": other}, h2.token, nil); code != 409 {
		t.Fatalf("key from another project: want 409, got %d", code)
	}

	// Devices that were in the enterprise before it was connected here are
	// taken in even though this server never issued their enrollment link, and
	// connecting changes nothing on them: no policy is written for them and
	// they are not pointed at another one.
	oldPolicy := fakeEnterprise + "/policies/from-the-old-server"
	before := h2.g.addDevice("before", obj{"enrollmentTokenData": tokenData("tok_from_an_earlier_server"), "enrollmentTime": at(-48 * time.Hour), "policyName": oldPolicy})
	// One that enrolls afterwards with a link this server does not know is
	// neither taken in nor erased: Forest cannot prove the link was invalid.
	h2.g.addDevice("after", obj{"enrollmentTokenData": tokenData("tok_from_an_earlier_server"), "enrollmentTime": at(time.Minute)})
	res := h2.sync()
	if res.Enrolled != 1 || res.Rejected != 0 || res.Held != 1 || len(h2.devices()) != 1 || h2.devices()[0].Serial != "SER-before" {
		t.Fatalf("sync after adopting: %+v", res)
	}
	adopted := h2.devices()[0]
	if len(h2.g.deletes) != 0 || len(h2.g.devicePatches) != 0 || h2.g.devices[before]["policyName"] != oldPolicy || h2.g.patches[policyOf(adopted.ID)] != 0 {
		t.Fatalf("adopting touched a device: deletes=%v patches=%v policy=%v", h2.g.deletes, h2.g.devicePatches, h2.g.devices[before]["policyName"])
	}
	h2.g.set(before, obj{})
	if h2.sync(); len(h2.g.devicePatches) != 0 || h2.g.patches[policyOf(adopted.ID)] != 0 {
		t.Fatalf("a later sync replaced an adopted device's policy: %v", h2.g.devicePatches)
	}
	// Assigning a Forest policy is what replaces the old one.
	yes := true
	h2.must("POST", "/api/v1/policies", map[string]any{"name": "Phones", "group_ids": []string{"all"}, "spec": core.PolicySpec{
		Restrictions: &core.Restrictions{AppStore: &yes}}}, nil)
	if h2.g.devices[before]["policyName"] != policyOf(adopted.ID) || h2.g.policy(policyOf(adopted.ID))["playStoreMode"] != "BLACKLIST" {
		t.Fatalf("after assigning a Forest policy: %v %v", h2.g.devices[before]["policyName"], h2.g.policy(policyOf(adopted.ID)))
	}
	// The guide says what adopting does to apps before anyone does it.
	var st2 android.Status
	h2.must("GET", "/api/v1/android/status", nil, &st2)
	if len(st2.HeldDevices) != 1 || st2.HeldDevices[0].ID != "after" || !st2.HeldDevices[0].NeedsErase {
		t.Fatalf("held devices after adopting: %+v", st2.HeldDevices)
	}
}

// ---- enrollment ----

func TestEnrollmentTokensAndQR(t *testing.T) {
	h := newHarness(t)
	h.connect()
	id, secret := h.enrollmentLink(map[string]any{"name": "phones", "expires_in_days": 2})

	valid, ms := h.methods(secret)
	managed, profile := ms["android-fully-managed"], ms["android-work-profile"]
	if !valid || len(ms) != 2 || managed.Channel != android.ID || profile.Platforms[0] != core.Android {
		t.Fatalf("methods: %v %+v", valid, ms)
	}
	if len(h.g.tokens) != 2 {
		t.Fatalf("want two enrollment tokens at Google, got %d", len(h.g.tokens))
	}
	var managedTok, profileTok obj
	for _, tk := range h.g.tokens {
		if tk["allowPersonalUsage"] == "PERSONAL_USAGE_DISALLOWED" {
			managedTok = tk
		} else if tk["allowPersonalUsage"] == "PERSONAL_USAGE_ALLOWED" {
			profileTok = tk
		}
	}
	if managedTok == nil || profileTok == nil {
		t.Fatalf("tokens: %v", h.g.tokens)
	}
	// The Forest link travels as additional data; its secret does not.
	var data map[string]string
	_ = json.Unmarshal([]byte(managedTok["additionalData"].(string)), &data)
	if data["forest_token"] != id || strings.Contains(managedTok["additionalData"].(string), secret) {
		t.Fatalf("additional data: %v", managedTok["additionalData"])
	}
	if managedTok["policyName"] != fakeEnterprise+"/policies/forest-default" || managedTok["oneTimeOnly"] == true {
		t.Fatalf("managed token: %v", managedTok)
	}
	// The link expires in two days, so the code must not outlive it.
	var secs int
	if _, err := fmtSscan(managedTok["duration"], &secs); err != nil || secs > 2*86400 || secs < 2*86400-120 {
		t.Fatalf("duration: %v", managedTok["duration"])
	}

	var qr, link, code string
	for _, b := range managed.Blocks {
		if b.Kind == app.BlockQR {
			qr = b.Value
		}
	}
	for _, b := range profile.Blocks {
		switch b.Kind {
		case app.BlockLink:
			link = b.URL
		case app.BlockCopy:
			code = b.Value
		}
	}
	var payload map[string]any
	if qr != managedTok["qrCode"] || json.Unmarshal([]byte(qr), &payload) != nil {
		t.Fatalf("QR payload: %q", qr)
	}
	if link != "https://enterprise.google.com/android/enroll?et="+profileTok["value"].(string) || code != profileTok["value"] {
		t.Fatalf("work profile link %q code %q", link, code)
	}
	text := ""
	for _, b := range managed.Blocks {
		text += b.Text
	}
	if !strings.Contains(text, "six times") {
		t.Fatal("the fully managed steps do not mention the six taps")
	}

	// Showing the page again reuses the codes.
	h.methods(secret)
	if len(h.g.tokens) != 2 {
		t.Fatalf("codes were not reused: %d", len(h.g.tokens))
	}
	// They are sealed in the database.
	keys, _ := h.app.Store.KVKeys(context.Background(), "android.tokens", "")
	if len(keys) != 2 {
		t.Fatalf("cached tokens: %v", keys)
	}
	sealed, _ := h.app.Store.KVGet(context.Background(), "android.tokens", keys[0])
	if bytes.Contains(sealed, []byte("ENROLLVALUE")) {
		t.Fatal("an enrollment code is stored in the clear")
	}

	// A single-use link becomes a one-time code.
	_, once := h.enrollmentLink(map[string]any{"name": "one phone", "max_uses": 1})
	h.methods(once)
	oneTime := 0
	for _, tk := range h.g.tokens {
		if tk["oneTimeOnly"] == true {
			oneTime++
		}
	}
	if oneTime != 2 {
		t.Fatalf("one-time tokens: %d", oneTime)
	}

	// Revoking the link removes its codes at Google at the next sync.
	h.must("POST", "/api/v1/enrollment-tokens/"+id+"/revoke", nil, nil)
	if valid, ms := h.methods(secret); valid || len(ms) != 0 {
		t.Fatal("a revoked link still offers Android enrollment")
	}
	h.sync()
	if len(h.g.deletedTokens) != 2 || len(h.g.tokens) != 2 {
		t.Fatalf("after revoke: deleted %v, left %d", h.g.deletedTokens, len(h.g.tokens))
	}
}

// ---- device sync ----

func TestDeviceSync(t *testing.T) {
	h := newHarness(t)
	h.connect()
	var group core.Group
	h.must("POST", "/api/v1/groups", map[string]any{"name": "Phones"}, &group)
	tokenID, _ := h.enrollmentLink(map[string]any{"name": "phones", "group_id": group.ID})

	// A device still in the setup wizard is not enrolled yet.
	name := h.g.addDevice("dev1", obj{"enrollmentTokenData": tokenData(tokenID), "state": "PROVISIONING"})
	if res := h.sync(); res.Enrolled != 0 || len(h.devices()) != 0 {
		t.Fatalf("a provisioning device was enrolled: %+v", res)
	}
	h.g.set(name, obj{"state": "ACTIVE"})
	// Three devices, so the list spans two pages.
	h.g.addDevice("dev2", obj{"enrollmentTokenData": tokenData(tokenID), "managementMode": "PROFILE_OWNER", "ownership": "PERSONALLY_OWNED",
		"securityPosture": obj{"devicePosture": "POTENTIALLY_COMPROMISED"}, "deviceSettings": obj{"isEncrypted": true, "isDeviceSecure": false},
		"softwareInfo": obj{"androidVersion": "13", "systemUpdateInfo": obj{"updateStatus": "SECURITY_UPDATE_AVAILABLE"}}})
	h.g.addDevice("dev3", obj{}) // enrolled some other way: no Forest link
	res := h.sync()
	if res.Devices != 3 || res.Enrolled != 3 || res.Removed != 0 || res.Rejected != 0 {
		t.Fatalf("first sync: %+v", res)
	}

	byExt := map[string]deviceView{}
	for _, d := range h.devices() {
		if len(d.Channels) != 1 || d.Channels[0].Channel != android.ID {
			t.Fatalf("channels: %+v", d.Channels)
		}
		byExt[d.Channels[0].ExternalID] = h.device(d.ID)
	}
	d1, d2 := byExt["dev1"], byExt["dev2"]
	if d1.ID == "" || d2.ID == "" || byExt["dev3"].ID == "" {
		t.Fatalf("devices: %v", byExt)
	}
	f := d1.Facts
	if d1.Platform != "android" || d1.Status != core.DeviceEnrolled || d1.Name != "Acme Phone 9" || d1.Serial != "SER-dev1" || d1.Model != "Phone 9" || d1.OSVersion != "14" {
		t.Fatalf("device record: %+v", d1)
	}
	if f.OSName != "Android" || f.OSVersion != "14" || f.OSBuild != "UP1A.000000.001" || f.Kernel != "6.1.0-test" ||
		f.MemoryBytes != 8000000000 || f.DiskTotalBytes != 128000000000 || f.DiskFreeBytes != 64000000000 ||
		f.IMEI != "000000000000001" || f.PhoneNumber != "+10000000001" || len(f.MACAddresses) != 1 {
		t.Fatalf("facts: %+v", f)
	}
	yes := func(b *bool) bool { return b != nil && *b }
	no := func(b *bool) bool { return b != nil && !*b }
	if !yes(f.DiskEncrypted) || !yes(f.PasscodeSet) || !yes(f.Supervised) || !no(f.Rooted) || f.BatteryPercent == nil || *f.BatteryPercent != 77 || f.UpdatesPending == nil || *f.UpdatesPending != 0 {
		t.Fatalf("posture facts: %+v", f)
	}
	if f.Extra["android_security_patch_level"] != "2026-11-05" || f.Extra["android_management_mode"] != "DEVICE_OWNER" {
		t.Fatalf("extra facts: %v", f.Extra)
	}
	f2 := d2.Facts
	if !no(f2.Supervised) || f2.Rooted != nil || !no(f2.PasscodeSet) || f2.UpdatesPending == nil || *f2.UpdatesPending != 1 || d2.OSVersion != "13" {
		t.Fatalf("work profile facts: %+v", f2)
	}
	if !contains(d1.Commands, "lock") || !contains(d1.Commands, "wipe") || contains(d1.Commands, "run_script") {
		t.Fatalf("supported commands: %v", d1.Commands)
	}

	// Tied to the right Forest link and its group; the third device to neither.
	var grp struct {
		DeviceCount int `json:"device_count"`
	}
	h.must("GET", "/api/v1/groups/"+group.ID, nil, &grp)
	var toks struct {
		Items []struct {
			ID   string
			Uses int
		}
	}
	h.must("GET", "/api/v1/enrollment-tokens", nil, &toks)
	if grp.DeviceCount != 2 || len(toks.Items) != 1 || toks.Items[0].Uses != 2 {
		t.Fatalf("group has %d devices, link: %+v", grp.DeviceCount, toks.Items)
	}

	var sw struct{ Items []core.Software }
	h.must("GET", "/api/v1/devices/"+d1.ID+"/software", nil, &sw)
	if len(sw.Items) != 1 || sw.Items[0].Name != "Example Mail" || sw.Items[0].BundleID != "com.example.mail" || sw.Items[0].Version != "1.2.3" || sw.Items[0].Source != "store" {
		t.Fatalf("software: %+v", sw.Items)
	}

	// Each device Forest enrolled was given its own policy and pointed at it.
	// The one that came some other way keeps the policy it has.
	if h.g.devices[name]["policyName"] != policyOf(d1.ID) || h.g.patches[policyOf(d1.ID)] != 1 || len(h.g.devicePatches) != 2 ||
		h.g.devices[fakeEnterprise+"/devices/dev3"]["policyName"] != fakeEnterprise+"/policies/forest-default" {
		t.Fatalf("policy assignment: %v %v", h.g.devices[name]["policyName"], h.g.devicePatches)
	}

	// Nothing changed: the next sync writes nothing to Google and enrolls nobody.
	res = h.sync()
	if res.Enrolled != 0 || res.Updated != 0 || h.g.patches[policyOf(d1.ID)] != 1 || len(h.g.devicePatches) != 2 || len(h.devices()) != 3 || toks.Items[0].Uses != 2 {
		t.Fatalf("idle sync: %+v patches=%d", res, h.g.patches[policyOf(d1.ID)])
	}
	// A new report updates inventory.
	h.g.set(name, obj{"softwareInfo": obj{"androidVersion": "15"}, "deviceSettings": obj{"isEncrypted": true, "isDeviceSecure": false}})
	if res = h.sync(); res.Updated != 1 {
		t.Fatalf("sync after a new report: %+v", res)
	}
	if d := h.device(d1.ID); d.OSVersion != "15" || !no(d.Facts.PasscodeSet) || d.Facts.IMEI == "" {
		t.Fatalf("updated facts: %+v", d)
	}

	// The device is gone from Google: unenrolled in Forest, its policy removed.
	h.g.with(func() { delete(h.g.devices, name) })
	if res = h.sync(); res.Removed != 1 || res.Devices != 2 {
		t.Fatalf("sync after removal: %+v", res)
	}
	if d := h.device(d1.ID); d.Status != core.DeviceUnenrolled || len(d.Channels) != 0 {
		t.Fatalf("vanished device: %+v", d)
	}
	if _, ok := h.g.policies[policyOf(d1.ID)]; ok {
		t.Fatal("the policy of a removed device is still at Google")
	}
	g, states := h.guide()
	if g.State != "ready" || states["enroll"] != "done" {
		t.Fatalf("guide with devices: %s %v", g.State, states)
	}
}

func TestEnrollmentLimits(t *testing.T) {
	h := newHarness(t)
	h.connect()
	tokenID, _ := h.enrollmentLink(map[string]any{"name": "two phones", "max_uses": 2})
	with := func(d time.Duration, more obj) obj {
		f := obj{"enrollmentTokenData": tokenData(tokenID), "enrollmentTime": at(d)}
		for k, v := range more {
			f[k] = v
		}
		return f
	}
	h.g.addDevice("a", with(-3*time.Hour, nil))
	h.g.addDevice("b", with(-2*time.Hour, nil))
	if res := h.sync(); res.Enrolled != 2 {
		t.Fatalf("sync: %+v", res)
	}
	// A third device squeezed in after the limit. Google cannot count, and
	// Forest's records show both uses went to devices that enrolled earlier,
	// so the link was already used up when this one enrolled: it is removed.
	c := h.g.addDevice("c", with(-time.Hour, nil))
	res := h.sync()
	if res.Rejected != 1 || res.Enrolled != 0 || res.Held != 0 || len(h.devices()) != 2 {
		t.Fatalf("over the limit: %+v, %d devices", res, len(h.devices()))
	}
	if len(h.g.deletes) != 1 || !strings.HasPrefix(h.g.deletes[0], c+"?") || !strings.Contains(h.g.deletes[0], "wipeReasonMessage=") {
		t.Fatalf("deletes: %v", h.g.deletes)
	}
	// Devices that enrolled before the two Forest counted are a different
	// matter: the link still had uses when they enrolled, so nothing proves
	// they were over the limit. They are held, never erased.
	h.g.addDevice("old1", with(-48*time.Hour, nil))
	old2 := h.g.addDevice("old2", with(-48*time.Hour, obj{"managementMode": "PROFILE_OWNER"}))
	old3 := h.g.addDevice("old3", with(-48*time.Hour, obj{"managementMode": "PROFILE_OWNER", "ownership": "PERSONALLY_OWNED"}))
	old4 := h.g.addDevice("old4", with(-48*time.Hour, obj{"managementMode": "PROFILE_OWNER", "ownership": "OWNERSHIP_UNSPECIFIED"}))
	res = h.sync()
	if res.Rejected != 0 || res.Enrolled != 0 || res.Held != 4 || len(h.g.deletes) != 1 || len(h.devices()) != 2 {
		t.Fatalf("old devices: %+v deletes=%v", res, h.g.deletes)
	}
	var st android.Status
	h.must("GET", "/api/v1/android/status", nil, &st)
	hd := st.HeldDevices
	if len(hd) != 4 || hd[0].ID != "old1" || hd[0].Serial != "SER-old1" || hd[0].Mode != "DEVICE_OWNER" || !hd[0].NeedsErase ||
		hd[1].Mode != "PROFILE_OWNER" || hd[1].Ownership != "COMPANY_OWNED" || !hd[1].NeedsErase ||
		hd[2].Ownership != "PERSONALLY_OWNED" || hd[2].NeedsErase || !hd[3].NeedsErase || hd[0].Reason == "" {
		t.Fatalf("held devices: %+v", hd)
	}
	// A held device has no Forest policy: it was never pointed at one.
	if len(h.g.devicePatches) != 2 {
		t.Fatalf("device patches: %v", h.g.devicePatches)
	}
	// Only an administrator settles a held device, and only a held one.
	var op struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "operator", "role": "operator"}, &op)
	if code := h.do("POST", "/api/v1/android/held/old1/accept", nil, op.Token, nil); code != 403 {
		t.Fatalf("operator accepting a held device: want 403, got %d", code)
	}
	if code := h.do("DELETE", "/api/v1/android/held/old3", nil, op.Token, nil); code != 403 {
		t.Fatalf("operator removing a held device: want 403, got %d", code)
	}
	if code := h.do("POST", "/api/v1/android/held/nobody/accept", nil, h.token, nil); code != 404 {
		t.Fatalf("accepting an unknown device: want 404, got %d", code)
	}
	if code := h.do("DELETE", "/api/v1/android/held/a?erase=true", nil, h.token, nil); code != 404 {
		t.Fatalf("removing an enrolled device as if it were held: want 404, got %d", code)
	}

	// Removing a held device erases it unless it is positively a personally
	// owned phone with a work profile, so every other kind needs erase=true,
	// and the refusal says which kind it is.
	refused := func(id, want string) {
		t.Helper()
		var e apiError
		if code := h.do("DELETE", "/api/v1/android/held/"+id, nil, h.token, &e); code != 409 || e.Error.Code != "erase_required" || !strings.Contains(e.Error.Message, want) {
			t.Fatalf("removing %s without erase: %d %+v", id, code, e)
		}
		if len(h.g.deletes) != 1 {
			t.Fatalf("removing %s without erase reached Google: %v", id, h.g.deletes)
		}
	}
	refused("old1", "fully managed")
	refused("old2", "company-owned device with a work profile")
	refused("old4", "ownership unknown")
	// What the list said a minute ago does not count: Google is asked again.
	h.g.with(func() { h.g.devices[old3]["ownership"] = "COMPANY_OWNED" })
	refused("old3", "company-owned device with a work profile")
	h.g.with(func() { h.g.devices[old3]["ownership"] = "PERSONALLY_OWNED" })
	h.must("DELETE", "/api/v1/android/held/old3", nil, nil)
	if len(h.g.deletes) != 2 || !strings.HasPrefix(h.g.deletes[1], old3+"?") {
		t.Fatalf("removing a personal work profile: %v", h.g.deletes)
	}
	h.must("DELETE", "/api/v1/android/held/old2?erase=true", nil, nil)
	h.must("DELETE", "/api/v1/android/held/old4?erase=true", nil, nil)
	if len(h.g.deletes) != 4 || !strings.HasPrefix(h.g.deletes[2], old2+"?") || !strings.HasPrefix(h.g.deletes[3], old4+"?") {
		t.Fatalf("removing with erase: %v", h.g.deletes)
	}
	h.must("GET", "/api/v1/android/status", nil, &st)
	if len(st.HeldDevices) != 1 || st.HeldDevices[0].ID != "old1" {
		t.Fatalf("after removing held devices: %+v", st.HeldDevices)
	}

	// Accepted: it is enrolled without counting a use of the dead link, and
	// keeps the policy it has.
	h.must("POST", "/api/v1/android/held/old1/accept", nil, &res)
	if res.Enrolled != 1 || res.Held != 0 || len(h.devices()) != 3 || len(h.g.deletes) != 4 || len(h.g.devicePatches) != 2 {
		t.Fatalf("accept: %+v patches=%v", res, h.g.devicePatches)
	}
	var toks struct{ Items []core.EnrollmentToken }
	h.must("GET", "/api/v1/enrollment-tokens", nil, &toks)
	if toks.Items[0].Uses != 2 {
		t.Fatalf("uses after accepting: %d", toks.Items[0].Uses)
	}
	// Once it is in Forest it cannot be removed as a held device any more.
	if code := h.do("DELETE", "/api/v1/android/held/old1?erase=true", nil, h.token, nil); code != 404 || len(h.g.deletes) != 4 {
		t.Fatalf("removing an accepted device as held: %d %v", code, h.g.deletes)
	}
	if res = h.sync(); res.Held != 0 || res.Enrolled != 0 || res.Rejected != 0 {
		t.Fatalf("sync after settling: %+v", res)
	}

	// A device Forest enrolled itself comes back after its Forest record is
	// deleted, even though its link is used up: Forest remembers enrolling it.
	var gone string
	for _, d := range h.devices() {
		if d.Serial == "SER-a" {
			gone = d.ID
		}
	}
	h.must("DELETE", "/api/v1/devices/"+gone, nil, nil)
	if res = h.sync(); res.Enrolled != 1 || res.Rejected != 0 || res.Held != 0 || len(h.g.deletes) != 4 {
		t.Fatalf("device whose Forest record was deleted: %+v deletes=%v", res, h.g.deletes)
	}

	// A device still in the setup wizard is never removed, whatever its link:
	// it is judged once it has finished.
	freshID, _ := h.enrollmentLink(map[string]any{"name": "fresh"})
	bad := h.g.addDevice("wizard-bad", obj{"state": "PROVISIONING", "enrollmentTokenData": tokenData(tokenID)})
	h.g.addDevice("wizard-ok", obj{"state": "PROVISIONING", "enrollmentTokenData": tokenData(freshID)})
	if res = h.sync(); res.Rejected != 0 || res.Enrolled != 0 || res.Held != 0 || len(h.g.deletes) != 4 {
		t.Fatalf("devices in the setup wizard: %+v deletes=%v", res, h.g.deletes)
	}
	h.g.set(bad, obj{"state": "ACTIVE"})
	h.g.set(fakeEnterprise+"/devices/wizard-ok", obj{"state": "ACTIVE"})
	if res = h.sync(); res.Enrolled != 1 || res.Rejected != 1 || len(h.g.deletes) != 5 || !strings.HasPrefix(h.g.deletes[4], bad+"?") {
		t.Fatalf("devices that finished setup: %+v deletes=%v", res, h.g.deletes)
	}

	// Token data that does not name a Forest link is not a reason to refuse a
	// device: only someone with the project's key can make such a token.
	h.g.addDevice("odd", obj{"enrollmentTokenData": "not json"})
	if res = h.sync(); res.Enrolled != 1 || res.Rejected != 0 {
		t.Fatalf("device with unreadable token data: %+v", res)
	}
}

// A link that stops working between a device's enrollment and the sync that
// sees it does not make the device a stranger. Forest removes a device only
// when its records prove the link was already invalid when Google says the
// device enrolled; anything it cannot prove is held.
func TestLinkValidityAtEnrollment(t *testing.T) {
	h := newHarness(t)
	h.connect()
	ctx := context.Background()
	var group core.Group
	h.must("POST", "/api/v1/groups", map[string]any{"name": "Phones"}, &group)
	link := func(name string) string {
		id, secret := h.enrollmentLink(map[string]any{"name": name, "group_id": group.ID})
		h.methods(secret) // the enrollment page makes the Google token Forest tracks the link by
		return id
	}
	dev := func(id, token string, d time.Duration) string {
		return h.g.addDevice(id, obj{"enrollmentTokenData": tokenData(token), "enrollmentTime": at(d)})
	}
	uses := func(id string) int {
		tok, err := h.app.Store.EnrollmentToken(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return tok.Uses
	}
	serials := func() map[string]bool {
		m := map[string]bool{}
		for _, d := range h.devices() {
			if d.Status == core.DeviceEnrolled {
				m[d.Serial] = true
			}
		}
		return m
	}
	reasons := func() map[string]string {
		var st android.Status
		h.must("GET", "/api/v1/android/status", nil, &st)
		m := map[string]string{}
		for _, d := range st.HeldDevices {
			m[d.ID] = d.Reason
		}
		return m
	}

	revoked, deleted := link("revoked later"), link("deleted later")
	h.sync() // Forest sees both links working

	// ---- revoked ----
	h.must("POST", "/api/v1/enrollment-tokens/"+revoked+"/revoke", nil, nil)
	dev("rev-before", revoked, -time.Hour)            // enrolled while the link worked
	dev("rev-around", revoked, time.Minute)           // enrolled around the time it was revoked
	late := dev("rev-after", revoked, 30*time.Minute) // enrolled well after Forest saw it revoked
	res := h.sync()
	if res.Enrolled != 1 || res.Held != 1 || res.Rejected != 1 {
		t.Fatalf("revoked link: %+v", res)
	}
	if !serials()["SER-rev-before"] || len(h.g.deletes) != 1 || !strings.HasPrefix(h.g.deletes[0], late+"?") {
		t.Fatalf("revoked link: enrolled %v deletes %v", serials(), h.g.deletes)
	}
	if r := reasons()["rev-around"]; !strings.Contains(r, "revoked around the time") {
		t.Fatalf("reason for the device in doubt: %q", r)
	}
	// The device is in the link's group; the revoked link's count is untouched.
	var grp struct {
		DeviceCount int `json:"device_count"`
	}
	h.must("GET", "/api/v1/groups/"+group.ID, nil, &grp)
	if grp.DeviceCount != 1 || uses(revoked) != 0 {
		t.Fatalf("group has %d devices, revoked link has %d uses", grp.DeviceCount, uses(revoked))
	}

	// ---- deleted ----
	h.must("DELETE", "/api/v1/enrollment-tokens/"+deleted, nil, nil)
	dev("del-before", deleted, -time.Hour)
	gone := dev("del-after", deleted, 30*time.Minute)
	res = h.sync()
	if res.Enrolled != 0 || res.Held != 2 || res.Rejected != 1 || len(h.g.deletes) != 2 || !strings.HasPrefix(h.g.deletes[1], gone+"?") {
		t.Fatalf("deleted link: %+v deletes=%v", res, h.g.deletes)
	}
	if r := reasons()["del-before"]; !strings.Contains(r, "has been deleted") {
		t.Fatalf("reason for the device of a deleted link: %q", r)
	}

	// ---- expired ----
	expired := &core.EnrollmentToken{ID: app.NewID(), Name: "expired", Secret: app.NewSecret(16), GroupID: group.ID,
		CreatedAt: core.Now(), ExpiresAt: core.Now().After(-30 * time.Minute)}
	if err := h.app.Store.InsertEnrollmentToken(ctx, expired); err != nil {
		t.Fatal(err)
	}
	dev("exp-before", expired.ID, -time.Hour)
	tooLate := dev("exp-after", expired.ID, -10*time.Minute)
	res = h.sync()
	if res.Enrolled != 1 || res.Rejected != 1 || res.Held != 2 || !serials()["SER-exp-before"] || len(h.g.deletes) != 3 || !strings.HasPrefix(h.g.deletes[2], tooLate+"?") {
		t.Fatalf("expired link: %+v enrolled=%v deletes=%v", res, serials(), h.g.deletes)
	}
	h.must("GET", "/api/v1/groups/"+group.ID, nil, &grp)
	if grp.DeviceCount != 2 {
		t.Fatalf("the device of the expired link is not in its group: %d", grp.DeviceCount)
	}

	// ---- no enrollment time ----
	// Without Google's time nothing can be proven, so nothing is removed.
	h.g.addDevice("untimed", obj{"enrollmentTokenData": tokenData(revoked), "enrollmentTime": nil})
	if res = h.sync(); res.Rejected != 0 || res.Held != 3 || len(h.g.deletes) != 3 {
		t.Fatalf("device without an enrollment time: %+v", res)
	}

	// ---- a device Forest already knows never costs a second use ----
	one, _ := h.enrollmentLink(map[string]any{"name": "one phone", "max_uses": 2})
	dev("known", one, -time.Hour)
	if res = h.sync(); res.Enrolled != 1 || uses(one) != 1 {
		t.Fatalf("first enrollment: %+v uses=%d", res, uses(one))
	}
	for _, d := range h.devices() {
		if d.Serial == "SER-known" {
			h.must("DELETE", "/api/v1/devices/"+d.ID, nil, nil)
		}
	}
	if res = h.sync(); res.Enrolled != 1 || uses(one) != 1 || !serials()["SER-known"] {
		t.Fatalf("the same device again: %+v uses=%d", res, uses(one))
	}

	// ---- a record that cannot be read defers the decision ----
	// Forest's note about the revoked link is unreadable: the device that
	// would otherwise be removed is left for the next sync instead.
	note, err := h.app.Store.KVGet(ctx, "android.dead", revoked)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.app.Store.KVSet(ctx, "android.dead", revoked, []byte("{damaged")); err != nil {
		t.Fatal(err)
	}
	dev("rev-unreadable", revoked, 30*time.Minute)
	if res = h.sync(); res.Rejected != 0 || len(h.g.deletes) != 3 {
		t.Fatalf("decision made on an unreadable record: %+v deletes=%v", res, h.g.deletes)
	}
	if err := h.app.Store.KVSet(ctx, "android.dead", revoked, note); err != nil {
		t.Fatal(err)
	}
	if res = h.sync(); res.Rejected != 1 || len(h.g.deletes) != 4 {
		t.Fatalf("once the record is readable again: %+v deletes=%v", res, h.g.deletes)
	}
}

// ---- policies ----

func TestPolicyCompilation(t *testing.T) {
	h := newHarness(t)
	h.connect()
	name := h.phone("dev1", obj{})
	h.sync()
	dev := h.devices()[0]
	pn := policyOf(dev.ID)
	if got := h.g.policy(pn); len(got) != 1 || got["statusReportingSettings"] == nil {
		t.Fatalf("a device without policies should get the bare policy, got %v", got)
	}

	f, tr := false, true
	var base, strict, custom core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Baseline", "priority": 1, "group_ids": []string{"all"}, "spec": core.PolicySpec{
		Passcode:       &core.PasscodePolicy{Required: true, MinLength: 4},
		ScreenLock:     &core.ScreenLockPolicy{MaxIdleMinutes: 5},
		OSUpdates:      &core.OSUpdatePolicy{AutoInstall: true, MinVersion: map[core.Platform]string{core.Android: "13"}},
		DiskEncryption: &core.DiskEncryptionPolicy{Required: true},
		Firewall:       &core.FirewallPolicy{Enabled: true}, // not an Android setting
		WiFi: []core.WiFiNetwork{
			{SSID: "Office", Security: "wpa2", Password: "office-wifi-secret", AutoJoin: true},
			{SSID: "Guest", Security: "none", Hidden: true},
			{SSID: "Secure", Security: "wpa2_enterprise"},
		},
		Apps: &core.AppPolicy{
			Required: []core.AppRef{{Platform: core.Android, ID: "com.example.mail"}, {Platform: core.IOS, ID: "com.example.ios"}, {Platform: core.Android, ID: "com.example.side", URL: "https://files.example.test/side.apk"}},
			Blocked:  []core.AppRef{{Platform: core.Android, ID: "com.example.game"}},
		},
		Restrictions: &core.Restrictions{Camera: &f, Screenshots: &f, AppStore: &tr, UnknownSources: &f, USBStorage: &f, Bluetooth: &f,
			CloudBackup: &f, FactoryReset: &f, AddAccounts: &f, DeveloperOptions: &f, Tethering: &f, AirDrop: &f},
	}}, &base)
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Strict", "priority": 10, "group_ids": []string{"all"}, "spec": core.PolicySpec{
		Passcode:     &core.PasscodePolicy{Required: true, MinLength: 8, RequireComplex: true, MaxAgeDays: 90, MaxFailedAttempts: 10, History: 5},
		WiFi:         []core.WiFiNetwork{{SSID: "Office", Security: "wpa3", Password: "strict-wifi-secret"}},
		Apps:         &core.AppPolicy{Required: []core.AppRef{{Platform: core.Android, ID: "com.example.game"}, {Platform: core.Android, ID: "com.example.vpn"}}},
		Restrictions: &core.Restrictions{Camera: &tr},
	}}, &strict)

	got := h.g.policy(pn)
	want := obj{
		"statusReportingSettings": obj{"applicationReportsEnabled": true, "deviceSettingsEnabled": true, "softwareInfoEnabled": true, "memoryInfoEnabled": true,
			"networkInfoEnabled": true, "displayInfoEnabled": true, "powerManagementEventsEnabled": true, "hardwareStatusEnabled": true},
		// passcode: the higher-priority policy wins the whole setting
		"passwordPolicies": []any{obj{"passwordScope": "SCOPE_DEVICE", "passwordQuality": "COMPLEX", "passwordMinimumSymbols": 1.0, "passwordMinimumLength": 8.0,
			"passwordExpirationTimeout": ninetyDays, "maximumFailedPasswordsForWipe": 10.0, "passwordHistoryLength": 5.0}},
		"maximumTimeToLock": "300000",
		"systemUpdate":      obj{"type": "AUTOMATIC"},
		"minimumApiLevel":   33.0,
		// wifi: merged per network; Office comes from Strict, Guest from Baseline, the EAP network is left out
		"openNetworkConfiguration": obj{"Type": "UnencryptedConfiguration", "NetworkConfigurations": []any{
			obj{"GUID": got["openNetworkConfiguration"].(obj)["NetworkConfigurations"].([]any)[0].(obj)["GUID"], "Name": "Office", "Type": "WiFi",
				"WiFi": obj{"SSID": "Office", "Security": "WPA-PSK", "Passphrase": "strict-wifi-secret", "AutoConnect": false}},
			obj{"GUID": got["openNetworkConfiguration"].(obj)["NetworkConfigurations"].([]any)[1].(obj)["GUID"], "Name": "Guest", "Type": "WiFi",
				"WiFi": obj{"SSID": "Guest", "Security": "None", "HiddenSSID": true, "AutoConnect": false}},
		}},
		// apps: merged per package; Strict requires the game that Baseline blocks
		"applications": []any{
			obj{"packageName": "com.example.game", "installType": "FORCE_INSTALLED"},
			obj{"packageName": "com.example.vpn", "installType": "FORCE_INSTALLED"},
			obj{"packageName": "com.example.mail", "installType": "FORCE_INSTALLED"},
			obj{"packageName": "com.example.side", "installType": "FORCE_INSTALLED"},
		},
		"cameraAccess":                 "CAMERA_ACCESS_USER_CHOICE", // Strict allows it explicitly
		"screenCaptureDisabled":        true,
		"playStoreMode":                "BLACKLIST",
		"advancedSecurityOverrides":    obj{"untrustedAppsPolicy": "DISALLOW_INSTALL", "developerSettings": "DEVELOPER_SETTINGS_DISABLED"},
		"mountPhysicalMediaDisabled":   true,
		"deviceConnectivityManagement": obj{"usbDataAccess": "DISALLOW_USB_FILE_TRANSFER", "tetheringSettings": "DISALLOW_ALL_TETHERING"},
		"bluetoothDisabled":            true,
		"backupService":                "BACKUP_SERVICE_DISABLED",
		"factoryResetDisabled":         true,
		"modifyAccountsDisabled":       true,
	}
	if !reflect.DeepEqual(got, want) {
		g, _ := json.MarshalIndent(got, "", " ")
		w, _ := json.MarshalIndent(want, "", " ")
		t.Fatalf("generated policy:\n%s\nwant:\n%s", g, w)
	}

	// Kiosk: one app pins it, several make a locked-down launcher. Custom JSON
	// goes over the generated policy without dropping the generated apps.
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Kiosk", "priority": 5, "group_ids": []string{"all"}, "spec": core.PolicySpec{
		Kiosk: &core.KioskPolicy{Enabled: true, Apps: []core.AppRef{{Platform: core.Android, ID: "com.example.kiosk"}}},
		Custom: &core.CustomPolicy{AndroidPolicy: json.RawMessage(`{"bluetoothDisabled": false, "funDisabled": true, "name": "ignored",
			"advancedSecurityOverrides": {"googlePlayProtectVerifyApps": "VERIFY_APPS_ENFORCED"},
			"applications": [{"packageName": "com.example.mail", "disabled": true}, {"packageName": "com.example.extra", "installType": "AVAILABLE"}]}`)},
	}}, &custom)
	got = h.g.policy(pn)
	apps := map[string]obj{}
	for _, a := range got["applications"].([]any) {
		apps[a.(obj)["packageName"].(string)] = a.(obj)
	}
	if apps["com.example.kiosk"]["installType"] != "KIOSK" || apps["com.example.mail"]["installType"] != "FORCE_INSTALLED" || apps["com.example.mail"]["disabled"] != true ||
		apps["com.example.extra"]["installType"] != "AVAILABLE" || len(apps) != 6 {
		t.Fatalf("applications with kiosk and custom: %v", got["applications"])
	}
	aso := got["advancedSecurityOverrides"].(obj)
	if got["bluetoothDisabled"] != false || got["funDisabled"] != true || got["name"] != nil || got["kioskCustomLauncherEnabled"] != nil ||
		aso["googlePlayProtectVerifyApps"] != "VERIFY_APPS_ENFORCED" || aso["developerSettings"] != "DEVELOPER_SETTINGS_DISABLED" {
		t.Fatalf("custom merge: %v", got)
	}
	h.must("PATCH", "/api/v1/policies/"+custom.ID, map[string]any{"spec": core.PolicySpec{
		Kiosk: &core.KioskPolicy{Enabled: true, Apps: []core.AppRef{{Platform: core.Android, ID: "com.example.kiosk"}, {Platform: core.Android, ID: "com.example.mail"}}},
	}}, nil)
	got = h.g.policy(pn)
	apps = map[string]obj{}
	for _, a := range got["applications"].([]any) {
		apps[a.(obj)["packageName"].(string)] = a.(obj)
	}
	if got["kioskCustomLauncherEnabled"] != true || apps["com.example.kiosk"]["installType"] != "FORCE_INSTALLED" || got["funDisabled"] != nil {
		t.Fatalf("multi-app kiosk: %v", got)
	}
	h.must("DELETE", "/api/v1/policies/"+custom.ID, nil, nil)

	// ---- status reporting ----
	// Nothing is reported until the device says it runs the version Forest wrote.
	h.sync()
	if s := h.policyStatus(base.ID)[dev.ID]; s.Status != core.PolicyPending {
		t.Fatalf("before the device applied the policy: %+v", s)
	}
	h.g.applies(name)
	h.sync()
	sb, ss := h.policyStatus(base.ID)[dev.ID], h.policyStatus(strict.ID)[dev.ID]
	if sb.Status != core.PolicyApplied || ss.Status != core.PolicyApplied || sb.Version != 1 {
		t.Fatalf("applied: %+v %+v", sb, ss)
	}
	// What could not be expressed is said, not hidden; and no secret leaks into it.
	for _, wantNote := range []string{"wpa2_enterprise", "passcode is set by the higher-priority policy", "installer URL is ignored", "com.example.game: installType is already set"} {
		if !strings.Contains(sb.Detail, wantNote) {
			t.Errorf("baseline detail lacks %q: %s", wantNote, sb.Detail)
		}
	}
	if strings.Contains(sb.Detail+ss.Detail, "wifi-secret") {
		t.Fatal("a Wi-Fi password leaked into a policy status")
	}
	if d := h.device(dev.ID); d.Compliant == nil || !*d.Compliant {
		t.Fatalf("device should be compliant: %+v", d.Compliant)
	}

	// The device reports problems: each goes to the Forest policy that set it.
	h.g.applies(name,
		obj{"settingName": "passwordPolicies", "nonComplianceReason": "USER_ACTION", "fieldPath": "passwordPolicies[0]"},
		obj{"settingName": "applications", "packageName": "com.example.mail", "nonComplianceReason": "APP_NOT_INSTALLED", "installationFailureReason": "NOT_FOUND"},
		obj{"settingName": "applications", "packageName": "com.example.vpn", "nonComplianceReason": "PENDING"})
	h.sync()
	sb, ss = h.policyStatus(base.ID)[dev.ID], h.policyStatus(strict.ID)[dev.ID]
	if ss.Status != core.PolicyFailed || !strings.Contains(ss.Detail, "passwordPolicies: waiting for the person") || strings.Contains(ss.Detail, "com.example.vpn") {
		t.Fatalf("strict: %+v", ss)
	}
	if sb.Status != core.PolicyFailed || !strings.Contains(sb.Detail, "applications (com.example.mail): the app is not installed, not found") || strings.Contains(sb.Detail, "passwordPolicies") {
		t.Fatalf("baseline: %+v", sb)
	}
	if d := h.device(dev.ID); d.Compliant == nil || *d.Compliant {
		t.Fatal("device should not be compliant")
	}
	// Disk encryption is verified from the device's report.
	h.g.applies(name)
	h.g.set(name, obj{"deviceSettings": obj{"isEncrypted": false, "isDeviceSecure": true}})
	h.sync()
	if sb = h.policyStatus(base.ID)[dev.ID]; sb.Status != core.PolicyFailed || !strings.Contains(sb.Detail, "not encrypted") {
		t.Fatalf("unencrypted device: %+v", sb)
	}
	if ss = h.policyStatus(strict.ID)[dev.ID]; ss.Status != core.PolicyApplied {
		t.Fatalf("strict after the passcode was set: %+v", ss)
	}

	// Changing a policy writes a new version; it is pending until the device has it.
	before := h.g.patches[pn]
	h.must("PATCH", "/api/v1/policies/"+strict.ID, map[string]any{"spec": core.PolicySpec{Restrictions: &core.Restrictions{Camera: &f}}}, nil)
	got = h.g.policy(pn)
	if h.g.patches[pn] != before+1 || got["cameraAccess"] != "CAMERA_ACCESS_DISABLED" ||
		got["passwordPolicies"].([]any)[0].(obj)["passwordQuality"] != "NUMERIC" || got["playStoreMode"] != "BLACKLIST" {
		t.Fatalf("after the change: patches %d -> %d, %v", before, h.g.patches[pn], got)
	}
	h.g.set(name, obj{"deviceSettings": obj{"isEncrypted": true, "isDeviceSecure": true}})
	h.sync() // the device still reports the old version
	if ss = h.policyStatus(strict.ID)[dev.ID]; ss.Status != core.PolicyPending || ss.Version != 2 {
		t.Fatalf("strict v2 before the device has it: %+v", ss)
	}
	h.g.applies(name, obj{"settingName": "cameraAccess", "nonComplianceReason": "MANAGEMENT_MODE"})
	h.sync()
	if ss = h.policyStatus(strict.ID)[dev.ID]; ss.Status != core.PolicyFailed || !strings.Contains(ss.Detail, "management mode") || ss.Version != 2 {
		t.Fatalf("strict v2: %+v", ss)
	}
	if sb = h.policyStatus(base.ID)[dev.ID]; sb.Status != core.PolicyApplied {
		t.Fatalf("baseline at the end: %+v", sb)
	}
}

// ---- commands ----

func TestCommands(t *testing.T) {
	h := newHarness(t)
	h.connect()
	name := h.phone("dev1", obj{})
	h.sync()
	dev := h.devices()[0]

	type tc struct {
		typ     string
		payload any
		check   func(c obj) bool
	}
	cases := []tc{
		{"lock", nil, func(c obj) bool { return c["type"] == "LOCK" && strings.HasSuffix(c["duration"].(string), "s") }},
		{"restart", nil, func(c obj) bool { return c["type"] == "REBOOT" }},
		{"clear_passcode", nil, func(c obj) bool { return c["type"] == "RESET_PASSWORD" && c["newPassword"] == nil }},
		{"clear_passcode", obj{"new_passcode": "482913"}, func(c obj) bool { return c["type"] == "RESET_PASSWORD" && c["newPassword"] == "482913" }},
		{"lost_mode_on", obj{"message": "Call the front desk", "phone": "+10000000002", "footnote": "Reward offered"}, func(c obj) bool {
			p, _ := c["startLostModeParams"].(obj)
			return c["type"] == "START_LOST_MODE" && p["lostMessage"].(obj)["defaultMessage"] == "Call the front desk\nReward offered" &&
				p["lostPhoneNumber"].(obj)["defaultMessage"] == "+10000000002" && p["lostOrganization"].(obj)["defaultMessage"] == "Test Org"
		}},
		{"lost_mode_off", nil, func(c obj) bool { return c["type"] == "STOP_LOST_MODE" }},
		{"raw", obj{"type": "CLEAR_APP_DATA", "clearAppsDataParams": obj{"packageNames": []string{"com.example.mail"}}}, func(c obj) bool {
			p, _ := c["clearAppsDataParams"].(obj)
			return c["type"] == "CLEAR_APP_DATA" && len(p["packageNames"].([]any)) == 1
		}},
	}
	var sent []core.Command
	for _, c := range cases {
		cmd := h.command(dev.ID, c.typ, c.payload)
		last := h.g.lastCommand()
		if cmd.Status != core.CmdSent || last == nil || last["device"] != name || !c.check(last["command"].(obj)) {
			t.Fatalf("%s: status %s, Google received %v", c.typ, cmd.Status, last)
		}
		// A passcode is not kept once it has been handed to Google.
		if strings.Contains(string(cmd.Payload), "482913") {
			t.Fatalf("%s: the new passcode is still stored: %s", c.typ, cmd.Payload)
		}
		sent = append(sent, cmd)
	}
	if len(h.g.commands) != len(cases) {
		t.Fatalf("commands at Google: %d", len(h.g.commands))
	}

	// Results arrive with the next sync.
	opOf := func(i int) string { return h.g.commands[i]["operation"].(string) }
	h.sync()
	status := func(id string) core.Command {
		var c core.Command
		h.must("GET", "/api/v1/commands/"+id, nil, &c)
		return c
	}
	if c := status(sent[0].ID); c.Status != core.CmdSent {
		t.Fatalf("lock before the device answered: %s", c.Status)
	}
	h.g.finish(opOf(0), nil, "")                                            // lock: done
	h.g.finish(opOf(1), nil, "MANAGEMENT_MODE")                             // restart: refused by the device
	h.g.finish(opOf(2), obj{"code": 4, "message": "deadline exceeded"}, "") // expired
	h.g.finish(opOf(3), nil, "")                                            // passcode reset
	h.g.finish(opOf(4), obj{"code": 1, "message": "cancelled"}, "")         // canceled
	h.sync()
	if c := status(sent[0].ID); c.Status != core.CmdSucceeded || !strings.Contains(string(c.Result), "LOCK") {
		t.Fatalf("lock: %+v", c)
	}
	if c := status(sent[1].ID); c.Status != core.CmdFailed || !strings.Contains(c.Error, "management mode") {
		t.Fatalf("restart: %+v", c)
	}
	if c := status(sent[2].ID); c.Status != core.CmdFailed || !strings.Contains(c.Error, "expired") {
		t.Fatalf("expired command: %+v", c)
	}
	if c := status(sent[3].ID); c.Status != core.CmdSucceeded || strings.Contains(string(c.Result), "482913") {
		t.Fatalf("passcode reset result must not keep the passcode: %+v", c)
	}
	if c := status(sent[4].ID); c.Status != core.CmdFailed || !strings.Contains(c.Error, "canceled") {
		t.Fatalf("canceled command: %+v", c)
	}
	if c := status(sent[5].ID); c.Status != core.CmdSent {
		t.Fatalf("lost_mode_off should still be waiting: %s", c.Status)
	}

	// A malformed raw command fails with a hint and never reaches Google.
	if c := h.command(dev.ID, "raw", obj{"nope": true}); c.Status != core.CmdFailed || !strings.Contains(c.Error, "Android Management API Command") || len(h.g.commands) != len(cases) {
		t.Fatalf("bad raw command: %+v", c)
	}
	// Google refusing a command is reported on the command.
	h.g.with(func() { h.g.apiDisabled = true })
	if c := h.command(dev.ID, "lock", nil); c.Status != core.CmdFailed || !strings.Contains(c.Error, "not enabled") {
		t.Fatalf("lock while Google refuses: %+v", c)
	}
	h.g.with(func() { h.g.apiDisabled = false })
	// Operators may lock but not wipe, unenroll or send raw commands.
	var operator struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "op", "role": "operator"}, &operator)
	for _, typ := range []string{"wipe", "unenroll", "raw"} {
		if code := h.do("POST", "/api/v1/devices/"+dev.ID+"/commands", map[string]any{"type": typ}, operator.Token, nil); code != 403 {
			t.Fatalf("operator sending %s: want 403, got %d", typ, code)
		}
	}

	// unenroll on a fully managed device would factory-reset it: refused unless asked for.
	c := h.command(dev.ID, "unenroll", nil)
	if c.Status != core.CmdFailed || !strings.Contains(c.Error, "factory reset") || len(h.g.deletes) != 0 || h.device(dev.ID).Status != core.DeviceEnrolled {
		t.Fatalf("unenroll without erase: %+v deletes=%v", c, h.g.deletes)
	}
	// wipe deletes the device at Google, which erases it.
	c = h.command(dev.ID, "wipe", obj{"wipe_external_storage": true, "preserve_reset_protection": true, "reason": "Lost"})
	if c.Status != core.CmdSucceeded || len(h.g.deletes) != 1 {
		t.Fatalf("wipe: %+v deletes=%v", c, h.g.deletes)
	}
	del := h.g.deletes[0]
	if !strings.HasPrefix(del, name+"?") || !strings.Contains(del, "wipeDataFlags=PRESERVE_RESET_PROTECTION_DATA") || !strings.Contains(del, "wipeDataFlags=WIPE_EXTERNAL_STORAGE") || !strings.Contains(del, "wipeReasonMessage=Lost") {
		t.Fatalf("devices.delete: %s", del)
	}
	if d := h.device(dev.ID); d.Status != core.DeviceUnenrolled {
		t.Fatalf("after wipe: %s", d.Status)
	}
	// The command that was still waiting is closed once Google forgets it.
	h.g.with(func() { delete(h.g.ops, opOf(5)) })
	h.sync()
	if c := status(sent[5].ID); c.Status != core.CmdFailed {
		t.Fatalf("orphaned command: %+v", c)
	}

	// Work profile: unenroll removes the profile, no erase flag needed.
	wp := h.phone("dev2", obj{"managementMode": "PROFILE_OWNER", "ownership": "PERSONALLY_OWNED"})
	h.sync()
	var dev2 deviceView
	for _, d := range h.devices() {
		if d.Status == core.DeviceEnrolled {
			dev2 = d
		}
	}
	c = h.command(dev2.ID, "unenroll", nil)
	if c.Status != core.CmdSucceeded || len(h.g.deletes) != 2 || !strings.HasPrefix(h.g.deletes[1], wp+"?") || !strings.Contains(h.g.deletes[1], "wipeReasonMessage=Test+Org+no+longer") {
		t.Fatalf("work profile unenroll: %+v deletes=%v", c, h.g.deletes)
	}
	if d := h.device(dev2.ID); d.Status != core.DeviceUnenrolled {
		t.Fatalf("after unenroll: %s", d.Status)
	}
	// And with erase, a fully managed device can be unenrolled.
	h.phone("dev3", obj{})
	h.sync()
	for _, d := range h.devices() {
		if d.Status == core.DeviceEnrolled {
			if c = h.command(d.ID, "unenroll", obj{"erase": true}); c.Status != core.CmdSucceeded || len(h.g.deletes) != 3 {
				t.Fatalf("unenroll with erase: %+v", c)
			}
		}
	}
}

// ---- disconnect ----

func TestUnbind(t *testing.T) {
	h := newHarness(t)
	h.connect()
	_, secret := h.enrollmentLink(map[string]any{"name": "phones"})
	h.methods(secret)
	h.phone("dev1", obj{})
	h.phone("dev2", obj{"managementMode": "PROFILE_OWNER", "ownership": "PERSONALLY_OWNED"})
	h.sync()

	var viewer struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "op", "role": "operator"}, &viewer)
	if code := h.do("DELETE", "/api/v1/android/enterprise?delete_enterprise=true", nil, viewer.Token, nil); code != 403 {
		t.Fatalf("operator disconnecting: want 403, got %d", code)
	}

	type result struct {
		DevicesRemoved  int    `json:"devices_removed"`
		DeletedAtGoogle bool   `json:"deleted_at_google"`
		Message         string `json:"message"`
	}
	intact := func(when string) {
		t.Helper()
		h.g.with(func() {
			if h.g.enterprise == nil || len(h.g.devices) != 2 || len(h.g.deletes) != 0 || len(h.g.cascaded) != 0 {
				t.Fatalf("%s: enterprise=%v devices=%d deletes=%v cascaded=%v", when, h.g.enterprise, len(h.g.devices), h.g.deletes, h.g.cascaded)
			}
		})
	}

	// The default only forgets the connection and deletes Forest's enrollment
	// codes. The enterprise and every device in it stay as they are at Google,
	// which would delete all of them with the enterprise.
	var out result
	h.must("DELETE", "/api/v1/android/enterprise", nil, &out)
	if out.DeletedAtGoogle || out.DevicesRemoved != 0 || !strings.Contains(out.Message, "Nothing was removed from any device") {
		t.Fatalf("disconnect: %+v", out)
	}
	intact("default disconnect")
	if len(h.g.tokens) != 0 {
		t.Fatalf("enrollment codes left at Google: %d", len(h.g.tokens))
	}
	for _, d := range h.devices() {
		if d.Status != core.DeviceUnenrolled {
			t.Fatalf("device %s is %s after disconnect", d.ID, d.Status)
		}
	}
	var st android.Status
	h.must("GET", "/api/v1/android/status", nil, &st)
	if st.Ready || st.Enterprise != "" || st.ProjectID != fakeProject {
		t.Fatalf("status after disconnect: %+v", st)
	}
	if valid, ms := h.methods(secret); !valid || len(ms) != 0 {
		t.Fatal("Android enrollment is still offered after disconnect")
	}
	if code := h.do("POST", "/api/v1/android/sync", nil, h.token, nil); code != 409 {
		t.Fatalf("sync while disconnected: want 409, got %d", code)
	}

	// Connected again, the devices come back without being touched.
	reconnect := func() {
		t.Helper()
		h.must("POST", "/api/v1/android/enterprise/adopt", map[string]string{"name": fakeEnterprise}, nil)
		if res := h.sync(); res.Enrolled != 2 || res.Rejected != 0 {
			t.Fatalf("sync after adopting: %+v", res)
		}
	}
	reconnect()
	intact("after connecting again")

	// Asking Google to delete the enterprise is its own choice. When Google
	// refuses, the answer says so and the devices are still untouched.
	h.g.with(func() { h.g.refuseEnterpriseDelete = true })
	h.must("DELETE", "/api/v1/android/enterprise?delete_enterprise=true", nil, &out)
	if out.DeletedAtGoogle || out.DevicesRemoved != 0 || !strings.Contains(out.Message, "play.google.com/work") || !strings.Contains(out.Message, "did not delete the enterprise") {
		t.Fatalf("delete refused by Google: %+v", out)
	}
	intact("delete refused by Google")

	// remove_devices removes them one by one and leaves the enterprise.
	h.g.with(func() { h.g.refuseEnterpriseDelete = false })
	reconnect()
	h.must("DELETE", "/api/v1/android/enterprise?remove_devices=true", nil, &out)
	if out.DeletedAtGoogle || out.DevicesRemoved != 2 || len(h.g.deletes) != 2 || len(h.g.devices) != 0 || h.g.enterprise == nil || len(h.g.cascaded) != 0 {
		t.Fatalf("disconnect removing devices: %+v deletes=%v", out, h.g.deletes)
	}

	// delete_enterprise, when Google allows it, takes every device with it.
	h.must("POST", "/api/v1/android/enterprise/adopt", map[string]string{"name": fakeEnterprise}, nil)
	h.phone("dev3", obj{})
	h.sync()
	h.must("DELETE", "/api/v1/android/enterprise?delete_enterprise=true", nil, &out)
	if !out.DeletedAtGoogle || !strings.Contains(out.Message, "every device in it") || h.g.enterprise != nil || len(h.g.cascaded) != 1 {
		t.Fatalf("deleting the enterprise: %+v cascaded=%v", out, h.g.cascaded)
	}

	h.must("DELETE", "/api/v1/android/service-account", nil, nil)
	var end android.Status
	h.must("GET", "/api/v1/android/status", nil, &end)
	if end.ProjectID != "" || end.ServiceAccount != "" || end.KeyWorks != nil {
		t.Fatalf("status after removing the key: %+v", end)
	}
}

// Syncs that overlap must not disagree about a link's last use: the device
// that used it stays, whichever sync counted it.
func TestOverlappingSyncs(t *testing.T) {
	h := newHarness(t)
	h.connect()
	tokenID, _ := h.enrollmentLink(map[string]any{"name": "one phone", "max_uses": 1})
	h.g.addDevice("only", obj{"enrollmentTokenData": tokenData(tokenID)})
	var wg sync.WaitGroup
	results := make([]*android.SyncResult, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := h.ch.SyncNow(context.Background())
			if err != nil {
				t.Errorf("sync: %v", err)
			}
			results[i] = res
		}()
	}
	wg.Wait()
	enrolled := 0
	for _, r := range results {
		if r != nil {
			enrolled += r.Enrolled
			if r.Rejected != 0 || r.Held != 0 {
				t.Fatalf("a sync turned the device away: %+v", r)
			}
		}
	}
	if enrolled != 1 || len(h.devices()) != 1 || len(h.g.deletes) != 0 {
		t.Fatalf("enrolled %d times, %d devices, deletes %v", enrolled, len(h.devices()), h.g.deletes)
	}
}
