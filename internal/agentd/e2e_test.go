package agentd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"forestmdm/internal/api"
	"forestmdm/internal/app"
	"forestmdm/internal/channel/agent"
	"forestmdm/internal/core"
	"forestmdm/internal/testdb"
)

// ---- a real server ----

type server struct {
	t     *testing.T
	app   *app.App
	srv   *httptest.Server
	token string
	dir   string
}

// newServer boots the real Forest server on a temporary database, the way
// internal/api's tests do, and makes an administrator.
func newServer(t *testing.T) *server {
	t.Helper()
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, DatabaseURL: testdb.URL(t), SetupCode: "TEST-CODE",
		AgentDir: filepath.Join(dir, "agents"), Dev: true}
	a, err := app.New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.AddChannel(agent.New())
	h := api.New(a)
	h.Registry.Authorize = nil // Simulate completed step-up in protocol fixtures.
	for _, c := range a.Channels() {
		if err := c.Start(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	s := &server{t: t, app: a, srv: httptest.NewServer(h), dir: dir}
	t.Cleanup(func() { s.srv.CloseClientConnections(); s.srv.Close(); a.Close() })

	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
	post := func(path string, body, out any) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", s.srv.URL+path, bytes.NewReader(b))
		req.Header.Set("X-Forest-Request", "1")
		resp, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("POST %s: %d %s", path, resp.StatusCode, raw)
		}
		if out != nil {
			_ = json.Unmarshal(raw, out)
		}
	}
	post("/api/v1/setup/admin", map[string]string{"setup_code": "test-code", "email": "admin@example.test", "name": "Admin", "password": "correct horse battery"}, nil)
	var tok struct{ Token string }
	post("/api/v1/api-tokens", map[string]any{"name": "test", "role": "admin"}, &tok)
	s.token = tok.Token
	s.must("PATCH", "/api/v1/settings", map[string]string{"org_name": "Test Org", "public_url": s.srv.URL}, nil)
	return s
}

func (s *server) do(method, path string, body, out any) int {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, s.srv.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			s.t.Fatalf("%s %s: bad JSON %q", method, path, raw)
		}
	}
	return resp.StatusCode
}

func (s *server) must(method, path string, body, out any) {
	s.t.Helper()
	if code := s.do(method, path, body, out); code >= 300 {
		s.t.Fatalf("%s %s: status %d", method, path, code)
	}
}

func (s *server) enrollmentToken() string {
	s.t.Helper()
	var tok struct{ Secret string }
	s.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "computers"}, &tok)
	return tok.Secret
}

type deviceView struct {
	ID        string
	Name      string
	Serial    string
	Status    string
	Platform  core.Platform
	OSVersion string `json:"os_version"`
	Facts     core.Facts
}

func (s *server) devices() []deviceView {
	s.t.Helper()
	var page struct{ Items []deviceView }
	s.must("GET", "/api/v1/devices", nil, &page)
	return page.Items
}

func (s *server) command(deviceID, typ string, payload any) core.Command {
	s.t.Helper()
	var cmd core.Command
	s.must("POST", "/api/v1/devices/"+deviceID+"/commands", map[string]any{"type": typ, "payload": payload}, &cmd)
	return cmd
}

// finished waits for a command to reach a final status.
func (s *server) finished(id string) core.Command {
	s.t.Helper()
	var cmd core.Command
	eventually(s.t, "command "+id+" to finish", func() bool {
		s.must("GET", "/api/v1/commands/"+id, nil, &cmd)
		return cmd.Status == core.CmdSucceeded || cmd.Status == core.CmdFailed
	})
	return cmd
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ---- a computer that is not this one ----

// fakeComputer stands in for the operating system, so the test asserts on
// known inventory and never changes the machine it runs on. Scripts still run
// for real.
type fakeComputer struct {
	mu       sync.Mutex
	software []core.Software
	applied  map[string]int
	reverted map[string]int
	firewall bool
	// softwareErr makes collecting the software list fail.
	softwareErr error
	// stuck names settings whose undo fails, as a restore on a real computer can.
	stuck map[string]bool
	// onApply runs before a setting changes anything, with the test's view of the disk.
	onApply func(key string)
}

func newFakeComputer() *fakeComputer {
	return &fakeComputer{applied: map[string]int{}, reverted: map[string]int{},
		software: []core.Software{{Name: "example-editor", Version: "1.2.3", Source: "deb"}, {Name: "example-shell", Version: "5.0", Source: "deb"}}}
}

func (f *fakeComputer) OS() core.Platform { return core.Linux }
func (f *fakeComputer) Identity(context.Context) Identity {
	return Identity{Serial: "SER-0001", HardwareUUID: "00000000-0000-4000-8000-000000000001", Model: "Example Book 14", Manufacturer: "Example Corp"}
}
func (f *fakeComputer) Facts(context.Context) core.Facts {
	f.mu.Lock()
	defer f.mu.Unlock()
	fw := f.firewall
	return core.Facts{Hostname: "forest-test-host", OSName: "Example Linux", OSVersion: "42.1", Arch: "arm64", CPUCores: 8,
		MemoryBytes: 16 << 30, FirewallEnabled: &fw}
}
func (f *fakeComputer) Software(context.Context) ([]core.Software, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.softwareErr != nil {
		return nil, f.softwareErr
	}
	return append([]core.Software{}, f.software...), nil
}
func (f *fakeComputer) Power(context.Context, bool) (string, error) {
	return "", errors.New("the test computer does not restart")
}
func (f *fakeComputer) Lock(context.Context) (string, error) { return "locked", nil }
func (f *fakeComputer) Message(_ context.Context, text string) (string, error) {
	return "shown: " + text, nil
}
func (f *fakeComputer) Settings() []string { return (&linuxOS{}).Settings() }
func (f *fakeComputer) Apply(_ context.Context, key string, spec *core.PolicySpec, rb *rollback) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied[key]++
	if key == setFirewall {
		if !f.firewall {
			if err := rb.remember("enabled_by_agent", "1"); err != nil {
				return err.Error(), false
			}
			if f.onApply != nil {
				f.onApply(key)
			}
			f.firewall = true
			return "turned the firewall on", true
		}
		return "the firewall is on", true
	}
	return "checked", true
}
func (f *fakeComputer) Revert(_ context.Context, key string, rb *rollback) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reverted[key]++
	if f.stuck[key] {
		return errors.New("the test computer refused to put " + key + " back")
	}
	rb.forget(keysOf(rb.mem)...)
	return nil
}
func (f *fakeComputer) count(m map[string]int, key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return m[key]
}

func fastTimings() timings {
	return timings{wait: 2 * time.Second, factsEvery: time.Hour, verifyEvery: 60 * time.Millisecond, tick: 30 * time.Millisecond,
		backoffBase: 10 * time.Millisecond, backoffMax: 100 * time.Millisecond, unenrollConfirm: 5, unenrollGap: 20 * time.Millisecond}
}

type running struct {
	done chan error
	stop context.CancelFunc
}

func startAgent(t *testing.T, dir string, pc platform, onUnenroll func() error) *running {
	t.Helper()
	a, err := New(Options{StateDir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), plat: pc, t: fastTimings(), OnUnenroll: onUnenroll})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{done: make(chan error, 1), stop: cancel}
	go func() { r.done <- a.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.done:
		case <-time.After(10 * time.Second):
		}
	})
	return r
}

func (r *running) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the agent did not stop")
		return nil
	}
}

func skipWithoutShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the end-to-end tests run scripts with sh")
	}
}

// TestAgentLifecycle drives the real agent loop against the real server:
// enrollment, inventory, a script command, policies and unenrollment.
func TestAgentLifecycle(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	dir := filepath.Join(t.TempDir(), "state")
	pc := newFakeComputer()
	ctx := context.Background()

	// A wrong token changes nothing on the computer.
	if _, err := Enroll(ctx, EnrollOptions{ServerURL: s.srv.URL, Token: "wrong", StateDir: dir, plat: pc}); err == nil {
		t.Fatal("enrolling with a wrong token must fail")
	}
	if _, err := loadState(dir); !errors.Is(err, errNoState) {
		t.Fatalf("a failed enrollment must leave no state, got %v", err)
	}

	res, err := Enroll(ctx, EnrollOptions{ServerURL: s.srv.URL + "/", Token: s.enrollmentToken(), StateDir: dir, plat: pc})
	if err != nil || res.Kept || res.NewRecord {
		t.Fatalf("enroll: %+v %v", res, err)
	}
	st := res.State
	if len(st.InstallID) != 32 || st.Secret == "" || st.ServerURL != s.srv.URL {
		t.Fatalf("state after enrolling: install id %q, server %q", st.InstallID, st.ServerURL)
	}
	if info, err := os.Stat(filepath.Join(dir, stateFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the enrollment file must be readable by its owner only: %v %v", info.Mode(), err)
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Fatalf("the state directory must be private: %v", info.Mode())
	}
	devs := s.devices()
	if len(devs) != 1 || devs[0].ID != st.DeviceID || devs[0].Serial != "SER-0001" || devs[0].Platform != core.Linux || devs[0].Status != core.DeviceEnrolled {
		t.Fatalf("device after enrolling: %+v", devs)
	}

	unenrollHook := make(chan struct{}, 1)
	ag := startAgent(t, dir, pc, func() error { unenrollHook <- struct{}{}; return nil })

	// Inventory arrives by itself.
	eventually(t, "facts", func() bool {
		d := s.devices()[0]
		return d.Facts.Hostname == "forest-test-host" && d.OSVersion == "42.1" && d.Facts.AgentVersion == Version && d.Facts.MemoryBytes == 16<<30
	})
	var sw struct {
		Items []core.Software
		Total int
	}
	eventually(t, "software", func() bool {
		s.must("GET", "/api/v1/devices/"+st.DeviceID+"/software", nil, &sw)
		return sw.Total == 2
	})

	// A script: output, error output and exit status all come back.
	cmd := s.finished(s.command(st.DeviceID, core.CmdRunScript, map[string]any{"script": "echo to-stdout\necho to-stderr >&2\nexit 3\n"}).ID)
	var sr core.ScriptResult
	_ = json.Unmarshal(cmd.Result, &sr)
	if cmd.Status != core.CmdFailed || sr.ExitCode != 3 || !strings.Contains(sr.Output, "to-stdout") || !strings.Contains(sr.Output, "to-stderr") || !strings.Contains(cmd.Error, "status 3") {
		t.Fatalf("failing script: %+v %+v", cmd, sr)
	}
	cmd = s.finished(s.command(st.DeviceID, core.CmdRunScript, map[string]any{"script": "printf 'two\\nlines\\n'"}).ID)
	_ = json.Unmarshal(cmd.Result, &sr)
	if cmd.Status != core.CmdSucceeded || sr.ExitCode != 0 || sr.Output != "two\nlines\n" {
		t.Fatalf("script: %+v %+v", cmd, sr)
	}
	// Other commands.
	if cmd = s.finished(s.command(st.DeviceID, core.CmdMessage, map[string]any{"text": "hello"}).ID); cmd.Status != core.CmdSucceeded {
		t.Fatalf("message: %+v", cmd)
	}
	if cmd = s.finished(s.command(st.DeviceID, core.CmdRestart, nil).ID); cmd.Status != core.CmdFailed || !strings.Contains(cmd.Error, "does not restart") {
		t.Fatalf("a command the computer refuses must fail with its reason: %+v", cmd)
	}
	// New software is reported after a refresh, without being asked twice.
	pc.mu.Lock()
	pc.software = append(pc.software, core.Software{Name: "example-new", Version: "0.1", Source: "deb"})
	pc.mu.Unlock()
	s.finished(s.command(st.DeviceID, core.CmdRefresh, nil).ID)
	eventually(t, "changed software", func() bool {
		s.must("GET", "/api/v1/devices/"+st.DeviceID+"/software", nil, &sw)
		return sw.Total == 3
	})

	// A policy with a script and a setting.
	marker := filepath.Join(t.TempDir(), "marker")
	spec := func(text string) map[string]any {
		return map[string]any{"firewall": map[string]any{"enabled": true},
			"scripts": []map[string]any{{"name": "mark", "run": "echo " + text + " >> '" + marker + "'"}}}
	}
	var pol core.Policy
	s.must("POST", "/api/v1/policies", map[string]any{"name": "Baseline", "group_ids": []string{"all"}, "spec": spec("one")}, &pol)
	policyStatus := func() core.PolicyStatus {
		var page struct{ Items []core.PolicyStatus }
		s.must("GET", "/api/v1/policies/"+pol.ID+"/status", nil, &page)
		for _, p := range page.Items {
			if p.DeviceID == st.DeviceID && p.Channel == agent.ID {
				return p
			}
		}
		return core.PolicyStatus{}
	}
	eventually(t, "the policy to be applied", func() bool { return policyStatus().Status == core.PolicyApplied })
	// (A later verification pass may already have replaced "turned the firewall on" with "the firewall is on".)
	if ps := policyStatus(); !strings.Contains(ps.Detail, "firewall") || !strings.Contains(ps.Detail, `script "mark"`) {
		t.Fatalf("policy detail should say what was done: %q", ps.Detail)
	}
	// The firewall fact follows without waiting for the next full inventory.
	eventually(t, "the firewall fact", func() bool { f := s.devices()[0].Facts.FirewallEnabled; return f != nil && *f })
	// The script ran once and is not run again by later verification passes.
	before := pc.count(pc.applied, setFirewall)
	eventually(t, "more verification passes", func() bool { return pc.count(pc.applied, setFirewall) >= before+3 })
	if b, _ := os.ReadFile(marker); string(b) != "one\n" {
		t.Fatalf("a policy script must run once per version of its text, marker: %q", b)
	}
	// Changing the script's text runs it again, once.
	s.must("PATCH", "/api/v1/policies/"+pol.ID, map[string]any{"spec": spec("two")}, nil)
	eventually(t, "the changed script", func() bool { b, _ := os.ReadFile(marker); return string(b) == "one\ntwo\n" })
	eventually(t, "the new version to be applied", func() bool { p := policyStatus(); return p.Status == core.PolicyApplied && p.Version == 2 })

	// Running the installer's enrollment again changes nothing: same
	// identity, same record, no token needed.
	again, err := Enroll(ctx, EnrollOptions{ServerURL: s.srv.URL, StateDir: dir, plat: pc})
	if err != nil || !again.Kept || again.State.InstallID != st.InstallID || again.State.Secret != st.Secret {
		t.Fatalf("enrolling an enrolled computer must keep its state: %+v %v", again, err)
	}
	if _, err := Enroll(ctx, EnrollOptions{ServerURL: "https://other.example.test", Token: "x", StateDir: dir, plat: pc}); err == nil || !strings.Contains(err.Error(), "uninstall") {
		t.Fatalf("pointing an enrolled computer at another server must be refused, got %v", err)
	}
	if n := len(s.devices()); n != 1 {
		t.Fatalf("still one device expected, got %d", n)
	}

	// Removing the policy undoes what is safe to undo.
	s.must("DELETE", "/api/v1/policies/"+pol.ID, nil, nil)
	eventually(t, "the setting to be reverted", func() bool { return pc.count(pc.reverted, setFirewall) == 1 })
	eventually(t, "the policy to leave the agent's state", func() bool {
		var ps policyStore
		return readJSONFile(filepath.Join(dir, policyFile), &ps) == nil && len(ps.Policies) == 0 && len(ps.Memory) == 0 && len(ps.Scripts) == 0
	})
	if b, _ := os.ReadFile(marker); string(b) != "one\ntwo\n" {
		t.Fatalf("removing a policy must not run its script again: %q", b)
	}

	// Unenroll: the result is delivered, then everything the agent kept goes.
	un := s.command(st.DeviceID, core.CmdUnenroll, nil)
	if err := ag.wait(t); !errors.Is(err, ErrUnenrolled) {
		t.Fatalf("Run after unenroll: %v", err)
	}
	select {
	case <-unenrollHook:
	default:
		t.Fatal("the service removal hook was not called")
	}
	if cmd := s.finished(un.ID); cmd.Status != core.CmdSucceeded {
		t.Fatalf("unenroll command: %+v", cmd)
	}
	if d := s.devices()[0]; d.Status != core.DeviceUnenrolled {
		t.Fatalf("device status after unenroll: %s", d.Status)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("unenroll must leave no state behind, found %v", left)
	}
	if _, err := New(Options{StateDir: dir}); !errors.Is(err, errNoState) {
		t.Fatalf("an unenrolled agent must not start: %v", err)
	}
}

// TestServerRemovesDevice: when the server no longer knows the computer the
// agent stops working, keeps its identity, and comes back as the same install
// when the installer runs again.
func TestServerRemovesDevice(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	dir := t.TempDir()
	pc := newFakeComputer()
	ctx := context.Background()
	res, err := Enroll(ctx, EnrollOptions{ServerURL: s.srv.URL, Token: s.enrollmentToken(), StateDir: dir, plat: pc})
	if err != nil {
		t.Fatal(err)
	}
	st := res.State
	var pol core.Policy
	s.must("POST", "/api/v1/policies", map[string]any{"name": "Firewall", "group_ids": []string{"all"},
		"spec": map[string]any{"firewall": map[string]any{"enabled": true}}}, &pol)
	ag := startAgent(t, dir, pc, nil)
	eventually(t, "the policy", func() bool { return pc.count(pc.applied, setFirewall) > 0 })

	s.must("DELETE", "/api/v1/devices/"+st.DeviceID, nil, nil)
	if err := ag.wait(t); !errors.Is(err, ErrUnenrolled) {
		t.Fatalf("Run after the device was deleted: %v", err)
	}
	kept, err := loadState(dir)
	if err != nil || !kept.Unenrolled || kept.InstallID != st.InstallID || kept.Secret != st.Secret || kept.Enrolled() {
		t.Fatalf("the agent must keep its identity and mark itself unenrolled: %+v %v", kept, err)
	}
	if pc.count(pc.reverted, setFirewall) != 1 {
		t.Fatal("settings must be reverted when the server drops the computer")
	}
	// It does not start again, and as a service it idles instead of exiting.
	if a, err := New(Options{StateDir: dir, plat: pc, t: fastTimings()}); err != nil || !errors.Is(a.Run(ctx), ErrUnenrolled) {
		t.Fatalf("an unenrolled agent must refuse to run: %v", err)
	}
	old := dormantCheck
	dormantCheck = 20 * time.Millisecond
	defer func() { dormantCheck = old }()
	sctx, cancel := context.WithCancel(ctx)
	idle := make(chan error, 1)
	go func() {
		idle <- runLoop(sctx, Options{StateDir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), plat: pc, t: fastTimings()}, true)
	}()
	select {
	case err := <-idle:
		t.Fatalf("a service that is not enrolled must stay idle, but it exited: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if _, err := Enroll(ctx, EnrollOptions{ServerURL: s.srv.URL, StateDir: dir, plat: pc}); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("enrolling again needs a token: %v", err)
	}

	// The installer runs again with a token: same install id, new secret,
	// and the idle service picks the enrollment up by itself.
	back, err := Enroll(ctx, EnrollOptions{ServerURL: s.srv.URL, Token: s.enrollmentToken(), StateDir: dir, plat: pc})
	if err != nil || back.Kept || back.NewRecord || back.State.InstallID != st.InstallID || back.State.Secret == st.Secret || !back.State.Enrolled() {
		t.Fatalf("enrolling again: %+v %v", back, err)
	}
	eventually(t, "the idle service to resume", func() bool {
		for _, d := range s.devices() {
			if d.ID == back.State.DeviceID && d.Facts.Hostname == "forest-test-host" {
				return true
			}
		}
		return false
	})
	cancel()
	if err := <-idle; err != nil {
		t.Fatalf("stopping the service: %v", err)
	}
	enrolled := 0
	for _, d := range s.devices() {
		if d.Status == core.DeviceEnrolled {
			enrolled++
		}
	}
	if enrolled != 1 {
		t.Fatalf("one enrolled device expected, got %d", enrolled)
	}
}

// TestEnrollWithLostOrStaleSecret: an install id whose secret the server does
// not accept is never retried in a loop. The computer enrolls once more under
// a new id and the old record stays for an administrator to deal with.
func TestEnrollWithLostOrStaleSecret(t *testing.T) {
	s := newServer(t)
	dir := t.TempDir()
	pc := newFakeComputer()
	ctx := context.Background()
	res, err := Enroll(ctx, EnrollOptions{ServerURL: s.srv.URL, Token: s.enrollmentToken(), StateDir: dir, plat: pc})
	if err != nil {
		t.Fatal(err)
	}
	// The state is restored from an old backup: right id, stale secret.
	stale := *res.State
	stale.Secret = "stale-secret-from-a-backup"
	if err := saveState(dir, &stale); err != nil {
		t.Fatal(err)
	}
	var said []string
	say := func(f string, a ...any) { said = append(said, f) }
	fresh, err := Enroll(ctx, EnrollOptions{ServerURL: s.srv.URL, Token: s.enrollmentToken(), StateDir: dir, plat: pc, Say: say})
	if err != nil || !fresh.NewRecord || fresh.State.InstallID == stale.InstallID || fresh.State.DeviceID == stale.DeviceID {
		t.Fatalf("enrolling with a stale secret: %+v %v", fresh, err)
	}
	if len(said) != 1 || !strings.Contains(said[0], "old record stays") {
		t.Fatalf("one clear line expected, got %q", said)
	}
	if n := len(s.devices()); n != 2 {
		t.Fatalf("the old record must stay next to the new one, got %d devices", n)
	}
	if err := newClient(s.srv.URL, fresh.State.InstallID, fresh.State.Secret).status(ctx); err != nil {
		t.Fatalf("the new enrollment must work: %v", err)
	}
	// The original agent, still holding the real secret, was not disturbed.
	if err := newClient(s.srv.URL, res.State.InstallID, res.State.Secret).status(ctx); err != nil {
		t.Fatalf("the first enrollment must still be valid: %v", err)
	}

	// A server that cannot be reached is no reason to throw an enrollment away.
	s.srv.CloseClientConnections()
	down := httptest.NewServer(http.NotFoundHandler())
	addr := down.URL
	down.Close()
	off := *fresh.State
	off.ServerURL = addr
	if err := saveState(dir, &off); err != nil {
		t.Fatal(err)
	}
	kept, err := Enroll(ctx, EnrollOptions{ServerURL: addr, Token: "unused", StateDir: dir, plat: pc})
	if err != nil || !kept.Kept || kept.State.Secret != off.Secret {
		t.Fatalf("an unreachable server must not cost the enrollment: %+v %v", kept, err)
	}
}

// TestUninstallTellsTheServer covers `forest-agent uninstall` on a state
// directory of its own: settings reverted, server told, nothing left.
func TestUninstallTellsTheServer(t *testing.T) {
	s := newServer(t)
	dir := filepath.Join(t.TempDir(), "state")
	var out, errOut bytes.Buffer
	t.Setenv("FOREST_TOKEN", s.enrollmentToken())
	if code := Main([]string{"enroll", "--url", s.srv.URL, "--state-dir", dir}, &out, &errOut); code != 0 {
		t.Fatalf("enroll: %d %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Enrolled with "+s.srv.URL) {
		t.Fatalf("enroll output: %q", out.String())
	}
	out.Reset()
	if code := Main([]string{"status", "--state-dir", dir}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "Server says:  enrolled") {
		t.Fatalf("status: %d %q %q", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := Main([]string{"uninstall", "--state-dir", dir}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "was removed") {
		t.Fatalf("uninstall: %d %q %q", code, out.String(), errOut.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("uninstall must remove the state directory: %v", err)
	}
	if d := s.devices(); len(d) != 1 || d[0].Status != core.DeviceUnenrolled {
		t.Fatalf("the server must know the agent left: %+v", d)
	}
	out.Reset()
	errOut.Reset()
	if code := Main([]string{"run", "--state-dir", dir}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "not enrolled") {
		t.Fatalf("run without enrollment: %d %q", code, errOut.String())
	}
	if code := Main([]string{"frobnicate"}, &out, &errOut); code != 2 {
		t.Fatalf("unknown command: %d", code)
	}
}

// TestInstallScripts checks what the server hands to `curl | sh`.
func TestInstallScripts(t *testing.T) {
	s := newServer(t)
	get := func(path string) (int, string, http.Header) {
		resp, err := http.Get(s.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}
	code, sh, _ := get("/agent/install.sh")
	if code != 200 || !strings.HasPrefix(sh, "#!/bin/sh\n") || !strings.Contains(sh, "SERVER='"+s.srv.URL+"'") || strings.Contains(sh, "__SERVER") {
		t.Fatalf("install.sh: %d\n%s", code, sh)
	}
	if !strings.HasSuffix(strings.TrimSpace(sh), `main "$@"`) {
		t.Fatal("install.sh must do all its work in a function called on the last line, so a cut-off download runs nothing")
	}
	code, ps, _ := get("/agent/install.ps1")
	if code != 200 || !strings.Contains(ps, "$server = '"+s.srv.URL+"'") || strings.Contains(ps, "__SERVER") || !strings.HasSuffix(strings.TrimSpace(ps), "Install-ForestAgent") {
		t.Fatalf("install.ps1: %d\n%s", code, ps)
	}

	// The commands the console shows are the ones the scripts document.
	var info struct{ Methods []app.EnrollmentMethod }
	tok := s.enrollmentToken()
	s.must("GET", "/api/v1/enroll/"+tok, nil, &info)
	want := map[string]string{
		"agent-linux":   "curl -fsSL " + s.srv.URL + "/agent/install.sh | sudo sh -s -- " + tok,
		"agent-macos":   "curl -fsSL " + s.srv.URL + "/agent/install.sh | sudo sh -s -- " + tok,
		"agent-windows": "$env:FOREST_TOKEN='" + tok + "'; irm " + s.srv.URL + "/agent/install.ps1 | iex",
	}
	for _, m := range info.Methods {
		found := false
		for _, b := range m.Blocks {
			found = found || (b.Kind == app.BlockCopy && b.Value == want[m.ID])
		}
		if !found {
			t.Fatalf("enrollment method %s does not show %q: %+v", m.ID, want[m.ID], m.Blocks)
		}
	}
	if !strings.Contains(sh, strings.Replace(want["agent-linux"], tok, "<token>", 1)) || !strings.Contains(ps, strings.Replace(want["agent-windows"], tok, "<token>", 1)) {
		t.Fatal("the usage line inside each script must match the command the console shows")
	}

	// Downloads and their checksums.
	if code, body, _ := get("/agent/v1/download/linux/amd64"); code != 404 || !strings.Contains(body, "no agent build") {
		t.Fatalf("a build the server does not have: %d %s", code, body)
	}
	if code, _, _ := get("/agent/v1/download/linux/amd64/sha256"); code != 404 {
		t.Fatalf("checksum of a missing build: %d", code)
	}
	if code, _, _ := get("/agent/v1/download/..%2f..%2fforest.db/amd64"); code != 404 {
		t.Fatalf("path tricks must not work: %d", code)
	}
	build := []byte("not really a program\n")
	agents := filepath.Join(s.dir, "agents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, "forest-agent-linux-amd64"), build, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(build)
	if code, body, _ := get("/agent/v1/download/linux/amd64"); code != 200 || body != string(build) {
		t.Fatalf("download: %d", code)
	}
	if code, body, _ := get("/agent/v1/download/linux/amd64/sha256"); code != 200 || body != hex.EncodeToString(sum[:])+"  forest-agent-linux-amd64\n" {
		t.Fatalf("checksum: %d %q", code, body)
	}

	// The guide reports what is really there.
	var guides struct{ Items []app.Guide }
	s.must("GET", "/api/v1/setup/guides", nil, &guides)
	var guide *app.Guide
	for i := range guides.Items {
		if guides.Items[i].ID == agent.ID {
			guide = &guides.Items[i]
		}
	}
	if guide == nil || len(guide.Steps) != 4 {
		t.Fatalf("agent guide: %+v", guide)
	}
	text, _ := json.Marshal(guide)
	for _, wantText := range []string{"Missing: Linux, ARM64", strings.Replace(want["agent-linux"], tok, "TOKEN", 1), "none yet"} {
		if !strings.Contains(string(text), wantText) {
			t.Fatalf("the guide should contain %q:\n%s", wantText, text)
		}
	}
	if guide.Steps[2].ID != "install" || guide.Steps[2].State != app.StepCurrent {
		t.Fatalf("with builds present and nothing enrolled, installing is the current step: %+v", guide.Steps[2])
	}

	if runtime.GOOS == "windows" {
		return
	}
	// The shell script is valid, and refuses plainly when it cannot work.
	script := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(script, []byte(sh), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("install.sh does not parse: %v\n%s", err, out)
	}
	if os.Geteuid() != 0 {
		out, err := exec.Command("sh", script, "some-token").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "needs root") {
			t.Fatalf("install.sh as a normal user must stop and say why: %v\n%s", err, out)
		}
	}
}

// TestInstallScriptDownloadsAndVerifies runs the real install.sh up to the
// point where it would install: a stand-in `id` makes it believe it is root
// and the "agent" it downloads is a script that records how it was called.
func TestInstallScriptDownloadsAndVerifies(t *testing.T) {
	skipWithoutShell(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	s := newServer(t)
	agents := filepath.Join(s.dir, "agents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	record := filepath.Join(work, "called")
	standIn := "#!/bin/sh\n[ \"$1\" = version ] && exit 0\necho \"$* token=$FOREST_TOKEN\" > '" + record + "'\n"
	goos := map[string]string{"darwin": "darwin", "linux": "linux"}[runtime.GOOS]
	if goos == "" {
		t.Skip("install.sh supports Linux and macOS")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if err := os.WriteFile(filepath.Join(agents, "forest-agent-"+goos+"-"+arch), []byte(standIn), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fakeBin := filepath.Join(work, "bin")
	_ = os.MkdirAll(fakeBin, 0o755)
	if err := os.WriteFile(filepath.Join(fakeBin, "id"), []byte("#!/bin/sh\necho 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(s.srv.URL + "/agent/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	run := func() (string, error) {
		cmd := exec.Command("sh", "-s", "--", "tok-123")
		cmd.Stdin = bytes.NewReader(sh)
		cmd.Env = append(os.Environ(), "PATH="+fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"), "TMPDIR="+work)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run()
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	called, _ := os.ReadFile(record)
	if strings.TrimSpace(string(called)) != "install --url "+s.srv.URL+" token=tok-123" {
		t.Fatalf("the agent was called with %q\n%s", called, out)
	}
	if left, _ := filepath.Glob(filepath.Join(work, "forest-agent.*")); len(left) != 0 {
		t.Fatalf("install.sh must clean up its downloads: %v", left)
	}

	// A download that does not match its checksum is refused. The server
	// caches checksums by size and time, so keep both and change the bytes.
	_ = os.Remove(record)
	for _, arch := range []string{"amd64", "arm64"} {
		p := filepath.Join(agents, "forest-agent-"+goos+"-"+arch)
		info, _ := os.Stat(p)
		damaged := strings.Replace(standIn, "exit 0", "exit 1", 1)
		if err := os.WriteFile(p, []byte(damaged), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, info.ModTime(), info.ModTime())
	}
	out, err = run()
	if err == nil || !strings.Contains(out, "download is damaged") {
		t.Fatalf("a damaged download must be refused: %v\n%s", err, out)
	}
	if _, err := os.Stat(record); err == nil {
		t.Fatal("a damaged download must not be run")
	}
}
