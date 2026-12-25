//go:build !windows

package agentd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// openForRead opens a file so that reading it cannot hang: a FIFO or a
// device opens without blocking and is then refused by the caller.
func openForRead(path string, nofollow bool) (*os.File, error) {
	flags := os.O_RDONLY | syscall.O_NONBLOCK
	if nofollow {
		flags |= syscall.O_NOFOLLOW
	}
	return os.OpenFile(path, flags, 0)
}

// requireTrustedDir fails unless dir and every directory above it belong to
// root and cannot be written by anyone else. A program the service runs as
// root, or the state it trusts, must not sit where a normal user could
// replace it.
func requireTrustedDir(dir string) error {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	for p := real; ; p = filepath.Dir(p) {
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		sys, ok := st.Sys().(*syscall.Stat_t)
		if !ok || sys.Uid != 0 || st.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s can be changed by users other than root, so nothing that runs as root is installed below it. Make it owned by root and writable only by root (chown root %s; chmod go-w %s)", p, p, p)
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

// securePrivateDir makes dir (which exists) usable for secrets: a real
// directory, owned by root, closed to everyone else, below trusted directories.
func securePrivateDir(dir string) error {
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || !ok || int(sys.Uid) != os.Geteuid() {
		return fmt.Errorf("%s is not a directory owned by %s; remove it and run the command again", dir, adminName)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	return requireTrustedDir(filepath.Dir(dir))
}
