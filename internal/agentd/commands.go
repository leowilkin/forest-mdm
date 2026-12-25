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

// unenroll removes management from this computer: it tells the server first,
// then undoes its settings, deletes its state and removes its service. The
// program file itself stays; `forest-agent uninstall` removes that too.
func (a *Agent) unenroll(ctx context.Context, c wire.Command) {
	a.log.Info("unenroll command received; removing management from this computer")
	a.mu.Lock()
	a.leaving = true
	done := "the agent removed its settings and its enrollment from this computer"
	if a.o.OnUnenroll != nil {
		done = "the agent removed its settings, its enrollment and its service from this computer"
	}
	a.out.results = append(a.out.results, wire.CommandResult{ID: c.ID, OK: true, Output: done})
	a.mu.Unlock()
	// Report before going away. Nothing is removed until the server has the
	// answer: it then no longer knows this agent's credentials.
	confirmed := 0
	for attempt := 1; ctx.Err() == nil; attempt++ {
		_, err := a.checkin(ctx, 0)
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
		return // stopped before the server knew: stay enrolled, the command is still open
	}
	a.work.Lock()
	a.removePolicies(context.WithoutCancel(ctx))
	a.work.Unlock()
	a.statusMu.Lock()
	a.mu.Lock()
	a.final = ErrUnenrolled
	a.mu.Unlock()
	for _, f := range []string{stateFile, policyFile, statusFile, "tmp"} {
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
