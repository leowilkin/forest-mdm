package agentd

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/core"
)

// linuxOS implements platform for Linux. Everything goes through host, so the
// collectors can be tested with captured output on any operating system.
type linuxOS struct{ h host }

func (l *linuxOS) OS() core.Platform { return core.Linux }

func (l *linuxOS) Settings() []string {
	return []string{setFirewall, setOSUpdates, setScreenLock, setDiskEncryption, setPasscode}
}

func (l *linuxOS) readTrim(path string) string {
	b, err := l.h.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}

// ---- identity and facts ----

func (l *linuxOS) Identity(ctx context.Context) Identity {
	dmi := func(name string) string { return cleanDMI(l.readTrim("/sys/class/dmi/id/" + name)) }
	id := Identity{Serial: dmi("product_serial"), HardwareUUID: strings.ToUpper(dmi("product_uuid")),
		Model: dmi("product_name"), Manufacturer: dmi("sys_vendor")}
	if v := dmi("product_version"); v != "" && strings.HasPrefix(id.Manufacturer, "LENOVO") {
		id.Model = v + " (" + id.Model + ")" // Lenovo puts the name people know in the version field
	}
	// Boards without DMI (most ARM single-board computers) describe themselves in the device tree.
	if id.Model == "" {
		id.Model = l.readTrim("/proc/device-tree/model")
	}
	if id.Serial == "" {
		id.Serial = cleanDMI(l.readTrim("/proc/device-tree/serial-number"))
	}
	return id
}

func (l *linuxOS) Facts(ctx context.Context) core.Facts {
	var f core.Facts
	osr := parseOSRelease(l.readTrim("/etc/os-release"))
	if len(osr) == 0 {
		osr = parseOSRelease(l.readTrim("/usr/lib/os-release"))
	}
	f.OSName, f.OSVersion = osr["NAME"], osr["VERSION_ID"]
	f.OSBuild = osr["BUILD_ID"]
	if f.OSBuild == "" {
		f.OSBuild = osr["VERSION"]
	}
	if f.OSName == "" {
		f.OSName = "Linux"
	}
	f.Kernel = l.readTrim("/proc/sys/kernel/osrelease")
	f.CPU, f.CPUCores = parseCPUInfo(l.readTrim("/proc/cpuinfo"))
	f.MemoryBytes = parseMemTotal(l.readTrim("/proc/meminfo"))
	f.UptimeSeconds = parseUptime(l.readTrim("/proc/uptime"))
	f.BatteryPercent = l.battery()
	f.LastUser = l.lastUser(ctx)
	f.DiskEncrypted = l.diskEncrypted(ctx)
	fw := l.firewallState(ctx)
	if fw.known {
		f.FirewallEnabled = ptr(fw.enabled)
	}
	f.SecureBoot = l.secureBoot()
	au := l.autoUpdates(ctx)
	f.AutoUpdates = au.on
	f.UpdatesPending = l.updatesPending(ctx, au.manager)
	f.ScreenLock = l.screenLockFact()
	f.PasscodeSet, _ = l.passcodeSet()
	f.Extra = map[string]any{}
	if fw.backend != "" {
		f.Extra["firewall"] = fw.backend
	}
	if au.manager != "" {
		f.Extra["package_manager"] = au.manager
	}
	if l.h.Has("systemd-detect-virt") {
		if out, err := l.h.Run(ctx, "systemd-detect-virt"); err == nil && strings.TrimSpace(out) != "none" {
			f.Extra["virtualization"] = strings.TrimSpace(out)
		}
	}
	if len(f.Extra) == 0 {
		f.Extra = nil
	}
	return f
}

func (l *linuxOS) battery() *int {
	for _, dir := range l.h.Glob("/sys/class/power_supply/*") {
		if l.readTrim(dir+"/type") != "Battery" || l.readTrim(dir+"/scope") == "Device" {
			continue // "Device" scope is a mouse or keyboard battery
		}
		if n, err := strconv.Atoi(l.readTrim(dir + "/capacity")); err == nil && n >= 0 && n <= 100 {
			return &n
		}
	}
	return nil
}

// lastUser is the person at the computer: the user of a graphical or console
// session if there is one, else the most recent login on record.
func (l *linuxOS) lastUser(ctx context.Context) string {
	if l.h.Has("loginctl") {
		if out, err := l.h.Run(ctx, "loginctl", "list-sessions", "--no-legend", "--no-pager"); err == nil {
			if s := pickSession(parseLoginctlSessions(out)); s != nil {
				return s.user
			}
		}
	}
	if l.h.Has("last") {
		if out, err := l.h.Run(ctx, "last", "-n", "20"); err == nil {
			return parseLastUser(out)
		}
	}
	return ""
}

func (l *linuxOS) secureBoot() *bool {
	if !l.h.Exists("/sys/firmware/efi") {
		return ptr(false) // started by a BIOS: there is no Secure Boot
	}
	for _, p := range l.h.Glob("/sys/firmware/efi/efivars/SecureBoot-*") {
		b, err := l.h.ReadFile(p)
		if err != nil {
			return nil
		}
		if len(b) >= 5 {
			return ptr(b[4] == 1)
		}
	}
	if l.h.Exists("/sys/firmware/efi/efivars") && len(l.h.ReadDir("/sys/firmware/efi/efivars")) > 0 {
		return ptr(false) // UEFI variables are readable and there is no SecureBoot variable
	}
	return nil
}

// diskEncrypted reports whether the root filesystem sits on LUKS.
func (l *linuxOS) diskEncrypted(ctx context.Context) *bool {
	if !l.h.Has("lsblk") {
		return nil
	}
	out, err := l.h.Run(ctx, "lsblk", "-J", "-o", "NAME,TYPE,FSTYPE,MOUNTPOINT")
	if err != nil {
		return nil
	}
	return parseLsblkEncrypted([]byte(out))
}

// ---- firewall ----

type fwState struct {
	known   bool // false: could not tell (usually not root)
	enabled bool
	backend string // ufw, firewalld, nftables, iptables
}

func (l *linuxOS) firewallState(ctx context.Context) fwState {
	if l.h.Has("ufw") {
		if out, err := l.h.RunAll(ctx, "ufw", "status"); err == nil {
			if ufwActive(out) {
				return fwState{true, true, "ufw"}
			}
		} else if conf, err := l.h.ReadFile("/etc/ufw/ufw.conf"); err == nil && ufwConfEnabled(string(conf)) {
			return fwState{true, true, "ufw"}
		}
	}
	if l.h.Has("firewall-cmd") {
		if out, _ := l.h.RunAll(ctx, "firewall-cmd", "--state"); strings.TrimSpace(out) == "running" {
			return fwState{true, true, "firewalld"}
		}
	}
	// No front end is active. Rules loaded straight into the kernel still count.
	answered := false
	if l.h.Has("nft") {
		if out, err := l.h.Run(ctx, "nft", "list", "ruleset"); err == nil {
			answered = true
			if nftFiltersInput(out) {
				return fwState{true, true, "nftables"}
			}
		}
	}
	if !answered && l.h.Has("iptables") {
		if out, err := l.h.Run(ctx, "iptables", "-S", "INPUT"); err == nil {
			answered = true
			if iptablesFiltersInput(out) {
				return fwState{true, true, "iptables"}
			}
		}
	}
	if answered || (!l.h.Has("nft") && !l.h.Has("iptables")) {
		return fwState{known: true}
	}
	return fwState{}
}

// sshPorts returns the ports the SSH server listens on, or nil when there is
// no SSH server. When in doubt it includes 22.
func (l *linuxOS) sshPorts(ctx context.Context) []int {
	if !l.h.Has("sshd") && !l.h.Exists("/etc/ssh/sshd_config") {
		return nil
	}
	var ports []int
	if out, err := l.h.Run(ctx, "sshd", "-T"); err == nil {
		ports = parseSSHPorts(out)
	}
	if len(ports) == 0 {
		conf := l.readTrim("/etc/ssh/sshd_config")
		for _, f := range l.h.Glob("/etc/ssh/sshd_config.d/*.conf") {
			conf += "\n" + l.readTrim(f)
		}
		ports = parseSSHPorts(conf)
	}
	if len(ports) == 0 {
		ports = []int{22}
	}
	return ports
}

func (l *linuxOS) applyFirewall(ctx context.Context, fw *core.FirewallPolicy) (string, bool) {
	if !fw.Enabled {
		return "the policy does not ask for the firewall to be on", true
	}
	st := l.firewallState(ctx)
	if st.enabled {
		if fw.BlockIncoming {
			return l.verifyBlockIncoming(ctx, st.backend)
		}
		return st.backend + " is on", true
	}
	if !l.h.Admin() {
		if !st.known {
			return "cannot tell whether a firewall is on: the agent is not running as root", false
		}
		return "the firewall is off and the agent is not running as root, so it cannot turn it on", false
	}
	const noFrontEnd = "no firewall is on, and neither ufw nor firewalld is installed. Install one (for example `apt install ufw`) and the agent turns it on."
	if !l.h.Has("ufw") && !(l.h.Has("firewall-offline-cmd") && l.h.Has("systemctl")) {
		return noFrontEnd, false
	}
	// Turning a firewall on must not cut anyone off. SSH always stays
	// reachable; unless the policy asks to block incoming connections, every
	// service that is listening right now stays reachable too.
	keep := map[string]bool{}
	for _, p := range l.sshPorts(ctx) {
		keep[fmt.Sprintf("%d/tcp", p)] = true
	}
	if !fw.BlockIncoming {
		out, err := l.h.Run(ctx, "ss", "-H", "-ltnu")
		if err != nil {
			return "did not turn the firewall on: could not list the services that are listening (" + err.Error() + "), and turning it on blind could cut them off", false
		}
		for _, p := range parseListeningPorts(out) {
			keep[p] = true
		}
	}
	ports := make([]string, 0, len(keep))
	for p := range keep {
		ports = append(ports, p)
	}
	sort.Slice(ports, func(i, j int) bool {
		a, _ := strconv.Atoi(strings.Split(ports[i], "/")[0])
		b, _ := strconv.Atoi(strings.Split(ports[j], "/")[0])
		if a != b {
			return a < b
		}
		return ports[i] < ports[j]
	})
	kept := "nothing was listening"
	if len(ports) > 0 {
		kept = "kept open: " + strings.Join(ports, ", ")
	}
	switch {
	case l.h.Has("ufw"):
		for _, p := range ports {
			if out, err := l.h.RunAll(ctx, "ufw", "allow", p, "comment", "Forest: open when the firewall was turned on"); err != nil {
				return "did not turn ufw on: could not keep " + p + " open: " + lastLine(out, 200), false
			}
		}
		if out, err := l.h.RunAll(ctx, "ufw", "--force", "enable"); err != nil {
			return "could not turn ufw on: " + lastLine(out, 200), false
		}
		if now := l.firewallState(ctx); !now.enabled {
			return "ufw was asked to turn on but reports that it is off", false
		}
		return "turned on ufw (" + kept + ")", true
	case l.h.Has("firewall-offline-cmd") && l.h.Has("systemctl"):
		for _, p := range ports {
			if out, err := l.h.RunAll(ctx, "firewall-offline-cmd", "--add-port="+p); err != nil {
				return "did not turn firewalld on: could not keep " + p + " open: " + lastLine(out, 200), false
			}
		}
		if out, err := l.h.RunAll(ctx, "systemctl", "enable", "--now", "firewalld.service"); err != nil {
			return "could not turn firewalld on: " + lastLine(out, 200), false
		}
		if now := l.firewallState(ctx); !now.enabled {
			return "firewalld was started but reports that it is not running", false
		}
		return "turned on firewalld (" + kept + ")", true
	}
	return noFrontEnd, false
}

// verifyBlockIncoming checks that an active firewall refuses incoming
// connections by default. The agent does not rewrite rules somebody else set up.
func (l *linuxOS) verifyBlockIncoming(ctx context.Context, backend string) (string, bool) {
	switch backend {
	case "ufw":
		out, err := l.h.RunAll(ctx, "ufw", "status", "verbose")
		if err != nil {
			return "ufw is on; could not read its default for incoming connections", false
		}
		if ufwDeniesIncoming(out) {
			return "ufw is on and refuses incoming connections by default", true
		}
		return "ufw is on but allows incoming connections by default; run `ufw default deny incoming`", false
	case "firewalld":
		return "firewalld is on and refuses incoming connections that its zone does not allow", true
	case "nftables":
		if out, err := l.h.Run(ctx, "nft", "list", "ruleset"); err == nil && nftInputPolicyDrop(out) {
			return "nftables is on and drops incoming connections by default", true
		}
		return "nftables rules are loaded but incoming connections are accepted by default", false
	case "iptables":
		if out, err := l.h.Run(ctx, "iptables", "-S", "INPUT"); err == nil && strings.Contains(out, "-P INPUT DROP") {
			return "iptables is on and drops incoming connections by default", true
		}
		return "iptables rules are loaded but incoming connections are accepted by default", false
	}
	return "a firewall is on", true
}

// ---- automatic updates ----

type autoUpdateState struct {
	on        *bool
	manager   string // apt, dnf, pacman, apk, zypper
	installed bool   // the tool that installs updates unattended is present
}

const (
	aptForestConf = "/etc/apt/apt.conf.d/99forest-auto-upgrades"
	dnfAutoConf   = "/etc/dnf/automatic.conf"
)

func (l *linuxOS) packageManager() string {
	for _, m := range []struct{ tool, name string }{{"apt-get", "apt"}, {"dnf", "dnf"}, {"yum", "dnf"}, {"zypper", "zypper"}, {"pacman", "pacman"}, {"apk", "apk"}} {
		if l.h.Has(m.tool) {
			return m.name
		}
	}
	return ""
}

func (l *linuxOS) dnfTimers(ctx context.Context) (installTimer, plainTimer string) {
	out, _ := l.h.RunAll(ctx, "systemctl", "list-unit-files", "--no-legend", "--no-pager", "dnf-automatic-install.timer", "dnf-automatic.timer", "dnf5-automatic.timer")
	for _, name := range []string{"dnf5-automatic.timer", "dnf-automatic.timer"} {
		if strings.Contains(out, name) {
			plainTimer = name
		}
	}
	if strings.Contains(out, "dnf-automatic-install.timer") {
		installTimer = "dnf-automatic-install.timer"
	}
	return
}

func (l *linuxOS) timerEnabled(ctx context.Context, name string) bool {
	out, _ := l.h.RunAll(ctx, "systemctl", "is-enabled", name)
	return strings.TrimSpace(out) == "enabled"
}

func (l *linuxOS) autoUpdates(ctx context.Context) autoUpdateState {
	st := autoUpdateState{manager: l.packageManager()}
	switch st.manager {
	case "apt":
		st.installed = l.h.Has("unattended-upgrade") || l.h.Has("unattended-upgrades")
		if !st.installed {
			st.on = ptr(false)
			return st
		}
		out, err := l.h.Run(ctx, "apt-config", "dump")
		if err != nil {
			return st
		}
		cfg := parseAptConfig(out)
		on := func(k string) bool { v := cfg[k]; return v != "" && v != "0" }
		st.on = ptr(on("APT::Periodic::Unattended-Upgrade") && on("APT::Periodic::Update-Package-Lists"))
	case "dnf":
		if !l.h.Has("systemctl") {
			return st
		}
		install, plain := l.dnfTimers(ctx)
		st.installed = install != "" || plain != ""
		if !st.installed {
			st.on = ptr(false)
			return st
		}
		applies := iniValue(l.readTrim(dnfAutoConf), "commands", "apply_updates")
		st.on = ptr((install != "" && l.timerEnabled(ctx, install)) ||
			(plain != "" && l.timerEnabled(ctx, plain) && isYes(applies)))
	}
	return st
}

func isYes(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "yes", "true", "1", "on":
		return true
	}
	return false
}

func (l *linuxOS) updatesPending(ctx context.Context, manager string) *int {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	switch manager {
	case "apt":
		// A simulated upgrade reads the package lists already on disk; it
		// changes nothing and needs neither root nor the network.
		if out, err := l.h.Run(ctx, "apt-get", "-s", "-o", "Debug::NoLocking=true", "upgrade"); err == nil {
			return ptr(countPrefix(out, "Inst "))
		}
	case "dnf":
		tool := "dnf"
		if !l.h.Has("dnf") {
			tool = "yum"
		}
		// -C: answer from the cache, never the network. Exit status 100 means "updates available".
		out, err := l.h.Run(ctx, tool, "-q", "-C", "check-update")
		if err == nil || exitCode(err) == 100 {
			return ptr(countDnfUpdates(out))
		}
	case "apk":
		if out, err := l.h.Run(ctx, "apk", "list", "--upgradable"); err == nil {
			return ptr(countLines(out))
		}
	case "pacman":
		if l.h.Has("checkupdates") { // from pacman-contrib; works on a copy of the database
			out, err := l.h.Run(ctx, "checkupdates")
			if err == nil {
				return ptr(countLines(out))
			}
			if exitCode(err) == 2 { // "no updates"
				return ptr(0)
			}
		}
	}
	return nil
}

func (l *linuxOS) applyOSUpdates(ctx context.Context, u *core.OSUpdatePolicy, mem memory) (string, bool) {
	if !u.AutoInstall {
		return "the policy does not ask for automatic updates", true
	}
	st := l.autoUpdates(ctx)
	if st.on != nil && *st.on {
		return "automatic updates are on (" + st.manager + ")", true
	}
	root := l.h.Admin()
	switch st.manager {
	case "apt":
		if !st.installed {
			return "automatic updates are off: unattended-upgrades is not installed. Install it with `apt install unattended-upgrades` and the agent turns it on.", false
		}
		if !root {
			return "automatic updates are off and the agent is not running as root, so it cannot turn them on", false
		}
		conf := "// Written by the Forest agent because a policy asks for automatic updates.\n// It is removed when the policy goes away.\n" +
			"APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n"
		if err := l.h.WriteFile(aptForestConf, []byte(conf), 0o644); err != nil {
			return "could not turn automatic updates on: " + err.Error(), false
		}
		mem["file"] = aptForestConf
		if now := l.autoUpdates(ctx); now.on == nil || !*now.on {
			return "wrote " + aptForestConf + " but apt still reports automatic updates as off; another file in /etc/apt/apt.conf.d overrides it", false
		}
		return "turned on unattended-upgrades (" + aptForestConf + ")", true
	case "dnf":
		if !st.installed {
			return "automatic updates are off: dnf-automatic is not installed. Install it with `dnf install dnf-automatic` and the agent turns it on.", false
		}
		if !root {
			return "automatic updates are off and the agent is not running as root, so it cannot turn them on", false
		}
		install, plain := l.dnfTimers(ctx)
		timer := install
		if timer == "" {
			timer = plain
			if !isYes(iniValue(l.readTrim(dnfAutoConf), "commands", "apply_updates")) {
				if l.h.Exists(dnfAutoConf) {
					return "automatic updates only download: set `apply_updates = yes` under [commands] in " + dnfAutoConf, false
				}
				conf := "# Written by the Forest agent because a policy asks for automatic updates.\n[commands]\napply_updates = yes\n"
				if err := l.h.WriteFile(dnfAutoConf, []byte(conf), 0o644); err != nil {
					return "could not turn automatic updates on: " + err.Error(), false
				}
				mem["file"] = dnfAutoConf
			}
		}
		if out, err := l.h.RunAll(ctx, "systemctl", "enable", "--now", timer); err != nil {
			return "could not turn on " + timer + ": " + lastLine(out, 200), false
		}
		mem["timer"] = timer
		return "turned on automatic updates (" + timer + ")", true
	case "":
		return "automatic updates: no package manager the agent knows was found", false
	}
	return "the agent cannot check or turn on automatic updates with " + st.manager + "; set them up on this computer yourself", false
}

// ---- screen lock ----

const (
	dconfProfile  = "/etc/dconf/profile/user"
	dconfSettings = "/etc/dconf/db/local.d/50-forest-screen-lock"
	dconfLocks    = "/etc/dconf/db/local.d/locks/50-forest-screen-lock"
)

func (l *linuxOS) hasDesktop() bool {
	return len(l.h.Glob("/usr/share/xsessions/*.desktop"))+len(l.h.Glob("/usr/share/wayland-sessions/*.desktop")) > 0
}

func (l *linuxOS) hasGNOME() bool {
	return l.h.Has("gnome-shell") || l.h.Exists("/usr/share/gnome-shell")
}

// screenLockFact reads the system-wide GNOME settings. Per-user settings of
// other desktops are not visible to the agent, so the answer is often unknown.
func (l *linuxOS) screenLockFact() *bool {
	var idle, lock string
	for _, f := range l.h.Glob("/etc/dconf/db/*.d/*") {
		text := l.readTrim(f)
		if v := iniValue(text, "org/gnome/desktop/session", "idle-delay"); v != "" {
			idle = v
		}
		if v := iniValue(text, "org/gnome/desktop/screensaver", "lock-enabled"); v != "" {
			lock = v
		}
	}
	if idle == "" || lock == "" {
		return nil
	}
	return ptr(lock == "true" && dconfUint(idle) > 0)
}

func dconfUint(v string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "uint32")))
	return n
}

func (l *linuxOS) applyScreenLock(ctx context.Context, s *core.ScreenLockPolicy, mem memory) (string, bool) {
	if s.MaxIdleMinutes <= 0 {
		return "the policy sets no idle time", true
	}
	if !l.hasDesktop() {
		return "no graphical desktop is installed, so there is no screen to lock", true
	}
	if !l.hasGNOME() || !l.h.Has("dconf") {
		return "the agent sets the screen lock for GNOME only; this computer's desktop has no system-wide setting the agent manages", false
	}
	settings := fmt.Sprintf("# Written by the Forest agent because a policy asks for a screen lock.\n[org/gnome/desktop/session]\nidle-delay=uint32 %d\n\n[org/gnome/desktop/screensaver]\nlock-enabled=true\nlock-delay=uint32 %d\n",
		s.MaxIdleMinutes*60, max(s.GraceSeconds, 0))
	locks := "/org/gnome/desktop/session/idle-delay\n/org/gnome/desktop/screensaver/lock-enabled\n/org/gnome/desktop/screensaver/lock-delay\n"
	if l.readTrim(dconfSettings) == strings.TrimSpace(settings) && l.readTrim(dconfLocks) == strings.TrimSpace(locks) {
		return fmt.Sprintf("GNOME locks the screen after %d idle minutes", s.MaxIdleMinutes), true
	}
	if !l.h.Admin() {
		return "the screen lock is not set and the agent is not running as root, so it cannot set it", false
	}
	profile := l.readTrim(dconfProfile)
	switch {
	case profile == "":
		if err := l.h.WriteFile(dconfProfile, []byte("user-db:user\nsystem-db:local\n"), 0o644); err != nil {
			return "could not set the screen lock: " + err.Error(), false
		}
		mem["profile"] = dconfProfile
	case !strings.Contains(profile, "system-db:local"):
		return "could not set the screen lock: " + dconfProfile + " does not include `system-db:local`; add that line and the agent applies the setting", false
	}
	if err := l.h.WriteFile(dconfSettings, []byte(settings), 0o644); err != nil {
		return "could not set the screen lock: " + err.Error(), false
	}
	mem["settings"] = dconfSettings
	if err := l.h.WriteFile(dconfLocks, []byte(locks), 0o644); err != nil {
		return "could not set the screen lock: " + err.Error(), false
	}
	mem["locks"] = dconfLocks
	if out, err := l.h.RunAll(ctx, "dconf", "update"); err != nil {
		return "wrote the screen lock settings but `dconf update` failed: " + lastLine(out, 200), false
	}
	return fmt.Sprintf("set GNOME to lock the screen after %d idle minutes (applies at the next sign-in at the latest)", s.MaxIdleMinutes), true
}

// ---- verification-only settings ----

func (l *linuxOS) applyDiskEncryption(ctx context.Context, d *core.DiskEncryptionPolicy) (string, bool) {
	if !d.Required {
		return "the policy does not require disk encryption", true
	}
	enc := l.diskEncrypted(ctx)
	switch {
	case enc == nil:
		return "cannot tell whether the system disk is encrypted (lsblk did not show the root filesystem)", false
	case !*enc:
		return "the system disk is not encrypted with LUKS. The agent does not encrypt disks: this has to be done when the system is installed.", false
	}
	return "the system disk is encrypted with LUKS", true
}

// passcodeSet reports whether every account a person can sign in to has a
// password, and names the ones that do not.
func (l *linuxOS) passcodeSet() (*bool, []string) {
	passwd, err1 := l.h.ReadFile("/etc/passwd")
	shadow, err2 := l.h.ReadFile("/etc/shadow")
	if err1 != nil || err2 != nil {
		return nil, nil
	}
	return emptyPasswordAccounts(string(passwd), string(shadow))
}

func (l *linuxOS) applyPasscode(ctx context.Context, p *core.PasscodePolicy) (string, bool) {
	var problems, unchecked []string
	if p.Required {
		set, empty := l.passcodeSet()
		switch {
		case set == nil:
			problems = append(problems, "cannot read /etc/shadow to check for accounts without a password (the agent is not running as root)")
		case !*set:
			problems = append(problems, "these accounts can sign in without a password: "+strings.Join(empty, ", "))
		}
	}
	if p.MinLength > 0 {
		conf := l.readTrim("/etc/security/pwquality.conf")
		for _, f := range l.h.Glob("/etc/security/pwquality.conf.d/*.conf") {
			conf += "\n" + l.readTrim(f)
		}
		switch n, ok := confInt(conf, "minlen", "="); {
		case !ok:
			problems = append(problems, fmt.Sprintf("no minimum password length is set (minlen in /etc/security/pwquality.conf); the policy asks for %d", p.MinLength))
		case n < p.MinLength:
			problems = append(problems, fmt.Sprintf("the minimum password length is %d; the policy asks for %d", n, p.MinLength))
		}
	}
	if p.MaxAgeDays > 0 {
		switch n, ok := confInt(l.readTrim("/etc/login.defs"), "PASS_MAX_DAYS", ""); {
		case !ok || n <= 0 || n >= 99999:
			problems = append(problems, fmt.Sprintf("passwords never expire (PASS_MAX_DAYS in /etc/login.defs); the policy asks for %d days", p.MaxAgeDays))
		case n > p.MaxAgeDays:
			problems = append(problems, fmt.Sprintf("passwords expire after %d days; the policy asks for %d", n, p.MaxAgeDays))
		}
	}
	for name, set := range map[string]bool{"require_alphanumeric": p.RequireAlphanumeric, "require_complex": p.RequireComplex,
		"max_failed_attempts": p.MaxFailedAttempts > 0, "history": p.History > 0} {
		if set {
			unchecked = append(unchecked, name)
		}
	}
	sort.Strings(unchecked)
	note := ""
	if len(unchecked) > 0 {
		note = " (not checked by the agent on Linux: " + strings.Join(unchecked, ", ") + ")"
	}
	if len(problems) > 0 {
		return strings.Join(problems, "; ") + note, false
	}
	return "password rules the agent checks are met" + note, true
}

// ---- policy entry points ----

func (l *linuxOS) Apply(ctx context.Context, key string, spec *core.PolicySpec, mem memory) (string, bool) {
	switch key {
	case setFirewall:
		return l.applyFirewall(ctx, spec.Firewall)
	case setOSUpdates:
		return l.applyOSUpdates(ctx, spec.OSUpdates, mem)
	case setScreenLock:
		return l.applyScreenLock(ctx, spec.ScreenLock, mem)
	case setDiskEncryption:
		return l.applyDiskEncryption(ctx, spec.DiskEncryption)
	case setPasscode:
		return l.applyPasscode(ctx, spec.Passcode)
	}
	return "the agent does not handle this setting on Linux", false
}

// Revert removes the files the agent wrote and turns off timers it turned on.
// A firewall the agent turned on stays on: the agent never lowers protection.
func (l *linuxOS) Revert(ctx context.Context, key string, mem memory) {
	switch key {
	case setOSUpdates:
		if f := mem["file"]; f == aptForestConf || f == dnfAutoConf {
			_ = l.h.Remove(f)
		}
		if t := mem["timer"]; t != "" {
			_, _ = l.h.RunAll(ctx, "systemctl", "disable", "--now", t)
		}
	case setScreenLock:
		if mem["settings"] == "" {
			return
		}
		_ = l.h.Remove(dconfSettings)
		_ = l.h.Remove(dconfLocks)
		_, _ = l.h.RunAll(ctx, "dconf", "update")
	}
}

// ---- commands ----

func (l *linuxOS) Power(ctx context.Context, restart bool) (string, error) {
	if !l.h.Admin() {
		return "", fmt.Errorf("the agent is not running as root, so it cannot restart or shut down the computer")
	}
	flag, word, fallback := "-h", "shut down", "poweroff"
	if restart {
		flag, word, fallback = "-r", "restart", "reboot"
	}
	if l.h.Has("shutdown") {
		if err := l.h.Start(ctx, "shutdown", flag, "+1", "Requested by your administrator through Forest"); err != nil {
			return "", err
		}
		return "the computer will " + word + " in one minute", nil
	}
	if !l.h.Has(fallback) {
		return "", fmt.Errorf("neither shutdown nor %s is available on this computer", fallback)
	}
	if err := l.h.Start(ctx, "sh", "-c", "sleep 60; exec "+fallback); err != nil {
		return "", err
	}
	return "the computer will " + word + " in one minute", nil
}

func (l *linuxOS) sessions(ctx context.Context) []loginSession {
	out, err := l.h.Run(ctx, "loginctl", "list-sessions", "--no-legend", "--no-pager")
	if err != nil {
		return nil
	}
	return parseLoginctlSessions(out)
}

func (l *linuxOS) Lock(ctx context.Context) (string, error) {
	if !l.h.Has("loginctl") {
		return "", fmt.Errorf("this computer has no systemd-logind, which is the only reliable way the agent has to lock a session on Linux")
	}
	if len(l.sessions(ctx)) == 0 {
		return "nobody is signed in, so there is nothing to lock", nil
	}
	if out, err := l.h.RunAll(ctx, "loginctl", "lock-sessions"); err != nil {
		return "", fmt.Errorf("could not lock the sessions: %s", lastLine(out, 200))
	}
	return "asked every signed-in session to lock. GNOME, KDE and most desktops lock at once; text consoles and SSH sessions are not affected.", nil
}

func (l *linuxOS) Message(ctx context.Context, text string) (string, error) {
	const title = "Message from your administrator"
	shown := 0
	if l.h.Has("notify-send") && l.h.Has("runuser") {
		done := map[string]bool{}
		for _, s := range l.sessions(ctx) {
			bus := fmt.Sprintf("/run/user/%d/bus", s.uid)
			if s.uid < 1000 || done[s.user] || !l.h.Exists(bus) {
				continue
			}
			done[s.user] = true
			if _, err := l.h.RunAll(ctx, "runuser", "-u", s.user, "--", "env", "DBUS_SESSION_BUS_ADDRESS=unix:path="+bus,
				"notify-send", "--urgency=critical", "--app-name=Forest", title, text); err == nil {
				shown++
			}
		}
	}
	if shown > 0 {
		return fmt.Sprintf("shown as a desktop notification to %d signed-in user(s)", shown), nil
	}
	if l.h.Has("wall") {
		if out, err := l.h.RunAll(ctx, "wall", title+": "+text); err == nil {
			return "no desktop session could show a notification; the message was written to every open terminal instead", nil
		} else if out != "" {
			return "", fmt.Errorf("could not show the message: %s", lastLine(out, 200))
		}
	}
	return "", fmt.Errorf("there is no way to show a message on this computer: no desktop session with notifications and no `wall`")
}

// ---- software ----

func (l *linuxOS) Software(ctx context.Context) []core.Software {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var out []core.Software
	if l.h.Has("dpkg-query") {
		if s, err := l.h.Run(ctx, "dpkg-query", "-W", "-f", `${Package}\t${Version}\t${db:Status-Abbrev}\t${Maintainer}\n`); err == nil {
			out = append(out, parseDpkg(s)...)
		}
	}
	if l.h.Has("rpm") {
		if s, err := l.h.Run(ctx, "rpm", "-qa", "--qf", `%{NAME}\t%{VERSION}-%{RELEASE}\t%{VENDOR}\n`); err == nil {
			out = append(out, parseRPM(s)...)
		}
	}
	if l.h.Has("pacman") {
		if s, err := l.h.Run(ctx, "pacman", "-Q"); err == nil {
			out = append(out, parsePacman(s)...)
		}
	}
	if b, err := l.h.ReadFile("/lib/apk/db/installed"); err == nil {
		out = append(out, parseApkDB(string(b))...)
	}
	if l.h.Has("snap") {
		if s, err := l.h.Run(ctx, "snap", "list"); err == nil {
			out = append(out, parseSnap(s)...)
		}
	}
	if l.h.Has("flatpak") {
		if s, err := l.h.Run(ctx, "flatpak", "list", "--app", "--columns=application,name,version,origin"); err == nil {
			out = append(out, parseFlatpak(s)...)
		}
	}
	return out
}
