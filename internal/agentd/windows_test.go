package agentd

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"forestmdm/internal/core"
)

// What the inventory script prints on an invented Windows computer.
const fxWinInventory = "WARNING: something PowerShell felt like saying\r\n" +
	`{"cs":{"Manufacturer":"Example Corp","Model":"Example Book 14","User":"EXAMPLE-PC\\river","Memory":17179869184,"Cores":8},` +
	`"serial":"SER-0005","uuid":"0a0b0c0d-0000-4000-8000-00000000ef05",` +
	`"os":{"Caption":"Microsoft Windows 11 Pro","Version":"10.0.99999","Build":"99999","Boot":1000000000},` +
	`"cv":{"DisplayVersion":"99H2","UBR":1234},"cpu":"Example(R)  Core(TM)   x9-0000","disk":{"Size":511000000000,"Free":200000000000},` +
	`"battery":77,"last_user":".\\sky","bitlocker":1,` +
	`"firewall":[{"Name":"Domain","Enabled":true,"Inbound":"NotConfigured"},{"Name":"Private","Enabled":true,"Inbound":"Block"},{"Name":"Public","Enabled":true,"Inbound":"Block"}],` +
	`"secure_boot":true,"au":{"NoAutoUpdate":null,"AUOptions":null,"StartMode":"Manual"},"inactivity":600,"pending":3,` +
	`"software":[{"Name":"Example Editor","Version":"1.2.3","Publisher":"Example Corp","Msi":true},{"Name":"Example Tool","Version":"","Publisher":"","Msi":false}]}` + "\r\n"

func TestWindowsInventory(t *testing.T) {
	h := newFakeHost()
	h.cmd("powershell script:Win32_ComputerSystem", fxWinInventory)
	w := &windowsOS{h: h}
	ctx := context.Background()
	if id := w.Identity(ctx); id != (Identity{Serial: "SER-0005", HardwareUUID: "0A0B0C0D-0000-4000-8000-00000000EF05", Model: "Example Book 14", Manufacturer: "Example Corp"}) {
		t.Fatalf("identity: %+v", id)
	}
	inv, err := parseWinInventory(fxWinInventory)
	if err != nil {
		t.Fatal(err)
	}
	f := winFacts(inv, time.Unix(1000003600, 0))
	want := core.Facts{OSName: "Windows 11 Pro", OSVersion: "10.0.99999.1234", OSBuild: "99999.1234", Kernel: "10.0.99999", CPU: "Example(R) Core(TM) x9-0000",
		CPUCores: 8, MemoryBytes: 17179869184, DiskTotalBytes: 511000000000, DiskFreeBytes: 200000000000, BatteryPercent: ptr(77),
		DiskEncrypted: ptr(true), FirewallEnabled: ptr(true), ScreenLock: ptr(true), SecureBoot: ptr(true), AutoUpdates: ptr(true),
		UpdatesPending: ptr(3), LastUser: `EXAMPLE-PC\river`, UptimeSeconds: 3600, Extra: map[string]any{"display_version": "99H2"}}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("facts:\n got %s\nwant %s", jsonOf(f), jsonOf(want))
	}
	if got, err := w.Software(ctx); err != nil || !reflect.DeepEqual(got, []core.Software{
		{Name: "Example Editor", Version: "1.2.3", Vendor: "Example Corp", Source: "msi"}, {Name: "Example Tool", Source: "exe"}}) {
		t.Fatalf("software: %s", jsonOf(got))
	}
	// One script run serves identity, facts and software.
	if n := len(h.ran("powershell")); n != 1 {
		t.Fatalf("the inventory script should run once per pass, ran %d times", n)
	}

	// Parts the script could not read stay unknown.
	inv, err = parseWinInventory(`{"cs":null,"os":{"Caption":"Microsoft Windows 10 Home","Version":"10.0.11111","Build":"11111","Boot":0},"bitlocker":2,"firewall":[{"Name":"Public","Enabled":false,"Inbound":"Allow"}],"au":{"NoAutoUpdate":1,"AUOptions":null,"StartMode":"Auto"},"software":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	f = winFacts(inv, time.Unix(1000003600, 0))
	if f.OSName != "Windows 10 Home" || f.DiskEncrypted != nil || f.SecureBoot != nil || f.ScreenLock != nil || f.BatteryPercent != nil || f.UpdatesPending != nil ||
		f.FirewallEnabled == nil || *f.FirewallEnabled || f.AutoUpdates == nil || *f.AutoUpdates || f.UptimeSeconds != 0 {
		t.Fatalf("sparse inventory: %s", jsonOf(f))
	}
	if _, err := parseWinInventory("Access is denied.\r\n"); err == nil {
		t.Fatal("output without JSON is an error, not an empty inventory")
	}
	if !inv.Software.known || len(winSoftware(inv)) != 0 {
		t.Fatalf("a computer with no programs has an empty list, not a failure: %+v", inv.Software)
	}
	failed := &windowsOS{h: newFakeHost()}
	if f := failed.Facts(ctx); !reflect.DeepEqual(f, core.Facts{}) {
		t.Fatalf("a failed inventory script must report nothing rather than guesses: %s", jsonOf(f))
	}
	if list, err := failed.Software(ctx); err == nil {
		t.Fatalf("a failed inventory script has no software list at all, got %v", list)
	}
}

func TestWindowsParsers(t *testing.T) {
	reg := "\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\Microsoft\\Windows\\WindowsUpdate\\AU\r\n    NoAutoUpdate    REG_DWORD    0x1\r\n    AUOptions    REG_DWORD    0x2\r\n    Name    REG_SZ    text\r\n\r\n"
	if n, ok := parseRegDword(reg, "noautoupdate"); !ok || n != 1 {
		t.Errorf("NoAutoUpdate: %d %v", n, ok)
	}
	if n, ok := parseRegDword(reg, "AUOptions"); !ok || n != 2 {
		t.Errorf("AUOptions: %d %v", n, ok)
	}
	if _, ok := parseRegDword(reg, "Name"); ok {
		t.Error("a string value is not a DWORD")
	}
	if _, ok := parseRegDword(reg, "Missing"); ok {
		t.Error("a missing value")
	}
	sec := parseSecedit("MinimumPasswordLength = 8\r\nPasswordComplexity = 1\r\nMaximumPasswordAge = 42\r\nPasswordHistorySize = 0\r\nLockoutBadCount = 0\r\n")
	if detail, ok := winPasscodeMeets(sec, &core.PasscodePolicy{Required: true, MinLength: 8, RequireComplex: true, MaxAgeDays: 90}); !ok {
		t.Errorf("policy that is met: %q", detail)
	}
	detail, ok := winPasscodeMeets(sec, &core.PasscodePolicy{MinLength: 12, History: 5, MaxFailedAttempts: 10})
	if ok || !strings.Contains(detail, "minimum password length is 8") || !strings.Contains(detail, "history is 0") || !strings.Contains(detail, "10 failed attempts") || !strings.Contains(detail, "does not change it") {
		t.Errorf("policy that is not met: %q", detail)
	}
	if _, ok := winPasscodeMeets(map[string]int{}, &core.PasscodePolicy{Required: true}); ok {
		t.Error("an unreadable password policy must not count as met")
	}
	// secedit writes UTF-16 with a byte order mark.
	if s := decodeUTF16([]byte{0xFF, 0xFE, 'O', 0, 'K', 0, 0xE9, 0}); s != "OKé" {
		t.Errorf("UTF-16: %q", s)
	}
	if ok, problem := winFirewallMeets([]winFirewallProfile{{"Domain", true, "Block"}, {"Public", false, "Block"}}, false); ok || !strings.Contains(problem, "Public") {
		t.Errorf("a profile that is off: %v %q", ok, problem)
	}
	if ok, problem := winFirewallMeets([]winFirewallProfile{{"Public", true, "Allow"}}, true); ok || !strings.Contains(problem, "allowed by default") {
		t.Errorf("inbound allowed: %v %q", ok, problem)
	}
}

// fakeRegistry answers reg.exe for the values a test sets.
type fakeRegistry struct {
	h      *fakeHost
	values map[string]int // "KEY\NAME"
	stuck  map[string]bool
}

func newFakeRegistry(h *fakeHost, values map[string]int) *fakeRegistry {
	r := &fakeRegistry{h: h, values: values, stuck: map[string]bool{}}
	h.cmd("reg", "")
	h.onRun = func(h *fakeHost, cmd string) {
		f := strings.Fields(cmd)
		if len(f) < 5 || f[0] != "reg" {
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		id := f[2] + `\` + f[4]
		switch f[1] {
		case "query":
			if v, ok := r.values[id]; ok {
				h.cmds[cmd] = fakeOut{out: "\r\n" + f[2] + "\r\n    " + f[4] + "    REG_DWORD    0x" + strconv.FormatInt(int64(v), 16) + "\r\n"}
			} else {
				h.cmds[cmd] = fakeOut{out: "ERROR: The system was unable to find the specified registry key or value.\r\n", code: 1}
			}
		case "add":
			h.cmds[cmd] = fakeOut{out: "ok"}
			if n, err := strconv.Atoi(f[8]); err == nil && !r.stuck[id] {
				r.values[id] = n
			}
		case "delete":
			h.cmds[cmd] = fakeOut{out: "ok"}
			if !r.stuck[id] {
				delete(r.values, id)
			}
		}
	}
	return r
}

func TestWindowsPoliciesRememberAndRestore(t *testing.T) {
	ctx := context.Background()
	updates := &core.PolicySpec{OSUpdates: &core.OSUpdatePolicy{AutoInstall: true}}
	h := newFakeHost()
	reg := newFakeRegistry(h, map[string]int{regAU + `\NoAutoUpdate`: 1})
	w := &windowsOS{h: h}

	mem := memory{}
	if detail, ok := w.Apply(ctx, setOSUpdates, updates, rbOf(mem)); !ok || !reflect.DeepEqual(mem, memory{"NoAutoUpdate": "1", "AUOptions": "unset"}) {
		t.Fatalf("updates: %v %q %v", ok, detail, mem)
	}
	if reg.values[regAU+`\NoAutoUpdate`] != 0 || reg.values[regAU+`\AUOptions`] != 4 {
		t.Fatalf("registry after applying: %v", reg.values)
	}
	// A restore that does not hold keeps its note and is reported.
	reg.stuck[regAU+`\NoAutoUpdate`] = true
	if err := w.Revert(ctx, setOSUpdates, rbOf(mem)); err == nil || !reflect.DeepEqual(mem, memory{"NoAutoUpdate": "1"}) {
		t.Fatalf("a failed restore: %v %v", err, mem)
	}
	reg.stuck = map[string]bool{}
	if err := w.Revert(ctx, setOSUpdates, rbOf(mem)); err != nil || len(mem) != 0 {
		t.Fatalf("the second try: %v %v", err, mem)
	}
	if _, set := reg.values[regAU+`\AUOptions`]; set || reg.values[regAU+`\NoAutoUpdate`] != 1 {
		t.Fatalf("revert must restore the old value and delete the one that was not set: %v", reg.values)
	}

	lock := memory{}
	if detail, ok := w.Apply(ctx, setScreenLock, &core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 10}}, rbOf(lock)); !ok || lock["InactivityTimeoutSecs"] != "unset" || reg.values[regSystem+`\InactivityTimeoutSecs`] != 600 {
		t.Fatalf("screen lock: %v %q %v", ok, detail, lock)
	}
	if err := w.Revert(ctx, setScreenLock, rbOf(lock)); err != nil || len(lock) != 0 {
		t.Fatalf("revert: %v %v", err, lock)
	}
	if _, set := reg.values[regSystem+`\InactivityTimeoutSecs`]; set {
		t.Fatal("revert must remove the inactivity limit the agent set")
	}

	// A computer with no update policy is already fine and is not touched.
	h2 := newFakeHost()
	newFakeRegistry(h2, map[string]int{})
	mem2 := memory{}
	if _, ok := (&windowsOS{h: h2}).Apply(ctx, setOSUpdates, updates, rbOf(mem2)); !ok || len(mem2) != 0 || len(h2.ran("reg add")) != 0 {
		t.Fatalf("no policy present: %v", mem2)
	}
	// A policy written back by something stronger: the agent does not claim success.
	h3 := newFakeHost()
	r3 := newFakeRegistry(h3, map[string]int{regAU + `\AUOptions`: 2})
	r3.stuck[regAU+`\AUOptions`] = true
	if detail, ok := (&windowsOS{h: h3}).Apply(ctx, setOSUpdates, updates, rbOf(memory{})); ok || !strings.Contains(detail, "did not hold") {
		t.Fatalf("a setting that does not hold: %v %q", ok, detail)
	}
	// A disabled update service: reported, never re-enabled, and nothing else is changed.
	h4 := newFakeHost()
	newFakeRegistry(h4, map[string]int{regWU + `\Start`: 4})
	if detail, ok := (&windowsOS{h: h4}).Apply(ctx, setOSUpdates, updates, rbOf(memory{})); ok || !strings.Contains(detail, "sc config wuauserv") || len(h4.ran("reg add")) != 0 {
		t.Fatalf("disabled update service: %v %q", ok, detail)
	}
}

// The inventory and the policy decide "are automatic updates off" in one place.
func TestWindowsAutoUpdateDecision(t *testing.T) {
	for _, c := range []struct {
		noAuto, opt *int
		disabled    bool
		off         bool
	}{
		{nil, nil, false, false},
		{ptr(0), ptr(4), false, false},
		{ptr(1), nil, false, true},
		{nil, ptr(2), false, true}, // notify only
		{nil, ptr(3), false, true}, // download, do not install
		{nil, ptr(5), false, false},
		{nil, nil, true, true},
	} {
		if off, why := winAutoUpdatesOff(c.noAuto, c.opt, c.disabled); off != c.off || (off && why == "") {
			t.Errorf("%s %s disabled=%v: off=%v %q", jsonOf(c.noAuto), jsonOf(c.opt), c.disabled, off, why)
		}
	}
	// The fact follows the same rule: a notify-only policy is "off".
	inv, err := parseWinInventory(`{"au":{"NoAutoUpdate":null,"AUOptions":2,"StartMode":"Manual"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if f := winFacts(inv, time.Now()); f.AutoUpdates == nil || *f.AutoUpdates {
		t.Fatal("a policy that only notifies must not be reported as automatic updates")
	}
}

// Windows PowerShell 5.1 prints a one-item list as the item and an empty one
// as null unless forced. Every shape is read, and null stays "not collected".
func TestWindowsListShapes(t *testing.T) {
	for doc, want := range map[string]int{
		`{"software":[],"firewall":[]}`: 0,
		`{"software":{"Name":"Example Editor","Version":"1","Publisher":"","Msi":false},"firewall":{"Name":"Public","Enabled":true,"Inbound":"Block"}}`:    1,
		`{"software":[{"Name":"Example Editor"},{"Name":"Example Tool"}],"firewall":[{"Name":"Public","Enabled":true},{"Name":"Private","Enabled":true}]}`: 2,
	} {
		inv, err := parseWinInventory(doc)
		if err != nil || !inv.Software.known || len(inv.Software.items) != want || !inv.Firewall.known || len(inv.Firewall.items) != want {
			t.Errorf("%s: %v %+v %+v", doc, err, inv.Software, inv.Firewall)
		}
	}
	for _, doc := range []string{`{"software":null,"firewall":null}`, `{}`} {
		inv, err := parseWinInventory(doc)
		if err != nil || inv.Software.known || inv.Firewall.known {
			t.Errorf("%s must leave both lists unknown: %v", doc, err)
		}
		if f := winFacts(inv, time.Now()); f.FirewallEnabled != nil {
			t.Errorf("%s: an unknown firewall list is not a firewall that is off", doc)
		}
	}
	// One firewall profile, printed as a bare object, is still read.
	h := newFakeHost()
	h.cmd("powershell script:Get-NetFirewallProfile", `{"Name":"Public","Enabled":true,"Inbound":"Block"}`)
	if detail, ok := (&windowsOS{h: h}).Apply(context.Background(), setFirewall, &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true, BlockIncoming: true}}, rbOf(memory{})); !ok {
		t.Fatalf("a single profile: %q", detail)
	}
}

// The real thing, where a PowerShell is at hand: the script's own List
// function keeps no item, one item and several items as arrays.
func TestWindowsInventoryScriptForcesArrays(t *testing.T) {
	pwsh := findPowerShell(t)
	i := strings.Index(winInventoryScript, "Part 'cs'")
	if i < 0 {
		t.Fatal("the inventory script changed shape; update this test")
	}
	script := winInventoryScript[:i] +
		"List 'none' { }\nList 'one' { @{ Name = 'a' } }\nList 'two' { @{ Name = 'a' }; @{ Name = 'b' } }\nList 'boom' { throw 'no' }\n" +
		"ConvertTo-Json -InputObject $r -Depth 5 -Compress\n"
	out := runPowerShell(t, pwsh, script)
	var got map[string]winList[struct{ Name string }]
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var raw map[string]json.RawMessage
	_ = json.Unmarshal([]byte(strings.TrimSpace(out)), &raw)
	for name, want := range map[string]int{"none": 0, "one": 1, "two": 2} {
		if !strings.HasPrefix(string(raw[name]), "[") || !got[name].known || len(got[name].items) != want {
			t.Errorf("%s: printed as %s", name, raw[name])
		}
	}
	if got["boom"].known {
		t.Errorf("a part that failed must be null, printed as %s", raw["boom"])
	}
}

// The helper that removes the program after it has ended copes with spaces
// and quotes in the path, which a cmd.exe command line did not.
func TestWindowsRemoveScript(t *testing.T) {
	pwsh := findPowerShell(t)
	dir := filepath.Join(t.TempDir(), "Program Files", "it's Forest")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "forest-agent.exe")
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-EncodedCommand", psEncoded(winRemoveScript(path)))
	cmd.Env = append(os.Environ(), "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the file is still there: %v", err)
	}
}

func findPowerShell(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"powershell", "pwsh"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("no PowerShell on this computer")
	return ""
}

func runPowerShell(t *testing.T, pwsh, script string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "test.ps1")
	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-File", file)
	cmd.Env = append(os.Environ(), "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("powershell: %v", err)
	}
	return string(out)
}
