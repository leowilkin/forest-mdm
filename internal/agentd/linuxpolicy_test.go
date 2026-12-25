package agentd

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"forestmdm/internal/core"
)

const fxSSProgs = `LISTEN 0      128          0.0.0.0:2222      0.0.0.0:*    users:(("sshd",pid=801,fd=3))
LISTEN 0      511                *:443             *:*        users:(("example-web",pid=900,fd=6))
LISTEN 0      128             [::]:2222         [::]:*    users:(("sshd",pid=801,fd=4))
`

const fxUfwVerbose = `Status: active
Logging: on (low)
Default: deny (incoming), allow (outgoing), disabled (routed)
New profiles: skip

To                         Action      From
--                         ------      ----
2222/tcp                   ALLOW IN    Anywhere                   # Forest: open when the firewall was turned on
443/tcp                    ALLOW IN    Anywhere
5353/udp                   ALLOW IN    Anywhere
2222/tcp (v6)              ALLOW IN    Anywhere (v6)
`

var firewallOn = &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true}}
var firewallBlock = &core.PolicySpec{Firewall: &core.FirewallPolicy{Enabled: true, BlockIncoming: true}}

// ufwHost is a computer with ufw installed and off, SSH on port 2222.
func ufwHost() *fakeHost {
	h := newFakeHost()
	h.cmd("ufw status", "Status: inactive\n")
	h.cmd("sshd -T", "port 2222\naddressfamily any\n")
	h.cmd("ss -H -ltnp", fxSSProgs)
	h.cmd("ss -H -ltnu", fxSS)
	for _, p := range []string{"2222/tcp", "443/tcp", "5353/udp"} {
		h.cmd("ufw allow "+p+" comment Forest: open when the firewall was turned on", "Rules updated\n")
	}
	h.cmd("ufw --force enable", "Firewall is active and enabled on system startup\n")
	h.cmd("ufw --force disable", "Firewall stopped and disabled on system startup\n")
	h.onRun = func(h *fakeHost, cmd string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch cmd {
		case "ufw --force enable":
			h.cmds["ufw status"] = fakeOut{out: "Status: active\n"}
		case "ufw --force disable":
			h.cmds["ufw status"] = fakeOut{out: "Status: inactive\n"}
		}
	}
	return h
}

// Turning the firewall on must keep SSH and running services reachable: the
// ports are allowed first, and the result is read back.
func TestLinuxUfwIsTurnedOnOnlyWithSSHProvablyOpen(t *testing.T) {
	ctx := context.Background()
	h := ufwHost()
	h.cmd("ufw status verbose", fxUfwVerbose)
	l := &linuxOS{h: h}
	detail, ok := l.Apply(ctx, setFirewall, firewallOn, rbOf(memory{}))
	if !ok || !strings.Contains(detail, "kept open: 443/tcp, 2222/tcp, 5353/udp") {
		t.Fatalf("apply: %v %q", ok, detail)
	}
	ufw := h.ran("ufw ")
	enabledAt := -1
	for i, c := range ufw {
		if c == "ufw --force enable" {
			enabledAt = i
		}
	}
	if enabledAt < 3 || len(h.ran("ufw allow")) != 3 {
		t.Fatalf("order of ufw calls: %v", ufw)
	}
	for _, c := range ufw[:enabledAt] {
		if c != "ufw status" && !strings.HasPrefix(c, "ufw allow ") {
			t.Fatalf("unexpected call before enabling: %q", c)
		}
	}
	// A second pass changes nothing.
	before := len(h.ran("ufw allow"))
	if detail, ok := l.Apply(ctx, setFirewall, firewallOn, rbOf(memory{})); !ok || detail != "ufw is on" || len(h.ran("ufw allow")) != before {
		t.Fatalf("second pass: %v %q", ok, detail)
	}
	// Removing the policy never turns the firewall off.
	if err := l.Revert(ctx, setFirewall, rbOf(memory{})); err != nil {
		t.Fatal(err)
	}
	if off := h.ranWhere(func(c string) bool { return strings.Contains(c, "disable") || strings.Contains(c, "reset") }); len(off) > 0 {
		t.Fatalf("revert lowered protection: %v", off)
	}

	// ufw came up but does not show SSH as allowed: it goes off again at once.
	h = ufwHost()
	h.cmd("ufw status verbose", strings.ReplaceAll(fxUfwVerbose, "2222/tcp", "2200/tcp"))
	detail, ok = (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{}))
	if ok || len(h.ran("ufw --force disable")) != 1 || !strings.Contains(detail, "straight off again") || !strings.Contains(detail, "2222/tcp") {
		t.Fatalf("SSH not provably allowed: %v %q %v", ok, detail, h.ran("ufw "))
	}
	// The same when ufw will not say what its rules are.
	h = ufwHost()
	h.cmdFail("ufw status verbose", "ERROR: problem running\n", 1)
	if detail, ok := (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{})); ok || len(h.ran("ufw --force disable")) != 1 {
		t.Fatalf("rules unreadable after enabling: %v %q", ok, detail)
	}
}

// Whenever the agent cannot establish where SSH listens, no firewall is
// turned on and the report says it only checks, and why.
func TestLinuxFirewallStaysOffWhenSSHCannotBeEstablished(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(h *fakeHost){
		"the listening programs cannot be listed": func(h *fakeHost) { h.cmdFail("ss -H -ltnp", "ss: cannot open netlink socket\n", 1) },
		"sshd will not print its settings":        func(h *fakeHost) { h.cmdFail("sshd -T", "sshd: no hostkeys available\n", 1) },
		"sshd names no port":                      func(h *fakeHost) { h.cmd("sshd -T", "addressfamily any\n") },
		"an SSH server is set up but sshd is not found": func(h *fakeHost) {
			delete(h.cmds, "sshd -T")
			h.cmd("ss -H -ltnp", "")
			h.file("/etc/ssh/sshd_config", "Port 2222\n")
		},
		"systemd will not describe its SSH sockets": func(h *fakeHost) {
			h.cmdFail("systemctl show -p Listen ssh.socket sshd.socket", "Failed to connect to bus\n", 1)
		},
		"the open ports cannot be listed": func(h *fakeHost) { h.cmdFail("ss -H -ltnu", "ss: cannot open netlink socket\n", 1) },
	}
	for name, breakIt := range cases {
		h := ufwHost()
		h.cmd("ufw status verbose", fxUfwVerbose)
		breakIt(h)
		detail, ok := (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{}))
		if ok || !strings.Contains(detail, "did not turn it on") || !strings.Contains(detail, "only checks") {
			t.Errorf("%s: %v %q", name, ok, detail)
		}
		if changed := h.ranWhere(func(c string) bool { return strings.HasPrefix(c, "ufw allow") || strings.HasPrefix(c, "ufw --force") }); len(changed) > 0 {
			t.Errorf("%s: the firewall was touched: %v", name, changed)
		}
	}
	// A socket-activated SSH has no sshd process listening; its port comes from systemd.
	h := ufwHost()
	h.cmd("ss -H -ltnp", `LISTEN 0 4096 *:2200 *:* users:(("systemd",pid=1,fd=40))`+"\n")
	h.cmd("systemctl show -p Listen ssh.socket sshd.socket", "Listen=[::]:2200 (Stream)\n\nListen=\n")
	h.cmd("ufw allow 2200/tcp comment Forest: open when the firewall was turned on", "Rules updated\n")
	h.cmd("ufw status verbose", fxUfwVerbose+"2200/tcp                   ALLOW IN    Anywhere\n")
	if detail, ok := (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{})); !ok || !strings.Contains(detail, "2200/tcp") {
		t.Fatalf("socket-activated SSH: %v %q", ok, detail)
	}

	// Without root the agent reports instead of trying.
	h3 := newFakeHost()
	h3.admin, h3.uid = false, 1001
	h3.cmd("ufw status", "Status: inactive\n")
	if detail, ok := (&linuxOS{h: h3}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{})); ok || !strings.Contains(detail, "not running as root") || len(h3.ran("ufw allow")) != 0 {
		t.Fatalf("without root: %v %q", ok, detail)
	}
	// Only kernel rules, no front end the agent drives: said plainly.
	h4 := newFakeHost()
	h4.cmd("nft list ruleset", "")
	if detail, ok := (&linuxOS{h: h4}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{})); ok || !strings.Contains(detail, "neither ufw nor firewalld") {
		t.Fatalf("no front end: %v %q", ok, detail)
	}
	// Nothing that could answer about a firewall: the fact is unknown, not "off".
	if f := (&linuxOS{h: newFakeHost()}).Facts(ctx); f.FirewallEnabled != nil {
		t.Fatalf("with neither nft nor iptables the firewall state is unknown, got %v", *f.FirewallEnabled)
	}
	if f := (&linuxOS{h: h4}).Facts(ctx); f.FirewallEnabled == nil || *f.FirewallEnabled {
		t.Fatal("an empty nftables ruleset that was read is a firewall that is off")
	}
}

// block_incoming is reported as met only from rules the agent read.
func TestLinuxBlockIncomingIsReportedFromTheRulesInForce(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.cmd("ufw status", "Status: active\n")
	h.cmd("ufw status verbose", fxUfwVerbose)
	l := &linuxOS{h: h}
	detail, ok := l.Apply(ctx, setFirewall, firewallBlock, rbOf(memory{}))
	if !ok || !strings.Contains(detail, "lets in only: 2222/tcp, 443/tcp, 5353/udp") {
		t.Fatalf("default deny: %v %q", ok, detail)
	}
	h.cmd("ufw status verbose", strings.Replace(fxUfwVerbose, "deny (incoming)", "allow (incoming)", 1))
	if detail, ok := l.Apply(ctx, setFirewall, firewallBlock, rbOf(memory{})); ok || !strings.Contains(detail, "ufw default deny incoming") {
		t.Fatalf("default allow: %v %q", ok, detail)
	}
	h.cmdFail("ufw status verbose", "ERROR\n", 1)
	if detail, ok := l.Apply(ctx, setFirewall, firewallBlock, rbOf(memory{})); ok || !strings.Contains(detail, "not confirmed") {
		t.Fatalf("unreadable rules: %v %q", ok, detail)
	}
	if changed := h.ranWhere(func(c string) bool {
		return strings.Contains(c, "default") || strings.Contains(c, "delete") || strings.Contains(c, "allow ")
	}); len(changed) > 0 {
		t.Fatalf("checking block_incoming changed rules: %v", changed)
	}

	// firewalld: every zone in force has to refuse what it does not allow.
	fd := newFakeHost()
	fd.cmd("firewall-cmd --state", "running\n")
	fd.cmd("firewall-cmd --get-active-zones", "public\n  interfaces: eth0\ntrusted\n  sources: 192.0.2.0/24\n")
	fd.cmd("firewall-cmd --get-default-zone", "public\n")
	fd.cmd("firewall-cmd --zone=public --list-all", "public (active)\n  target: default\n  services: dhcpv6-client ssh\n  ports: 8443/tcp\n  rich rules: \n")
	fd.cmd("firewall-cmd --zone=trusted --list-all", "trusted (active)\n  target: ACCEPT\n  services: \n  ports: \n  rich rules: \n")
	if detail, ok := (&linuxOS{h: fd}).Apply(ctx, setFirewall, firewallBlock, rbOf(memory{})); ok || !strings.Contains(detail, "zone trusted accepts every incoming connection") {
		t.Fatalf("a zone that accepts everything: %v %q", ok, detail)
	}
	fd.cmd("firewall-cmd --get-active-zones", "public\n  interfaces: eth0\n")
	if detail, ok := (&linuxOS{h: fd}).Apply(ctx, setFirewall, firewallBlock, rbOf(memory{})); !ok || !strings.Contains(detail, "zone public lets in only: dhcpv6-client, ssh, 8443/tcp") {
		t.Fatalf("a zone that refuses by default: %v %q", ok, detail)
	}
	fd.cmdFail("firewall-cmd --zone=public --list-all", "Error: INVALID_ZONE\n", 112)
	if detail, ok := (&linuxOS{h: fd}).Apply(ctx, setFirewall, firewallBlock, rbOf(memory{})); ok || !strings.Contains(detail, "not confirmed") {
		t.Fatalf("unreadable zone: %v %q", ok, detail)
	}
	// Kernel rules without a front end.
	nf := newFakeHost()
	nf.cmd("nft list ruleset", "table inet filter {\n\tchain input {\n\t\ttype filter hook input priority filter; policy accept;\n\t\ttcp dport 23 drop\n\t}\n}\n")
	if detail, ok := (&linuxOS{h: nf}).Apply(ctx, setFirewall, firewallBlock, rbOf(memory{})); ok || !strings.Contains(detail, "accepted by default") {
		t.Fatalf("nftables accepting by default: %v %q", ok, detail)
	}
}

// firewalldHost is a computer with firewalld installed and stopped, SSH on
// 2222, and three places a zone can come from.
func firewalldHost() *fakeHost {
	h := newFakeHost()
	h.cmdFail("firewall-cmd --state", "not running\n", 252)
	h.cmd("sshd -T", "port 2222\n")
	h.cmd("ss -H -ltnp", fxSSProgs)
	h.cmd("ss -H -ltnu", "tcp LISTEN 0 128 0.0.0.0:2222 0.0.0.0:*\n")
	h.cmd("systemctl show -p Listen ssh.socket sshd.socket", "Listen=\n\nListen=\n")
	h.cmd("firewall-offline-cmd --get-default-zone", "public\n")
	h.file("/etc/firewalld/zones/work.xml", `<zone><interface name="eth1"/></zone>`).
		file("/etc/firewalld/zones/unused.xml", `<zone><service name="ssh"/></zone>`).
		file("/etc/NetworkManager/system-connections/office.nmconnection", "[connection]\nid=office\nzone=home\n")
	for _, z := range []string{"home", "public", "work"} {
		h.cmd("firewall-offline-cmd --zone="+z+" --add-port=2222/tcp", "success\n")
	}
	h.cmd("systemctl enable --now firewalld.service", "")
	h.cmd("systemctl disable --now firewalld.service", "")
	h.cmd("firewall-cmd --get-active-zones", "public\n  interfaces: eth0\nwork\n  interfaces: eth1\n")
	h.cmd("firewall-cmd --get-default-zone", "public\n")
	h.cmd("firewall-cmd --zone=public --list-all", "public (active)\n  target: default\n  services: dhcpv6-client\n  ports: 2222/tcp\n  rich rules: \n")
	h.cmd("firewall-cmd --zone=work --list-all", "work (active)\n  target: default\n  services: \n  ports: 2000-2300/tcp\n  rich rules: \n")
	return h
}

func TestLinuxFirewalldActivation(t *testing.T) {
	ctx := context.Background()
	h := firewalldHost()
	detail, ok := (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{}))
	if !ok || !strings.Contains(detail, "zone public, work") || !strings.Contains(detail, "kept open: 2222/tcp") {
		t.Fatalf("apply: %v %q", ok, detail)
	}
	// SSH was opened in every zone a connection could land in, before the start.
	calls := h.ranWhere(func(c string) bool {
		return strings.HasPrefix(c, "firewall-offline-cmd --zone") || strings.HasPrefix(c, "systemctl enable")
	})
	want := []string{"firewall-offline-cmd --zone=home --add-port=2222/tcp", "firewall-offline-cmd --zone=public --add-port=2222/tcp",
		"firewall-offline-cmd --zone=work --add-port=2222/tcp", "systemctl enable --now firewalld.service"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls:\n got %v\nwant %v", calls, want)
	}
	if len(h.ran("systemctl disable")) != 0 {
		t.Fatal("a firewall that allows SSH everywhere must stay on")
	}

	// With block_incoming the answer names what each zone lets in.
	h = firewalldHost()
	if detail, ok := (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallBlock, rbOf(memory{})); !ok || !strings.Contains(detail, "refuses incoming connections by default") {
		t.Fatalf("block_incoming: %v %q", ok, detail)
	}

	// A zone in force that does not allow SSH: firewalld is stopped again.
	h = firewalldHost()
	h.cmd("firewall-cmd --zone=work --list-all", "work (active)\n  target: default\n  services: \n  ports: 8080/tcp\n  rich rules: \n")
	detail, ok = (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{}))
	if ok || len(h.ran("systemctl disable --now firewalld.service")) != 1 || !strings.Contains(detail, "zone work does not allow SSH (2222/tcp)") {
		t.Fatalf("SSH closed in one zone: %v %q", ok, detail)
	}
	// firewalld started but will not describe itself: the same.
	h = firewalldHost()
	h.cmdFail("firewall-cmd --get-active-zones", "FirewallD is not running\n", 252)
	if detail, ok := (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{})); ok || len(h.ran("systemctl disable --now firewalld.service")) != 1 {
		t.Fatalf("zones unreadable after starting: %v %q", ok, detail)
	}
	// The default zone cannot be found out beforehand: nothing is started.
	h = firewalldHost()
	h.cmdFail("firewall-offline-cmd --get-default-zone", "", 1)
	if detail, ok := (&linuxOS{h: h}).Apply(ctx, setFirewall, firewallOn, rbOf(memory{})); ok || len(h.ran("systemctl enable")) != 0 || !strings.Contains(detail, "did not turn it on") {
		t.Fatalf("unknown default zone: %v %q", ok, detail)
	}
	// SSH on its usual port is recognised through the ssh service of a zone.
	if !parseFirewalldZone("public", "  target: default\n  services: ssh\n  ports: \n").allows("22/tcp") ||
		parseFirewalldZone("public", "  target: default\n  services: ssh\n  ports: \n").allows("2222/tcp") {
		t.Fatal("the ssh service allows port 22 and nothing else")
	}
}

func TestLinuxAutoUpdatesApplyAndRevert(t *testing.T) {
	ctx := context.Background()
	spec := &core.PolicySpec{OSUpdates: &core.OSUpdatePolicy{AutoInstall: true}}
	aptHost := func(dump string) *fakeHost {
		h := newFakeHost()
		h.cmd("apt-get -s -o Debug::NoLocking=true upgrade", "")
		h.cmd("unattended-upgrade --version", "")
		h.cmd("apt-config dump", dump)
		h.file("/etc/cron.daily/apt-compat", "#!/bin/sh\n")
		h.onRun = func(h *fakeHost, cmd string) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if _, written := h.files[aptForestConf]; written && cmd == "apt-config dump" {
				h.cmds[cmd] = fakeOut{out: "APT::Periodic::Enable \"1\";\nAPT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n"}
			}
		}
		return h
	}
	on := "APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n"

	h := aptHost("APT::Periodic::Update-Package-Lists \"0\";\n")
	l := &linuxOS{h: h}
	mem := memory{}
	detail, ok := l.Apply(ctx, setOSUpdates, spec, rbOf(mem))
	if !ok || !strings.Contains(h.files[aptForestConf], `APT::Periodic::Unattended-Upgrade "1";`) || mem["file"] != aptForestConf {
		t.Fatalf("apply: %v %q %v", ok, detail, mem)
	}
	if err := l.Revert(ctx, setOSUpdates, rbOf(mem)); err != nil || len(mem) != 0 {
		t.Fatalf("revert: %v %v", err, mem)
	}
	if _, still := h.files[aptForestConf]; still {
		t.Fatal("revert must remove the file the agent wrote")
	}
	// A computer where updates were already on is left alone, and so is its configuration on revert.
	h2 := aptHost(on)
	mem2 := memory{}
	if _, ok := (&linuxOS{h: h2}).Apply(ctx, setOSUpdates, spec, rbOf(mem2)); !ok || len(mem2) != 0 || len(h2.ran("write ")) != 0 {
		t.Fatalf("already on: %v %v", ok, mem2)
	}
	// The tool is missing: the agent says what to install and installs nothing itself.
	h3 := newFakeHost()
	h3.cmd("apt-get -s -o Debug::NoLocking=true upgrade", "")
	if detail, ok := (&linuxOS{h: h3}).Apply(ctx, setOSUpdates, spec, rbOf(memory{})); ok || !strings.Contains(detail, "apt install unattended-upgrades") {
		t.Fatalf("missing tool: %v %q", ok, detail)
	}

	// The settings alone are not "on". APT::Periodic::Enable "0" switches everything off...
	if st := (&linuxOS{h: aptHost("APT::Periodic::Enable \"0\";\n" + on)}).autoUpdates(ctx); st.on == nil || *st.on {
		t.Fatal("APT::Periodic::Enable 0 means no automatic updates")
	}
	// ...and so does a timer that is not running, on a systemd computer.
	h4 := aptHost(on)
	h4.file("/run/systemd/system/placeholder", "")
	h4.cmd("systemctl is-enabled "+aptTimer, "enabled\n")
	h4.cmdFail("systemctl is-active "+aptTimer, "inactive\n", 3)
	st := (&linuxOS{h: h4}).autoUpdates(ctx)
	if st.on == nil || *st.on || !strings.Contains(st.why, aptTimer) {
		t.Fatalf("a stopped timer: %+v", st)
	}
	if f := (&linuxOS{h: h4}).Facts(ctx); f.AutoUpdates == nil || *f.AutoUpdates {
		t.Fatal("the inventory and the policy must agree: updates are off")
	}
	if detail, ok := (&linuxOS{h: h4}).Apply(ctx, setOSUpdates, spec, rbOf(memory{})); ok || !strings.Contains(detail, "still off") {
		t.Fatalf("the agent must not claim updates are on when the timer is stopped: %v %q", ok, detail)
	}
	h4.cmd("systemctl is-active "+aptTimer, "active\n")
	if st := (&linuxOS{h: h4}).autoUpdates(ctx); st.on == nil || !*st.on {
		t.Fatalf("settings and a running timer: %+v", st)
	}
	// Without systemd and without cron's daily job nothing starts apt.
	h5 := aptHost(on)
	delete(h5.files, "/etc/cron.daily/apt-compat")
	if st := (&linuxOS{h: h5}).autoUpdates(ctx); st.on == nil || *st.on {
		t.Fatalf("nothing starts apt's daily job: %+v", st)
	}
}

// dnf: the timer goes back to exactly how it was found.
func TestLinuxDnfTimerIsRestoredAsFound(t *testing.T) {
	ctx := context.Background()
	spec := &core.PolicySpec{OSUpdates: &core.OSUpdatePolicy{AutoInstall: true}}
	const timer = "dnf-automatic-install.timer"
	dnfHost := func(enabled, active bool) (*fakeHost, *[2]bool) {
		state := &[2]bool{enabled, active}
		h := newFakeHost()
		h.cmd("dnf --version", "")
		h.cmd("systemctl list-unit-files --no-legend --no-pager dnf-automatic-install.timer dnf-automatic.timer dnf5-automatic.timer", timer+" disabled disabled\n")
		sync := func() {
			h.cmds["systemctl is-enabled "+timer] = map[bool]fakeOut{true: {out: "enabled\n"}, false: {out: "disabled\n", code: 1}}[state[0]]
			h.cmds["systemctl is-active "+timer] = map[bool]fakeOut{true: {out: "active\n"}, false: {out: "inactive\n", code: 3}}[state[1]]
		}
		sync()
		h.cmd("systemctl enable --now "+timer, "")
		h.cmd("systemctl stop "+timer, "")
		h.cmd("systemctl disable "+timer, "")
		h.onRun = func(h *fakeHost, cmd string) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.cmds[cmd].code != 0 {
				return // the command fails: nothing changes
			}
			switch cmd {
			case "systemctl enable --now " + timer:
				*state = [2]bool{true, true}
			case "systemctl stop " + timer:
				state[1] = false
			case "systemctl disable " + timer:
				state[0] = false
			default:
				return
			}
			sync()
		}
		return h, state
	}

	// Found off: turned on, and off again when the policy goes.
	h, state := dnfHost(false, false)
	l := &linuxOS{h: h}
	mem := memory{}
	if detail, ok := l.Apply(ctx, setOSUpdates, spec, rbOf(mem)); !ok || *state != [2]bool{true, true} {
		t.Fatalf("apply: %v %q", ok, detail)
	}
	if !reflect.DeepEqual(mem, memory{"timer": timer, "timer_enabled": "no", "timer_active": "no"}) {
		t.Fatalf("what the agent remembers: %v", mem)
	}
	if err := l.Revert(ctx, setOSUpdates, rbOf(mem)); err != nil || *state != [2]bool{false, false} || len(mem) != 0 {
		t.Fatalf("revert: %v %v %v", err, *state, mem)
	}

	// Found enabled but stopped (somebody chose that): only started, and on
	// revert only stopped. It is never disabled.
	h, state = dnfHost(true, false)
	l = &linuxOS{h: h}
	mem = memory{}
	if _, ok := l.Apply(ctx, setOSUpdates, spec, rbOf(mem)); !ok || mem["timer_enabled"] != "yes" || mem["timer_active"] != "no" {
		t.Fatalf("apply on an enabled, stopped timer: %v %v", ok, mem)
	}
	if err := l.Revert(ctx, setOSUpdates, rbOf(mem)); err != nil || *state != [2]bool{true, false} || len(h.ran("systemctl disable")) != 0 {
		t.Fatalf("revert must put back exactly what was there: %v %v %v", err, *state, h.ran("systemctl "))
	}

	// A restore that fails keeps the note.
	h, state = dnfHost(false, false)
	l = &linuxOS{h: h}
	mem = memory{}
	l.Apply(ctx, setOSUpdates, spec, rbOf(mem))
	h.cmdFail("systemctl disable "+timer, "Failed to disable unit: Access denied\n", 1)
	if err := l.Revert(ctx, setOSUpdates, rbOf(mem)); err == nil || mem["timer"] != timer {
		t.Fatalf("a failed restore must be reported and remembered: %v %v", err, mem)
	}
	h.cmd("systemctl disable "+timer, "")
	if err := l.Revert(ctx, setOSUpdates, rbOf(mem)); err != nil || len(mem) != 0 || state[0] {
		t.Fatalf("the second try: %v %v", err, mem)
	}
}

// GNOME: the files alone change nothing; the database has to be compiled and
// the profile has to include it. All of it is undone, and only what the agent made.
func TestLinuxScreenLockCompilesAndCleansUp(t *testing.T) {
	ctx := context.Background()
	spec := &core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 10}}
	gnome := func() *fakeHost {
		h := newFakeHost()
		h.file("/usr/share/wayland-sessions/gnome.desktop", "[Desktop Entry]\n").file("/usr/share/gnome-shell/placeholder", "")
		h.cmd("dconf update", "")
		h.onRun = func(h *fakeHost, cmd string) {
			if cmd == "dconf update" {
				h.mu.Lock()
				if h.cmds[cmd].code == 0 {
					h.files["/etc/dconf/db/local"] = "compiled"
				}
				h.mu.Unlock()
			}
		}
		return h
	}
	h := gnome()
	l := &linuxOS{h: h}
	mem := memory{}
	// The first compile fails: not applied, and the next pass tries again.
	h.cmdFail("dconf update", "error: cannot open db\n", 1)
	if detail, ok := l.Apply(ctx, setScreenLock, spec, rbOf(mem)); ok || !strings.Contains(detail, "not in force yet") {
		t.Fatalf("a failed compile must not count as applied: %v %q", ok, detail)
	}
	if mem["compiled"] != "" || mem["settings"] == "" || mem["profile"] == "" {
		t.Fatalf("after a failed compile: %v", mem)
	}
	h.cmd("dconf update", "")
	if detail, ok := l.Apply(ctx, setScreenLock, spec, rbOf(mem)); !ok || len(h.ran("dconf update")) != 2 || mem["compiled"] == "" {
		t.Fatalf("the retry: %v %q %v", ok, detail, mem)
	}
	if !strings.Contains(h.files[dconfSettings], "idle-delay=uint32 600") || h.files[dconfProfile] != dconfProfileText {
		t.Fatalf("files: %q %q", h.files[dconfSettings], h.files[dconfProfile])
	}
	// In place: a further pass runs nothing.
	if _, ok := l.Apply(ctx, setScreenLock, spec, rbOf(mem)); !ok || len(h.ran("dconf update")) != 2 {
		t.Fatalf("a pass with everything in place must not compile again: %v", h.ran("dconf"))
	}
	// A changed policy compiles again.
	if _, ok := l.Apply(ctx, setScreenLock, &core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 5}}, rbOf(mem)); !ok || len(h.ran("dconf update")) != 3 {
		t.Fatal("a changed idle time must be compiled")
	}
	// Undo: files gone, database rebuilt, the profile the agent wrote gone.
	h.cmdFail("dconf update", "error\n", 1)
	if err := l.Revert(ctx, setScreenLock, rbOf(mem)); err == nil || len(mem) == 0 {
		t.Fatalf("an undo whose compile fails leaves the lock in force and must say so: %v %v", err, mem)
	}
	h.cmd("dconf update", "")
	h.file(dconfSettings, "left over").file(dconfLocks, "left over") // as if the first try had not removed them
	if err := l.Revert(ctx, setScreenLock, rbOf(mem)); err != nil || len(mem) != 0 {
		t.Fatalf("undo: %v %v", err, mem)
	}
	for _, f := range []string{dconfSettings, dconfLocks, dconfProfile} {
		if _, still := h.files[f]; still {
			t.Fatalf("%s is still there", f)
		}
	}

	// A profile that was there before, or that somebody edited, is not removed.
	h = gnome()
	h.file(dconfProfile, "user-db:user\nsystem-db:local\nsystem-db:site\n")
	l = &linuxOS{h: h}
	mem = memory{}
	if _, ok := l.Apply(ctx, setScreenLock, spec, rbOf(mem)); !ok || mem["profile"] != "" {
		t.Fatalf("an existing profile is used as it is: %v %v", ok, mem)
	}
	if err := l.Revert(ctx, setScreenLock, rbOf(mem)); err != nil || h.files[dconfProfile] == "" {
		t.Fatalf("the administrator's profile must stay: %v", err)
	}
	// A profile without the system database: the agent does not edit it.
	h = gnome()
	h.file(dconfProfile, "user-db:user\n")
	if detail, ok := (&linuxOS{h: h}).Apply(ctx, setScreenLock, spec, rbOf(memory{})); ok || !strings.Contains(detail, "system-db:local") || len(h.ran("write ")) != 0 {
		t.Fatalf("a profile the agent would have to edit: %v %q", ok, detail)
	}
	// No desktop at all: nothing to lock, nothing written.
	if detail, ok := (&linuxOS{h: newFakeHost()}).Apply(ctx, setScreenLock, spec, rbOf(memory{})); !ok || !strings.Contains(detail, "no graphical desktop") {
		t.Fatalf("no desktop: %v %q", ok, detail)
	}
}

func TestLinuxSoftwareFailureIsNotAnEmptyList(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.cmdFail(`dpkg-query -W -f ${Package}\t${Version}\t${db:Status-Abbrev}\t${Maintainer}\n`, "dpkg-query: error: database is locked\n", 2)
	h.cmd("pacman -Q", "example-shell 5.0-1\n")
	if list, err := (&linuxOS{h: h}).Software(ctx); err == nil {
		t.Fatalf("one package source failing must fail the whole list, got %v", list)
	}
	if list, err := (&linuxOS{h: newFakeHost()}).Software(ctx); err == nil {
		t.Fatalf("no package manager at all is not an empty computer, got %v", list)
	}
	// A package manager that answers with nothing is a real, empty list.
	h2 := newFakeHost()
	h2.cmd("pacman -Q", "")
	if list, err := (&linuxOS{h: h2}).Software(ctx); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("an empty answer: %v %v", list, err)
	}
	// Pending updates on pacman come from the lists on disk, without the network.
	h2.cmd("pacman -Qu", "example-shell 5.0-1 -> 5.1-1\n")
	if n := (&linuxOS{h: h2}).updatesPending(ctx, "pacman"); n == nil || *n != 1 {
		t.Fatalf("pacman updates: %v", n)
	}
	h2.cmdFail("pacman -Qu", "", 1)
	if n := (&linuxOS{h: h2}).updatesPending(ctx, "pacman"); n == nil || *n != 0 {
		t.Fatalf("pacman with nothing to update: %v", n)
	}
}
