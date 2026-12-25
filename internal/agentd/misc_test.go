package agentd

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/core"
)

// The server declares wire.Settings; the agent's code handles SettingsFor.
// They must be the same list, or the server would send the agent policy
// sections it ignores, or hold back ones it enforces.
func TestDeclaredSettingsMatchTheCode(t *testing.T) {
	for _, p := range []core.Platform{core.Linux, core.MacOS, core.Windows} {
		if got, want := SettingsFor(p), wire.Settings(p); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the agent handles %v but the server declares %v", p, got, want)
		}
	}
	for _, s := range wire.Settings(core.MacOS) {
		if s == "passcode" {
			t.Error("macOS must not declare passcode: the agent cannot check it there")
		}
	}
	for _, p := range []core.Platform{core.Linux, core.MacOS, core.Windows} {
		for _, s := range wire.Settings(p) {
			if s == "wifi" || s == "custom" {
				t.Errorf("%s declares %s, which carries secrets the agent does not apply", p, s)
			}
		}
	}
}

// ---- property lists ----

// bplistOf builds a small binary property list (strings of at most 14 bytes).
func bplistOf(id string) []byte {
	var objs [][]byte
	str := func(s string) []byte { return append([]byte{0x50 | byte(len(s))}, s...) }
	objs = append(objs,
		[]byte{0xD4, 1, 2, 3, 4, 5, 6, 7, 8}, // dict with 4 entries: keys 1-4, values 5-8
		str("CFBundleIdenti"), str("n"), str("ok"), str("list"),
		str(id), []byte{0x10, 7}, []byte{0x09}, []byte{0xA1, 5})
	out := []byte("bplist00")
	var offsets []int
	for _, o := range objs {
		offsets = append(offsets, len(out))
		out = append(out, o...)
	}
	table := len(out)
	for _, off := range offsets {
		out = append(out, byte(off))
	}
	trailer := make([]byte, 32)
	trailer[6], trailer[7] = 1, 1
	binary.BigEndian.PutUint64(trailer[8:], uint64(len(objs)))
	binary.BigEndian.PutUint64(trailer[16:], 0)
	binary.BigEndian.PutUint64(trailer[24:], uint64(table))
	return append(out, trailer...)
}

func TestPlist(t *testing.T) {
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Name</key><string>Example &amp; Co</string>
  <key>On</key><true/><key>Off</key><false/>
  <key>Count</key><integer>42</integer>
  <key>Ratio</key><real>1.5</real>
  <key>When</key><date>2001-01-01T00:00:00Z</date>
  <key>Blob</key><data>aGVsbG8=</data>
  <key>List</key><array><string>a</string><dict><key>k</key><string>v</string></dict></array>
</dict></plist>`
	m := plistDict([]byte(xml))
	if m == nil || plistString(m, "Name") != "Example & Co" || m["Count"] != int64(42) || m["Ratio"] != 1.5 || string(m["Blob"].([]byte)) != "hello" {
		t.Fatalf("xml plist: %#v", m)
	}
	if on, ok := plistBool(m, "On"); !ok || !on {
		t.Error("true")
	}
	if off, ok := plistBool(m, "Off"); !ok || off {
		t.Error("false")
	}
	if _, ok := plistBool(m, "Missing"); ok {
		t.Error("a missing key is not false")
	}
	if list, _ := m["List"].([]any); len(list) != 2 || list[1].(map[string]any)["k"] != "v" {
		t.Errorf("array: %#v", m["List"])
	}

	b := plistDict(bplistOf("test.ex.app"))
	if b == nil || plistString(b, "CFBundleIdenti") != "test.ex.app" || b["n"] != int64(7) || b["ok"] != true {
		t.Fatalf("binary plist: %#v", b)
	}
	if list, _ := b["list"].([]any); len(list) != 1 || list[0] != "test.ex.app" {
		t.Errorf("binary array: %#v", b["list"])
	}

	// Hostile or damaged files are refused, quickly, without a panic.
	good := bplistOf("x")
	huge := append([]byte(nil), good...)
	// Turn the dictionary marker into "length follows as a 64-bit integer" with an absurd length.
	evil := append([]byte("bplist00"), 0xDF, 0x13, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF)
	evilOff := len(evil)
	evil = append(evil, 8)
	tr := make([]byte, 32)
	tr[6], tr[7] = 1, 8
	binary.BigEndian.PutUint64(tr[8:], 1)
	binary.BigEndian.PutUint64(tr[24:], uint64(evilOff))
	evil = append(evil, tr...)
	selfRef := append([]byte("bplist00"), 0xA1, 0) // an array that contains itself
	selfOff := len(selfRef)
	selfRef = append(selfRef, 8)
	tr2 := make([]byte, 32)
	tr2[6], tr2[7] = 1, 1
	binary.BigEndian.PutUint64(tr2[8:], 1)
	binary.BigEndian.PutUint64(tr2[24:], uint64(selfOff))
	selfRef = append(selfRef, tr2...)
	for name, data := range map[string][]byte{"cut short": huge[:len(huge)-10], "absurd length": evil, "self reference": selfRef,
		"empty": {}, "header only": []byte("bplist00"), "not xml": []byte("<plist><dict><key>a</key>"), "garbage": bytes.Repeat([]byte{0xFF}, 64)} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if v, err := parsePlist(data); err == nil {
				if _, isMap := v.(map[string]any); isMap && name != "not xml" {
					t.Errorf("%s: accepted as a dictionary", name)
				}
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the parser did not come back", name)
		}
	}
}

// ---- scripts and output ----

func TestInterpreterCommand(t *testing.T) {
	cases := []struct {
		goos, interpreter, source string
		name, ext                 string
		fails                     bool
	}{
		{"linux", "", "echo hi", "sh", ".sh", false},
		{"darwin", "", "#!/usr/bin/env python3\nprint(1)", "", "", false},
		{"linux", "Bash", "echo hi", "bash", ".sh", false},
		{"windows", "", "Write-Host hi", "powershell.exe", ".ps1", false},
		{"windows", "cmd", "echo hi", "cmd.exe", ".cmd", false},
		{"windows", "sh", "echo hi", "", "", true},
		{"linux", "cmd", "echo hi", "", "", true},
		{"linux", "ruby", "puts 1", "", "", true},
		{"linux", "python", "print(1)", "python3", ".py", false},
	}
	for _, c := range cases {
		name, _, ext, err := interpreterCommand(c.goos, c.interpreter, c.source)
		if (err != nil) != c.fails || name != c.name || ext != c.ext {
			t.Errorf("%s/%q: got %q %q %v", c.goos, c.interpreter, name, ext, err)
		}
	}
}

func TestRunScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	dir := filepath.Join(t.TempDir(), "tmp")
	ctx := context.Background()
	r := runScript(ctx, scriptSpec{Source: "echo out; echo err >&2; exit 7", TmpDir: dir})
	if r.ExitCode != 7 || r.Err != "" || !strings.Contains(r.Output, "out") || !strings.Contains(r.Output, "err") {
		t.Fatalf("exit status and output: %+v", r)
	}
	if r := runScript(ctx, scriptSpec{Source: "#!/bin/sh\necho from-shebang", TmpDir: dir}); r.ExitCode != 0 || strings.TrimSpace(r.Output) != "from-shebang" {
		t.Fatalf("shebang: %+v", r)
	}
	// A script that outlives its time is stopped, together with what it started.
	start := time.Now()
	r = runScript(ctx, scriptSpec{Source: "sleep 30 & sleep 30", TmpDir: dir, Timeout: 300 * time.Millisecond})
	if r.Err == "" || !strings.Contains(r.Err, "stopped") || time.Since(start) > 10*time.Second {
		t.Fatalf("timeout: %+v after %s", r, time.Since(start))
	}
	// Endless output is cut, keeping the start and the end.
	r = runScript(ctx, scriptSpec{Source: "echo FIRST; i=0; while [ $i -lt 40000 ]; do echo 0123456789012345678901234567890123456789; i=$((i+1)); done; echo LAST", TmpDir: dir})
	if len(r.Output) > 300<<10 || !strings.HasPrefix(r.Output, "FIRST") || !strings.HasSuffix(strings.TrimSpace(r.Output), "LAST") || !strings.Contains(r.Output, "left out") {
		t.Fatalf("capped output: %d bytes, starts %q", len(r.Output), r.Output[:min(len(r.Output), 20)])
	}
	if r := runScript(ctx, scriptSpec{Source: "puts 1", Interpreter: "ruby", TmpDir: dir}); r.Err == "" {
		t.Fatal("an unknown interpreter must fail with a reason")
	}
	// The script file is private while it runs and gone afterwards.
	r = runScript(ctx, scriptSpec{Source: `ls -l "$0" | cut -c1-10`, TmpDir: dir})
	if strings.TrimSpace(r.Output) != "-rwx------" {
		t.Fatalf("script file mode: %q", r.Output)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("scripts left behind: %v", left)
	}
	// A state directory given as a relative path (found by running the agent for real).
	t.Chdir(t.TempDir())
	if r := runScript(ctx, scriptSpec{Source: "echo relative-ok", TmpDir: "state/tmp"}); r.ExitCode != 0 || strings.TrimSpace(r.Output) != "relative-ok" {
		t.Fatalf("relative directory: %+v", r)
	}
}

func TestCommandsFailCleanly(t *testing.T) {
	pc := newFakeComputer()
	a := &Agent{plat: pc, log: slog.New(slog.NewTextHandler(io.Discard, nil)), dir: t.TempDir()}
	ctx := context.Background()
	if r := a.runCommand(ctx, wire.Command{ID: "c1", Type: "install_app"}); r.OK || !strings.Contains(r.Error, `does not know the command "install_app"`) {
		t.Fatalf("unknown command: %+v", r)
	}
	if r := a.runCommand(ctx, wire.Command{Type: core.CmdRunScript, Payload: []byte(`{"script":"  "}`)}); r.OK || !strings.Contains(r.Error, "no script") {
		t.Fatalf("empty script: %+v", r)
	}
	if r := a.runCommand(ctx, wire.Command{Type: core.CmdRunScript, Payload: []byte(`not json`)}); r.OK {
		t.Fatalf("bad payload: %+v", r)
	}
	if r := a.runCommand(ctx, wire.Command{Type: core.CmdMessage, Payload: []byte(`{}`)}); r.OK || !strings.Contains(r.Error, "no message text") {
		t.Fatalf("empty message: %+v", r)
	}
	if r := a.runCommand(ctx, wire.Command{Type: core.CmdLock}); !r.OK || r.Output != "locked" {
		t.Fatalf("lock: %+v", r)
	}
	// A collector that panics costs one command, not the agent.
	a.plat = panicky{pc}
	if r := a.runCommand(ctx, wire.Command{Type: core.CmdLock}); r.OK || !strings.Contains(r.Error, "internal error") {
		t.Fatalf("panic: %+v", r)
	}
}

type panicky struct{ *fakeComputer }

func (panicky) Lock(context.Context) (string, error) { panic("boom") }

func TestBackoffAndJitter(t *testing.T) {
	// The n-th wait lies between half and all of base*2^(n-1), capped.
	for n := 1; n < 40; n++ {
		ceiling := 5 * time.Minute
		if n < 9 {
			ceiling = min(2*time.Second<<(n-1), ceiling)
		}
		for range 20 {
			if d := backoff(n, 2*time.Second, 5*time.Minute); d < ceiling/2 || d > ceiling {
				t.Fatalf("backoff(%d) = %s, want %s..%s", n, d, ceiling/2, ceiling)
			}
		}
	}
	different := false
	first := jitter(time.Minute)
	for range 50 {
		d := jitter(time.Minute)
		if d < 54*time.Second || d > 66*time.Second {
			t.Fatalf("jitter out of range: %s", d)
		}
		different = different || d != first
	}
	if !different {
		t.Fatal("jitter never varied")
	}
}

func TestLogFileStaysBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "agent.log")
	l, err := openLogFile(path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	line := []byte(strings.Repeat("x", 99) + "\n")
	for range 100 {
		if _, err := l.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	l.Close()
	total := int64(0)
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		info, _ := e.Info()
		total += info.Size()
	}
	if len(entries) != 2 || total > 2000 || total < 1000 {
		t.Fatalf("log files: %d files, %d bytes", len(entries), total)
	}
	// It appends after a restart instead of starting over.
	l, _ = openLogFile(path, 1000)
	before, _ := os.Stat(path)
	_, _ = l.Write([]byte("more\n"))
	l.Close()
	if after, _ := os.Stat(path); after.Size() != before.Size()+5 && after.Size() != 5 {
		t.Fatalf("append: %d -> %d", before.Size(), after.Size())
	}
}

func TestNormalizeSoftwareAndInstallID(t *testing.T) {
	got := normalizeSoftware([]core.Software{{Name: " b ", Source: "deb"}, {Name: "a", Source: "deb", Version: "2"}, {Name: "a", Source: "deb", Version: "2"},
		{Name: "", Version: "1"}, {Name: "z", Source: "app"}, {Name: strings.Repeat("n", 500), Source: "rpm"}, {Name: "bad\xffname", Source: "rpm"}})
	if len(got) != 5 || got[0].Name != "z" || got[1].Name != "a" || got[2].Name != "b" || len(got[4].Name) != 200 || got[3].Name != "badname" {
		t.Fatalf("normalized: %s", jsonOf(got))
	}
	seen := map[string]bool{}
	for range 100 {
		id := newInstallID()
		if len(id) != 32 || seen[id] {
			t.Fatalf("install ids must be random: %q", id)
		}
		seen[id] = true
	}
	for in, ok := range map[string]bool{"https://mdm.example.test": true, "https://mdm.example.test:8443/": true, "http://127.0.0.1:8080": true,
		"mdm.example.test": false, "ftp://mdm.example.test": false, "https://user:pw@mdm.example.test": false, "https://mdm.example.test/?a=1": false, "": false} {
		if _, err := normalizeServerURL(in); (err == nil) != ok {
			t.Errorf("normalizeServerURL(%q): %v", in, err)
		}
	}
	if virtualInterface("eth0") || virtualInterface("en0") || !virtualInterface("docker0") || !virtualInterface("veth1a2b") {
		t.Error("virtual interfaces")
	}
}

func TestScriptDue(t *testing.T) {
	now := time.Now()
	s := core.PolicyScript{Name: "x", Run: "true"}
	ok := &scriptRecord{Hash: scriptHash(s), RanAt: now.Add(-48 * time.Hour), OK: true}
	if !scriptDue(s, nil, now) || scriptDue(s, ok, now) {
		t.Fatal("a script runs once per version of its text")
	}
	changed := s
	changed.Run = "false"
	if !scriptDue(changed, ok, now) {
		t.Fatal("changed text runs again")
	}
	every := s
	every.IntervalMinutes = 60
	if !scriptDue(every, ok, now) || scriptDue(every, &scriptRecord{Hash: scriptHash(every), RanAt: now.Add(-10 * time.Minute), OK: true}, now) {
		t.Fatal("interval")
	}
	failed := &scriptRecord{Hash: scriptHash(s), RanAt: now.Add(-2 * time.Hour), Attempts: 1}
	if !scriptDue(s, failed, now) {
		t.Fatal("a failed script is tried again later")
	}
	failed.RanAt = now.Add(-time.Minute)
	if scriptDue(s, failed, now) {
		t.Fatal("but not right away")
	}
	failed.RanAt, failed.Attempts = now.Add(-48*time.Hour), scriptMaxAttempts
	if scriptDue(s, failed, now) {
		t.Fatal("and not forever")
	}
}
