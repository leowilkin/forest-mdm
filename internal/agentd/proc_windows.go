//go:build windows

package agentd

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

func setProcAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}

// killTree stops the process and everything it started. taskkill walks the
// tree; Kill is the fallback when it is not available.
func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	k.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := k.Run(); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS, HideWindow: true}
}

func isAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func currentUID() int { return -1 }

const adminName = "an administrator"

func openForRead(path string, nofollow bool) (*os.File, error) {
	if nofollow {
		if st, err := os.Lstat(path); err != nil {
			return nil, err
		} else if !st.Mode().IsRegular() {
			return nil, errors.New(path + " is not a regular file")
		}
	}
	return os.Open(path)
}
