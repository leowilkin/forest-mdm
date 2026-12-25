package agentd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// capBuffer keeps the beginning and the end of what is written to it and
// drops the middle, so a chatty script cannot use unbounded memory.
type capBuffer struct {
	mu      sync.Mutex
	limit   int // total bytes kept
	head    []byte
	tail    []byte
	dropped int64
}

func newCapBuffer(limit int) *capBuffer { return &capBuffer{limit: limit} }

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	half := b.limit / 2
	if room := half - len(b.head); room > 0 {
		take := min(room, len(p))
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	if len(p) == 0 {
		return n, nil
	}
	b.tail = append(b.tail, p...)
	if over := len(b.tail) - half; over > 0 {
		b.dropped += int64(over)
		b.tail = append(b.tail[:0], b.tail[over:]...)
	}
	return n, nil
}

func (b *capBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dropped == 0 {
		return string(b.head) + string(b.tail)
	}
	return string(b.head) + fmt.Sprintf("\n[... %d bytes left out ...]\n", b.dropped) + string(b.tail)
}

type execSpec struct {
	Path     string
	Args     []string
	Env      []string // nil inherits
	Dir      string
	Timeout  time.Duration
	MaxOut   int  // bytes of output kept; 0 means 1 MiB
	Combined bool // stderr into the same buffer as stdout
}

type execResult struct {
	Out      string
	Stderr   string // empty when Combined
	ExitCode int
	TimedOut bool
}

// execute runs one process to completion. A non-zero exit is not an error; a
// process that cannot be started is. On timeout the whole process tree is
// killed and TimedOut is set.
func execute(ctx context.Context, s execSpec) (execResult, error) {
	if s.Timeout <= 0 {
		s.Timeout = 20 * time.Second
	}
	if s.MaxOut <= 0 {
		s.MaxOut = 1 << 20
	}
	cctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.Path, s.Args...)
	cmd.Env, cmd.Dir = s.Env, s.Dir
	out := newCapBuffer(s.MaxOut)
	errBuf := out
	if !s.Combined {
		errBuf = newCapBuffer(16 << 10)
	}
	cmd.Stdout, cmd.Stderr = out, errBuf
	setProcAttrs(cmd)
	cmd.Cancel = func() error { return killTree(cmd) }
	cmd.WaitDelay = 3 * time.Second // do not wait forever for children that keep the pipes open
	err := cmd.Run()
	res := execResult{Out: out.String()}
	if !s.Combined {
		res.Stderr = errBuf.String()
	}
	var ee *exec.ExitError
	switch {
	case cctx.Err() == context.DeadlineExceeded:
		res.TimedOut, res.ExitCode = true, -1
		return res, nil
	case ctx.Err() != nil:
		return res, ctx.Err()
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitCode()
		return res, nil
	case errors.Is(err, exec.ErrWaitDelay):
		return res, nil // exited fine, a child kept the pipe open
	case err != nil:
		return res, err
	}
	return res, nil
}

// extraPath lists directories that hold system tools but are often missing
// from a service's PATH.
var extraPath = []string{"/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin", "/snap/bin"}

// lookPath finds a program on PATH, then in the usual system directories.
func lookPath(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	if runtime.GOOS != "windows" && !strings.ContainsRune(name, '/') {
		for _, dir := range extraPath {
			p := filepath.Join(dir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

// toolEnv is the environment for inventory and enforcement tools: the
// agent's own, with a C locale so output can be parsed, and a full PATH.
func toolEnv() []string {
	env := os.Environ()
	if runtime.GOOS == "windows" {
		return env
	}
	out := env[:0:0]
	path := ""
	for _, kv := range env {
		switch {
		case strings.HasPrefix(kv, "LC_"), strings.HasPrefix(kv, "LANG="), strings.HasPrefix(kv, "LANGUAGE="):
		case strings.HasPrefix(kv, "PATH="):
			path = strings.TrimPrefix(kv, "PATH=")
		default:
			out = append(out, kv)
		}
	}
	return append(out, "LC_ALL=C", "LANG=C", "PATH="+fullPath(path))
}

func fullPath(path string) string {
	have := map[string]bool{}
	var parts []string
	for _, p := range append(filepath.SplitList(path), extraPath...) {
		if p != "" && !have[p] {
			have[p] = true
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

// lastLine returns the last non-empty line of s, shortened to max bytes.
func lastLine(s string, max int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if len(l) > max {
		l = l[:max] + "..."
	}
	return l
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

var _ = bytes.TrimSpace
