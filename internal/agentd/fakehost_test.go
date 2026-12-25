package agentd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// fakeHost replays invented tool output and files, so the collectors of every
// operating system are tested on whatever machine runs the tests.
type fakeHost struct {
	mu    sync.Mutex
	cmds  map[string]fakeOut // "name arg arg" -> answer
	files map[string]string
	admin bool
	uid   int
	calls []string
	// onRun lets a test change the world when a command runs (a firewall that turns on).
	onRun func(h *fakeHost, cmd string)
}

type fakeOut struct {
	out  string
	code int
}

func newFakeHost() *fakeHost {
	return &fakeHost{cmds: map[string]fakeOut{}, files: map[string]string{}, uid: 0, admin: true}
}

func (h *fakeHost) cmd(line, out string)                { h.cmds[line] = fakeOut{out: out} }
func (h *fakeHost) cmdFail(line, out string, code int)  { h.cmds[line] = fakeOut{out: out, code: code} }
func (h *fakeHost) file(path, content string) *fakeHost { h.files[path] = content; return h }
func (h *fakeHost) ran(prefix string) (matching []string) {
	return h.ranWhere(func(c string) bool { return strings.HasPrefix(c, prefix) })
}
func (h *fakeHost) ranWhere(f func(string) bool) (matching []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.calls {
		if f(c) {
			matching = append(matching, c)
		}
	}
	return
}

func (h *fakeHost) run(name string, args ...string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	h.mu.Lock()
	h.calls = append(h.calls, line)
	on := h.onRun
	h.mu.Unlock()
	if on != nil {
		on(h, line)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	o, ok := h.cmds[line]
	if !ok {
		if !h.hasLocked(name) {
			return "", errors.New(name + " is not installed")
		}
		return "", &exitError{Name: name, Code: 127, Msg: "the test has no answer for: " + line}
	}
	if o.code != 0 {
		return o.out, &exitError{Name: name, Code: o.code, Msg: lastLine(o.out, 200)}
	}
	return o.out, nil
}

func (h *fakeHost) Run(_ context.Context, name string, args ...string) (string, error) {
	return h.run(name, args...)
}
func (h *fakeHost) RunAll(_ context.Context, name string, args ...string) (string, error) {
	return h.run(name, args...)
}
func (h *fakeHost) Script(_ context.Context, interpreter, source string) (string, error) {
	// Scripts are looked up by interpreter and a marker the test chooses.
	h.mu.Lock()
	h.calls = append(h.calls, interpreter+" <script>")
	defer h.mu.Unlock()
	for key, o := range h.cmds {
		if marker, ok := strings.CutPrefix(key, interpreter+" script:"); ok && strings.Contains(source, marker) {
			if o.code != 0 {
				return o.out, &exitError{Name: interpreter, Code: o.code}
			}
			return o.out, nil
		}
	}
	return "", errors.New("the test has no answer for this script")
}
func (h *fakeHost) Start(_ context.Context, name string, args ...string) error {
	_, err := h.run(name, args...)
	return err
}

func (h *fakeHost) hasLocked(name string) bool {
	for key := range h.cmds {
		if key == name || strings.HasPrefix(key, name+" ") {
			return true
		}
	}
	return false
}
func (h *fakeHost) Has(name string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hasLocked(name)
}
func (h *fakeHost) ReadFile(path string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c, ok := h.files[path]; ok {
		return []byte(c), nil
	}
	return nil, os.ErrNotExist
}
func (h *fakeHost) ReadUserFile(root, rel string) ([]byte, error) {
	return h.ReadFile(root + "/" + rel)
}
func (h *fakeHost) WriteFile(path string, data []byte, _ os.FileMode) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[path] = string(data)
	h.calls = append(h.calls, "write "+path)
	return nil
}
func (h *fakeHost) Remove(path string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.files, path)
	h.calls = append(h.calls, "remove "+path)
	return nil
}
func (h *fakeHost) Exists(path string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.files[path]; ok {
		return true
	}
	for f := range h.files {
		if strings.HasPrefix(f, strings.TrimRight(path, "/")+"/") {
			return true
		}
	}
	return false
}
func (h *fakeHost) Glob(pattern string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[string]bool{}
	depth := strings.Count(pattern, "/")
	for f := range h.files {
		// Match the file itself or any directory above it.
		parts := strings.Split(f, "/")
		if len(parts)-1 < depth {
			continue
		}
		candidate := strings.Join(parts[:depth+1], "/")
		if ok, _ := filepath.Match(pattern, candidate); ok {
			seen[candidate] = true
		}
	}
	out := make([]string, 0, len(seen))
	for f := range seen {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}
func (h *fakeHost) ReadDir(path string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[string]bool{}
	prefix := strings.TrimRight(path, "/") + "/"
	for f := range h.files {
		if rest, ok := strings.CutPrefix(f, prefix); ok {
			seen[strings.Split(rest, "/")[0]] = true
		}
	}
	out := make([]string, 0, len(seen))
	for f := range seen {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}
func (h *fakeHost) UID() int    { return h.uid }
func (h *fakeHost) Admin() bool { return h.admin }
