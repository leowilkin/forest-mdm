//go:build windows

package agentd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Finding 18: a directory the installer did not create is never removed. This
// test only runs on Windows.
func TestMakePrivateDirNeverRemoves(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Forest")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dir, "somebody-elses-file.txt")
	if err := os.WriteFile(keep, []byte("important"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A directory made the ordinary way inherits its access list, so it is
	// not one the installer made.
	if privateDirOK(dir) {
		t.Skip("the temporary directory is already restricted to SYSTEM and Administrators")
	}
	err := makePrivateDir(dir)
	if err == nil || !strings.Contains(err.Error(), "run the installer again") {
		t.Fatalf("a directory that is not the installer's must be refused with what to do, got %v", err)
	}
	if b, rerr := os.ReadFile(keep); rerr != nil || string(b) != "important" {
		t.Fatalf("the directory's contents must be untouched: %v", rerr)
	}
	// A path that does not exist yet is created restricted (needs an administrator).
	fresh := filepath.Join(t.TempDir(), "Fresh")
	if err := makePrivateDir(fresh); err == nil && !privateDirOK(fresh) {
		t.Fatal("a directory the installer made must be restricted")
	}
}
