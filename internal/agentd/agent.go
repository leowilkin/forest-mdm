package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/core"
)

// ErrUnenrolled is returned by Run when this computer is no longer enrolled:
// the server said so, or an unenroll command was carried out.
var ErrUnenrolled = errors.New("this computer is not enrolled")

// Options configures an Agent.
type Options struct {
	// StateDir holds the enrollment and the policy state.
	StateDir string
	Log      *slog.Logger
	// OnUnenroll removes the system service after an unenroll command. It is
	// called last, because removing the service may end the process. Leave it
	// nil when the agent is not running as a service.
	OnUnenroll func() error

	plat platform
	t    timings
}

// timings are the agent's clocks. Tests shorten them.
type timings struct {
	wait            time.Duration // how long a check-in is held open
	factsEvery      time.Duration // full inventory
	verifyEvery     time.Duration // re-verify policies
	tick            time.Duration // how often to look for due work
	backoffBase     time.Duration
	backoffMax      time.Duration
	unenrollConfirm int           // answers needed before believing "unenrolled"
	unenrollGap     time.Duration // time between those answers
}

func defaultTimings() timings {
	// "Not enrolled" is believed after five answers spread over ten minutes:
	// long enough for a server that is being restored or pointed at the wrong
	// database for a moment to come back, without the agent undoing anything.
	return timings{wait: 45 * time.Second, factsEvery: 4 * time.Hour, verifyEvery: time.Hour, tick: time.Minute,
		backoffBase: 2 * time.Second, backoffMax: 5 * time.Minute, unenrollConfirm: 5, unenrollGap: 150 * time.Second}
}

// Agent is the service loop: it checks in, reports inventory, runs commands
// and keeps policies in place.
type Agent struct {
	o    Options
	log  *slog.Logger
	dir  string
	st   *State
	cl   *client
	plat platform

	mu           sync.Mutex // guards everything below
	out          outbox
	policyHash   string
	seen         map[string]bool
	softwareSent string
	status       Status
	statusSaved  time.Time
	leaving      bool
	final        error

	statusMu sync.Mutex // held while status.json is written or the state is deleted

	work sync.Mutex // one command or policy run at a time; guards pol and apps
	pol  *policyStore
	apps *appStore

	jobs         chan job
	flush        chan struct{}
	invNow       chan struct{}
	verifyQueued atomic.Bool
	invMu        sync.Mutex
	cancel       context.CancelFunc
}

type job struct {
	cmd      *wire.Command
	policies *[]wire.Policy // a new desired set
	apps     *[]wire.App    // library apps, sent with the policies to agents that install them
	hash     string
	verify   bool
}

// outbox is what waits to be sent with the next check-in.
type outbox struct {
	facts        *core.Facts
	software     *[]core.Software // nil: nothing to send; empty: "no software"
	softwareHash string
	results      []wire.CommandResult
	policies     map[string]wire.PolicyReport
	apps         map[string]wire.AppReport
}

func (o *outbox) empty() bool {
	return o.facts == nil && o.software == nil && len(o.results) == 0 && len(o.policies) == 0 && len(o.apps) == 0
}

// New loads the enrollment from the state directory.
func New(o Options) (*Agent, error) {
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	if o.t == (timings{}) {
		o.t = defaultTimings()
	}
	if abs, err := filepath.Abs(o.StateDir); err == nil {
		o.StateDir = abs
	}
	st, err := loadState(o.StateDir)
	if err != nil {
		return nil, err
	}
	a := &Agent{o: o, log: o.Log, dir: o.StateDir, st: st, plat: o.plat, seen: map[string]bool{},
		jobs: make(chan job, 64), flush: make(chan struct{}, 1), invNow: make(chan struct{}, 1)}
	if a.plat == nil {
		a.plat = newPlatform(&osHost{tmpDir: filepath.Join(o.StateDir, "tmp")})
	}
	a.cl = newClient(st.ServerURL, st.InstallID, st.Secret)
	a.pol = loadPolicyStore(filepath.Join(o.StateDir, policyFile))
	a.policyHash = a.pol.Hash
	a.apps = loadAppStore(filepath.Join(o.StateDir, appsFile))
	a.status = Status{Version: Version, PID: os.Getpid(), StartedAt: time.Now().UTC()}
	return a, nil
}

// Run checks in until ctx ends (it then returns nil) or the computer is no
// longer enrolled (ErrUnenrolled).
func (a *Agent) Run(ctx context.Context) error {
	if !a.st.Enrolled() {
		return ErrUnenrolled
	}
	ctx, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	defer cancel()
	a.log.Info("agent started", "version", Version, "server", a.st.ServerURL, "device", a.st.DeviceID)
	_ = os.RemoveAll(filepath.Join(a.dir, "tmp")) // scripts left behind by a crash

	var wg sync.WaitGroup
	wg.Go(func() { a.worker(ctx) })
	wg.Go(func() { a.reporter(ctx) })
	wg.Go(func() { a.scheduler(ctx) })
	a.verifyQueued.Store(true)
	a.jobs <- job{verify: true} // policies kept from the last run are checked right away
	a.poll(ctx)
	cancel()
	wg.Wait()

	a.mu.Lock()
	final, pending := a.final, !a.out.empty()
	a.mu.Unlock()
	if final == nil && pending {
		// Stopping: hand over results that are ready, briefly, and ask for
		// nothing in return. Nobody is left to carry out a command.
		fctx, fcancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = a.checkin(fctx, 0, true)
		fcancel()
	}
	a.saveStatus(true)
	a.log.Info("agent stopped")
	return final
}

func (a *Agent) finish(err error) {
	a.mu.Lock()
	if a.final == nil {
		a.final = err
	}
	a.mu.Unlock()
	a.cancel()
}

func sleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// backoff is how long to wait after the n-th failure in a row: doubling from
// base up to max, with jitter so a fleet does not come back all at once.
func backoff(n int, base, max time.Duration) time.Duration {
	d := base
	for i := 1; i < n && d < max; i++ {
		d *= 2
	}
	d = min(d, max)
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

func jitter(d time.Duration) time.Duration {
	return d - d/10 + time.Duration(rand.Int64N(int64(d/5)+1))
}

// poll is the long-poll loop.
func (a *Agent) poll(ctx context.Context) {
	t := a.o.t
	failures, quick, refused := 0, 0, 0
	for ctx.Err() == nil {
		start := time.Now()
		resp, err := a.checkin(ctx, int(t.wait/time.Second), false)
		if ctx.Err() != nil {
			return
		}
		if isUnenrolled(err) {
			a.mu.Lock()
			leaving := a.leaving
			a.mu.Unlock()
			if leaving { // the unenroll command is finishing up
				<-ctx.Done()
				return
			}
			if refused++; refused >= t.unenrollConfirm {
				a.serverUnenrolled(ctx)
				return
			}
			sleep(ctx, t.unenrollGap)
			continue
		}
		refused = 0
		if err != nil {
			failures++
			if failures == 1 || failures%20 == 0 {
				a.log.Warn("cannot reach the server; will keep trying", "err", err, "attempt", failures)
			}
			a.noteError(err)
			sleep(ctx, backoff(failures, t.backoffBase, t.backoffMax))
			continue
		}
		if failures > 0 {
			a.log.Info("connected to the server again")
		}
		failures = 0
		worked := len(resp.Commands) > 0 || resp.Policies != nil
		elapsed := time.Since(start)
		switch {
		case !worked && elapsed < t.wait/2:
			// The server answered at once with nothing to do: it is not
			// holding check-ins open, so use the interval it asks for.
			d := time.Duration(resp.IntervalSeconds) * time.Second
			sleep(ctx, jitter(min(max(d, 5*time.Second), 10*time.Minute)))
		case elapsed < 2*time.Second:
			// Work keeps coming. Stay quick for a burst, slow down if it never ends.
			quick++
			sleep(ctx, min(time.Duration(quick*quick)*50*time.Millisecond, 30*time.Second))
		default:
			quick = 0
		}
	}
}

// checkin sends what is waiting and handles the answer. Reports leave the
// outbox only when the server answered that it has stored them. reportsOnly
// asks the server to hand out no work.
func (a *Agent) checkin(ctx context.Context, waitSeconds int, reportsOnly bool) (*wire.CheckinResponse, error) {
	a.mu.Lock()
	sent := a.out
	a.out = outbox{}
	var software []core.Software // stays nil, and is sent as null, when there is no list to send
	if sent.software != nil {
		software = append([]core.Software{}, *sent.software...)
	}
	req := wire.CheckinRequest{Facts: sent.facts, Software: software, Results: sent.results,
		PolicyHash: a.policyHash, WaitSeconds: waitSeconds, ReportsOnly: reportsOnly}
	for _, p := range sent.policies {
		req.Policies = append(req.Policies, p)
	}
	for _, r := range sent.apps {
		req.Apps = append(req.Apps, r)
	}
	a.mu.Unlock()

	resp, err := a.cl.checkin(ctx, req)
	a.mu.Lock()
	if err != nil {
		// Put everything back, unless something newer has been queued since.
		if a.out.facts == nil {
			a.out.facts = sent.facts
		}
		if a.out.software == nil {
			a.out.software, a.out.softwareHash = sent.software, sent.softwareHash
		}
		a.out.results = append(sent.results, a.out.results...)
		for id, p := range sent.policies {
			if _, newer := a.out.policies[id]; !newer {
				if a.out.policies == nil {
					a.out.policies = map[string]wire.PolicyReport{}
				}
				a.out.policies[id] = p
			}
		}
		for id, r := range sent.apps {
			if _, newer := a.out.apps[id]; !newer {
				if a.out.apps == nil {
					a.out.apps = map[string]wire.AppReport{}
				}
				a.out.apps[id] = r
			}
		}
		a.mu.Unlock()
		return nil, err
	}
	if sent.software != nil {
		a.softwareSent = sent.softwareHash
	}
	a.status.LastCheckin, a.status.LastError = time.Now().UTC(), ""
	a.mu.Unlock()
	a.saveStatus(false)

	for i := range resp.Commands {
		c := resp.Commands[i]
		a.mu.Lock()
		dup := a.seen[c.ID]
		a.seen[c.ID] = true
		a.mu.Unlock()
		if dup {
			continue
		}
		select {
		case a.jobs <- job{cmd: &c}:
		case <-ctx.Done():
			return resp, nil
		}
	}
	if resp.Policies != nil {
		a.mu.Lock()
		a.policyHash = resp.PolicyHash
		a.mu.Unlock()
		select {
		case a.jobs <- job{policies: resp.Policies, apps: resp.Apps, hash: resp.PolicyHash}:
		case <-ctx.Done():
		}
	}
	return resp, nil
}

func (a *Agent) signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (a *Agent) queueResult(r wire.CommandResult) {
	a.mu.Lock()
	a.out.results = append(a.out.results, r)
	a.mu.Unlock()
	a.signal(a.flush)
}

func (a *Agent) queuePolicyReports(reports []wire.PolicyReport) {
	if len(reports) == 0 {
		return
	}
	a.mu.Lock()
	if a.out.policies == nil {
		a.out.policies = map[string]wire.PolicyReport{}
	}
	for _, r := range reports {
		a.out.policies[r.ID] = r
	}
	a.mu.Unlock()
	a.signal(a.flush)
}

// reporter sends results as soon as they are ready instead of waiting for
// the long poll to come back.
func (a *Agent) reporter(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.flush:
		}
		sleep(ctx, 50*time.Millisecond) // let things that finish together go together
		for attempt := 1; attempt <= 3 && ctx.Err() == nil; attempt++ {
			a.mu.Lock()
			empty := a.out.empty()
			a.mu.Unlock()
			if empty {
				break
			}
			if _, err := a.checkin(ctx, 0, false); err == nil || isUnenrolled(err) {
				break
			}
			// Still failing after three tries: the long poll carries it later.
			sleep(ctx, backoff(attempt, a.o.t.backoffBase, 15*time.Second))
		}
	}
}

// worker runs commands and policy work one at a time.
func (a *Agent) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-a.jobs:
			switch {
			case j.cmd != nil:
				a.handleCommand(ctx, *j.cmd)
			case j.policies != nil:
				if j.apps != nil {
					a.applyApps(ctx, j.apps)
				}
				a.applyPolicies(ctx, j.policies, j.hash)
			case j.verify:
				a.verifyQueued.Store(false)
				a.applyApps(ctx, nil)
				a.applyPolicies(ctx, nil, "")
			}
		}
	}
}

// scheduler collects inventory at start and every few hours, and asks the
// worker to look at the policies regularly.
func (a *Agent) scheduler(ctx context.Context) {
	a.inventory(ctx, true)
	facts := time.NewTimer(jitter(a.o.t.factsEvery))
	defer facts.Stop()
	tick := time.NewTicker(a.o.t.tick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-facts.C:
			a.inventory(ctx, false)
			facts.Reset(jitter(a.o.t.factsEvery))
		case <-a.invNow:
			a.inventory(ctx, false)
		case <-tick.C:
			if a.verifyQueued.CompareAndSwap(false, true) {
				select {
				case a.jobs <- job{verify: true}:
				default:
					a.verifyQueued.Store(false) // the worker is busy; next tick
				}
			}
		}
	}
}

func softwareHash(list []core.Software) string {
	b, _ := json.Marshal(list)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// inventory collects facts and software and queues them. The software list is
// sent only when it changed since the server last got it, or when forced.
func (a *Agent) inventory(ctx context.Context, forceSoftware bool) {
	a.invMu.Lock()
	defer a.invMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	started := time.Now()
	facts := safely(a.log, "facts", core.Facts{}, func() core.Facts { return collectFacts(ctx, a.plat) })
	type swResult struct {
		list []core.Software
		err  error
	}
	got := safely(a.log, "software", swResult{err: errors.New("the collector failed")}, func() swResult {
		list, err := a.plat.Software(ctx)
		return swResult{list, err}
	})
	if ctx.Err() != nil {
		return
	}
	// A list that could not be collected is not sent: the server keeps what
	// it has. A list that was collected and is empty is sent, and clears it.
	sw := normalizeSoftware(got.list)
	hash := softwareHash(sw)
	a.mu.Lock()
	a.out.facts = &facts
	sendSW := got.err == nil && (forceSoftware || hash != a.softwareSent)
	if sendSW {
		a.out.software, a.out.softwareHash = &sw, hash
	}
	a.mu.Unlock()
	if got.err != nil {
		a.log.Warn("the software list could not be collected; the server keeps the last one", "err", got.err)
	}
	a.log.Debug("inventory collected", "took", time.Since(started).Round(time.Millisecond), "software", len(sw), "software_sent", sendSW)
	a.signal(a.flush)
}

// safely runs a collector and turns a panic into a log line, so a surprise in
// one tool's output cannot take the agent down.
func safely[T any](log *slog.Logger, what string, zero T, f func() T) (out T) {
	defer func() {
		if r := recover(); r != nil {
			if log != nil {
				log.Error("collector failed", "what", what, "panic", r)
			}
			out = zero
		}
	}()
	return f()
}

// serverUnenrolled handles the server saying this computer is not enrolled
// any more: settings the agent put in place are undone where that is safe,
// the state is marked, and the agent stops working. The program and its
// state stay, so running the install command again brings it back.
func (a *Agent) serverUnenrolled(ctx context.Context) {
	a.log.Warn("the server says this computer is no longer enrolled; the agent stops working until it is enrolled again")
	a.work.Lock()
	left := a.removePolicies(ctx)
	a.work.Unlock()
	for _, l := range left {
		a.log.Error("a setting could not be put back; the agent keeps what it remembers and tries again", "setting", l)
	}
	a.st.Unenrolled = true
	if err := saveState(a.dir, a.st); err != nil {
		a.log.Error("cannot save the enrollment state", "err", err)
	}
	a.finish(ErrUnenrolled)
}

func (a *Agent) noteError(err error) {
	a.mu.Lock()
	changed := a.status.LastError != err.Error()
	a.status.LastError, a.status.LastErrorAt = err.Error(), time.Now().UTC()
	a.mu.Unlock()
	a.saveStatus(changed)
}

// saveStatus writes status.json for `forest-agent status`, at most once a
// minute unless forced.
func (a *Agent) saveStatus(force bool) {
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	a.mu.Lock()
	if (!force && time.Since(a.statusSaved) < time.Minute) || (a.leaving && a.final != nil) {
		a.mu.Unlock()
		return // too soon, or unenrolled and cleaned up: leave nothing behind
	}
	a.statusSaved = time.Now()
	st := a.status
	a.mu.Unlock()
	_ = writeJSONFile(filepath.Join(a.dir, statusFile), st)
}
