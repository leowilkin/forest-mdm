//go:build !windows

package agentd

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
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
func requireTrustedDir(dir string) error { return trustedPath("/", dir, 0) }

// trustedPath walks path one name at a time, starting at base, the way the
// kernel will when the service opens it. Every directory on the way, and
// every link, must belong to owner and be writable by nobody else. Checking
// only where the links end up today would miss a link that a user owns and
// can point somewhere else tomorrow.
func trustedPath(base, path string, owner uint32) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s is not an absolute path", path)
	}
	check := func(p string) (os.FileInfo, error) {
		st, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		sys, ok := st.Sys().(*syscall.Stat_t)
		link := st.Mode()&os.ModeSymlink != 0
		// The permission bits of a link mean nothing; its owner and the
		// directory it sits in (already checked) decide who can replace it.
		if !ok || sys.Uid != owner || (!link && st.Mode().Perm()&0o022 != 0) {
			return nil, fmt.Errorf("%s can be changed by users other than root, so nothing that runs as root is installed below it. Make it owned by root and writable only by root (chown -h root %s; chmod go-w %s)", p, p, p)
		}
		if !link && !st.IsDir() {
			return nil, fmt.Errorf("%s is not a directory", p)
		}
		return st, nil
	}
	rel, err := filepath.Rel(base, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return fmt.Errorf("%s is not below %s", path, base)
	}
	if _, err := check(base); err != nil {
		return err
	}
	cur := base // always a real, checked directory
	todo := strings.Split(rel, "/")
	for links := 0; len(todo) > 0; {
		name := todo[0]
		todo = todo[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			if cur != base {
				cur = filepath.Dir(cur)
			}
			continue
		}
		next := filepath.Join(cur, name)
		st, err := check(next)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		if links++; links > 40 {
			return fmt.Errorf("%s: too many links", path)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return err
		}
		if filepath.IsAbs(target) {
			rel, err := filepath.Rel(base, target)
			if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
				return fmt.Errorf("%s points outside %s", next, base)
			}
			cur, target = base, rel
		}
		todo = append(strings.Split(target, "/"), todo...)
	}
	return nil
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

// leaveScriptGroup takes an installer that the agent started as a script out
// of that script's process group and session. When the installer restarts
// the service, the stopping agent ends its script and everything in the
// script's group; the installer must not be in it, or it would be stopped
// between taking the old service down and bringing the new one up. Stop
// signals meant for the script are ignored for the same reason.
//
// Under systemd the service's control group is stopped as a whole and this
// does not help, but there it is not needed: the new program is in place
// before `systemctl restart` is asked for, and systemd finishes a restart it
// has accepted whether or not the caller is still alive.
func leaveScriptGroup() error {
	_, _ = syscall.Setsid() // fails only for a group leader, which then stays where it is
	// SIGPIPE too: the stopped agent no longer reads what the installer prints.
	signal.Ignore(syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	return nil
}
