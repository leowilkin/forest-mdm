//go:build !windows

package agentd

import (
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
