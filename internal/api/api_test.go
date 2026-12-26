package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"forestmdm/internal/api"
	"forestmdm/internal/app"
	"forestmdm/internal/channel/agent"
	"forestmdm/internal/core"
	"forestmdm/internal/metrics"
	"forestmdm/internal/op"
	"forestmdm/internal/testdb"
)

// harness boots a full server on a temporary database. Set
// FOREST_TEST_DATABASE_URL to a postgres:// URL to run the suite on PostgreSQL.
type harness struct {
	t      *testing.T
	app    *app.App
	srv    *httptest.Server
	client *http.Client
	token  string // admin API token, set by setup()
}

func newHarness(t *testing.T) *harness {
	return bootServer(t, false)
}
func bootServer(t *testing.T, exerciseMFA bool) *harness {
	t.Helper()
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, DatabaseURL: testdb.URL(t), SetupCode: "TEST-CODE", AgentDir: filepath.Join(dir, "agents"), Dev: true}
	a, err := app.New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.AddChannel(agent.New())
	s := api.New(a)
	// Protocol fixtures model already approved requests. Security tests exercise the full gate.
	if !exerciseMFA {
		s.Registry.Authorize = nil
	}
	s.Metrics = metrics.New(a)
	for _, c := range a.Channels() {
		if err := c.Start(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(s)
	jar, _ := cookiejar.New(nil)
	h := &harness{t: t, app: a, srv: srv, client: &http.Client{Jar: jar}}
	t.Cleanup(func() { srv.Close(); a.Close() })
	return h
}

// do sends a JSON request. auth is "", "cookie" or a bearer token.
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
	if code := h.do(method, path, body, h.token, out); code >= 300 {
		h.t.Fatalf("%s %s: status %d", method, path, code)
	}
}

// setup creates the first admin, signs in and mints an admin API token.
func (h *harness) setup() {
	h.t.Helper()
	admin := map[string]string{"setup_code": "test-code", "email": "admin@example.test", "name": "Admin", "password": "correct horse battery"}
	if code := h.do("POST", "/api/v1/setup/admin", admin, "cookie", nil); code != 200 {
		h.t.Fatalf("create admin: %d", code)
	}
	var tok struct{ Token string }
	if code := h.do("POST", "/api/v1/api-tokens", map[string]any{"name": "test", "role": "admin"}, "cookie", &tok); code != 200 || !strings.HasPrefix(tok.Token, "fst_") {
		h.t.Fatalf("create api token: %d %q", code, tok.Token)
	}
	h.token = tok.Token
	h.must("PATCH", "/api/v1/settings", map[string]string{"org_name": "Test Org", "public_url": h.srv.URL}, nil)
}

func TestPrivateMetrics(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]string{"name": "test"}, &tok)
	h.must("GET", "/api/v1/enroll/"+tok.Secret, nil, nil)
	ag := &agentClient{h: h, installID: "test-install"}
	if ag.enroll(tok.Secret, core.Linux, "box") != 200 {
		t.Fatal("enroll failed")
	}
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]string{"type": "refresh"}, nil)
	h.do("GET", "/api/v1/devices", nil, "", nil)
	scrape := func(handler http.Handler) string {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
		return rec.Body.String()
	}
	s := h.srv.Config.Handler.(*api.Server)
	if strings.Contains(scrape(s), "forest_database_up") {
		t.Fatal("metrics exposed on public mux")
	}
	body := scrape(s.Metrics)
	if strings.Contains(body, tok.Secret) || strings.Contains(body, ag.deviceID) {
		t.Fatal("raw path in metrics")
	}
	for _, want := range []string{
		"forest_database_up 1", "forest_build_info{version=",
		`forest_devices{platform="linux",status="enrolled"} 1`,
		`forest_commands{status="queued"} 1`,
		`forest_http_requests_total{route="GET /api/v1/devices",status="401"} 1`,
		`forest_http_request_duration_seconds_count{route="GET /api/v1/enroll/{secret}",status="200"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
	h.app.Close()
	if !strings.Contains(scrape(s.Metrics), "forest_database_up 0") {
		t.Fatal("unavailable store reported healthy")
	}
}

func TestSetupAndAuth(t *testing.T) {
	h := newHarness(t)
	var st struct{ Initialized bool }
	h.do("GET", "/api/v1/setup/status", nil, "", &st)
	if st.Initialized {
		t.Fatal("fresh instance claims to be initialized")
	}
	if code := h.do("GET", "/api/v1/devices", nil, "", nil); code != 401 {
		t.Fatalf("anonymous list: want 401, got %d", code)
	}
	bad := map[string]string{"setup_code": "nope", "email": "admin@example.test", "password": "correct horse battery"}
	if code := h.do("POST", "/api/v1/setup/admin", bad, "", nil); code != 422 {
		t.Fatalf("wrong setup code: want 422, got %d", code)
	}
	h.setup()
	if code := h.do("POST", "/api/v1/setup/admin", bad, "", nil); code != 409 {
		t.Fatalf("second setup: want 409, got %d", code)
	}
	// The session cookie works for reads, and for writes only with the CSRF header.
	var who struct{ Role string }
	if code := h.do("GET", "/api/v1/auth/me", nil, "cookie", &who); code != 200 || who.Role != "admin" {
		t.Fatalf("me: %d %+v", code, who)
	}
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/v1/groups", strings.NewReader(`{"name":"x"}`))
	resp, _ := h.client.Do(req) // cookie, but no X-Forest-Request header
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("cookie write without CSRF header: want 401, got %d", resp.StatusCode)
	}
	// Roles: a viewer token can read but not write.
	var viewer struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "ro", "role": "viewer"}, &viewer)
	if code := h.do("GET", "/api/v1/devices", nil, viewer.Token, nil); code != 200 {
		t.Fatalf("viewer read: %d", code)
	}
	if code := h.do("POST", "/api/v1/groups", map[string]string{"name": "x"}, viewer.Token, nil); code != 403 {
		t.Fatalf("viewer write: want 403, got %d", code)
	}
	if code := h.do("POST", "/api/v1/auth/login", map[string]string{"email": "admin@example.test", "password": "wrong"}, "", nil); code != 401 {
		t.Fatalf("bad password: want 401, got %d", code)
	}
}

// agentClient speaks the agent protocol like the real agent does.
type agentClient struct {
	h         *harness
	installID string
	secret    string
	deviceID  string
}

func (c *agentClient) enroll(token string, platform core.Platform, host string) int {
	var resp agent.EnrollResponse
	code := c.h.do("POST", "/agent/v1/enroll", agent.EnrollRequest{Token: token, InstallID: c.installID, Platform: platform, Hostname: host, Serial: "SER-" + host}, "", &resp)
	c.secret, c.deviceID = resp.Secret, resp.DeviceID
	return code
}

func (c *agentClient) checkin(req agent.CheckinRequest) (agent.CheckinResponse, int) {
	b, _ := json.Marshal(req)
	r, _ := http.NewRequest("POST", c.h.srv.URL+"/agent/v1/checkin", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+c.secret)
	r.Header.Set("X-Forest-Install", c.installID)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		c.h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out agent.CheckinResponse
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out, resp.StatusCode
}

func TestDeviceLifecycle(t *testing.T) {
	h := newHarness(t)
	h.setup()

	var tok struct{ ID, Secret, URL string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "laptops"}, &tok)
	if !strings.HasSuffix(tok.URL, "/enroll/"+tok.Secret) {
		t.Fatalf("token url: %q", tok.URL)
	}
	var info struct {
		Valid   bool
		Methods []app.EnrollmentMethod
	}
	h.do("GET", "/api/v1/enroll/"+tok.Secret, nil, "", &info)
	if !info.Valid || len(info.Methods) != 3 {
		t.Fatalf("enrollment info: %+v", info)
	}

	ag := &agentClient{h: h, installID: "install-1"}
	if code := ag.enroll("wrong", core.Linux, "box"); code != 403 {
		t.Fatalf("enroll with bad token: want 403, got %d", code)
	}
	if code := ag.enroll(tok.Secret, core.Linux, "box"); code != 200 || ag.deviceID == "" {
		t.Fatalf("enroll: %d", code)
	}

	// A dynamic group and a policy assigned to it.
	var group core.Group
	h.must("POST", "/api/v1/groups", map[string]any{"name": "Linux", "rule": map[string]any{"platforms": []string{"linux"}}}, &group)
	if group.DeviceCount != 1 || !group.Dynamic {
		t.Fatalf("dynamic group: %+v", group)
	}
	var pol core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Baseline", "group_ids": []string{group.ID},
		"spec": map[string]any{"firewall": map[string]any{"enabled": true}, "restrictions": map[string]any{"airdrop": false}}}, &pol)

	// First check-in: reports facts, receives the policy.
	no := false
	resp, code := ag.checkin(agent.CheckinRequest{Facts: &core.Facts{Hostname: "box", OSName: "Ubuntu", OSVersion: "24.04", FirewallEnabled: &no},
		Software: []core.Software{{Name: "curl", Version: "8.5", Source: "deb"}}})
	if code != 200 || resp.Policies == nil || len(*resp.Policies) != 1 || (*resp.Policies)[0].ID != pol.ID {
		t.Fatalf("checkin policies: %d %+v", code, resp)
	}
	if got := (*resp.Policies)[0].Settings; len(got) != 1 || got[0] != "firewall" {
		t.Fatalf("agent should be asked for firewall only, got %v", got)
	}

	// Firewall is off, so the device is not compliant even once the policy is applied.
	ag.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash, Policies: []agent.PolicyReport{{ID: pol.ID, Version: 1, OK: true}}})
	var comp struct {
		Compliant *bool
		Issues    []app.ComplianceIssue
	}
	h.must("GET", "/api/v1/devices/"+ag.deviceID+"/compliance", nil, &comp)
	if comp.Compliant == nil || *comp.Compliant || len(comp.Issues) != 1 || comp.Issues[0].Setting != "firewall" {
		t.Fatalf("compliance: %+v", comp)
	}
	yes := true
	ag.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash, Facts: &core.Facts{FirewallEnabled: &yes}})
	var dev struct {
		Compliant         *bool
		Online            bool
		OSVersion         string   `json:"os_version"`
		SupportedCommands []string `json:"supported_commands"`
		Facts             core.Facts
	}
	h.must("GET", "/api/v1/devices/"+ag.deviceID, nil, &dev)
	if dev.Compliant == nil || !*dev.Compliant || !dev.Online || dev.OSVersion != "24.04" || dev.Facts.OSName != "Ubuntu" || len(dev.SupportedCommands) == 0 {
		t.Fatalf("device after facts: %+v", dev)
	}

	// Commands: queue, deliver over a long poll, report the result.
	var cmd core.Command
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]any{"type": "run_script", "payload": map[string]any{"script": "echo hi"}}, &cmd)
	if code := h.do("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]any{"type": "wipe"}, h.token, nil); code != 400 {
		t.Fatalf("wipe through the agent: want 400, got %d", code)
	}
	resp, _ = ag.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash, WaitSeconds: 5})
	if len(resp.Commands) != 1 || resp.Commands[0].ID != cmd.ID || resp.Policies != nil {
		t.Fatalf("command delivery: %+v", resp)
	}
	ag.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash, Results: []agent.CommandResult{{ID: cmd.ID, OK: true, Output: "hi\n"}}})
	h.must("GET", "/api/v1/commands/"+cmd.ID, nil, &cmd)
	if cmd.Status != core.CmdSucceeded || !strings.Contains(string(cmd.Result), "hi") {
		t.Fatalf("command result: %+v", cmd)
	}

	var sw struct{ Total int }
	h.must("GET", "/api/v1/software?search=cur", nil, &sw)
	if sw.Total != 1 {
		t.Fatalf("software search: %d", sw.Total)
	}

	// Deleting the policy clears it from the device's desired set.
	h.must("DELETE", "/api/v1/policies/"+pol.ID, nil, nil)
	resp, _ = ag.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash})
	if resp.Policies == nil || len(*resp.Policies) != 0 {
		t.Fatalf("policy removal should send an empty set, got %+v", resp.Policies)
	}

	// Unenroll: the agent confirms, then its secret stops working.
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]any{"type": "unenroll"}, &cmd)
	ag.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash})
	ag.checkin(agent.CheckinRequest{Results: []agent.CommandResult{{ID: cmd.ID, OK: true}}})
	if _, code := ag.checkin(agent.CheckinRequest{}); code != 401 {
		t.Fatalf("checkin after unenroll: want 401, got %d", code)
	}
	var gone struct{ Status string }
	h.must("GET", "/api/v1/devices/"+ag.deviceID, nil, &gone)
	if gone.Status != core.DeviceUnenrolled {
		t.Fatalf("status after unenroll: %s", gone.Status)
	}

	var audit struct{ Total int }
	h.must("GET", "/api/v1/audit?action=devices.", nil, &audit)
	if audit.Total < 3 {
		t.Fatalf("audit entries for devices.*: %d", audit.Total)
	}
}

func TestOpenAPIAndMCPCoverEveryOperation(t *testing.T) {
	h := newHarness(t)
	h.setup()

	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Tool        string `json:"x-mcp-tool"`
		}
	}
	h.do("GET", "/api/v1/openapi.json", nil, "", &doc)
	want := map[string]bool{}
	ops := 0
	for _, item := range doc.Paths {
		for _, o := range item {
			ops++
			if o.Tool != "" {
				want[o.Tool] = true
			}
		}
	}
	if ops < 50 {
		t.Fatalf("openapi lists only %d operations", ops)
	}

	// No credentials: MCP refuses.
	resp, _ := http.Post(h.srv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("mcp without token: want 401, got %d", resp.StatusCode)
	}

	ctx := context.Background()
	connect := func(token string) *mcp.ClientSession {
		transport := &mcp.StreamableClientTransport{Endpoint: h.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{token}}}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, transport, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		return cs
	}
	cs := connect(h.token)
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tl := range tools.Tools {
		got[tl.Name] = true
	}
	for name := range want {
		if !got[name] {
			t.Errorf("operation has no MCP tool: %s", name)
		}
	}
	if len(got) != len(want) {
		t.Errorf("MCP offers %d tools, OpenAPI names %d", len(got), len(want))
	}

	// Call tools end to end: create a group, then list groups.
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "groups_create", Arguments: map[string]any{"name": "From MCP"}})
	if err != nil || res.IsError {
		t.Fatalf("groups_create: %v %+v", err, res)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "groups_list", Arguments: map[string]any{}})
	if err != nil || res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "From MCP") {
		t.Fatalf("groups_list: %v %+v", err, res)
	}
	res, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "groups_get", Arguments: map[string]any{"id": "missing"}})
	if res == nil || !res.IsError {
		t.Fatalf("groups_get on a missing id should be a tool error: %+v", res)
	}

	// A viewer token is offered only read tools.
	var viewer struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "ro", "role": "viewer"}, &viewer)
	vt, err := connect(viewer.Token).ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range vt.Tools {
		if tl.Name == "groups_create" || tl.Name == "devices_command" {
			t.Errorf("viewer token is offered %s", tl.Name)
		}
	}
	if len(vt.Tools) == 0 || len(vt.Tools) >= len(tools.Tools) {
		t.Errorf("viewer tools: %d of %d", len(vt.Tools), len(tools.Tools))
	}
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func TestGuides(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var guides struct{ Items []app.Guide }
	h.must("GET", "/api/v1/setup/guides", nil, &guides)
	if len(guides.Items) != 2 || guides.Items[0].ID != "instance" || guides.Items[1].ID != "agent" {
		t.Fatalf("guides: %+v", guides.Items)
	}
	inst := guides.Items[0]
	state := map[string]string{}
	for _, s := range inst.Steps {
		state[s.ID] = s.State
	}
	if state["admin"] != "done" || state["organization"] != "done" || state["address"] != "done" || state["token"] != "current" || state["first_device"] != "todo" {
		t.Fatalf("instance guide states: %v", state)
	}
	if inst.State != "in_progress" {
		t.Fatalf("instance guide state: %s", inst.State)
	}
}

// login signs a fresh browser-like client in and returns it.
func (h *harness) login(email, password string) (*http.Client, int) {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	b, _ := json.Marshal(map[string]string{"email": email, "password": password})
	resp, err := c.Post(h.srv.URL+"/api/v1/auth/login", "application/json", bytes.NewReader(b))
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return c, resp.StatusCode
}

func cookieGet(c *http.Client, url string) int {
	resp, err := c.Get(url)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestCommandRoles(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "t"}, &tok)
	ag := &agentClient{h: h, installID: "install-roles"}
	ag.enroll(tok.Secret, core.Linux, "box")
	var operator struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "op", "role": "operator"}, &operator)

	path := "/api/v1/devices/" + ag.deviceID + "/commands"
	for _, typ := range []string{"run_script", "raw", "wipe", "unenroll", "install_app"} {
		if code := h.do("POST", path, map[string]any{"type": typ, "payload": map[string]any{"script": "id"}}, operator.Token, nil); code != 403 {
			t.Errorf("operator sending %s: want 403, got %d", typ, code)
		}
	}
	if code := h.do("POST", "/api/v1/commands", map[string]any{"type": "run_script", "device_ids": []string{ag.deviceID}, "payload": map[string]any{"script": "id"}}, operator.Token, nil); code != 403 {
		t.Errorf("operator bulk run_script: want 403, got %d", code)
	}
	if code := h.do("POST", path, map[string]any{"type": "restart"}, operator.Token, nil); code != 200 {
		t.Errorf("operator sending restart: want 200, got %d", code)
	}
	// Operators can run a script an administrator saved.
	var script core.Script
	h.must("POST", "/api/v1/scripts", map[string]any{"name": "uptime", "content": "uptime"}, &script)
	if code := h.do("POST", "/api/v1/scripts/"+script.ID+"/run", map[string]any{"device_ids": []string{ag.deviceID}}, operator.Token, nil); code != 200 {
		t.Errorf("operator running a saved script: want 200, got %d", code)
	}
	if code := h.do("POST", "/api/v1/scripts", map[string]any{"name": "x", "content": "id"}, operator.Token, nil); code != 403 {
		t.Errorf("operator saving a script: want 403, got %d", code)
	}
}

func TestPolicySecrets(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "t"}, &tok)
	var viewer struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "ro", "role": "viewer"}, &viewer)

	spec := map[string]any{
		"firewall": map[string]any{"enabled": true},
		"wifi":     []map[string]any{{"ssid": "Office", "security": "wpa2", "password": "hunter2-wifi"}},
		"custom":   map[string]any{"windows_csp": []map[string]any{{"loc_uri": "./Vendor/Example", "data": "vpn-shared-secret"}}},
	}
	var created json.RawMessage
	var pol core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Net", "group_ids": []string{"all"}, "spec": spec}, &created)
	_ = json.Unmarshal(created, &pol)
	if strings.Contains(string(created), "hunter2-wifi") {
		t.Fatal("create response returns the Wi-Fi password")
	}

	read := func(token string) string {
		var raw json.RawMessage
		if code := h.do("GET", "/api/v1/policies/"+pol.ID, nil, token, &raw); code != 200 {
			t.Fatalf("read policy: %d", code)
		}
		var list json.RawMessage
		h.do("GET", "/api/v1/policies", nil, token, &list)
		return string(raw) + string(list)
	}
	admin := read(h.token)
	if strings.Contains(admin, "hunter2-wifi") || !strings.Contains(admin, `"password_set":true`) || !strings.Contains(admin, "vpn-shared-secret") {
		t.Fatalf("admin read should hide the Wi-Fi password, flag it as set, and show custom payloads: %s", admin)
	}
	ro := read(viewer.Token)
	if strings.Contains(ro, "hunter2-wifi") || strings.Contains(ro, "vpn-shared-secret") || !strings.Contains(ro, `"redacted":true`) {
		t.Fatalf("viewer read leaks secrets: %s", ro)
	}

	// At rest the spec is sealed.
	var stored string
	if err := h.app.Store.QueryRow(context.Background(), `SELECT spec FROM policies WHERE id = ?`, pol.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "sealed:") || strings.Contains(stored, "hunter2") || strings.Contains(stored, "Office") {
		t.Fatalf("policy spec is not encrypted at rest: %.60s", stored)
	}

	// Saving the policy back as the console would (no password) keeps the stored password,
	// and the device still receives the real one.
	var got struct{ Spec map[string]any }
	h.must("GET", "/api/v1/policies/"+pol.ID, nil, &got)
	got.Spec["firewall"] = map[string]any{"enabled": false}
	h.must("PATCH", "/api/v1/policies/"+pol.ID, map[string]any{"spec": got.Spec}, nil)
	desired, err := h.app.Store.PoliciesForDevice(context.Background(), "nobody")
	if err != nil || len(desired) != 1 || desired[0].Spec.WiFi[0].Password != "hunter2-wifi" || desired[0].Version != 2 {
		t.Fatalf("password lost on update: %+v %v", desired, err)
	}
}

// No channel stores a recovery key, so a saved policy never claims one is
// kept: escrow_key is accepted from older callers and cleared, and a policy
// stored with it before still reads and saves.
func TestPolicyRecoveryKeyIsNotKept(t *testing.T) {
	h := newHarness(t)
	h.setup()
	ctx := context.Background()

	var created json.RawMessage
	var pol core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Disks", "group_ids": []string{"all"},
		"spec": map[string]any{"disk_encryption": map[string]any{"required": true, "escrow_key": true}}}, &created)
	_ = json.Unmarshal(created, &pol)
	if strings.Contains(string(created), "escrow_key") || pol.Spec.DiskEncryption == nil || !pol.Spec.DiskEncryption.Required {
		t.Fatalf("create should keep the encryption requirement and drop escrow_key: %s", created)
	}

	// A policy stored before this rule still carries the flag.
	old, err := h.app.Store.Policy(ctx, pol.ID)
	if err != nil {
		t.Fatal(err)
	}
	old.Spec.DiskEncryption.EscrowKey = true
	if err := h.app.Store.SavePolicy(ctx, old); err != nil {
		t.Fatal(err)
	}
	var got struct{ Spec map[string]any }
	h.must("GET", "/api/v1/policies/"+pol.ID, nil, &got)

	// Saving it back unchanged, as an older client would, clears the flag.
	h.must("PATCH", "/api/v1/policies/"+pol.ID, map[string]any{"spec": got.Spec}, nil)
	saved, err := h.app.Store.Policy(ctx, pol.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d := saved.Spec.DiskEncryption; d == nil || !d.Required || d.EscrowKey {
		t.Fatalf("after saving: want required without escrow_key, got %+v", d)
	}
}

func TestPasswordChangeEndsSessions(t *testing.T) {
	h := newHarness(t)
	h.setup()
	const email, pass = "admin@example.test", "correct horse battery"
	thief, code := h.login(email, pass)
	if code != 200 || cookieGet(thief, h.srv.URL+"/api/v1/auth/me") != 200 {
		t.Fatalf("second session: %d", code)
	}
	if code := h.do("POST", "/api/v1/auth/password", map[string]string{"current": pass, "new": "a brand new passphrase"}, "cookie", nil); code != 204 {
		t.Fatalf("change password: %d", code)
	}
	if got := cookieGet(thief, h.srv.URL+"/api/v1/auth/me"); got != 401 {
		t.Fatalf("other session after password change: want 401, got %d", got)
	}
	if code := h.do("GET", "/api/v1/auth/me", nil, "cookie", nil); code != 200 {
		t.Fatalf("the caller should stay signed in with a fresh session, got %d", code)
	}
	if _, code := h.login(email, pass); code != 401 {
		t.Fatalf("old password still works: %d", code)
	}
}

func TestLoginLimiterNormalizesEmail(t *testing.T) {
	h := newHarness(t)
	h.setup()
	variants := []string{"victim@example.test", " victim@example.test", "VICTIM@example.test", "victim@example.test ", "Victim@Example.Test"}
	last := 0
	for i := 0; i < 12; i++ {
		last = h.do("POST", "/api/v1/auth/login", map[string]string{"email": variants[i%len(variants)], "password": "wrong-password"}, "", nil)
	}
	if last != 429 {
		t.Fatalf("spelling variants of one email must share a limit: want 429, got %d", last)
	}
}

func TestEnrollmentDoesNotTrustClaimedIdentity(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "t"}, &tok)

	victim := &agentClient{h: h, installID: "install-victim"}
	if code := victim.enroll(tok.Secret, core.Linux, "victim"); code != 200 {
		t.Fatalf("enroll: %d", code)
	}
	// Someone with the same enrollment link claims the victim's install id: refused.
	thief := &agentClient{h: h, installID: "install-victim"}
	if code := thief.enroll(tok.Secret, core.Linux, "victim"); code != 409 {
		t.Fatalf("re-enrolling a known install id without its secret: want 409, got %d", code)
	}
	if _, code := victim.checkin(agent.CheckinRequest{}); code != 200 {
		t.Fatalf("the real agent must keep working, got %d", code)
	}
	// Claiming the victim's serial from a new install id yields a separate record, not a takeover.
	clone := &agentClient{h: h, installID: "install-clone"}
	if code := clone.enroll(tok.Secret, core.Linux, "victim"); code != 200 || clone.deviceID == victim.deviceID {
		t.Fatalf("same serial must not merge automatically: %d %s", code, clone.deviceID)
	}
	var dev struct {
		SameHardware []string `json:"same_hardware"`
	}
	h.must("GET", "/api/v1/devices/"+victim.deviceID, nil, &dev)
	if len(dev.SameHardware) != 1 || dev.SameHardware[0] != clone.deviceID {
		t.Fatalf("same_hardware hint: %+v", dev.SameHardware)
	}
	// Two agent enrollments are two machines: merging them is refused.
	if code := h.do("POST", "/api/v1/devices/"+victim.deviceID+"/merge", map[string]string{"source_id": clone.deviceID}, h.token, nil); code != 409 {
		t.Fatalf("merging two devices on the same channel: want 409, got %d", code)
	}
	// The real agent can re-enroll by proving its previous secret.
	var resp agent.EnrollResponse
	code := h.do("POST", "/agent/v1/enroll", agent.EnrollRequest{Token: tok.Secret, InstallID: "install-victim", Platform: core.Linux, Hostname: "victim", PreviousSecret: victim.secret}, "", &resp)
	if code != 200 || resp.DeviceID != victim.deviceID {
		t.Fatalf("re-enroll with proof: %d %+v", code, resp)
	}
}

// Sign-ins that race a password change must not leave a session behind that
// was opened with the old password.
func TestPasswordChangeRacesSignIn(t *testing.T) {
	h := newHarness(t)
	h.setup()
	const email, pass = "admin@example.test", "correct horse battery"
	var mu sync.Mutex
	var clients []*http.Client
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 8; n++ {
				select {
				case <-stop:
					return
				default:
				}
				if c, code := h.login(email, pass); code == 200 {
					mu.Lock()
					clients = append(clients, c)
					mu.Unlock()
				}
			}
		}()
	}
	if code := h.do("POST", "/api/v1/auth/password", map[string]string{"current": pass, "new": "a brand new passphrase"}, "cookie", nil); code != 204 {
		t.Fatalf("change password: %d", code)
	}
	close(stop)
	wg.Wait()
	for i, c := range clients {
		if got := cookieGet(c, h.srv.URL+"/api/v1/auth/me"); got != 401 {
			t.Fatalf("session %d opened with the old password survived the change: %d", i, got)
		}
	}
	u, err := h.app.Store.UserByEmail(context.Background(), email)
	if err != nil || !app.CheckPassword(u.PasswordHash, "a brand new passphrase") {
		t.Fatalf("a racing sign-in wrote the old password back: %v", err)
	}
	// The last administrator cannot be disabled or removed.
	if code := h.do("PATCH", "/api/v1/users/"+u.ID, map[string]any{"disabled": true}, h.token, nil); code != 409 {
		t.Fatalf("disabling the last administrator: want 409, got %d", code)
	}
	if code := h.do("DELETE", "/api/v1/users/"+u.ID, nil, h.token, nil); code != 409 {
		t.Fatalf("removing the last administrator: want 409, got %d", code)
	}
}

// An enrollment link made for one device adds a channel to that device.
func TestDeviceBoundEnrollmentLink(t *testing.T) {
	h := newHarness(t)
	h.setup()
	ctx := context.Background()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "t"}, &tok)
	ag := &agentClient{h: h, installID: "install-bound"}
	if code := ag.enroll(tok.Secret, core.MacOS, "mac"); code != 200 {
		t.Fatalf("enroll: %d", code)
	}

	var bound struct {
		ID, Secret, DeviceID string
		MaxUses              int       `json:"max_uses"`
		ExpiresAt            core.Time `json:"expires_at"`
	}
	if code := h.do("POST", "/api/v1/enrollment-tokens", map[string]any{"device_id": "nope"}, h.token, nil); code != 422 {
		t.Fatalf("link for a missing device: want 422, got %d", code)
	}
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"device_id": ag.deviceID}, &bound)
	if bound.MaxUses != 1 || bound.ExpiresAt.IsZero() {
		t.Fatalf("a device link must be single use and expire: %+v", bound)
	}
	token := func() *core.EnrollmentToken {
		tk, err := h.app.Store.EnrollmentTokenBySecret(ctx, bound.Secret)
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	status := func(err error) int {
		var oe *op.Error
		if errors.As(err, &oe) {
			return oe.Status
		}
		return 0
	}
	// Wrong platform and a channel the device already has are refused without using the link up.
	if _, err := h.app.Enroll(ctx, app.EnrollRequest{Channel: "native", ExternalID: "ext-1", Platform: core.Windows, Token: token()}); status(err) != 409 {
		t.Fatalf("other platform: want 409, got %v", err)
	}
	if _, err := h.app.Enroll(ctx, app.EnrollRequest{Channel: "agent", ExternalID: "another-install", Platform: core.MacOS, Token: token()}); status(err) != 409 {
		t.Fatalf("channel already connected: want 409, got %v", err)
	}
	d, err := h.app.Enroll(ctx, app.EnrollRequest{Channel: "native", ExternalID: "ext-1", Platform: core.MacOS, Serial: "SER-0001", Token: token()})
	if err != nil || d.ID != ag.deviceID {
		t.Fatalf("bound enrollment should join the existing device: %v %+v", err, d)
	}
	links, _ := h.app.Store.DeviceChannels(ctx, ag.deviceID)
	if len(links) != 2 {
		t.Fatalf("want two channels on one device, got %d", len(links))
	}
	var list struct{ Total int }
	h.must("GET", "/api/v1/devices", nil, &list)
	if list.Total != 1 {
		t.Fatalf("want one device, got %d", list.Total)
	}
	// The link worked once.
	if _, err := h.app.Enroll(ctx, app.EnrollRequest{Channel: "other", ExternalID: "ext-2", Platform: core.MacOS, Token: token()}); status(err) != 403 {
		t.Fatalf("second use: want 403, got %v", err)
	}
}

// A channel is only sent the policy sections it enforces.
func TestAgentOnlyReceivesWhatItEnforces(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "t"}, &tok)
	ag := &agentClient{h: h, installID: "install-scope"}
	ag.enroll(tok.Secret, core.Linux, "box")
	spec := map[string]any{
		"firewall": map[string]any{"enabled": true},
		"wifi":     []map[string]any{{"ssid": "Office", "security": "wpa2", "password": "hunter2-wifi"}},
		"custom": map[string]any{"windows_csp": []map[string]any{{"loc_uri": "./Vendor/Example", "data": "vpn-shared-secret"}},
			"apple_mobileconfig": []string{"<plist>mobileconfig-secret</plist>"}},
	}
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Net", "group_ids": []string{"all"}, "spec": spec}, nil)
	resp, code := ag.checkin(agent.CheckinRequest{})
	if code != 200 || resp.Policies == nil || len(*resp.Policies) != 1 {
		t.Fatalf("checkin: %d %+v", code, resp)
	}
	b, _ := json.Marshal(resp)
	for _, secret := range []string{"hunter2-wifi", "vpn-shared-secret", "mobileconfig-secret", "Office"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("the agent was sent %q, which it does not enforce: %s", secret, b)
		}
	}
	if (*resp.Policies)[0].Spec.Firewall == nil {
		t.Fatalf("the agent must still get the firewall section: %s", b)
	}
}

func TestSetupCodeIsThrottled(t *testing.T) {
	h := newHarness(t)
	bad := map[string]string{"setup_code": "guess", "email": "admin@example.test", "password": "correct horse battery"}
	last := 0
	for i := 0; i < 11; i++ {
		last = h.do("POST", "/api/v1/setup/admin", bad, "", nil)
	}
	if last != 429 {
		t.Fatalf("eleventh wrong setup code: want 429, got %d", last)
	}
	// Generated codes carry 80 bits.
	dir := t.TempDir()
	a, err := app.New(context.Background(), app.Config{DataDir: dir, DatabaseURL: testdb.URL(t)}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if code := strings.ReplaceAll(a.SetupCode(), "-", ""); len(code) != 20 {
		t.Fatalf("generated setup code has %d hex digits, want 20", len(code))
	}
}

// A setup code copied from a log line arrives with spaces, in any case.
func TestSetupCodeIgnoresSpacesAndCase(t *testing.T) {
	h := newHarness(t)
	admin := map[string]string{"setup_code": "  test code\n", "email": "admin@example.test", "password": "correct horse battery"}
	if code := h.do("POST", "/api/v1/setup/admin", admin, "", nil); code != 200 {
		t.Fatalf("setup code with spaces and lower case: want 200, got %d", code)
	}
}

func TestDeviceLinkSecretsAreForAdmins(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "shared"}, &tok)
	ag := &agentClient{h: h, installID: "install-links"}
	ag.enroll(tok.Secret, core.Linux, "box")
	var bound struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"device_id": ag.deviceID}, &bound)
	var operator struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "op", "role": "operator"}, &operator)
	var raw json.RawMessage
	if code := h.do("GET", "/api/v1/enrollment-tokens", nil, operator.Token, &raw); code != 200 {
		t.Fatalf("operator list: %d", code)
	}
	if strings.Contains(string(raw), bound.Secret) {
		t.Fatal("an operator can read the secret of a link made for one device")
	}
	if !strings.Contains(string(raw), tok.Secret) {
		t.Fatal("operators should still see ordinary enrollment links")
	}
	h.must("GET", "/api/v1/enrollment-tokens", nil, &raw)
	if !strings.Contains(string(raw), bound.Secret) {
		t.Fatal("administrators should see the device link")
	}
}

// Enrollments racing for one install id produce one device.
func TestConcurrentEnrollmentOfOneID(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "t"}, &tok)
	var wg sync.WaitGroup
	var ok, conflict, other atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := &agentClient{h: h, installID: "install-race"}
			switch c.enroll(tok.Secret, core.Linux, "box") {
			case 200:
				ok.Add(1)
			case 409:
				conflict.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	wg.Wait()
	var list struct{ Total int }
	h.must("GET", "/api/v1/devices", nil, &list)
	if ok.Load() != 1 || other.Load() != 0 || list.Total != 1 {
		t.Fatalf("want exactly one winner and one device: ok=%d conflict=%d other=%d devices=%d", ok.Load(), conflict.Load(), other.Load(), list.Total)
	}
	var tk struct {
		Items []struct{ Uses int }
	}
	h.must("GET", "/api/v1/enrollment-tokens", nil, &tk)
	if tk.Items[0].Uses != 1 {
		t.Fatalf("losing enrollments must not use the link up: uses=%d", tk.Items[0].Uses)
	}
}

// Secrets in commands are sealed at rest and hidden from people who could not have sent them.
func TestCommandSecrets(t *testing.T) {
	h := newHarness(t)
	h.setup()
	ctx := context.Background()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "t"}, &tok)
	ag := &agentClient{h: h, installID: "install-cmd"}
	ag.enroll(tok.Secret, core.Linux, "box")
	var viewer, operator struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "ro", "role": "viewer"}, &viewer)
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "op", "role": "operator"}, &operator)

	var created json.RawMessage
	var cmd core.Command
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]any{"type": "run_script", "payload": map[string]any{"script": "echo deploy-key-123"}}, &created)
	_ = json.Unmarshal(created, &cmd)

	var stored, storedResult string
	if err := h.app.Store.QueryRow(ctx, `SELECT payload FROM commands WHERE id = ?`, cmd.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "deploy-key-123") || !strings.HasPrefix(stored, "sealed:") {
		t.Fatalf("command payload is not encrypted at rest: %.40s", stored)
	}
	// The device still gets the real script, and its output is sealed too.
	resp, _ := ag.checkin(agent.CheckinRequest{})
	if len(resp.Commands) != 1 || !strings.Contains(string(resp.Commands[0].Payload), "deploy-key-123") {
		t.Fatalf("the agent did not get the script: %+v", resp.Commands)
	}
	ag.checkin(agent.CheckinRequest{Results: []agent.CommandResult{{ID: cmd.ID, OK: true, Output: "output-secret-456"}}})
	if err := h.app.Store.QueryRow(ctx, `SELECT result FROM commands WHERE id = ?`, cmd.ID).Scan(&storedResult); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedResult, "output-secret-456") {
		t.Fatal("command result is not encrypted at rest")
	}

	read := func(token string) string {
		var one, list json.RawMessage
		h.do("GET", "/api/v1/commands/"+cmd.ID, nil, token, &one)
		h.do("GET", "/api/v1/commands?device_id="+ag.deviceID, nil, token, &list)
		return string(one) + string(list)
	}
	if got := read(h.token); !strings.Contains(got, "deploy-key-123") || !strings.Contains(got, "output-secret-456") {
		t.Fatalf("administrators should read the script and its output: %s", got)
	}
	if got := read(operator.Token); strings.Contains(got, "deploy-key-123") || !strings.Contains(got, `"payload_hidden":true`) || !strings.Contains(got, "output-secret-456") {
		t.Fatalf("operators should see the output but not a script they could not have sent: %s", got)
	}
	if got := read(viewer.Token); strings.Contains(got, "deploy-key-123") || strings.Contains(got, "output-secret-456") || !strings.Contains(got, `"result_hidden":true`) {
		t.Fatalf("viewers should see neither: %s", got)
	}
	// A failed script's error text is output too.
	var failed core.Command
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]any{"type": "run_script", "payload": map[string]any{"script": "false"}}, &failed)
	ag.checkin(agent.CheckinRequest{})
	ag.checkin(agent.CheckinRequest{Results: []agent.CommandResult{{ID: failed.ID, OK: false, ExitCode: 1, Error: "stderr-secret-000"}}})
	var storedErr string
	if err := h.app.Store.QueryRow(ctx, `SELECT error FROM commands WHERE id = ?`, failed.ID).Scan(&storedErr); err != nil || storedErr == "" || strings.Contains(storedErr, "stderr-secret-000") {
		t.Fatalf("command error text is not encrypted at rest: %q %v", storedErr, err)
	}
	var one json.RawMessage
	h.do("GET", "/api/v1/commands/"+failed.ID, nil, viewer.Token, &one)
	if strings.Contains(string(one), "stderr-secret-000") || !strings.Contains(string(one), `"result_hidden":true`) || !strings.Contains(string(one), `"status":"failed"`) {
		t.Fatalf("viewers must see that it failed but not the error text: %s", one)
	}
	h.do("GET", "/api/v1/commands/"+failed.ID, nil, operator.Token, &one)
	if !strings.Contains(string(one), "stderr-secret-000") {
		t.Fatalf("operators should read the error text: %s", one)
	}
	if code := h.do("GET", "/api/v1/scripts", nil, viewer.Token, nil); code != 403 {
		t.Fatalf("viewer listing saved scripts: want 403, got %d", code)
	}

	// A passcode is never echoed, not even to the person who sent it.
	var raw json.RawMessage
	payload, _ := json.Marshal(map[string]any{"new_passcode": "135790", "text": "hello"})
	c, err := h.app.Store.Command(ctx, cmd.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.ID, c.Type, c.Payload, c.Result, c.Status = app.NewID(), core.CmdClearPasscode, payload, nil, core.CmdQueued
	if err := h.app.Store.InsertCommand(ctx, c); err != nil {
		t.Fatal(err)
	}
	h.must("GET", "/api/v1/commands/"+c.ID, nil, &raw)
	if strings.Contains(string(raw), "135790") || !strings.Contains(string(raw), "hello") {
		t.Fatalf("a new passcode must not be returned: %s", raw)
	}
	back, _ := h.app.Store.Command(ctx, c.ID)
	if !strings.Contains(string(back.Payload), "135790") {
		t.Fatal("the channel must still be able to read the passcode")
	}

	// A PIN in a result is for the people who could have sent the command.
	lock, wipe := *c, *c
	lock.ID, lock.Type, lock.Payload = app.NewID(), core.CmdLock, nil
	wipe.ID, wipe.Type, wipe.Payload = app.NewID(), core.CmdWipe, nil
	for _, x := range []*core.Command{&lock, &wipe} {
		if err := h.app.Store.InsertCommand(ctx, x); err != nil {
			t.Fatal(err)
		}
		if _, err := h.app.Store.FinishCommand(ctx, x.ID, core.CmdSucceeded, json.RawMessage(`{"pin":"246802","note":"locked"}`), ""); err != nil {
			t.Fatal(err)
		}
	}
	sees := func(token, id string) bool {
		var one json.RawMessage
		h.do("GET", "/api/v1/commands/"+id, nil, token, &one)
		if !strings.Contains(string(one), "locked") {
			t.Fatalf("the rest of the result should stay readable: %s", one)
		}
		return strings.Contains(string(one), "246802")
	}
	if sees(viewer.Token, lock.ID) || !sees(operator.Token, lock.ID) || !sees(h.token, lock.ID) {
		t.Fatal("a lock PIN is for operators and administrators")
	}
	if sees(viewer.Token, wipe.ID) || sees(operator.Token, wipe.ID) || !sees(h.token, wipe.ID) {
		t.Fatal("an erase PIN is for administrators")
	}

	// Policy scripts are for administrators to read.
	var pol core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "S", "group_ids": []string{"all"},
		"spec": map[string]any{"scripts": []map[string]any{{"name": "join", "run": "join-domain --password policy-secret-789"}}}}, &pol)
	h.do("GET", "/api/v1/policies/"+pol.ID, nil, operator.Token, &raw)
	if strings.Contains(string(raw), "policy-secret-789") || !strings.Contains(string(raw), `"hidden":true`) {
		t.Fatalf("operators must not read policy script text: %s", raw)
	}
	h.must("GET", "/api/v1/policies/"+pol.ID, nil, &raw)
	if !strings.Contains(string(raw), "policy-secret-789") {
		t.Fatalf("administrators should read policy script text: %s", raw)
	}
}

// Replicas that start together on an empty database must all come up.
func TestConcurrentFirstStart(t *testing.T) {
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, DatabaseURL: testdb.URL(t), SecretKey: "test-key", SetupCode: "TEST-CODE"}
	errs := make(chan error, 6)
	for i := 0; i < cap(errs); i++ {
		go func() {
			a, err := app.New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err == nil {
				err = a.Close()
			}
			errs <- err
		}()
	}
	for i := 0; i < cap(errs); i++ {
		if err := <-errs; err != nil {
			t.Errorf("a replica failed to start: %v", err)
		}
	}
}

// A command the device took and never answered must not stay "sent" for
// ever, and a late answer still counts.
func TestUnansweredCommandsExpire(t *testing.T) {
	h := newHarness(t)
	h.setup()
	ctx := context.Background()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "expiry"}, &tok)
	ag := &agentClient{h: h, installID: "install-expiry"}
	if code := ag.enroll(tok.Secret, core.Linux, "box"); code != 200 {
		t.Fatalf("enroll: %d", code)
	}
	var taken, waiting, fresh struct{ ID string }
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]string{"type": "refresh"}, &taken)
	if resp, _ := ag.checkin(agent.CheckinRequest{}); len(resp.Commands) != 1 || resp.Commands[0].ID != taken.ID {
		t.Fatalf("the agent should have taken the command: %+v", resp.Commands)
	}
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]string{"type": "refresh"}, &waiting)
	past := time.Now().Add(-time.Hour).UnixMilli()
	if _, err := h.app.Store.Exec(ctx, `UPDATE commands SET expires_at = ? WHERE id IN (?, ?)`, past, taken.ID, waiting.ID); err != nil {
		t.Fatal(err)
	}
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]string{"type": "refresh"}, &fresh)

	if n, err := h.app.Store.ExpireCommands(ctx); err != nil || n != 2 {
		t.Fatalf("expire: changed %d commands, err %v; want 2", n, err)
	}
	status := func(id string) (string, string) {
		c, err := h.app.Store.Command(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return c.Status, c.Error
	}
	if s, why := status(taken.ID); s != core.CmdExpired || !strings.Contains(why, "did not answer") {
		t.Fatalf("taken command: %s %q", s, why)
	}
	if s, why := status(waiting.ID); s != core.CmdExpired || !strings.Contains(why, "did not pick") {
		t.Fatalf("waiting command: %s %q", s, why)
	}
	if s, _ := status(fresh.ID); s != core.CmdQueued {
		t.Fatalf("a command that has not expired changed to %s", s)
	}
	// The device answers the first one after all.
	ag.checkin(agent.CheckinRequest{Results: []agent.CommandResult{{ID: taken.ID, OK: true}}})
	if s, _ := status(taken.ID); s != core.CmdSucceeded {
		t.Fatalf("late answer: want succeeded, got %s", s)
	}
}

// Canceling withdraws a command the device has already taken, says that the
// device may have run it, and still records an answer that arrives later.
func TestCancelAfterTheDeviceTookTheCommand(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "cancel"}, &tok)
	ag := &agentClient{h: h, installID: "install-cancel"}
	if code := ag.enroll(tok.Secret, core.Linux, "box"); code != 200 {
		t.Fatalf("enroll: %d", code)
	}
	var queued, taken struct{ ID string }
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]string{"type": "refresh"}, &taken)
	if resp, _ := ag.checkin(agent.CheckinRequest{}); len(resp.Commands) != 1 {
		t.Fatalf("the agent should have taken one command, got %d", len(resp.Commands))
	}
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]string{"type": "refresh"}, &queued)

	var out struct{ Status, Error string }
	h.must("POST", "/api/v1/commands/"+queued.ID+"/cancel", nil, &out)
	if out.Status != core.CmdCanceled || out.Error != "" {
		t.Fatalf("cancel a queued command: %+v", out)
	}
	h.must("POST", "/api/v1/commands/"+taken.ID+"/cancel", nil, &out)
	if out.Status != core.CmdCanceled || !strings.Contains(out.Error, "may already have carried it out") {
		t.Fatalf("cancel a sent command: %+v", out)
	}
	if code := h.do("POST", "/api/v1/commands/"+taken.ID+"/cancel", nil, h.token, nil); code != 409 {
		t.Fatalf("cancel twice: want 409, got %d", code)
	}
	// The canceled queued command is never handed out.
	if resp, _ := ag.checkin(agent.CheckinRequest{}); len(resp.Commands) != 0 {
		t.Fatalf("a canceled command was delivered: %+v", resp.Commands)
	}
	// The device had run the first one after all.
	ag.checkin(agent.CheckinRequest{Results: []agent.CommandResult{{ID: taken.ID, OK: true}}})
	h.must("GET", "/api/v1/commands/"+taken.ID, nil, &out)
	if out.Status != core.CmdSucceeded {
		t.Fatalf("answer after cancel: want succeeded, got %s", out.Status)
	}
}

// Text a database cannot hold (PostgreSQL refuses a NUL byte in text) can
// turn up anywhere a computer reports: a package name, a script's output.
// It must be stored without it, and must never cut the device off from work.
func TestReportsWithTextTheDatabaseCannotHold(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "nul"}, &tok)
	ag := &agentClient{h: h, installID: "install-nul"}
	if code := ag.enroll(tok.Secret, core.Linux, "box"); code != 200 {
		t.Fatalf("enroll: %d", code)
	}
	var pol core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "fw", "spec": map[string]any{"firewall": map[string]any{"enabled": true}}, "group_ids": []string{"all"}}, &pol)
	var taken, next struct{ ID string }
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]string{"type": "refresh"}, &taken)
	if resp, _ := ag.checkin(agent.CheckinRequest{}); len(resp.Commands) != 1 {
		t.Fatalf("the agent should have taken one command, got %d", len(resp.Commands))
	}
	h.must("POST", "/api/v1/devices/"+ag.deviceID+"/commands", map[string]string{"type": "refresh"}, &next)

	const odd = "a\x00b"
	resp, code := ag.checkin(agent.CheckinRequest{
		Facts:    &core.Facts{Hostname: odd, OSName: odd, OSVersion: odd, Extra: map[string]any{odd: odd}},
		Software: []core.Software{{Name: odd, Version: odd, Source: odd, BundleID: odd, Vendor: odd}},
		Results:  []agent.CommandResult{{ID: taken.ID, OK: false, Output: odd, Error: odd}},
		Policies: []agent.PolicyReport{{ID: pol.ID, Version: 1, OK: false, Detail: odd}},
	})
	if code != 200 {
		t.Fatalf("check-in with odd text: want 200, got %d", code)
	}
	if len(resp.Commands) != 1 || resp.Commands[0].ID != next.ID {
		t.Fatalf("the next command was not handed out: %+v", resp.Commands)
	}
	var sw struct{ Items []core.Software }
	h.must("GET", "/api/v1/devices/"+ag.deviceID+"/software", nil, &sw)
	if len(sw.Items) != 1 || sw.Items[0].Name != "ab" {
		t.Fatalf("software: %+v", sw.Items)
	}
	// A command's error and result are stored encrypted, which holds anything.
	var cmd struct{ Status string }
	h.must("GET", "/api/v1/commands/"+taken.ID, nil, &cmd)
	if cmd.Status != core.CmdFailed {
		t.Fatalf("the result was not recorded: %+v", cmd)
	}
	var d struct{ Name string }
	h.must("GET", "/api/v1/devices/"+ag.deviceID, nil, &d)
	if strings.ContainsRune(d.Name, 0) {
		t.Fatalf("the device name kept the NUL byte: %q", d.Name)
	}
}
