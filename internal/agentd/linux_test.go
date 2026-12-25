package agentd

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"forestmdm/internal/core"
)

// All fixtures below are invented; none is captured from a real computer.

const fxOSRelease = `PRETTY_NAME="Example Linux 42.1 LTS"
NAME="Example Linux"
VERSION_ID="42.1"
VERSION="42.1 LTS (Fictional Ferret)"
ID=example
# a comment
HOME_URL='https://example.test/'
`

const fxCPUInfo = `processor	: 0
vendor_id	: ExampleCPU
model name	: Example(R) Core(TM) x9-0000 CPU @ 3.00GHz
cpu cores	: 2

processor	: 1
vendor_id	: ExampleCPU
model name	: Example(R) Core(TM) x9-0000 CPU @ 3.00GHz
cpu cores	: 2

processor	: 2
model name	: Example(R) Core(TM) x9-0000 CPU @ 3.00GHz

processor	: 3
model name	: Example(R) Core(TM) x9-0000 CPU @ 3.00GHz
`

const fxLsblkLUKS = `{"blockdevices": [
 {"name":"nvme0n1","type":"disk","fstype":null,"mountpoint":null,"children":[
   {"name":"nvme0n1p1","type":"part","fstype":"vfat","mountpoint":"/boot/efi"},
   {"name":"nvme0n1p2","type":"part","fstype":"crypto_LUKS","mountpoint":null,"children":[
     {"name":"cryptroot","type":"crypt","fstype":"LVM2_member","mountpoint":null,"children":[
       {"name":"vg-root","type":"lvm","fstype":"ext4","mountpoint":"/"},
       {"name":"vg-swap","type":"lvm","fstype":"swap","mountpoint":"[SWAP]"}]}]}]}]}`

const fxLsblkPlain = `{"blockdevices": [
 {"name":"sda","type":"disk","fstype":null,"mountpoints":[null],"children":[
   {"name":"sda1","type":"part","fstype":"ext4","mountpoints":["/"]},
   {"name":"sda2","type":"part","fstype":"crypto_LUKS","mountpoints":[null],"children":[
     {"name":"data","type":"crypt","fstype":"ext4","mountpoints":["/srv/data"]}]}]}]}`

const fxLoginctl = `     c1  120 gdm    seat0 tty1
      3 1001 river  seat0 tty2
      7 1002 sky          pts/0
`

const fxSS = `udp   UNCONN 0      0            127.0.0.53%lo:53         0.0.0.0:*
udp   UNCONN 0      0                  0.0.0.0:5353       0.0.0.0:*
tcp   LISTEN 0      4096         127.0.0.53%lo:53         0.0.0.0:*
tcp   LISTEN 0      128                0.0.0.0:2222       0.0.0.0:*
tcp   LISTEN 0      511                      *:443              *:*
tcp   LISTEN 0      128                   [::]:2222          [::]:*
tcp   LISTEN 0      128                  [::1]:631           [::]:*
tcp   LISTEN 0      10                 0.0.0.0:45001      0.0.0.0:*
`

func linuxFixture() *fakeHost {
	h := newFakeHost()
	h.file("/sys/class/dmi/id/product_serial", "SER-0001\n").
		file("/sys/class/dmi/id/product_uuid", "0a0b0c0d-0000-4000-8000-00000000abcd\n").
		file("/sys/class/dmi/id/product_name", "Example Book 14\n").
		file("/sys/class/dmi/id/sys_vendor", "Example Corp\n").
		file("/sys/class/dmi/id/product_version", "Not Specified\n").
		file("/etc/os-release", fxOSRelease).
		file("/proc/sys/kernel/osrelease", "6.99.0-example\n").
		file("/proc/cpuinfo", fxCPUInfo).
		file("/proc/meminfo", "MemTotal:       16303412 kB\nMemFree:         1000000 kB\n").
		file("/proc/uptime", "86461.42 300000.00\n").
		file("/sys/class/power_supply/AC/type", "Mains\n").
		file("/sys/class/power_supply/hidpp_battery_0/type", "Battery\n").
		file("/sys/class/power_supply/hidpp_battery_0/scope", "Device\n").
		file("/sys/class/power_supply/hidpp_battery_0/capacity", "15\n").
		file("/sys/class/power_supply/BAT0/type", "Battery\n").
		file("/sys/class/power_supply/BAT0/capacity", "81\n").
		file("/sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c", "\x06\x00\x00\x00\x01").
		file("/etc/passwd", "root:x:0:0:root:/root:/bin/bash\ndaemon:x:1:1::/usr/sbin:/usr/sbin/nologin\nriver:x:1001:1001:River Example:/home/river:/bin/bash\nsky:x:1002:1002::/home/sky:/bin/zsh\n").
		file("/etc/shadow", "root:!:19000:0:99999:7:::\ndaemon:*:19000:0:99999:7:::\nriver:$y$j9T$examplesalt$examplehash:19000:0:99999:7:::\nsky:$y$j9T$examplesalt$examplehash2:19000:0:99999:7:::\n")
	h.cmd("loginctl list-sessions --no-legend --no-pager", fxLoginctl)
	h.cmd("lsblk -J -o NAME,TYPE,FSTYPE,MOUNTPOINT", fxLsblkLUKS)
	h.cmd("ufw status", "Status: active\n\nTo                         Action      From\n--                         ------      ----\n22/tcp                     ALLOW       Anywhere\n")
	h.cmd("apt-get -s -o Debug::NoLocking=true upgrade", "Reading package lists...\nInst example-editor [1.2.3] (1.2.4 Example:42/stable [amd64])\nInst example-lib [2.0] (2.1 Example:42/stable [amd64])\nConf example-editor (1.2.4 Example:42/stable [amd64])\nConf example-lib (2.1 Example:42/stable [amd64])\n")
	h.cmd("unattended-upgrade --version", "")
	h.cmd("apt-config dump", "APT \"\";\nAPT::Periodic \"\";\nAPT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n")
	h.cmd("systemd-detect-virt", "none\n")
	return h
}

func TestLinuxIdentityAndFacts(t *testing.T) {
	h := linuxFixture()
	l := &linuxOS{h: h}
	ctx := context.Background()
	if id := l.Identity(ctx); id != (Identity{Serial: "SER-0001", HardwareUUID: "0A0B0C0D-0000-4000-8000-00000000ABCD", Model: "Example Book 14", Manufacturer: "Example Corp"}) {
		t.Fatalf("identity: %+v", id)
	}
	f := l.Facts(ctx)
	want := core.Facts{OSName: "Example Linux", OSVersion: "42.1", OSBuild: "42.1 LTS (Fictional Ferret)", Kernel: "6.99.0-example",
		CPU: "Example(R) Core(TM) x9-0000 CPU @ 3.00GHz", CPUCores: 4, MemoryBytes: 16303412 * 1024, UptimeSeconds: 86461,
		BatteryPercent: ptr(81), LastUser: "river", DiskEncrypted: ptr(true), FirewallEnabled: ptr(true), SecureBoot: ptr(true),
		AutoUpdates: ptr(true), UpdatesPending: ptr(2), PasscodeSet: ptr(true),
		Extra: map[string]any{"firewall": "ufw", "package_manager": "apt"}}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("facts:\n got %s\nwant %s", jsonOf(f), jsonOf(want))
	}
	// Nothing in an inventory pass may change the computer.
	if changed := h.ranWhere(func(c string) bool {
		return strings.HasPrefix(c, "write ") || strings.HasPrefix(c, "remove ") || strings.Contains(c, "enable") || strings.Contains(c, "allow")
	}); len(changed) > 0 {
		t.Fatalf("collecting facts changed the system: %v", changed)
	}
}

// A computer that says little: unknown stays unknown instead of becoming false.
func TestLinuxFactsUnknownStaysNil(t *testing.T) {
	h := newFakeHost()
	h.admin, h.uid = false, 1001
	h.file("/usr/lib/os-release", "NAME=Tiny\n").
		file("/sys/class/dmi/id/product_serial", "To Be Filled By O.E.M.\n").
		file("/sys/class/dmi/id/product_uuid", "00000000-0000-0000-0000-000000000000\n").
		file("/proc/device-tree/model", "Example Board Model B\x00").
		file("/proc/device-tree/serial-number", "SER-0002\x00").
		file("/sys/firmware/efi/placeholder", "")
	// nft exists but refuses to answer without root.
	h.cmdFail("nft list ruleset", "Operation not permitted (you must be root)\n", 1)
	l := &linuxOS{h: h}
	ctx := context.Background()
	if id := l.Identity(ctx); id != (Identity{Serial: "SER-0002", Model: "Example Board Model B"}) {
		t.Fatalf("identity: %+v", id)
	}
	f := l.Facts(ctx)
	if f.OSName != "Tiny" || f.OSVersion != "" || f.CPUCores != 0 {
		t.Fatalf("basics: %s", jsonOf(f))
	}
	for name, v := range map[string]any{"battery": f.BatteryPercent, "disk_encrypted": f.DiskEncrypted, "firewall": f.FirewallEnabled,
		"secure_boot": f.SecureBoot, "auto_updates": f.AutoUpdates, "updates_pending": f.UpdatesPending, "screen_lock": f.ScreenLock, "passcode": f.PasscodeSet} {
		if !reflect.ValueOf(v).IsNil() {
			t.Errorf("%s should be unknown, got %s", name, jsonOf(v))
		}
	}
}

func TestLinuxParsers(t *testing.T) {
	if enc := parseLsblkEncrypted([]byte(fxLsblkPlain)); enc == nil || *enc {
		t.Errorf("an encrypted data disk does not make the system disk encrypted: %v", enc)
	}
	if enc := parseLsblkEncrypted([]byte(`{"blockdevices":[]}`)); enc != nil {
		t.Errorf("no root filesystem: want unknown, got %v", *enc)
	}
	if got := parseListeningPorts(fxSS); !reflect.DeepEqual(got, []string{"2222/tcp", "443/tcp", "5353/udp"}) {
		t.Errorf("listening ports: %v", got)
	}
	if got := parseSSHPorts("port 2222\nPort 22\naddressfamily any\n#Port 9\nPort seventy\n"); !reflect.DeepEqual(got, []int{2222, 22}) {
		t.Errorf("ssh ports: %v", got)
	}
	if s := pickSession(parseLoginctlSessions(fxLoginctl)); s == nil || s.user != "river" || s.uid != 1001 || s.seat != "seat0" {
		t.Errorf("session at the screen: %+v", s)
	}
	if s := pickSession(parseLoginctlSessions("  7 1002 sky - pts/0\n c1 120 gdm seat0 tty1\n")); s == nil || s.user != "sky" {
		t.Errorf("without a seat session, a person's remote session counts: %+v", s)
	}
	if u := parseLastUser("reboot   system boot  6.99.0-example Mon Jan  1 09:00   still running\nriver    tty2         tty2             Mon Jan  1 09:01   still logged in\n\nwtmp begins Mon Jan  1 08:00:00 2001\n"); u != "river" {
		t.Errorf("last user: %q", u)
	}
	for _, junk := range []string{"To Be Filled By O.E.M.", "Default string", "0000000", "None", "XXXXXXXX", " "} {
		if cleanDMI(junk) != "" {
			t.Errorf("cleanDMI(%q) should be empty", junk)
		}
	}
	if ok, names := emptyPasswordAccounts("river:x:1001:1001::/home/river:/bin/bash\nsky:x:1002:1002::/home/sky:/bin/bash\nsvc:x:999:999::/var/lib/svc:/usr/sbin/nologin\n",
		"river:$y$hash:1::::::\nsky::1::::::\nsvc::1::::::\n"); ok == nil || *ok || !reflect.DeepEqual(names, []string{"sky"}) {
		t.Errorf("accounts without a password: %v %v", ok, names)
	}
	if !ufwActive("Status: active\n") || ufwActive("Status: inactive\n") || !ufwConfEnabled("# comment\nENABLED=yes\n") || ufwConfEnabled("ENABLED=no\n") {
		t.Error("ufw state")
	}
	if !ufwDeniesIncoming("Status: active\nDefault: deny (incoming), allow (outgoing), disabled (routed)\n") || ufwDeniesIncoming("Default: allow (incoming), allow (outgoing)\n") {
		t.Error("ufw default policy")
	}
	nftDrop := "table inet filter {\n\tchain input {\n\t\ttype filter hook input priority filter; policy drop;\n\t\tct state established,related accept\n\t\ttcp dport 22 accept\n\t}\n\tchain forward {\n\t\ttype filter hook forward priority filter; policy accept;\n\t}\n}\n"
	nftEmpty := "table inet filter {\n\tchain input {\n\t\ttype filter hook input priority filter; policy accept;\n\t}\n}\n"
	if !nftFiltersInput(nftDrop) || !nftInputPolicyDrop(nftDrop) || nftFiltersInput(nftEmpty) || nftInputPolicyDrop(nftEmpty) || nftFiltersInput("") {
		t.Error("nftables rules")
	}
	if !iptablesFiltersInput("-P INPUT DROP\n") || !iptablesFiltersInput("-P INPUT ACCEPT\n-A INPUT -p tcp --dport 23 -j DROP\n") || iptablesFiltersInput("-P INPUT ACCEPT\n") {
		t.Error("iptables rules")
	}
	if n := countDnfUpdates("\nexample-editor.x86_64   1.2.4-1.ex42   updates\nexample-lib.noarch      2.1-3.ex42     updates\n\nObsoleting Packages\nexample-old.x86_64      0.9-1.ex42     updates\n"); n != 2 {
		t.Errorf("dnf updates: %d", n)
	}
	if v := iniValue("[emitters]\napply_updates = no\n[commands]\n# apply_updates = no\napply_updates = yes\n", "commands", "apply_updates"); v != "yes" {
		t.Errorf("ini value: %q", v)
	}
	if n, ok := confInt("# minlen = 8\nminlen = 12\n", "minlen", "="); !ok || n != 12 {
		t.Errorf("pwquality minlen: %d %v", n, ok)
	}
	if n, ok := confInt("PASS_MAX_DAYS\t90\nPASS_MIN_DAYS 0\n", "PASS_MAX_DAYS", ""); !ok || n != 90 {
		t.Errorf("login.defs: %d %v", n, ok)
	}
}

func TestLinuxSoftware(t *testing.T) {
	h := newFakeHost()
	h.cmd(`dpkg-query -W -f ${Package}\t${Version}\t${db:Status-Abbrev}\t${Maintainer}\n`,
		"example-editor\t1.2.3-1\tii \tExample Maintainers <packages@example.test>\nexample-removed\t0.1\trc \tExample Maintainers <packages@example.test>\nexample-lib\t2.0\tii \t\n")
	h.cmd(`rpm -qa --qf %{NAME}\t%{VERSION}-%{RELEASE}\t%{VENDOR}\n`, "example-tool\t3.1-2.ex42\tExample Project\ngpg-pubkey\t0000-1111\t(none)\nexample-plain\t1.0-1\t(none)\n")
	h.cmd("pacman -Q", "example-shell 5.0-1\n")
	h.file("/lib/apk/db/installed", "C:Q1examplechecksum=\nP:example-base\nV:3.1-r0\nA:x86_64\nm:Example Packager <packager@example.test>\n\nP:example-ssl\nV:1.1-r2\n")
	h.cmd("snap list", "Name     Version  Rev   Tracking       Publisher     Notes\nexample  1.0      12    latest/stable  examplecorp✓  -\ncore99   2024     7     latest/stable  canonical**   base\n")
	h.cmd("flatpak list --app --columns=application,name,version,origin", "test.example.Notes\tExample Notes\t4.2\texamplehub\ntest.example.Bare\t\t\t\n")
	got := (&linuxOS{h: h}).Software(context.Background())
	want := []core.Software{
		{Name: "example-editor", Version: "1.2.3-1", Source: "deb", Vendor: "Example Maintainers"},
		{Name: "example-lib", Version: "2.0", Source: "deb"},
		{Name: "example-tool", Version: "3.1-2.ex42", Source: "rpm", Vendor: "Example Project"},
		{Name: "example-plain", Version: "1.0-1", Source: "rpm"},
		{Name: "example-shell", Version: "5.0-1", Source: "pacman"},
		{Name: "example-base", Version: "3.1-r0", Source: "apk", Vendor: "Example Packager"},
		{Name: "example-ssl", Version: "1.1-r2", Source: "apk"},
		{Name: "example", Version: "1.0", Source: "snap", Vendor: "examplecorp"},
		{Name: "core99", Version: "2024", Source: "snap", Vendor: "canonical"},
		{Name: "Example Notes", Version: "4.2", Source: "flatpak", BundleID: "test.example.Notes", Vendor: "examplehub"},
		{Name: "test.example.Bare", Source: "flatpak", BundleID: "test.example.Bare"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("software:\n got %s\nwant %s", jsonOf(got), jsonOf(want))
	}
}

// Turning the firewall on must keep SSH and running services reachable, in
// that order: the ports are allowed before the firewall is enabled.
func TestLinuxFirewallKeepsServicesReachable(t *testing.T) {
	h := newFakeHost()
	on := false
	h.cmd("ufw status", "Status: inactive\n")
	h.cmd("sshd -T", "port 2222\naddressfamily any\n")
	h.cmd("ss -H -ltnu", fxSS)
	for _, p := range []string{"2222/tcp", "443/tcp", "5353/udp"} {
		h.cmd("ufw allow "+p+" comment Forest: open when the firewall was turned on", "Rules updated\n")
	}
	h.cmd("ufw --force enable", "Firewall is active and enabled on system startup\n")
	h.onRun = func(h *fakeHost, cmd string) {
		if cmd == "ufw --force enable" {
			on = true
			h.mu.Lock()
			h.cmds["ufw status"] = fakeOut{out: "Status: active\n"}
			h.mu.Unlock()
		}
	}
	l := &linuxOS{h: h}
	ctx := context.Background()
	detail, ok := l.Apply(ctx, setFirewall, &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true}}, memory{})
	if !ok || !on || !strings.Contains(detail, "kept open: 443/tcp, 2222/tcp, 5353/udp") {
		t.Fatalf("apply: %v %q", ok, detail)
	}
	ufw := h.ran("ufw ")
	if len(ufw) < 5 || ufw[len(ufw)-2] != "ufw --force enable" {
		t.Fatalf("order of ufw calls: %v", ufw)
	}
	for _, c := range ufw[:len(ufw)-2] {
		if c != "ufw status" && !strings.HasPrefix(c, "ufw allow ") {
			t.Fatalf("unexpected call before enabling: %q", c)
		}
	}
	// A second pass changes nothing.
	before := len(h.ran("ufw allow"))
	if detail, ok := l.Apply(ctx, setFirewall, &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true}}, memory{}); !ok || detail != "ufw is on" || len(h.ran("ufw allow")) != before {
		t.Fatalf("second pass: %v %q", ok, detail)
	}
	// Removing the policy never turns the firewall off.
	l.Revert(ctx, setFirewall, memory{})
	if off := h.ranWhere(func(c string) bool { return strings.Contains(c, "disable") || strings.Contains(c, "reset") }); len(off) > 0 {
		t.Fatalf("revert lowered protection: %v", off)
	}

	// If the listening services cannot be listed, the firewall stays off rather than risk a lockout.
	h2 := newFakeHost()
	h2.cmd("ufw status", "Status: inactive\n")
	h2.cmd("sshd -T", "port 22\n")
	h2.cmdFail("ss -H -ltnu", "ss: cannot open netlink socket\n", 1)
	if detail, ok := (&linuxOS{h: h2}).Apply(ctx, setFirewall, &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true}}, memory{}); ok || len(h2.ran("ufw --force")) != 0 || !strings.Contains(detail, "did not turn the firewall on") {
		t.Fatalf("blind enable: %v %q", ok, detail)
	}
	// Without root the agent reports instead of trying.
	h3 := newFakeHost()
	h3.admin, h3.uid = false, 1001
	h3.cmd("ufw status", "Status: inactive\n")
	if detail, ok := (&linuxOS{h: h3}).Apply(ctx, setFirewall, &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true}}, memory{}); ok || !strings.Contains(detail, "not running as root") || len(h3.ran("ufw allow")) != 0 {
		t.Fatalf("without root: %v %q", ok, detail)
	}
	// Only kernel rules, no front end the agent drives: verified, and said plainly.
	h4 := newFakeHost()
	h4.cmd("nft list ruleset", "")
	if detail, ok := (&linuxOS{h: h4}).Apply(ctx, setFirewall, &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true}}, memory{}); ok || !strings.Contains(detail, "neither ufw nor firewalld") {
		t.Fatalf("no front end: %v %q", ok, detail)
	}
}

func TestLinuxAutoUpdatesApplyAndRevert(t *testing.T) {
	h := newFakeHost()
	h.cmd("apt-get -s -o Debug::NoLocking=true upgrade", "")
	h.cmd("unattended-upgrade --version", "")
	h.cmd("apt-config dump", "APT::Periodic::Update-Package-Lists \"0\";\n")
	h.onRun = func(h *fakeHost, cmd string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, written := h.files[aptForestConf]; written && cmd == "apt-config dump" {
			h.cmds[cmd] = fakeOut{out: "APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n"}
		}
	}
	l := &linuxOS{h: h}
	ctx := context.Background()
	mem := memory{}
	spec := &core.PolicySpec{OSUpdates: &core.OSUpdatePolicy{AutoInstall: true}}
	detail, ok := l.Apply(ctx, setOSUpdates, spec, mem)
	if !ok || !strings.Contains(h.files[aptForestConf], `APT::Periodic::Unattended-Upgrade "1";`) || mem["file"] != aptForestConf {
		t.Fatalf("apply: %v %q %v", ok, detail, mem)
	}
	l.Revert(ctx, setOSUpdates, mem)
	if _, still := h.files[aptForestConf]; still {
		t.Fatal("revert must remove the file the agent wrote")
	}
	// A computer where updates were already on is left alone, and so is its configuration on revert.
	h2 := newFakeHost()
	h2.cmd("apt-get -s -o Debug::NoLocking=true upgrade", "")
	h2.cmd("unattended-upgrade --version", "")
	h2.cmd("apt-config dump", "APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n")
	mem2 := memory{}
	if _, ok := (&linuxOS{h: h2}).Apply(ctx, setOSUpdates, spec, mem2); !ok || len(mem2) != 0 || len(h2.ran("write ")) != 0 {
		t.Fatalf("already on: %v %v", ok, mem2)
	}
	// The tool is missing: the agent says what to install and installs nothing itself.
	h3 := newFakeHost()
	h3.cmd("apt-get -s -o Debug::NoLocking=true upgrade", "")
	if detail, ok := (&linuxOS{h: h3}).Apply(ctx, setOSUpdates, spec, memory{}); ok || !strings.Contains(detail, "apt install unattended-upgrades") {
		t.Fatalf("missing tool: %v %q", ok, detail)
	}
}

func TestLinuxVerifyOnlySettings(t *testing.T) {
	ctx := context.Background()
	h := linuxFixture()
	l := &linuxOS{h: h}
	if detail, ok := l.Apply(ctx, setDiskEncryption, &core.PolicySpec{DiskEncryption: &core.DiskEncryptionPolicy{Required: true}}, memory{}); !ok || !strings.Contains(detail, "LUKS") {
		t.Fatalf("encrypted disk: %v %q", ok, detail)
	}
	h.cmd("lsblk -J -o NAME,TYPE,FSTYPE,MOUNTPOINT", fxLsblkPlain)
	if detail, ok := l.Apply(ctx, setDiskEncryption, &core.PolicySpec{DiskEncryption: &core.DiskEncryptionPolicy{Required: true}}, memory{}); ok || !strings.Contains(detail, "does not encrypt disks") {
		t.Fatalf("plain disk: %v %q", ok, detail)
	}
	h.file("/etc/security/pwquality.conf", "minlen = 8\n").file("/etc/login.defs", "PASS_MAX_DAYS 99999\n")
	detail, ok := l.Apply(ctx, setPasscode, &core.PolicySpec{Passcode: &core.PasscodePolicy{Required: true, MinLength: 12, MaxAgeDays: 90, History: 5}}, memory{})
	if ok || !strings.Contains(detail, "minimum password length is 8") || !strings.Contains(detail, "never expire") || !strings.Contains(detail, "not checked by the agent on Linux: history") {
		t.Fatalf("password rules: %v %q", ok, detail)
	}
	h.file("/etc/security/pwquality.conf", "minlen = 14\n").file("/etc/login.defs", "PASS_MAX_DAYS 60\n")
	if detail, ok := l.Apply(ctx, setPasscode, &core.PolicySpec{Passcode: &core.PasscodePolicy{Required: true, MinLength: 12, MaxAgeDays: 90}}, memory{}); !ok {
		t.Fatalf("password rules met: %q", detail)
	}
	if changed := h.ranWhere(func(c string) bool { return strings.HasPrefix(c, "write ") || strings.HasPrefix(c, "remove ") }); len(changed) > 0 {
		t.Fatalf("verify-only settings changed the system: %v", changed)
	}
}
