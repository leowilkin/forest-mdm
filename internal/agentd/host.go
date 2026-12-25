package agentd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// host is everything the collectors and enforcers need from the operating
// system. Going through it keeps every command under a timeout and lets tests
// replay captured output on any platform.
type host interface {
	// Run starts a program and returns its standard output. A missing
	// program, a non-zero exit and a timeout are errors.
	Run(ctx context.Context, name string, args ...string) (string, error)
	// RunAll is Run with standard error mixed in. The output is returned
	// together with the error when the program exits non-zero.
	RunAll(ctx context.Context, name string, args ...string) (string, error)
	// Script runs source with an interpreter (sh, powershell) and returns its
	// standard output.
	Script(ctx context.Context, interpreter, source string) (string, error)
	// Start launches a program that outlives the call. It waits a moment so
	// an immediate failure is reported.
	Start(ctx context.Context, name string, args ...string) error
	Has(name string) bool
	// ReadFile reads a regular file of moderate size. It never blocks on a
	// pipe or a device and never reads without bound.
	ReadFile(path string) ([]byte, error)
	// ReadUserFile reads root/rel where root is a directory a normal user
	// controls. No part of the path may be a symbolic link, so a user cannot
	// point the agent, which runs as root, at some other file.
	ReadUserFile(root, rel string) ([]byte, error)
	WriteFile(path string, data []byte, perm os.FileMode) error
	Remove(path string) error
	Exists(path string) bool
	Glob(pattern string) []string
	ReadDir(path string) []string
	// UID is the numeric user the agent runs as; -1 on Windows.
	UID() int
	// Admin reports whether the agent runs as root or SYSTEM/administrator.
	Admin() bool
}

// errTimeout marks a tool that did not finish in time.
var errTimeout = errors.New("timed out")

// defaultToolTimeout bounds every tool that is not given its own deadline.
const defaultToolTimeout = 20 * time.Second

type osHost struct {
	tmpDir string // for Script; root-only
}

func toolTimeout(ctx context.Context) time.Duration {
	if dl, ok := ctx.Deadline(); ok {
		return max(time.Until(dl), time.Millisecond)
	}
	return defaultToolTimeout
}

func (h *osHost) run(ctx context.Context, combined bool, name string, args ...string) (string, error) {
	path, err := lookPath(name)
	if err != nil {
		return "", err
	}
	res, err := execute(ctx, execSpec{Path: path, Args: args, Env: toolEnv(), Timeout: toolTimeout(ctx), Combined: combined})
	if err != nil {
		return res.Out, fmt.Errorf("%s: %w", name, err)
	}
	if res.TimedOut {
		return res.Out, fmt.Errorf("%s: %w", name, errTimeout)
	}
	if res.ExitCode != 0 {
		msg := firstLine(res.Stderr)
		if msg == "" {
			msg = lastLine(res.Out, 200)
		}
		return res.Out, &exitError{Name: name, Code: res.ExitCode, Msg: msg}
	}
	return res.Out, nil
}

// exitError is a tool that ran and exited non-zero.
type exitError struct {
	Name string
	Code int
	Msg  string
}

func (e *exitError) Error() string {
	if e.Msg == "" {
		return fmt.Sprintf("%s: exit status %d", e.Name, e.Code)
	}
	return fmt.Sprintf("%s: exit status %d: %s", e.Name, e.Code, e.Msg)
}

func exitCode(err error) int {
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	return -1
}

func (h *osHost) Run(ctx context.Context, name string, args ...string) (string, error) {
	return h.run(ctx, false, name, args...)
}

func (h *osHost) RunAll(ctx context.Context, name string, args ...string) (string, error) {
	return h.run(ctx, true, name, args...)
}

func (h *osHost) Script(ctx context.Context, interpreter, source string) (string, error) {
	res := runScript(ctx, scriptSpec{Source: source, Interpreter: interpreter, TmpDir: h.tmpDir, Timeout: toolTimeout(ctx), SplitStderr: true})
	if res.Err != "" {
		return res.Output, errors.New(res.Err)
	}
	if res.ExitCode != 0 {
		return res.Output, &exitError{Name: interpreter, Code: res.ExitCode, Msg: firstLine(res.Stderr)}
	}
	return res.Output, nil
}

func (h *osHost) Start(ctx context.Context, name string, args ...string) error {
	path, err := lookPath(name)
	if err != nil {
		return err
	}
	cmd := exec.Command(path, args...)
	cmd.Env = toolEnv()
	out := newCapBuffer(8 << 10)
	cmd.Stdout, cmd.Stderr = out, out
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s: %v: %s", name, err, lastLine(out.String(), 200))
		}
	case <-time.After(3 * time.Second):
	case <-ctx.Done():
	}
	return nil
}

func (h *osHost) Has(name string) bool {
	_, err := lookPath(name)
	return err == nil
}

// maxReadFile bounds every file the agent reads for inventory.
const maxReadFile = 8 << 20

func readRegular(path string, nofollow bool) ([]byte, error) {
	f, err := openForRead(path, nofollow)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxReadFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxReadFile {
		return nil, fmt.Errorf("%s is larger than %d MiB", path, maxReadFile>>20)
	}
	return b, nil
}

func (h *osHost) ReadFile(path string) ([]byte, error) { return readRegular(path, false) }

func (h *osHost) ReadUserFile(root, rel string) ([]byte, error) {
	path := filepath.Clean(root)
	parts := append([]string{""}, strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/")...)
	for i, part := range parts {
		if part == ".." {
			return nil, fmt.Errorf("%s leaves %s", rel, root)
		}
		path = filepath.Join(path, part)
		st, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if st.Mode()&os.ModeSymlink != 0 || (i < len(parts)-1 && !st.IsDir()) {
			return nil, fmt.Errorf("%s is a link or not a directory", path)
		}
	}
	return readRegular(path, true)
}

func (h *osHost) WriteFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(path, data, perm)
}

func (h *osHost) Remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (h *osHost) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (h *osHost) Glob(pattern string) []string {
	m, _ := filepath.Glob(pattern)
	sort.Strings(m)
	return m
}

func (h *osHost) ReadDir(path string) []string {
	entries, _ := os.ReadDir(path)
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func (h *osHost) UID() int    { return currentUID() }
func (h *osHost) Admin() bool { return isAdmin() }

// writeFileAtomic replaces path with data without ever leaving a half-written file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil && !strings.Contains(err.Error(), "not supported") {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
