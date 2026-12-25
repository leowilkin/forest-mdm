package agentd

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"forestmdm/internal/core"
)

const fxSPHardware = `{"SPHardwareDataType":[{"_name":"hardware_overview","chip_type":"Example M9","machine_model":"ExampleBook1,1",
"machine_name":"ExampleBook Pro","serial_number":"SER-0003","platform_UUID":"0a0b0c0d-0000-4000-8000-00000000ef01","physical_memory":"16 GB"}]}`

const fxSystemVersion = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>ProductBuildVersion</key>
	<string>99A100</string>
	<key>ProductName</key>
	<string>macOS</string>
	<key>ProductVersion</key>
	<string>99.1</string>
</dict>
</plist>`

const fxSUPlist = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>AutomaticCheckEnabled</key><true/>
	<key>AutomaticallyInstallMacOSUpdates</key><true/>
	<key>LastUpdatesAvailable</key><integer>1</integer>
	<key>RecommendedUpdates</key>
	<array><dict><key>Display Name</key><string>Example Update</string></dict></array>
</dict></plist>`

func appPlist(id, short, build string) string {
	s := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + id + `</string>`
	if short != "" {
		s += `<key>CFBundleShortVersionString</key><string>` + short + `</string>`
	}
	return s + `<key>CFBundleVersion</key><string>` + build + `</string></dict></plist>`
}

func darwinFixture() *fakeHost {
	h := newFakeHost()
	h.cmd("system_profiler SPHardwareDataType -json", fxSPHardware)
	h.cmd("system_profiler SPiBridgeDataType -json", `{"SPiBridgeDataType":[{"ibridge_secure_boot":"Full Security","ibridge_sip":"Enabled"}]}`)
	h.cmd("sysctl kern.osrelease machdep.cpu.brand_string hw.ncpu hw.memsize kern.boottime hw.optional.arm64",
		"kern.osrelease: 99.1.0\nmachdep.cpu.brand_string: Example M9\nhw.ncpu: 10\nhw.memsize: 17179869184\nkern.boottime: { sec = 1000000000, usec = 123 } Sun Sep  9 01:46:40 2001\nhw.optional.arm64: 1\n")
	h.cmd("pmset -g batt", "Now drawing from 'Battery Power'\n -InternalBattery-0 (id=1234567)\t64%; discharging; 4:10 remaining present: true\n")
	h.cmd("stat -f %u %Su /dev/console", "501 river\n")
	h.cmd("fdesetup status", "FileVault is On.\n")
	h.cmd(socketFilterFW+" --getglobalstate", "Firewall is enabled. (State = 1)\n")
	h.cmd("launchctl asuser 501 sudo -u river -- sysadminctl -screenLock status", "2001-01-01 10:00:00.000 sysadminctl[123:456] screenLock delay is immediate\n")
	h.cmd("pmset -g", "System-wide power settings:\nCurrently in use:\n standby              1\n displaysleep         10\n sleep                1 (sleep prevented by example)\n")
	h.cmdFail("launchctl asuser 501 sudo -u river -- defaults -currentHost read com.apple.screensaver idleTime", "The domain/default pair of (com.apple.screensaver, idleTime) does not exist\n", 1)
	h.cmd("csrutil status", "System Integrity Protection status: enabled.\n")
	h.cmd("spctl --status", "assessments enabled\n")
	h.file("/System/Library/CoreServices/SystemVersion.plist", fxSystemVersion)
	h.file(suPrefs+".plist", fxSUPlist)
	return h
}

func TestDarwinIdentityAndFacts(t *testing.T) {
	h := darwinFixture()
	d := &darwinOS{h: h}
	ctx := context.Background()
	if id := d.Identity(ctx); id != (Identity{Serial: "SER-0003", HardwareUUID: "0A0B0C0D-0000-4000-8000-00000000EF01", Model: "ExampleBook Pro (ExampleBook1,1)", Manufacturer: "Apple"}) {
		t.Fatalf("identity: %+v", id)
	}
	f := d.Facts(ctx)
	if f.UptimeSeconds < 700000000 {
		t.Fatalf("uptime from kern.boottime: %d", f.UptimeSeconds)
	}
	f.UptimeSeconds = 0
	want := core.Facts{OSName: "macOS", OSVersion: "99.1", OSBuild: "99A100", Kernel: "99.1.0", Arch: "arm64", CPU: "Example M9", CPUCores: 10,
		MemoryBytes: 17179869184, BatteryPercent: ptr(64), LastUser: "river", DiskEncrypted: ptr(true), FirewallEnabled: ptr(true),
		ScreenLock: ptr(true), SecureBoot: ptr(true), AutoUpdates: ptr(true), UpdatesPending: ptr(1),
		Extra: map[string]any{"firewall_block_all": false, "secure_boot_level": "Full Security", "sip_enabled": true, "gatekeeper_enabled": true}}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("facts:\n got %s\nwant %s", jsonOf(f), jsonOf(want))
	}
	if changed := h.ranWhere(func(c string) bool {
		return strings.HasPrefix(c, "write ") || strings.Contains(c, "defaults write") || strings.Contains(c, "--set")
	}); len(changed) > 0 {
		t.Fatalf("collecting facts changed the system: %v", changed)
	}
}

// At the login window, as a normal user, with tools that fail: unknown stays unknown.
func TestDarwinFactsUnknownStaysNil(t *testing.T) {
	h := newFakeHost()
	h.admin, h.uid = false, 502
	h.cmd("stat -f %u %Su /dev/console", "0 root\n")
	h.cmd("ioreg -rd1 -c IOPlatformExpertDevice", "+-o Root  <class IOPlatformExpertDevice>\n    {\n      \"IOPlatformSerialNumber\" = \"SER-0004\"\n      \"IOPlatformUUID\" = \"0A0B0C0D-0000-4000-8000-00000000EF02\"\n      \"model\" = <\"ExampleMini9,1\">\n    }\n")
	h.cmdFail("fdesetup status", "", 1)
	h.cmd("pmset -g batt", "Now drawing from 'AC Power'\n")
	h.file(loginWindowPref, `<plist version="1.0"><dict><key>lastUserName</key><string>sky</string></dict></plist>`)
	d := &darwinOS{h: h}
	ctx := context.Background()
	if id := d.Identity(ctx); id.Serial != "SER-0004" || id.HardwareUUID != "0A0B0C0D-0000-4000-8000-00000000EF02" || id.Manufacturer != "Apple" {
		t.Fatalf("identity from ioreg: %+v", id)
	}
	f := d.Facts(ctx)
	if f.OSName != "macOS" || f.LastUser != "sky" {
		t.Fatalf("basics: %s", jsonOf(f))
	}
	for name, v := range map[string]any{"battery": f.BatteryPercent, "disk_encrypted": f.DiskEncrypted, "firewall": f.FirewallEnabled,
		"secure_boot": f.SecureBoot, "auto_updates": f.AutoUpdates, "updates_pending": f.UpdatesPending, "screen_lock": f.ScreenLock, "passcode": f.PasscodeSet} {
		if !reflect.ValueOf(v).IsNil() {
			t.Errorf("%s should be unknown, got %s", name, jsonOf(v))
		}
	}
}

func TestDarwinParsers(t *testing.T) {
	for out, want := range map[string]int{"Firewall is disabled. (State = 0)": 0, "Firewall is enabled. (State = 1)": 1,
		"Firewall is on and blocking all non-essential incoming connections. (State = 2)": 2, "Firewall is enabled.": 1} {
		if got, ok := parseSocketFilterState(out); !ok || got != want {
			t.Errorf("firewall state %q: %d %v", out, got, ok)
		}
	}
	if _, ok := parseSocketFilterState("something else"); ok {
		t.Error("unknown firewall output must not be read as a state")
	}
	if off, delay, ok := parseScreenLockStatus("sysadminctl[1:2] screenLock delay is 300.000000 seconds"); !ok || off || delay != 300 {
		t.Errorf("screen lock delay: %v %d %v", off, delay, ok)
	}
	if off, _, ok := parseScreenLockStatus("sysadminctl[1:2] screenLock is off"); !ok || !off {
		t.Error("screen lock off")
	}
	if v := parseFileVault("FileVault is Off.\n"); v == nil || *v {
		t.Error("FileVault off")
	}
	if v := parseFileVault("Error: unable to read\n"); v != nil {
		t.Error("unreadable FileVault status is unknown")
	}
	if parseBatteryPercent("Now drawing from 'AC Power'\n") != nil {
		t.Error("a Mac without a battery has no battery level")
	}
	if n := parsePmsetValue(" displaysleep         0\n", "displaysleep"); n != 0 {
		t.Errorf("displaysleep: %d", n)
	}
}

func TestDarwinSoftware(t *testing.T) {
	h := newFakeHost()
	h.file("/Applications/Example Notes.app/Contents/Info.plist", appPlist("test.example.notes", "4.2", "420")).
		file("/Applications/Example Notes.app/Contents/_MASReceipt/receipt", "x").
		file("/Applications/Utilities/Example Tool.app/Contents/Info.plist", appPlist("test.example.tool", "", "77")).
		file("/Applications/Broken.app/Contents/Info.plist", "this is not a property list").
		file("/Applications/.hidden.app/Contents/Info.plist", appPlist("test.example.hidden", "1", "1")).
		file("/Users/river/Applications/Example Game.app/Contents/Info.plist", appPlist("test.example.game", "1.0", "1")).
		file("/opt/homebrew/Cellar/example-cli/2.0.1/bin/example", "x").
		file("/opt/homebrew/Cellar/example-cli/2.1.0/bin/example", "x").
		file("/opt/homebrew/Caskroom/example-cask/9.9/x", "x")
	list, err := (&darwinOS{h: h}).Software(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := normalizeSoftware(list)
	want := []core.Software{
		{Name: "Example Game", Version: "1.0", Source: "app", BundleID: "test.example.game"},
		{Name: "Example Tool", Version: "77", Source: "app", BundleID: "test.example.tool"},
		{Name: "example-cask", Version: "9.9", Source: "brew"},
		{Name: "example-cli", Version: "2.1.0", Source: "brew"},
		{Name: "Example Notes", Version: "4.2", Source: "store", BundleID: "test.example.notes"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("software:\n got %s\nwant %s", jsonOf(got), jsonOf(want))
	}
	// /Applications that cannot be read is a failure, not "no apps".
	bare := newFakeHost()
	bare.file("/opt/homebrew/Cellar/example-cli/2.0.1/bin/example", "x")
	if list, err := (&darwinOS{h: bare}).Software(context.Background()); err == nil {
		t.Fatalf("an unreadable /Applications must be an error, got %s", jsonOf(list))
	}
}

func TestDarwinPolicies(t *testing.T) {
	ctx := context.Background()

	// Firewall: off -> on, and "block all" is lifted again when the policy stops asking for it.
	h := darwinFixture()
	state := 0
	setState := func(n int) {
		state = n
		text := map[int]string{0: "Firewall is disabled. (State = 0)", 1: "Firewall is enabled. (State = 1)", 2: "Firewall is blocking all. (State = 2)"}[n]
		h.cmds[socketFilterFW+" --getglobalstate"] = fakeOut{out: text + "\n"}
	}
	setState(0)
	h.cmd(socketFilterFW+" --getstealthmode", "Firewall stealth mode is off\n")
	h.cmd(socketFilterFW+" --setglobalstate on", "Firewall is enabled. (State = 1)\n")
	h.cmd(socketFilterFW+" --setblockall on", "Firewall is set to block all non-essential incoming connections\n")
	h.cmd(socketFilterFW+" --setblockall off", "Firewall is set to allow\n")
	h.onRun = func(h *fakeHost, cmd string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch cmd {
		case socketFilterFW + " --setglobalstate on":
			setState(1)
		case socketFilterFW + " --setblockall on":
			setState(2)
		case socketFilterFW + " --setblockall off":
			setState(1)
		}
	}
	d := &darwinOS{h: h}
	mem := memory{}
	if detail, ok := d.Apply(ctx, setFirewall, &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true, BlockIncoming: true}}, rbOf(mem)); !ok || state != 2 || mem["block_all"] == "" {
		t.Fatalf("firewall with block all: %v %q %d %v", ok, detail, state, rbOf(mem))
	}
	if detail, ok := d.Apply(ctx, setFirewall, &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true}}, rbOf(mem)); !ok || state != 1 || mem["block_all"] != "" {
		t.Fatalf("firewall without block all: %v %q %d %v", ok, detail, state, rbOf(mem))
	}
	if err := d.Revert(ctx, setFirewall, rbOf(mem)); err != nil {
		t.Fatal(err)
	}
	if state == 0 || len(h.ran(socketFilterFW+" --setglobalstate off")) != 0 {
		t.Fatal("revert must never turn the firewall off")
	}

	// Disk encryption and screen lock are checked, never changed.
	h.cmd("fdesetup status", "FileVault is Off.\n")
	if detail, ok := d.Apply(ctx, setDiskEncryption, &core.PolicySpec{DiskEncryption: &core.DiskEncryptionPolicy{Required: true}}, rbOf(memory{})); ok || !strings.Contains(detail, "does not turn it on") {
		t.Fatalf("FileVault off: %v %q", ok, detail)
	}
	if detail, ok := d.Apply(ctx, setScreenLock, &core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 15}}, rbOf(memory{})); !ok || !strings.Contains(detail, "10 idle minutes") {
		t.Fatalf("screen lock within the limit: %v %q", ok, detail)
	}
	if detail, ok := d.Apply(ctx, setScreenLock, &core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 5}}, rbOf(memory{})); ok || !strings.Contains(detail, "cannot set it") {
		t.Fatalf("screen lock over the limit: %v %q", ok, detail)
	}
	if detail, ok := d.Apply(ctx, setPasscode, &core.PolicySpec{Passcode: &core.PasscodePolicy{Required: true}}, rbOf(memory{})); ok || !strings.Contains(detail, "does not handle") {
		t.Fatalf("the agent must not claim password rules on macOS: %v %q", ok, detail)
	}

	// Lock: only when the Mac asks for its password at once.
	h.cmd("pmset displaysleepnow", "")
	if detail, err := d.Lock(ctx); err != nil || !strings.Contains(detail, "display was turned off") {
		t.Fatalf("lock: %q %v", detail, err)
	}
	// Even a few seconds of grace mean the display can be woken without a password.
	for _, delay := range []string{"900.000000", "5.000000"} {
		h.cmd("launchctl asuser 501 sudo -u river -- sysadminctl -screenLock status", "sysadminctl[1:2] screenLock delay is "+delay+" seconds\n")
		before := len(h.ran("pmset displaysleepnow"))
		if _, err := d.Lock(ctx); err == nil || len(h.ran("pmset displaysleepnow")) != before {
			t.Fatalf("lock must refuse, and say so, when the password is asked only after %s seconds", delay)
		}
	}
	// The policy's own grace time is the limit, not a built-in allowance.
	if detail, ok := d.Apply(ctx, setScreenLock, &core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 15}}, rbOf(memory{})); ok || !strings.Contains(detail, "5 seconds after") {
		t.Fatalf("a 5 second delay against a policy that allows none: %v %q", ok, detail)
	}
	if detail, ok := d.Apply(ctx, setScreenLock, &core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 15, GraceSeconds: 5}}, rbOf(memory{})); !ok {
		t.Fatalf("a 5 second delay against a policy that allows 5: %q", detail)
	}
}

func TestDarwinAutoUpdatesRememberAndRestore(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	values := map[string]string{"AutomaticCheckEnabled": "1", "AutomaticDownload": "0", "CriticalUpdateInstall": "1", "ConfigDataInstall": "1"}
	sync := func() {
		for _, k := range suAutoKeys {
			if v, ok := values[k]; ok {
				h.cmds["defaults read "+suPrefs+" "+k] = fakeOut{out: v + "\n"}
			} else {
				h.cmds["defaults read "+suPrefs+" "+k] = fakeOut{out: "does not exist\n", code: 1}
			}
		}
	}
	sync()
	for _, k := range suAutoKeys {
		h.cmd("defaults write "+suPrefs+" "+k+" -bool true", "")
		h.cmd("defaults write "+suPrefs+" "+k+" -bool false", "")
		h.cmd("defaults delete "+suPrefs+" "+k, "")
	}
	h.onRun = func(h *fakeHost, cmd string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		f := strings.Fields(cmd)
		switch {
		case len(f) == 6 && f[1] == "write":
			values[f[3]] = map[string]string{"true": "1", "false": "0"}[f[5]]
		case len(f) == 4 && f[1] == "delete":
			delete(values, f[3])
		default:
			return
		}
		sync()
	}
	d := &darwinOS{h: h}
	mem := memory{}
	spec := &core.PolicySpec{OSUpdates: &core.OSUpdatePolicy{AutoInstall: true}}
	if detail, ok := d.Apply(ctx, setOSUpdates, spec, rbOf(mem)); !ok || values["AutomaticDownload"] != "1" || values["AutomaticallyInstallMacOSUpdates"] != "1" {
		t.Fatalf("apply: %v %q %v", ok, detail, values)
	}
	if !reflect.DeepEqual(mem, memory{"AutomaticDownload": "false", "AutomaticallyInstallMacOSUpdates": "unset"}) {
		t.Fatalf("the agent must remember exactly what it changed: %v", rbOf(mem))
	}
	writes := len(h.ran("defaults write"))
	if _, ok := d.Apply(ctx, setOSUpdates, spec, rbOf(mem)); !ok || len(h.ran("defaults write")) != writes {
		t.Fatal("a second pass must change nothing")
	}
	// A restore that does not take keeps its note, so it is tried again.
	h.cmdFail("defaults write "+suPrefs+" AutomaticDownload -bool false", "could not write\n", 1)
	stuck := h.onRun
	h.onRun = func(h *fakeHost, cmd string) {
		if !strings.Contains(cmd, "AutomaticDownload -bool false") {
			stuck(h, cmd)
		}
	}
	if err := d.Revert(ctx, setOSUpdates, rbOf(mem)); err == nil || !reflect.DeepEqual(mem, memory{"AutomaticDownload": "false"}) {
		t.Fatalf("a failed restore must be reported and remembered: %v %v", err, rbOf(mem))
	}
	h.cmd("defaults write "+suPrefs+" AutomaticDownload -bool false", "")
	h.onRun = stuck
	if err := d.Revert(ctx, setOSUpdates, rbOf(mem)); err != nil || len(mem) != 0 {
		t.Fatalf("the second try: %v %v", err, rbOf(mem))
	}
	if values["AutomaticDownload"] != "0" || values["CriticalUpdateInstall"] != "1" {
		t.Fatalf("revert must put back what was there and leave the rest: %v", values)
	}
	if _, still := values["AutomaticallyInstallMacOSUpdates"]; still {
		t.Fatalf("a value that was not set before must be unset again: %v", values)
	}
}
