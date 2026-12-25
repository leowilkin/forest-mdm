package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"forestmdm/internal/api"
	"forestmdm/internal/app"
	"forestmdm/internal/channel/agent"
	"forestmdm/internal/core"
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

// Give every connection in the pool the same private search path. Never
// migrate the caller's default schema, even when tests run concurrently.
func postgresSchema(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("FOREST_TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	schema := "forest_test_" + app.NewSecret(12)
	if _, err := db.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, DatabaseURL: "sqlite:" + filepath.Join(dir, "forest.db"), SetupCode: "TEST-CODE", AgentDir: filepath.Join(dir, "agents"), Dev: true}
	if pg := os.Getenv("FOREST_TEST_DATABASE_URL"); pg != "" {
		cfg.DatabaseURL = postgresSchema(t, pg)
	}
	a, err := app.New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.AddChannel(agent.New())
	s := api.New(a)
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
