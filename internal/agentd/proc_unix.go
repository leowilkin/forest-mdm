//go:build !windows

package agentd

import (
	"os"
	"os/exec"
	"syscall"
)

// setProcAttrs puts the child in its own process group so a timeout can stop
// everything it started.
func setProcAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}

// detach makes the child survive the agent: its own session, no shared group.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func isAdmin() bool { return os.Geteuid() == 0 }

func currentUID() int { return os.Getuid() }

const adminName = "root"
