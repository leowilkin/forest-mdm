package agentd

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/app"
	"forestmdm/internal/channel/agent"
	"forestmdm/internal/core"
)

// agentCall speaks the agent protocol directly, as an agent with these
// credentials would.
func (s *server) agentCall(method, path, installID, secret string, body, out any) (int, wire.ErrorResponse) {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, s.srv.URL+path, rd)
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if installID != "" {
		req.Header.Set(wire.HeaderInstall, installID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var e wire.ErrorResponse
	if resp.StatusCode != 200 {
		_ = json.Unmarshal(raw, &e)
	} else if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			s.t.Fatalf("%s %s: bad JSON: %v", method, path, err)
		}
	}
	return resp.StatusCode, e
}

func (s *server) checkin(st *State, req wire.CheckinRequest) (int, wire.ErrorResponse, wire.CheckinResponse) {
	s.t.Helper()
	var out wire.CheckinResponse
	code, e := s.agentCall("POST", wire.PathCheckin, st.InstallID, st.Secret, req, &out)
	return code, e, out
}

func (s *server) commandStatus(id string) core.Command {
	s.t.Helper()
	var cmd core.Command
	s.must("GET", "/api/v1/commands/"+id, nil, &cmd)
	return cmd
}

func enrolled(t *testing.T, s *server, pc platform) (string, *State) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	res, err := Enroll(context.Background(), EnrollOptions{ServerURL: s.srv.URL, Token: s.enrollmentToken(), StateDir: dir, plat: pc})
	if err != nil {
		t.Fatal(err)
	}
	return dir, res.State
}

// Findings 2 and 17. Only a link that is positively missing, or a secret that
// positively does not match, is answered with "unenrolled". A server that
// cannot read its database answers 503, and an agent that hears 503 for as
// long as it likes stays enrolled.
func TestStorageFailureIsNeverUnenrolled(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	pc := newFakeComputer()
	dir, st := enrolled(t, s, pc)

	// What does earn the answer, while the database works.
	if code, e := s.agentCall("GET", wire.PathStatus, st.InstallID, "not-the-secret", nil, nil); code != 401 || e.Error != wire.ErrorUnenrolled {
		t.Fatalf("a wrong secret: %d %+v", code, e)
	}
	if code, e := s.agentCall("GET", wire.PathStatus, "0123456789abcdef0123456789abcdef", st.Secret, nil, nil); code != 401 || e.Error != wire.ErrorUnenrolled {
		t.Fatalf("an unknown install id: %d %+v", code, e)
	}
	// A request without credentials says nothing about any enrollment.
	if code, e := s.agentCall("GET", wire.PathStatus, "", "", nil, nil); code == 401 || e.Error == wire.ErrorUnenrolled {
		t.Fatalf("no credentials: %d %+v", code, e)
	}

	ag := startAgent(t, dir, pc, nil)
	eventually(t, "facts", func() bool { return s.devices()[0].Facts.Hostname == "forest-test-host" })

	// The database goes away under the running server.
	if err := s.app.Store.Close(); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() (int, wire.ErrorResponse){
		"status": func() (int, wire.ErrorResponse) {
			return s.agentCall("GET", wire.PathStatus, st.InstallID, st.Secret, nil, nil)
		},
		"leave": func() (int, wire.ErrorResponse) {
			return s.agentCall("POST", wire.PathLeave, st.InstallID, st.Secret, nil, nil)
		},
		"checkin": func() (int, wire.ErrorResponse) { c, e, _ := s.checkin(st, wire.CheckinRequest{}); return c, e },
		"checkin with a report": func() (int, wire.ErrorResponse) {
			c, e, _ := s.checkin(st, wire.CheckinRequest{Results: []wire.CommandResult{{ID: "cmd_example", OK: true}}})
			return c, e
		},
		"enroll": func() (int, wire.ErrorResponse) {
			return s.agentCall("POST", wire.PathEnroll, "", "", wire.EnrollRequest{Token: "any", InstallID: "0123456789abcdef0123456789abcdef", Platform: core.Linux, Hostname: "forest-test-host"}, nil)
		},
	} {
		if code, e := call(); code != 503 || e.Error != wire.ErrorUnavailable {
			t.Errorf("%s with the database gone: %d %+v, want 503 %s", name, code, e, wire.ErrorUnavailable)
		}
	}
	// Far more refusals than it takes to believe "unenrolled" go by.
	time.Sleep(40 * fastTimings().unenrollGap)
	select {
	case err := <-ag.done:
		t.Fatalf("the agent stopped because the server's database was away: %v", err)
	default:
	}
	if now, err := loadState(dir); err != nil || !now.Enrolled() {
		t.Fatalf("the enrollment must survive a server that cannot read its database: %+v %v", now, err)
	}
	if pc.count(pc.reverted, setFirewall) != 0 {
		t.Fatal("nothing may be undone")
	}
}

// Finding 2, the agent's half: a report stays queued until the server has
// answered that it stored it, and sending it again changes nothing.
func TestReportsAreResentUntilAcknowledged(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	pc := newFakeComputer()
	// A network that loses the server's answer to the first two check-ins
	// that carry a result: the server has stored it, the agent cannot know.
	var mu sync.Mutex
	lost, delivered := 0, 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, s.srv.URL+r.URL.Path, bytes.NewReader(body))
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if r.URL.Path == wire.PathCheckin && bytes.Contains(body, []byte(`"results"`)) {
			mu.Lock()
			delivered++
			drop := lost < 2
			if drop {
				lost++
			}
			mu.Unlock()
			if drop {
				w.WriteHeader(502)
				return
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
	}))
	defer proxy.Close()
	dir := filepath.Join(t.TempDir(), "state")
	res, err := Enroll(context.Background(), EnrollOptions{ServerURL: proxy.URL, Token: s.enrollmentToken(), StateDir: dir, plat: pc})
	if err != nil {
		t.Fatal(err)
	}
	startAgent(t, dir, pc, nil)
	marker := filepath.Join(t.TempDir(), "marker")
	cmd := s.finished(s.command(res.State.DeviceID, core.CmdRunScript, map[string]any{"script": "echo ran >> '" + marker + "'; echo done"}).ID)
	first := cmd
	eventually(t, "the result to be delivered a third time", func() bool { mu.Lock(); defer mu.Unlock(); return delivered >= 3 })
	cmd = s.commandStatus(cmd.ID)
	if cmd.Status != core.CmdSucceeded || !bytes.Equal(cmd.Result, first.Result) || cmd.UpdatedAt != first.UpdatedAt {
		t.Fatalf("a result that is sent again must change nothing:\nfirst %+v\n  now %+v", first, cmd)
	}
	if b, _ := os.ReadFile(marker); string(b) != "ran\n" {
		t.Fatalf("the command must run once however often its result is sent: %q", b)
	}

	// Straight at the server: a second, different answer for a finished
	// command is accepted and ignored, and a report for a policy that no
	// longer exists does not hold up the reports sent with it.
	st := res.State
	other := s.command(st.DeviceID, core.CmdMessage, map[string]any{"text": "x"})
	eventually(t, "the message", func() bool { return s.commandStatus(other.ID).Status == core.CmdSucceeded })
	code, e, _ := s.checkin(st, wire.CheckinRequest{ReportsOnly: true,
		Results:  []wire.CommandResult{{ID: other.ID, OK: false, Error: "a late, different answer"}, {ID: "cmd_does_not_exist", OK: true}},
		Policies: []wire.PolicyReport{{ID: "pol_does_not_exist", Version: 1, OK: true}}})
	if code != 200 {
		t.Fatalf("a resend and a report for a deleted policy: %d %+v", code, e)
	}
	if c := s.commandStatus(other.ID); c.Status != core.CmdSucceeded {
		t.Fatalf("a finished command must keep its first result: %+v", c)
	}
}

// Finding 16: a check-in that only reports cannot claim work.
func TestReportsOnlyCheckinClaimsNothing(t *testing.T) {
	s := newServer(t)
	_, st := enrolled(t, s, newFakeComputer())
	s.must("POST", "/api/v1/policies", map[string]any{"name": "Firewall", "group_ids": []string{"all"},
		"spec": map[string]any{"firewall": map[string]any{"enabled": true}}}, nil)
	cmd := s.command(st.DeviceID, core.CmdMessage, map[string]any{"text": "hello"})

	code, e, resp := s.checkin(st, wire.CheckinRequest{ReportsOnly: true, WaitSeconds: 30})
	if code != 200 || len(resp.Commands) != 0 || resp.Policies != nil {
		t.Fatalf("a reports-only check-in was handed work: %d %+v %+v", code, e, resp)
	}
	if c := s.commandStatus(cmd.ID); c.Status != core.CmdQueued {
		t.Fatalf("the command must still be waiting, not %q", c.Status)
	}
	// The next ordinary check-in gets both.
	code, _, resp = s.checkin(st, wire.CheckinRequest{})
	if code != 200 || len(resp.Commands) != 1 || resp.Commands[0].ID != cmd.ID || resp.Policies == nil || len(*resp.Policies) != 1 {
		t.Fatalf("an ordinary check-in: %d %+v", code, resp)
	}
	if c := s.commandStatus(cmd.ID); c.Status != core.CmdSent {
		t.Fatalf("a delivered command is sent, not %q", c.Status)
	}
}

// The agent's last check-in when it stops is such a check-in: a command that
// is waiting at that moment stays queued for the next start.
func TestStoppingAgentClaimsNothing(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	pc := newFakeComputer()
	dir, st := enrolled(t, s, pc)
	// The proxy holds the agent's last check-in back until the test has
	// queued a command for it to (not) pick up.
	arrived, release := make(chan wire.CheckinRequest, 1), make(chan struct{})
	var once sync.Once
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ctx := r.Context()
		if r.URL.Path == wire.PathCheckin {
			var req wire.CheckinRequest
			_ = json.Unmarshal(body, &req)
			if len(req.Results) > 0 {
				held := false
				once.Do(func() { held = true })
				if held {
					arrived <- req
					<-release
					ctx = context.WithoutCancel(ctx)
				}
			}
		}
		req, _ := http.NewRequestWithContext(ctx, r.Method, s.srv.URL+r.URL.Path, bytes.NewReader(body))
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxy.Close()
	st.ServerURL = proxy.URL
	if err := saveState(dir, st); err != nil {
		t.Fatal(err)
	}
	ag := startAgent(t, dir, pc, nil)
	eventually(t, "facts", func() bool { return s.devices()[0].Facts.Hostname == "forest-test-host" })
	// A script is running when the agent is told to stop. Its result is the
	// first report the proxy sees, and it comes with the agent's last check-in.
	slow := s.command(st.DeviceID, core.CmdRunScript, map[string]any{"script": "sleep 30"})
	eventually(t, "the script to be handed over", func() bool { return s.commandStatus(slow.ID).Status == core.CmdSent })
	ag.stop()
	var last wire.CheckinRequest
	select {
	case last = <-arrived:
	case <-time.After(20 * time.Second):
		t.Fatal("the stopping agent did not hand over the result it had")
	}
	waiting := s.command(st.DeviceID, core.CmdMessage, map[string]any{"text": "for the next start"})
	close(release)
	if err := ag.wait(t); err != nil {
		t.Fatalf("stopping: %v", err)
	}
	if !last.ReportsOnly || len(last.Results) != 1 || last.Results[0].ID != slow.ID {
		t.Fatalf("the last check-in must carry the result and ask for nothing: %+v", last)
	}
	if c := s.finished(slow.ID); c.Status != core.CmdFailed || !strings.Contains(c.Error, "stopped") {
		t.Fatalf("the interrupted script: %+v", c)
	}
	if c := s.commandStatus(waiting.ID); c.Status != core.CmdQueued {
		t.Fatalf("a stopping agent claimed a command it cannot carry out: it is %q", c.Status)
	}
}

// Finding 30: the server never claims a command it cannot deliver. One that
// is too large fails on the server with a message; a batch that does not fit
// in one answer is handed out over several.
func TestOversizeCommandsAreNeverClaimed(t *testing.T) {
	s := newServer(t)
	_, st := enrolled(t, s, newFakeComputer())
	script := func(size int) map[string]any {
		return map[string]any{"script": "# " + strings.Repeat("a", size) + "\necho ok\n"}
	}

	huge := s.command(st.DeviceID, core.CmdRunScript, script(wire.MaxCommandBytes+1000))
	small := s.command(st.DeviceID, core.CmdMessage, map[string]any{"text": "hello"})
	code, e, resp := s.checkin(st, wire.CheckinRequest{})
	if code != 200 || len(resp.Commands) != 1 || resp.Commands[0].ID != small.ID {
		t.Fatalf("check-in with an oversize command waiting: %d %+v, %d commands", code, e, len(resp.Commands))
	}
	if c := s.commandStatus(huge.ID); c.Status != core.CmdFailed || !strings.Contains(c.Error, "too large") {
		t.Fatalf("the oversize command must fail on the server with a reason: %q %q", c.Status, c.Error)
	}

	// Three commands of 3 MiB: two fit in an answer, the third waits its turn.
	var ids []string
	for range 3 {
		ids = append(ids, s.command(st.DeviceID, core.CmdRunScript, script(3<<20)).ID)
		time.Sleep(5 * time.Millisecond) // distinct creation times, so the order is known
	}
	_, _, resp = s.checkin(st, wire.CheckinRequest{})
	if len(resp.Commands) != 2 || resp.Commands[0].ID != ids[0] || resp.Commands[1].ID != ids[1] {
		t.Fatalf("the first answer must carry the two oldest commands, got %d", len(resp.Commands))
	}
	b, _ := json.Marshal(resp)
	if len(b) > wire.MaxResponseBytes {
		t.Fatalf("the answer is %d bytes, over the limit of %d", len(b), wire.MaxResponseBytes)
	}
	if c := s.commandStatus(ids[2]); c.Status != core.CmdQueued {
		t.Fatalf("a command that did not fit must not be claimed: %q", c.Status)
	}
	_, _, resp = s.checkin(st, wire.CheckinRequest{})
	if len(resp.Commands) != 1 || resp.Commands[0].ID != ids[2] {
		t.Fatalf("the next answer must carry the third, got %d", len(resp.Commands))
	}
}

// Finding 5: what there is to put back is on disk before the change is made.
func TestRollbackMemoryIsStoredBeforeTheChange(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	pc := newFakeComputer()
	dir, _ := enrolled(t, s, pc)
	var onDisk memory
	checked := false
	pc.onApply = func(key string) {
		var ps policyStore
		_ = readJSONFile(filepath.Join(dir, policyFile), &ps)
		onDisk, checked = ps.Memory[key], true
	}
	s.must("POST", "/api/v1/policies", map[string]any{"name": "Firewall", "group_ids": []string{"all"},
		"spec": map[string]any{"firewall": map[string]any{"enabled": true}}}, nil)
	startAgent(t, dir, pc, nil)
	eventually(t, "the firewall to be turned on", func() bool { pc.mu.Lock(); defer pc.mu.Unlock(); return pc.firewall })
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if !checked || onDisk["enabled_by_agent"] != "1" {
		t.Fatalf("at the moment of the change the state file must already say what to undo, it said: %v", onDisk)
	}
}

// Findings 5 and 6: an undo that fails is remembered, retried, and reported;
// unenrolling with something left over says so instead of claiming a clean exit.
func TestUnenrollReportsPartialCleanup(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	pc := newFakeComputer()
	pc.stuck = map[string]bool{setFirewall: true}
	dir, st := enrolled(t, s, pc)
	var pol core.Policy
	s.must("POST", "/api/v1/policies", map[string]any{"name": "Firewall", "group_ids": []string{"all"},
		"spec": map[string]any{"firewall": map[string]any{"enabled": true}}}, &pol)
	ag := startAgent(t, dir, pc, nil)
	eventually(t, "the policy", func() bool { pc.mu.Lock(); defer pc.mu.Unlock(); return pc.firewall })

	// The policy goes away and the undo fails: the note stays and it is tried again.
	s.must("DELETE", "/api/v1/policies/"+pol.ID, nil, nil)
	eventually(t, "the undo to be retried", func() bool { return pc.count(pc.reverted, setFirewall) >= 3 })
	var ps policyStore
	if err := readJSONFile(filepath.Join(dir, policyFile), &ps); err != nil || ps.Memory[setFirewall]["enabled_by_agent"] != "1" {
		t.Fatalf("what could not be put back must stay remembered: %v %v", ps.Memory, err)
	}

	un := s.command(st.DeviceID, core.CmdUnenroll, nil)
	if err := ag.wait(t); !errors.Is(err, ErrUnenrolled) {
		t.Fatalf("Run after unenroll: %v", err)
	}
	cmd := s.finished(un.ID)
	if all := string(cmd.Result) + cmd.Error; !strings.Contains(all, "could not put back every setting") || !strings.Contains(all, "firewall") {
		t.Fatalf("the result must say what is still set: %s %q", cmd.Result, cmd.Error)
	}
	if _, err := os.Stat(filepath.Join(dir, stateFile)); !os.IsNotExist(err) {
		t.Fatal("the enrollment itself must be gone")
	}
	ps = policyStore{}
	if err := readJSONFile(filepath.Join(dir, policyFile), &ps); err != nil || len(ps.Memory[setFirewall]) == 0 {
		t.Fatalf("the note of what to put back must outlive the enrollment: %v %v", ps.Memory, err)
	}
	// Later the computer lets go: the uninstall command finishes the job.
	pc.mu.Lock()
	pc.stuck = nil
	pc.mu.Unlock()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	if left := retryUndo(context.Background(), Options{StateDir: dir, Log: quiet, plat: pc}); len(left) != 0 {
		t.Fatalf("the retry: %v", left)
	}
	if _, err := os.Stat(filepath.Join(dir, policyFile)); !os.IsNotExist(err) {
		t.Fatal("once everything is back the note is removed")
	}
}

// Finding 17, the agent's half: an agent the server turned away asks again
// now and then, so a fleet that was turned away by mistake comes back by itself.
func TestDormantAgentAsksAgain(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	pc := newFakeComputer()
	dir, st := enrolled(t, s, pc)
	// Turned away by a server that had the wrong database for a while: the
	// agent is marked unenrolled, the server (now right again) knows it.
	st.Unenrolled = true
	if err := saveState(dir, st); err != nil {
		t.Fatal(err)
	}
	oldCheck, oldFirst, oldMax := dormantCheck, dormantAskFirst, dormantAskMax
	dormantCheck, dormantAskFirst, dormantAskMax = 10*time.Millisecond, 40*time.Millisecond, 200*time.Millisecond
	defer func() { dormantCheck, dormantAskFirst, dormantAskMax = oldCheck, oldFirst, oldMax }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	o := Options{StateDir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), plat: pc, t: fastTimings()}
	go func() { done <- runLoop(ctx, o, true) }()
	eventually(t, "the dormant agent to go back to work", func() bool {
		now, err := loadState(dir)
		return err == nil && now.Enrolled() && s.devices()[0].Facts.Hostname == "forest-test-host"
	})

	// A computer the server really removed stays idle, however often it asks.
	s.must("DELETE", "/api/v1/devices/"+st.DeviceID, nil, nil)
	eventually(t, "the agent to be turned away", func() bool { now, err := loadState(dir); return err == nil && now.Unenrolled })
	time.Sleep(600 * time.Millisecond) // several rounds of asking
	select {
	case err := <-done:
		t.Fatalf("the service must stay idle, but it exited: %v", err)
	default:
	}
	if now, err := loadState(dir); err != nil || !now.Unenrolled || now.Secret != st.Secret {
		t.Fatalf("still turned away, identity kept: %+v %v", now, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Finding 27, the part that was a bug: two scripts of one policy that share
// a name each keep their own record, so each runs once and not on every pass.
func TestScriptsWithTheSameName(t *testing.T) {
	skipWithoutShell(t)
	scripts := []core.PolicyScript{{Name: "setup", Run: "a"}, {Name: "setup", Run: "b"}, {Run: "c"}, {Name: "setup", Run: "d"}, {Run: "e"}}
	keys := scriptKeys("pol_1", scripts)
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] || !strings.HasPrefix(k, "pol_1/") {
			t.Fatalf("keys must be distinct: %v", keys)
		}
		seen[k] = true
	}
	if keys[0] != "pol_1/setup" {
		t.Fatalf("the first script of a name keeps the plain key, so existing records still match: %v", keys)
	}

	s := newServer(t)
	pc := newFakeComputer()
	dir, _ := enrolled(t, s, pc)
	one, two := filepath.Join(t.TempDir(), "one"), filepath.Join(t.TempDir(), "two")
	s.must("POST", "/api/v1/policies", map[string]any{"name": "Twins", "group_ids": []string{"all"}, "spec": map[string]any{
		"firewall": map[string]any{"enabled": true},
		"scripts":  []map[string]any{{"name": "setup", "run": "echo x >> '" + one + "'"}, {"name": "setup", "run": "echo x >> '" + two + "'"}}}}, nil)
	startAgent(t, dir, pc, nil)
	eventually(t, "several verification passes", func() bool { return pc.count(pc.applied, setFirewall) >= 5 })
	for _, f := range []string{one, two} {
		if b, _ := os.ReadFile(f); string(b) != "x\n" {
			t.Fatalf("each script must have run exactly once, %s holds %q", filepath.Base(f), b)
		}
	}
}

// The rest of finding 27 is how it is meant to work, pinned down here: a
// script with an interval runs every interval even while it fails, and a
// script without one stops after a few tries.
func TestFailingScriptSchedule(t *testing.T) {
	now := time.Now()
	check := core.PolicyScript{Name: "check", Run: "false", IntervalMinutes: 30}
	failing := &scriptRecord{Hash: scriptHash(check), RanAt: now.Add(-31 * time.Minute), Attempts: scriptMaxAttempts + 5}
	if !scriptDue(check, failing, now) {
		t.Fatal("an interval script keeps its interval while it fails")
	}
	failing.RanAt = now.Add(-5 * time.Minute)
	if scriptDue(check, failing, now) {
		t.Fatal("but it does not run more often than its interval")
	}
	once := core.PolicyScript{Name: "once", Run: "false"}
	rec := &scriptRecord{Hash: scriptHash(once), RanAt: now.Add(-2 * scriptRetryAfter), Attempts: scriptMaxAttempts - 1}
	if !scriptDue(once, rec, now) {
		t.Fatal("a failed script is retried")
	}
	rec.Attempts = scriptMaxAttempts
	if scriptDue(once, rec, now) {
		t.Fatal("until its tries are used up")
	}
}

// Test gap 5: when a script's time is up, what it started is stopped too.
// The proof is a side effect that must never happen.
func TestTimeoutStopsWhatTheScriptStarted(t *testing.T) {
	skipWithoutShell(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "late")
	start := time.Now()
	r := runScript(context.Background(), scriptSpec{TmpDir: filepath.Join(dir, "tmp"), Timeout: 300 * time.Millisecond,
		Source: "(sleep 1; echo late > '" + marker + "') &\n( (sleep 1; echo late > '" + marker + ".2') & )\nsleep 30\n"})
	if r.Err == "" || time.Since(start) > 10*time.Second {
		t.Fatalf("timeout: %+v", r)
	}
	time.Sleep(1500 * time.Millisecond) // well past the moment the children would have written
	for _, f := range []string{marker, marker + ".2"} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("a process the script started outlived the timeout and wrote %s", filepath.Base(f))
		}
	}
}

// Test gap 6: the agent offers exactly these ways to enroll, with exactly
// these commands, and nothing for a platform it does not serve.
func TestEnrollmentMethodsExactly(t *testing.T) {
	s := newServer(t)
	tok := s.enrollmentToken()
	var info struct{ Methods []app.EnrollmentMethod }
	s.must("GET", "/api/v1/enroll/"+tok, nil, &info)
	type method struct {
		Platforms []core.Platform
		Copies    []string
	}
	got := map[string]method{}
	for _, m := range info.Methods {
		if m.Channel != agent.ID {
			continue
		}
		var copies []string
		for _, b := range m.Blocks {
			if b.Kind == app.BlockCopy {
				copies = append(copies, b.Value)
			}
		}
		got[m.ID] = method{m.Platforms, copies}
	}
	curl := "curl -fsSL " + s.srv.URL + "/agent/install.sh | sudo sh -s -- " + tok
	want := map[string]method{
		"agent-linux":   {[]core.Platform{core.Linux}, []string{curl, "wget -qO- " + s.srv.URL + "/agent/install.sh | sudo sh -s -- " + tok}},
		"agent-macos":   {[]core.Platform{core.MacOS}, []string{curl}},
		"agent-windows": {[]core.Platform{core.Windows}, []string{"$env:FOREST_TOKEN='" + tok + "'; irm " + s.srv.URL + "/agent/install.ps1 | iex"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("enrollment methods:\n got %s\nwant %s", jsonOf(got), jsonOf(want))
	}
}

// Finding 24: an empty software list is a fact and clears what the server
// holds; a list that could not be collected changes nothing.
func TestSoftwareEmptyVersusNotCollected(t *testing.T) {
	skipWithoutShell(t)
	s := newServer(t)
	pc := newFakeComputer()
	dir, st := enrolled(t, s, pc)
	startAgent(t, dir, pc, nil)
	total := func() int {
		var sw struct{ Total int }
		s.must("GET", "/api/v1/devices/"+st.DeviceID+"/software", nil, &sw)
		return sw.Total
	}
	eventually(t, "software", func() bool { return total() == 2 })
	refresh := func() {
		if c := s.finished(s.command(st.DeviceID, core.CmdRefresh, nil).ID); c.Status != core.CmdSucceeded {
			t.Fatalf("refresh: %+v", c)
		}
	}
	pc.mu.Lock()
	pc.softwareErr = errors.New("the package database is locked")
	pc.mu.Unlock()
	refresh()
	refresh() // the first one's inventory has certainly been stored by now
	if n := total(); n != 2 {
		t.Fatalf("a list that could not be collected must leave the server's list alone, it has %d", n)
	}
	pc.mu.Lock()
	pc.softwareErr, pc.software = nil, nil
	pc.mu.Unlock()
	refresh()
	eventually(t, "the list to be cleared", func() bool { return total() == 0 })
}

// ---- smaller findings ----

// Finding 28: the log stays bounded even when the old file cannot be moved
// aside, and one enormous record cannot break the bound either.
func TestLogFileBoundHolds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.log")
	// "<log>.1" is a directory with something in it: it cannot be replaced.
	if err := os.MkdirAll(filepath.Join(path+".1", "in-the-way"), 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := openLogFile(path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	line := []byte(strings.Repeat("x", 99) + "\n")
	for range 200 {
		if _, err := l.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := os.Stat(path); st.Size() > 1000 {
		t.Fatalf("the log grew to %d bytes with its rotation blocked", st.Size())
	}
	if n, err := l.Write(bytes.Repeat([]byte("y"), 50000)); err != nil || n != 50000 {
		t.Fatalf("a record longer than the whole log: %d %v", n, err)
	}
	if st, _ := os.Stat(path); st.Size() > 1000 {
		t.Fatalf("one long record made the log %d bytes", st.Size())
	}
}

// A binary property list shares its objects by reference; one long string
// named many times must not decode into many copies.
func TestPlistDecodingIsBounded(t *testing.T) {
	const refs, size = 200, 1 << 20
	out := []byte("bplist00")
	arrayAt := len(out)
	out = append(out, 0xAF, 0x10, refs)
	for range refs {
		out = append(out, 1)
	}
	stringAt := len(out)
	out = append(out, 0x5F, 0x12, 0, 0x10, 0, 0)
	out = append(out, bytes.Repeat([]byte("a"), size)...)
	table := len(out)
	for _, off := range []int{arrayAt, stringAt} {
		out = binary.BigEndian.AppendUint32(out, uint32(off))
	}
	trailer := make([]byte, 32)
	trailer[6], trailer[7] = 4, 1
	binary.BigEndian.PutUint64(trailer[8:], 2)
	binary.BigEndian.PutUint64(trailer[24:], uint64(table))
	out = append(out, trailer...)
	if v, err := parsePlist(out); err == nil {
		t.Fatalf("a 1 MB file that decodes to %d MB must be refused, got %T", refs, v)
	}
}
