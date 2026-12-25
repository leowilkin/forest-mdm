package agentd

import (
	"context"
	"reflect"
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
	if got := w.Software(ctx); !reflect.DeepEqual(got, []core.Software{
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
	if f := (&windowsOS{h: newFakeHost()}).Facts(ctx); !reflect.DeepEqual(f, core.Facts{}) {
		t.Fatalf("a failed inventory script must report nothing rather than guesses: %s", jsonOf(f))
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

func TestWindowsPoliciesRememberAndRestore(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	query := func(key, name string) string { return "reg query " + key + " /v " + name }
	h.cmd(query(regAU, "NoAutoUpdate"), "\r\n"+regAU+"\r\n    NoAutoUpdate    REG_DWORD    0x1\r\n")
	h.cmdFail(query(regAU, "AUOptions"), "ERROR: The system was unable to find the specified registry key or value.\r\n", 1)
	h.cmdFail(query(regSystem, "InactivityTimeoutSecs"), "ERROR: The system was unable to find the specified registry key or value.\r\n", 1)
	h.cmd("reg add "+regAU+" /v NoAutoUpdate /t REG_DWORD /d 0 /f", "ok")
	h.cmd("reg add "+regAU+" /v AUOptions /t REG_DWORD /d 4 /f", "ok")
	h.cmd("reg add "+regSystem+" /v InactivityTimeoutSecs /t REG_DWORD /d 600 /f", "ok")
	h.cmd("reg add "+regAU+" /v NoAutoUpdate /t REG_DWORD /d 1 /f", "ok")
	h.cmd("reg delete "+regAU+" /v AUOptions /f", "ok")
	h.cmd("reg delete "+regSystem+" /v InactivityTimeoutSecs /f", "ok")
	w := &windowsOS{h: h}

	mem := memory{}
	if detail, ok := w.Apply(ctx, setOSUpdates, &core.PolicySpec{OSUpdates: &core.OSUpdatePolicy{AutoInstall: true}}, mem); !ok || !reflect.DeepEqual(mem, memory{"NoAutoUpdate": "1", "AUOptions": "unset"}) {
		t.Fatalf("updates: %v %q %v", ok, detail, mem)
	}
	w.Revert(ctx, setOSUpdates, mem)
	if len(h.ran("reg add "+regAU+" /v NoAutoUpdate /t REG_DWORD /d 1 /f")) != 1 || len(h.ran("reg delete "+regAU+" /v AUOptions /f")) != 1 {
		t.Fatalf("revert must restore the old value and delete the one that was not set: %v", h.ran("reg "))
	}

	lock := memory{}
	if detail, ok := w.Apply(ctx, setScreenLock, &core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 10}}, lock); !ok || lock["InactivityTimeoutSecs"] != "unset" {
		t.Fatalf("screen lock: %v %q %v", ok, detail, lock)
	}
	w.Revert(ctx, setScreenLock, lock)
	if len(h.ran("reg delete "+regSystem+" /v InactivityTimeoutSecs /f")) != 1 {
		t.Fatal("revert must remove the inactivity limit the agent set")
	}

	// A computer with no update policy is already fine and is not touched.
	h2 := newFakeHost()
	h2.cmdFail(query(regAU, "NoAutoUpdate"), "ERROR", 1)
	h2.cmdFail(query(regAU, "AUOptions"), "ERROR", 1)
	mem2 := memory{}
	if _, ok := (&windowsOS{h: h2}).Apply(ctx, setOSUpdates, &core.PolicySpec{OSUpdates: &core.OSUpdatePolicy{AutoInstall: true}}, mem2); !ok || len(mem2) != 0 || len(h2.ran("reg add")) != 0 {
		t.Fatalf("no policy present: %v", mem2)
	}
}
