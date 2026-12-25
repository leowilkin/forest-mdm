package agentd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/core"
)

// handleCommand carries out one command and queues its result.
func (a *Agent) handleCommand(ctx context.Context, c wire.Command) {
	if c.Type == core.CmdUnenroll {
		a.unenroll(ctx, c)
		return
	}
	a.work.Lock()
	started := time.Now()
	res := a.runCommand(ctx, c)
	a.work.Unlock()
	if ctx.Err() != nil && !res.OK && res.Error == "" {
		res.Error = "the agent was stopped while the command was running"
	}
	res.ID = c.ID
	a.log.Info("command finished", "id", c.ID, "type", c.Type, "ok", res.OK, "took", time.Since(started).Round(time.Millisecond))
	a.queueResult(res)
}

func failed(format string, args ...any) wire.CommandResult {
	return wire.CommandResult{Error: fmt.Sprintf(format, args...)}
}

func (a *Agent) runCommand(ctx context.Context, c wire.Command) (res wire.CommandResult) {
	defer func() {
		if r := recover(); r != nil {
			a.log.Error("command failed unexpectedly", "type", c.Type, "panic", r)
			res = failed("the agent hit an internal error while running this command: %v", r)
		}
	}()
	report := func(detail string, err error) wire.CommandResult {
		if err != nil {
			return wire.CommandResult{Error: err.Error(), Output: detail}
		}
		return wire.CommandResult{OK: true, Output: detail}
	}
	switch c.Type {
	case core.CmdRunScript:
		var p core.ScriptPayload
		if err := json.Unmarshal(c.Payload, &p); err != nil || strings.TrimSpace(p.Script) == "" {
			return failed("the command carries no script")
		}
		r := runScript(ctx, scriptSpec{Source: p.Script, Interpreter: p.Interpreter, TmpDir: filepath.Join(a.dir, "tmp"),
			Timeout: time.Duration(p.TimeoutSeconds) * time.Second})
		res = wire.CommandResult{OK: r.Err == "" && r.ExitCode == 0, ExitCode: r.ExitCode, Output: r.Output, Error: r.Err}
		if !res.OK && res.Error == "" {
			res.Error = fmt.Sprintf("the script exited with status %d", r.ExitCode)
		}
		return res
	case core.CmdRefresh:
		a.inventory(ctx, true)
		return wire.CommandResult{OK: true, Output: "inventory collected"}
	case core.CmdRestart:
		return report(a.plat.Power(ctx, true))
	case core.CmdShutdown:
		return report(a.plat.Power(ctx, false))
	case core.CmdLock:
		return report(a.plat.Lock(ctx))
	case core.CmdMessage:
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(c.Payload, &p)
		if strings.TrimSpace(p.Text) == "" {
			return failed("the command carries no message text")
		}
		if len(p.Text) > 2000 {
			p.Text = p.Text[:2000]
		}
		return report(a.plat.Message(ctx, p.Text))
	}
	return failed("this version of the agent (%s) does not know the command %q", Version, c.Type)
}

// unenroll removes management from this computer: it undoes its settings,
// tells the server what it did, then deletes its enrollment and removes its
// service. The program file itself stays; `forest-agent uninstall` removes
// that too.
//
// The settings are undone first so that the answer can say what really
// happened. If something could not be put back, the answer names it, and the
// agent keeps its memory of that setting on disk: installing the agent again
// or running `forest-agent uninstall` tries once more.
func (a *Agent) unenroll(ctx context.Context, c wire.Command) {
	a.log.Info("unenroll command received; removing management from this computer")
	a.mu.Lock()
	a.leaving = true
	a.mu.Unlock()
	a.work.Lock()
	left := a.removePolicies(context.WithoutCancel(ctx))
	a.work.Unlock()

	done := "the agent put back the settings it had changed and removed its enrollment from this computer"
	if a.o.OnUnenroll != nil {
		done = "the agent put back the settings it had changed and removed its enrollment and its service from this computer"
	}
	if len(left) > 0 {
		done = "the agent removed its enrollment from this computer, but could not put back every setting it had changed. Still as the agent set it: " +
			strings.Join(left, "; ") + ". Put these back by hand, or run `forest-agent uninstall` on the computer to try again."
	}
	a.mu.Lock()
	a.out.results = append(a.out.results, wire.CommandResult{ID: c.ID, OK: true, Output: done})
	a.mu.Unlock()
	// Nothing of the enrollment is removed until the server has the answer:
	// after that it no longer knows this agent's credentials.
	confirmed := 0
	for attempt := 1; ctx.Err() == nil; attempt++ {
		_, err := a.checkin(ctx, 0, true)
		if isUnenrolled(err) {
			break
		}
		if err == nil {
			if isUnenrolled(a.cl.status(ctx)) {
				break
			}
			// Delivered, but the server still accepts the credentials. Do not
			// wait for it forever.
			if confirmed++; confirmed >= 5 {
				break
			}
		}
		sleep(ctx, backoff(attempt, a.o.t.backoffBase, a.o.t.backoffMax))
	}
	if ctx.Err() != nil {
		// Stopped before the server knew: the computer stays enrolled and the
		// server sends the policies again at the next start.
		return
	}
	a.statusMu.Lock()
	a.mu.Lock()
	a.final = ErrUnenrolled
	a.mu.Unlock()
	gone := []string{stateFile, statusFile, appsFile, "tmp"} // installed apps stay; only the list goes
	if len(left) == 0 {
		gone = append(gone, policyFile) // otherwise it still holds what to put back
	}
	for _, f := range gone {
		_ = os.RemoveAll(filepath.Join(a.dir, f))
	}
	a.statusMu.Unlock()
	if a.o.OnUnenroll != nil {
		if err := a.o.OnUnenroll(); err != nil {
			a.log.Error("could not remove the service; run `forest-agent uninstall` to finish", "err", err)
		}
	}
	a.log.Info("this computer is no longer managed by Forest")
	a.finish(ErrUnenrolled)
}
