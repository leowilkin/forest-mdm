//go:build !windows

package agentd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ---- reading files as root ----

func TestReadFileRefusesWhatCouldHangOrMislead(t *testing.T) {
	dir := t.TempDir()
	h := &osHost{}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("cannot make a FIFO here:", err)
	}
	done := make(chan error, 1)
	go func() { _, err := h.ReadFile(fifo); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a FIFO must be refused")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a FIFO must not block")
	}
	if _, err := h.ReadFile(dir); err == nil {
		t.Fatal("a directory is not a file")
	}
	big := filepath.Join(dir, "big")
	f, _ := os.Create(big)
	_ = f.Truncate(maxReadFile + 1)
	f.Close()
	if _, err := h.ReadFile(big); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("an oversized file must be refused: %v", err)
	}

	// A user's folder: links are not followed, at any depth.
	secret := filepath.Join(dir, "secret")
	_ = os.WriteFile(secret, []byte("root only"), 0o600)
	apps := filepath.Join(dir, "home", "Applications")
	_ = os.MkdirAll(filepath.Join(apps, "Real.app", "Contents"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "Real.app", "Contents", "Info.plist"), []byte("real"), 0o644)
	_ = os.MkdirAll(filepath.Join(apps, "LinkedFile.app", "Contents"), 0o755)
	_ = os.Symlink(secret, filepath.Join(apps, "LinkedFile.app", "Contents", "Info.plist"))
	_ = os.MkdirAll(filepath.Join(dir, "elsewhere", "Contents"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "elsewhere", "Contents", "Info.plist"), []byte("elsewhere"), 0o644)
	_ = os.Symlink(filepath.Join(dir, "elsewhere"), filepath.Join(apps, "LinkedDir.app"))
	if b, err := h.ReadUserFile(apps, "Real.app/Contents/Info.plist"); err != nil || string(b) != "real" {
		t.Fatalf("a real file: %q %v", b, err)
	}
	for _, rel := range []string{"LinkedFile.app/Contents/Info.plist", "LinkedDir.app/Contents/Info.plist", "../secret", "Real.app/../../../secret"} {
		if b, err := h.ReadUserFile(apps, rel); err == nil {
			t.Errorf("%s must be refused, read %q", rel, b)
		}
	}
	linkRoot := filepath.Join(dir, "linkroot")
	_ = os.Symlink(apps, linkRoot)
	if _, err := h.ReadUserFile(linkRoot, "Real.app/Contents/Info.plist"); err == nil {
		t.Error("a linked Applications folder must be refused")
	}
}

// The directories above the program are walked name by name, the way the
// kernel does, so a link on the way is judged as a link.
func TestTrustedPathWalksLinks(t *testing.T) {
	skipWithoutShell(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Getuid())
	if st, err := os.Stat(base); err != nil || st.Sys().(*syscall.Stat_t).Uid != me {
		t.Skip("the temporary directory does not belong to the test's user")
	}
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	mk := func(rel string, mode os.FileMode) string {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := mk("safe/bin", 0o755)
	open := mk("open", 0o777)
	mk("open/bin", 0o755)
	if err := trustedPath(base, good, me); err != nil {
		t.Fatalf("a path of private directories: %v", err)
	}
	if err := trustedPath(base, filepath.Join(open, "bin"), me); err == nil {
		t.Fatal("a directory others can write to is on the way")
	}
	// A link into a private place is fine; a link through a writable one is not.
	link := func(target, rel string) string {
		p := filepath.Join(base, rel)
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if err := trustedPath(base, filepath.Join(link("safe", "to-safe"), "bin"), me); err != nil {
		t.Fatalf("a relative link to a private directory: %v", err)
	}
	if err := trustedPath(base, filepath.Join(link(good, "abs-to-bin")), me); err != nil {
		t.Fatalf("an absolute link to a private directory: %v", err)
	}
	if err := trustedPath(base, filepath.Join(link("open/bin", "to-open")), me); err == nil {
		t.Fatal("a link that leads through a writable directory")
	}
	// ".." in a link cannot climb out of the tree that was checked.
	if err := trustedPath(base, filepath.Join(link("../../../../../../../..", "up"), "safe", "bin"), me); err != nil {
		t.Fatalf("a link full of dots stays inside the base: %v", err)
	}
	if err := trustedPath(base, link(filepath.Dir(base), "outside"), me); err == nil {
		t.Fatal("a link that points outside the tree")
	}
	// A link somebody else owns is refused, whatever it points at: here the
	// expected owner is simply not the one who made the link.
	if err := trustedPath(base, filepath.Join(base, "to-safe", "bin"), me+1); err == nil {
		t.Fatal("ownership must be checked")
	}
	if err := trustedPath(base, "relative/path", me); err == nil {
		t.Fatal("a relative path cannot be judged")
	}
	loop := link("loop-b", "loop-a")
	link("loop-a", "loop-b")
	if err := trustedPath(base, loop, me); err == nil {
		t.Fatal("links in a circle")
	}
}

// An installer started from a script the agent runs restarts the service that
// is running that script. It must outlive the script being stopped, or the
// service would be left down halfway through. The helper is this test binary.
func TestInstallerOutlivesTheScriptThatStartedIt(t *testing.T) {
	if marker := os.Getenv("FOREST_TEST_LEAVE"); marker != "" {
		if os.Getenv("FOREST_TEST_STAY") == "" {
			if os.Getenv(scriptEnv) == "" {
				os.Exit(3)
			}
			_ = leaveScriptGroup()
		}
		time.Sleep(1200 * time.Millisecond)
		fmt.Println("still printing after the reader has gone")
		_ = os.WriteFile(marker, []byte("done"), 0o600)
		os.Exit(0)
	}
	skipWithoutShell(t)
	self, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	run := func(stay string) string {
		dir := t.TempDir()
		marker := filepath.Join(dir, "installed")
		t.Setenv("FOREST_TEST_LEAVE", marker)
		t.Setenv("FOREST_TEST_STAY", stay)
		r := runScript(context.Background(), scriptSpec{TmpDir: filepath.Join(dir, "tmp"), Timeout: 300 * time.Millisecond,
			Source: "'" + self + "' -test.run '^TestInstallerOutlivesTheScriptThatStartedIt$'\n"})
		if r.Err == "" {
			t.Fatalf("the script should have been stopped: %+v", r)
		}
		t.Setenv("FOREST_TEST_LEAVE", "")
		time.Sleep(2500 * time.Millisecond)
		return marker
	}
	if _, err := os.Stat(run("")); err != nil {
		t.Fatalf("the installer was stopped together with the script: %v", err)
	}
	// The control: without leaving, a process the script started is stopped.
	if _, err := os.Stat(run("1")); !os.IsNotExist(err) {
		t.Fatalf("the control process outlived the script (%v), so this test proves nothing", err)
	}
}
