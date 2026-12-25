package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/core"
)

// policyScriptTimeout bounds a script that runs as part of a policy.
const policyScriptTimeout = 10 * time.Minute

// scriptRecord remembers the last run of one policy script.
type scriptRecord struct {
	Hash   string    `json:"hash"` // of interpreter and content
	RanAt  time.Time `json:"ran_at"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail"`
	// Attempts counts runs of this version of the script that failed in a row.
	Attempts int `json:"attempts,omitempty"`
}

// A script that fails is tried again, a limited number of times: the cause
// is often temporary (no network yet, a package lock), but a script that
// keeps failing must not run forever.
const scriptMaxAttempts = 3

var scriptRetryAfter = time.Hour

// policyStore is the agent's memory of the policies it keeps in place. It is
// saved to disk so policies stay enforced while the server is unreachable and
// across restarts.
type policyStore struct {
	Hash     string                       `json:"hash"`
	Policies []wire.Policy                `json:"policies"`
	Scripts  map[string]*scriptRecord     `json:"scripts,omitempty"`
	Memory   map[string]memory            `json:"memory,omitempty"`
	Reports  map[string]wire.PolicyReport `json:"reports,omitempty"`

	path       string
	verifiedAt time.Time
}

func loadPolicyStore(path string) *policyStore {
	ps := &policyStore{path: path}
	_ = readJSONFile(path, ps) // a missing or damaged file means "nothing yet": the server sends the set again
	ps.path = path
	if ps.Scripts == nil {
		ps.Scripts = map[string]*scriptRecord{}
	}
	if ps.Memory == nil {
		ps.Memory = map[string]memory{}
	}
	if ps.Reports == nil {
		ps.Reports = map[string]wire.PolicyReport{}
	}
	return ps
}

func (ps *policyStore) save() error { return writeJSONFile(ps.path, ps) }

func scriptHash(s core.PolicyScript) string {
	h := sha256.Sum256([]byte(s.Interpreter + "\x00" + s.Run))
	return hex.EncodeToString(h[:])
}

// scriptKeys names the scripts of one policy for the run records: the
// policy and the script's name, or its position when it has none. Two scripts
// that share a name get different keys, so neither wipes the other's record.
func scriptKeys(policyID string, scripts []core.PolicyScript) []string {
	used := map[string]bool{}
	keys := make([]string, len(scripts))
	for i, s := range scripts {
		name := s.Name
		if name == "" {
			name = fmt.Sprintf("#%d", i+1)
		}
		key := name
		for n := 2; used[key]; n++ {
			key = fmt.Sprintf("%s (%d)", name, n)
		}
		used[key] = true
		keys[i] = policyID + "/" + key
	}
	return keys
}

func scriptForPlatform(s core.PolicyScript, p core.Platform) bool {
	return len(s.Platforms) == 0 || slices.Contains(s.Platforms, p)
}

// scriptDue reports whether a policy script has to run now.
//
// A script runs when its text or interpreter changed, or it never ran. A
// script with an interval runs again every interval, whether its last run
// failed or not: that is what the administrator asked for, and a script that
// checks something is expected to fail until the thing is fixed. A script
// that failed is also tried again after scriptRetryAfter, at most
// scriptMaxAttempts times in a row; after that a script without an interval
// waits for its text to change.
func scriptDue(s core.PolicyScript, rec *scriptRecord, now time.Time) bool {
	if rec == nil || rec.Hash != scriptHash(s) {
		return true
	}
	since := now.Sub(rec.RanAt)
	if s.IntervalMinutes > 0 && since >= time.Duration(s.IntervalMinutes)*time.Minute {
		return true
	}
	return !rec.OK && rec.Attempts < scriptMaxAttempts && since >= scriptRetryAfter
}

// anyScriptDue reports whether some script of the stored policies has to run.
func (ps *policyStore) anyScriptDue(p core.Platform, now time.Time) bool {
	for _, pol := range ps.Policies {
		if !slices.Contains(pol.Settings, setScripts) {
			continue
		}
		keys := scriptKeys(pol.ID, pol.Spec.Scripts)
		for i, s := range pol.Spec.Scripts {
			if scriptForPlatform(s, p) && scriptDue(s, ps.Scripts[keys[i]], now) {
				return true
			}
		}
	}
	return false
}

// rollbackFor is the memory of one setting, wired to the policy file: a note
// is on disk before the platform makes the change the note describes.
func (ps *policyStore) rollbackFor(key string) *rollback {
	mem := ps.Memory[key]
	if mem == nil {
		mem = memory{}
	}
	return &rollback{mem: mem, save: func() error {
		if len(mem) > 0 {
			ps.Memory[key] = mem
		} else {
			delete(ps.Memory, key)
		}
		return ps.save()
	}}
}

// revertSetting puts one setting back. The memory of whatever could not be
// put back stays in the policy file, and the error says what that is.
func (a *Agent) revertSetting(ctx context.Context, ps *policyStore, key string) (err error) {
	rb := ps.rollbackFor(key)
	defer func() {
		if r := recover(); r != nil {
			a.log.Error("undoing a policy setting failed unexpectedly", "setting", key, "panic", r)
			err = fmt.Errorf("the agent hit an internal error: %v", r)
		}
		if len(rb.mem) == 0 {
			delete(ps.Memory, key)
		}
		if serr := ps.save(); serr != nil && err == nil && len(rb.mem) > 0 {
			err = serr
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := a.plat.Revert(ctx, key, rb); err != nil {
		return err
	}
	if len(rb.mem) > 0 {
		return fmt.Errorf("not everything could be put back")
	}
	return nil
}

// applyPolicies brings the computer in line with the desired policies and
// reports the outcome per policy. With a new set from the server every policy
// is reported; on a periodic pass only outcomes that changed are.
func (a *Agent) applyPolicies(ctx context.Context, newSet *[]wire.Policy, hash string) {
	a.work.Lock()
	defer a.work.Unlock()
	ps := a.pol
	now := time.Now()
	if newSet != nil {
		ps.Policies = make([]wire.Policy, 0, len(*newSet))
		for _, p := range *newSet {
			p.Spec = trimSpec(p.Spec)
			ps.Policies = append(ps.Policies, p)
		}
		sort.SliceStable(ps.Policies, func(i, j int) bool { return ps.Policies[i].Priority > ps.Policies[j].Priority })
		ps.Hash = hash
	} else if !ps.verifiedAt.IsZero() && now.Sub(ps.verifiedAt) < a.o.t.verifyEvery && !ps.anyScriptDue(a.plat.OS(), now) {
		return
	}
	if len(ps.Policies) == 0 && len(ps.Memory) == 0 && len(ps.Reports) == 0 && newSet == nil {
		ps.verifiedAt = now
		return
	}
	reports, settingsChanged := a.enforce(ctx, ps, now)
	if ctx.Err() != nil {
		// Stopping in the middle of a pass. What was changed and which
		// scripts ran is already on disk; the outcome is not reported, so the
		// next start does the pass again.
		if err := ps.save(); err != nil {
			a.log.Error("cannot save the policy state", "err", err)
		}
		return
	}
	ps.verifiedAt = now
	var send []wire.PolicyReport
	for _, r := range reports {
		if prev, ok := ps.Reports[r.ID]; newSet != nil || !ok || prev != r {
			send = append(send, r)
		}
	}
	ps.Reports = map[string]wire.PolicyReport{}
	for _, r := range reports {
		ps.Reports[r.ID] = r
	}
	if err := ps.save(); err != nil {
		a.log.Error("cannot save the policy state", "err", err)
	}
	for _, r := range send {
		a.log.Info("policy checked", "policy", r.ID, "version", r.Version, "ok", r.OK, "detail", r.Detail)
	}
	a.queuePolicyReports(send)
	if settingsChanged {
		a.signal(a.invNow) // the inventory should show the new state soon
	}
}

// enforce is one pass over the stored policies. It returns one report per
// policy and whether any system setting was looked at or changed.
func (a *Agent) enforce(ctx context.Context, ps *policyStore, now time.Time) (reports []wire.PolicyReport, settingsChanged bool) {
	handled := a.plat.Settings()
	// Which policy decides each setting: the highest priority one that sets it.
	owner := map[string]int{}
	for i, p := range ps.Policies {
		for _, key := range p.Settings {
			if _, taken := owner[key]; !taken && slices.Contains(handled, key) && specHas(&p.Spec, key) {
				owner[key] = i
			}
		}
	}
	// Settings no policy asks for any more are put back. What cannot be put
	// back now is kept and tried again on every later pass.
	var unwanted []string
	for key := range ps.Memory {
		if _, wanted := owner[key]; !wanted {
			unwanted = append(unwanted, key)
		}
	}
	sort.Strings(unwanted)
	for _, key := range unwanted {
		a.log.Info("policy setting removed; undoing what is safe to undo", "setting", key)
		if err := a.revertSetting(ctx, ps, key); err != nil {
			a.log.Error("could not put a setting back; it will be tried again", "setting", key, "err", err, "kept", describeMemory(ps.Memory[key]))
		}
		settingsChanged = true
	}
	type outcome struct {
		detail string
		ok     bool
	}
	results := map[string]outcome{}
	for _, key := range handled {
		i, wanted := owner[key]
		if !wanted || ctx.Err() != nil {
			continue
		}
		rb := ps.rollbackFor(key)
		detail, ok := a.applySetting(ctx, key, &ps.Policies[i].Spec, rb)
		if err := rb.save(); err != nil {
			a.log.Error("cannot save the policy state", "err", err)
		}
		results[key] = outcome{detail, ok}
		settingsChanged = true
	}

	liveScripts := map[string]bool{}
	for i, p := range ps.Policies {
		ok := true
		var parts []string
		keys := scriptKeys(p.ID, p.Spec.Scripts)
		for _, key := range p.Settings {
			switch {
			case key == setScripts:
				for n, s := range p.Spec.Scripts {
					if !scriptForPlatform(s, a.plat.OS()) {
						continue
					}
					k := keys[n]
					liveScripts[k] = true
					rec := ps.Scripts[k]
					if scriptDue(s, rec, now) && ctx.Err() == nil {
						next := a.runPolicyScript(ctx, p, s)
						if ctx.Err() != nil {
							break // cut short by the agent stopping: not a run to remember
						}
						if !next.OK {
							next.Attempts = 1
							if rec != nil && rec.Hash == next.Hash && !rec.OK {
								next.Attempts = rec.Attempts + 1
							}
							switch {
							case s.IntervalMinutes > 0:
								next.Detail += fmt.Sprintf(" (it runs again every %d minutes)", s.IntervalMinutes)
							case next.Attempts >= scriptMaxAttempts:
								next.Detail += fmt.Sprintf(" (failed %d times; it runs again when its text changes)", next.Attempts)
							}
						}
						rec = next
						ps.Scripts[k] = rec
						// A script that ran is on record before the next one starts.
						if err := ps.save(); err != nil {
							a.log.Error("cannot save the policy state", "err", err)
						}
					}
					if rec == nil {
						continue
					}
					ok = ok && rec.OK
					parts = append(parts, rec.Detail)
				}
			case key == setApps:
				if !specHas(&p.Spec, key) {
					continue
				}
				d, good := a.appsPolicyReport(&p.Spec)
				ok = ok && good
				parts = append(parts, "apps: "+d)
			case !slices.Contains(handled, key):
				ok = false
				parts = append(parts, key+": this version of the agent cannot handle this setting")
			case !specHas(&p.Spec, key):
			case owner[key] != i:
				parts = append(parts, key+": decided by the higher-priority policy "+quote(ps.Policies[owner[key]].Name))
			default:
				r := results[key]
				ok = ok && r.ok
				parts = append(parts, key+": "+r.detail)
			}
		}
		detail := strings.Join(parts, "; ")
		if detail == "" {
			detail = "nothing in this policy applies to this computer"
		}
		if len(detail) > 1500 {
			detail = detail[:1500] + "..."
		}
		reports = append(reports, wire.PolicyReport{ID: p.ID, Version: p.Version, OK: ok, Detail: detail})
	}
	if ctx.Err() == nil {
		for k := range ps.Scripts {
			if !liveScripts[k] {
				delete(ps.Scripts, k)
			}
		}
	}
	return reports, settingsChanged
}

func quote(s string) string { return `"` + s + `"` }

// applySetting calls the platform and keeps a surprise there from stopping the pass.
func (a *Agent) applySetting(ctx context.Context, key string, spec *core.PolicySpec, rb *rollback) (detail string, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			a.log.Error("policy setting failed unexpectedly", "setting", key, "panic", r)
			detail, ok = fmt.Sprintf("the agent hit an internal error: %v", r), false
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return a.plat.Apply(ctx, key, spec, rb)
}

func (a *Agent) runPolicyScript(ctx context.Context, p wire.Policy, s core.PolicyScript) *scriptRecord {
	name := s.Name
	if name == "" {
		name = "script"
	}
	a.log.Info("running policy script", "policy", p.Name, "script", name)
	r := runScript(ctx, scriptSpec{Source: s.Run, Interpreter: s.Interpreter, TmpDir: filepath.Join(a.dir, "tmp"), Timeout: policyScriptTimeout})
	rec := &scriptRecord{Hash: scriptHash(s), RanAt: time.Now().UTC(), OK: r.Err == "" && r.ExitCode == 0}
	switch {
	case rec.OK:
		rec.Detail = "script " + quote(name) + ": ran"
	case r.Err != "":
		rec.Detail = "script " + quote(name) + ": " + r.Err
	default:
		rec.Detail = fmt.Sprintf("script %s: exited with status %d", quote(name), r.ExitCode)
		if l := lastLine(r.Output, 200); l != "" {
			rec.Detail += ": " + l
		}
	}
	return rec
}

// removePolicies undoes every setting the agent put in place, as far as that
// is safe, and forgets the policies. It returns one line per setting that
// could not be put back; the memory of those stays in the policy file, so a
// later pass, `forest-agent uninstall` or a new enrollment can try again.
// The caller holds a.work.
func (a *Agent) removePolicies(ctx context.Context) (left []string) {
	left = undoSettings(ctx, a, a.pol)
	// Installed apps stay where they are; the agent only stops looking after them.
	a.apps.Apps, a.apps.State, a.apps.Sent = nil, map[string]*appRecord{}, map[string]wire.AppReport{}
	a.saveApps()
	a.mu.Lock()
	a.policyHash = ""
	a.mu.Unlock()
	return left
}

func undoSettings(ctx context.Context, a *Agent, ps *policyStore) (left []string) {
	keys := make([]string, 0, len(ps.Memory))
	for key := range ps.Memory {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := a.revertSetting(ctx, ps, key); err != nil {
			line := fmt.Sprintf("%s: %v (%s)", key, err, describeMemory(ps.Memory[key]))
			a.log.Error("could not put a setting back", "setting", key, "err", err, "kept", describeMemory(ps.Memory[key]))
			left = append(left, line)
		}
	}
	ps.Policies, ps.Hash = nil, ""
	ps.Scripts, ps.Reports = map[string]*scriptRecord{}, map[string]wire.PolicyReport{}
	if err := ps.save(); err != nil {
		a.log.Error("cannot save the policy state", "err", err)
	}
	return left
}

// describeMemory says what the agent still remembers about a setting, in
// words a person can act on.
func describeMemory(mem memory) string {
	if len(mem) == 0 {
		return "nothing left to put back"
	}
	keys := make([]string, 0, len(mem))
	for k := range mem {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+" was "+quote(mem[k]))
	}
	return "before the agent changed it: " + strings.Join(parts, ", ")
}
