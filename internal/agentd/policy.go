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

func scriptKey(policyID string, index int, s core.PolicyScript) string {
	name := s.Name
	if name == "" {
		name = fmt.Sprintf("#%d", index+1)
	}
	return policyID + "/" + name
}

func scriptForPlatform(s core.PolicyScript, p core.Platform) bool {
	return len(s.Platforms) == 0 || slices.Contains(s.Platforms, p)
}

// scriptDue reports whether a policy script has to run now: its content
// changed (or it never ran), its interval has passed, or its last run failed
// and it has attempts left.
func scriptDue(s core.PolicyScript, rec *scriptRecord, now time.Time) bool {
	if rec == nil || rec.Hash != scriptHash(s) {
		return true
	}
	if !rec.OK && rec.Attempts < scriptMaxAttempts && now.Sub(rec.RanAt) >= scriptRetryAfter {
		return true
	}
	return s.IntervalMinutes > 0 && now.Sub(rec.RanAt) >= time.Duration(s.IntervalMinutes)*time.Minute
}

// anyScriptDue reports whether some script of the stored policies has to run.
func (ps *policyStore) anyScriptDue(p core.Platform, now time.Time) bool {
	for _, pol := range ps.Policies {
		if !slices.Contains(pol.Settings, setScripts) {
			continue
		}
		for i, s := range pol.Spec.Scripts {
			if scriptForPlatform(s, p) && scriptDue(s, ps.Scripts[scriptKey(pol.ID, i, s)], now) {
				return true
			}
		}
	}
	return false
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
		return // stopping: do not record half a pass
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
	// Settings no policy asks for any more are put back.
	for key, mem := range ps.Memory {
		if _, wanted := owner[key]; !wanted {
			a.log.Info("policy setting removed; undoing what is safe to undo", "setting", key)
			a.plat.Revert(ctx, key, mem)
			delete(ps.Memory, key)
			settingsChanged = true
		}
	}
	type outcome struct {
		detail string
		ok     bool
	}
	results := map[string]outcome{}
	for _, key := range handled {
		i, wanted := owner[key]
		if !wanted {
			continue
		}
		mem := ps.Memory[key]
		if mem == nil {
			mem = memory{}
		}
		detail, ok := a.applySetting(ctx, key, &ps.Policies[i].Spec, mem)
		if len(mem) > 0 {
			ps.Memory[key] = mem
		} else {
			delete(ps.Memory, key)
		}
		results[key] = outcome{detail, ok}
		settingsChanged = true
	}

	liveScripts := map[string]bool{}
	for i, p := range ps.Policies {
		ok := true
		var parts []string
		for _, key := range p.Settings {
			switch {
			case key == setScripts:
				for n, s := range p.Spec.Scripts {
					if !scriptForPlatform(s, a.plat.OS()) {
						continue
					}
					k := scriptKey(p.ID, n, s)
					liveScripts[k] = true
					rec := ps.Scripts[k]
					if scriptDue(s, rec, now) && ctx.Err() == nil {
						next := a.runPolicyScript(ctx, p, s)
						if !next.OK {
							next.Attempts = 1
							if rec != nil && rec.Hash == next.Hash && !rec.OK {
								next.Attempts = rec.Attempts + 1
							}
							if next.Attempts >= scriptMaxAttempts && s.IntervalMinutes == 0 {
								next.Detail += fmt.Sprintf(" (failed %d times; it runs again when its text changes)", next.Attempts)
							}
						}
						rec = next
						ps.Scripts[k] = rec
					}
					if rec == nil {
						continue
					}
					ok = ok && rec.OK
					parts = append(parts, rec.Detail)
				}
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
	for k := range ps.Scripts {
		if !liveScripts[k] {
			delete(ps.Scripts, k)
		}
	}
	return reports, settingsChanged
}

func quote(s string) string { return `"` + s + `"` }

// applySetting calls the platform and keeps a surprise there from stopping the pass.
func (a *Agent) applySetting(ctx context.Context, key string, spec *core.PolicySpec, mem memory) (detail string, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			a.log.Error("policy setting failed unexpectedly", "setting", key, "panic", r)
			detail, ok = fmt.Sprintf("the agent hit an internal error: %v", r), false
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return a.plat.Apply(ctx, key, spec, mem)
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
// is safe, and forgets the policies. The caller holds a.work.
func (a *Agent) removePolicies(ctx context.Context) {
	ps := a.pol
	for key, mem := range ps.Memory {
		func() {
			defer func() { _ = recover() }()
			a.plat.Revert(ctx, key, mem)
		}()
	}
	ps.Policies, ps.Hash = nil, ""
	ps.Scripts, ps.Memory, ps.Reports = map[string]*scriptRecord{}, map[string]memory{}, map[string]wire.PolicyReport{}
	_ = ps.save()
	a.mu.Lock()
	a.policyHash = ""
	a.mu.Unlock()
}
