package agentd

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"forestmdm/internal/core"
)

// Turning a firewall on is the one thing the agent does that can cut an
// administrator off from a computer for good. So it is only done when the
// agent has established, from the system itself and not from a guess, that
// SSH stays reachable on the port it really uses and in every firewall zone
// that can apply. Whenever that cannot be established the firewall is left
// as it is and the policy is reported as checked only, with the reason.

var sshServers = map[string]bool{"sshd": true, "dropbear": true}

var (
	ssProcRE       = regexp.MustCompile(`\(\("([^"]+)"`)
	socketListenRE = regexp.MustCompile(`:(\d+) \(Stream\)`)
)

// parseListenerPrograms reads `ss -H -ltnp` and returns the program behind
// each TCP port something listens on, for every address including loopback.
func parseListenerPrograms(out string) map[int][]string {
	m := map[int][]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		local := f[3]
		i := strings.LastIndexByte(local, ':')
		if i < 0 {
			continue
		}
		n, err := strconv.Atoi(local[i+1:])
		if err != nil || n <= 0 || n > 65535 {
			continue
		}
		prog := ""
		if g := ssProcRE.FindStringSubmatch(line); g != nil {
			prog = g[1]
		}
		m[n] = append(m[n], prog)
	}
	return m
}

// sshPorts returns every port SSH answers on: the ports an SSH server is
// listening on right now, the ports sshd says it is configured for, and the
// ports of systemd's SSH sockets. No SSH at all is an empty list. An error
// means the agent could not find out, and then no firewall is turned on.
func (l *linuxOS) sshPorts(ctx context.Context) ([]int, error) {
	set := map[int]bool{}
	out, err := l.h.Run(ctx, "ss", "-H", "-ltnp")
	if err != nil {
		return nil, fmt.Errorf("it could not list the programs that are listening (%v)", err)
	}
	running := false
	for port, progs := range parseListenerPrograms(out) {
		for _, p := range progs {
			if sshServers[p] {
				set[port], running = true, true
			}
		}
	}
	switch {
	case l.h.Has("sshd"):
		out, err := l.h.Run(ctx, "sshd", "-T")
		if err != nil {
			return nil, fmt.Errorf("it could not read the SSH server's settings (%v)", err)
		}
		ports := parseSSHPorts(out)
		if len(ports) == 0 {
			return nil, errors.New("`sshd -T` named no port")
		}
		for _, p := range ports {
			set[p] = true
		}
	case l.h.Exists("/etc/ssh/sshd_config") && !running:
		return nil, errors.New("an SSH server is set up (/etc/ssh/sshd_config) but the agent cannot find the sshd program to ask which port it uses")
	}
	if l.h.Has("systemctl") {
		out, err := l.h.Run(ctx, "systemctl", "show", "-p", "Listen", "ssh.socket", "sshd.socket")
		if err != nil {
			return nil, fmt.Errorf("it could not ask systemd about its SSH sockets (%v)", err)
		}
		for _, g := range socketListenRE.FindAllStringSubmatch(out, -1) {
			if n, err := strconv.Atoi(g[1]); err == nil && n > 0 && n < 65536 {
				set[n] = true
			}
		}
	}
	ports := make([]int, 0, len(set))
	for p := range set {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	return ports, nil
}

func sortPorts(ports []string) {
	sort.Slice(ports, func(i, j int) bool {
		a, _ := strconv.Atoi(strings.Split(ports[i], "/")[0])
		b, _ := strconv.Atoi(strings.Split(ports[j], "/")[0])
		if a != b {
			return a < b
		}
		return ports[i] < ports[j]
	})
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
	useUfw := l.h.Has("ufw")
	useFirewalld := !useUfw && l.h.Has("firewall-offline-cmd") && l.h.Has("firewall-cmd") && l.h.Has("systemctl")
	if !useUfw && !useFirewalld {
		return "no firewall is on, and neither ufw nor firewalld is installed. Install one (for example `apt install ufw`) and the agent turns it on.", false
	}
	// From here on every "no" leaves the firewall off and says why.
	const checkedOnly = "the firewall is off and the agent did not turn it on, because "
	const stays = ". Turn it on yourself once SSH is allowed through; the agent then only checks it."
	ssh, err := l.sshPorts(ctx)
	if err != nil {
		return checkedOnly + "it could not make sure that SSH stays reachable: " + err.Error() + stays, false
	}
	keep := map[string]bool{}
	var sshKeep []string
	for _, p := range ssh {
		sshKeep = append(sshKeep, fmt.Sprintf("%d/tcp", p))
		keep[fmt.Sprintf("%d/tcp", p)] = true
	}
	if !fw.BlockIncoming {
		// Without block_incoming every service that is reachable now stays reachable.
		out, err := l.h.Run(ctx, "ss", "-H", "-ltnu")
		if err != nil {
			return checkedOnly + "it could not list the services that are listening (" + err.Error() + "), and turning it on blind could cut them off" + stays, false
		}
		for _, p := range parseListeningPorts(out) {
			keep[p] = true
		}
	}
	ports := make([]string, 0, len(keep))
	for p := range keep {
		ports = append(ports, p)
	}
	sortPorts(ports)
	kept := "nothing was listening, so no port was opened"
	if len(ports) > 0 {
		kept = "kept open: " + strings.Join(ports, ", ")
	}
	if useUfw {
		return l.turnOnUfw(ctx, fw, ports, sshKeep, kept)
	}
	return l.turnOnFirewalld(ctx, fw, ports, sshKeep, kept, checkedOnly, stays)
}

// ---- ufw ----

type ufwStatus struct {
	active       bool
	denyIncoming bool
	allowed      []string // what ALLOW rules name, e.g. "22/tcp"
}

// parseUfwVerbose reads `ufw status verbose`.
func parseUfwVerbose(out string) ufwStatus {
	st := ufwStatus{active: ufwActive(out), denyIncoming: ufwDeniesIncoming(out)}
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		for i := 1; i < len(f) && i <= 2; i++ { // "22/tcp ALLOW IN Anywhere", "22/tcp (v6) ALLOW IN ..."
			if f[i] == "ALLOW" && (i == 1 || f[1] == "(v6)") && !seen[f[0]] {
				seen[f[0]] = true
				st.allowed = append(st.allowed, f[0])
			}
		}
	}
	return st
}

func (l *linuxOS) turnOnUfw(ctx context.Context, fw *core.FirewallPolicy, ports, ssh []string, kept string) (string, bool) {
	for _, p := range ports {
		if out, err := l.h.RunAll(ctx, "ufw", "allow", p, "comment", "Forest: open when the firewall was turned on"); err != nil {
			return "did not turn ufw on: could not keep " + p + " open: " + lastLine(out, 200), false
		}
	}
	if out, err := l.h.RunAll(ctx, "ufw", "--force", "enable"); err != nil {
		return "could not turn ufw on: " + lastLine(out, 200), false
	}
	// Look at what is in force now. If SSH is not provably allowed, the
	// firewall the agent turned on a moment ago goes off again.
	out, err := l.h.RunAll(ctx, "ufw", "status", "verbose")
	now := parseUfwVerbose(out)
	missing := ""
	for _, p := range ssh {
		if !containsString(now.allowed, p) {
			missing = p
		}
	}
	if err != nil || !now.active || missing != "" {
		why := "ufw did not report its rules"
		switch {
		case err == nil && !now.active:
			return "ufw was asked to turn on but reports that it is off", false
		case missing != "":
			why = "ufw does not show SSH (" + missing + ") as allowed"
		}
		if off, err := l.h.RunAll(ctx, "ufw", "--force", "disable"); err != nil {
			return "ufw is on, but " + why + ", and turning it off again failed (" + lastLine(off, 200) + "). Check that SSH still works on this computer now.", false
		}
		return "turned ufw on and straight off again, because " + why + ". The firewall is off as before; the agent only checks it.", false
	}
	if fw.BlockIncoming && !now.denyIncoming {
		return "turned on ufw (" + kept + "), but ufw allows incoming connections by default, so block_incoming is not in force. Run `ufw default deny incoming`; the agent does not change that default.", false
	}
	if fw.BlockIncoming {
		return "turned on ufw; it refuses incoming connections by default (" + kept + ")", true
	}
	return "turned on ufw (" + kept + ")", true
}

// ---- firewalld ----

type firewalldZone struct {
	name      string
	target    string
	services  []string
	ports     []string
	richRules bool
}

// parseFirewalldZone reads `firewall-cmd --zone=<zone> --list-all`.
func parseFirewalldZone(name, out string) firewalldZone {
	z := firewalldZone{name: name}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "target":
			z.target = v
		case "services":
			z.services = strings.Fields(v)
		case "ports":
			z.ports = strings.Fields(v)
		case "rich rules":
			z.richRules = v != ""
		}
	}
	return z
}

// accepts reports whether a zone lets everything in.
func (z firewalldZone) acceptsAll() bool { return strings.EqualFold(z.target, "ACCEPT") }

// allows reports whether a zone lets a port ("22/tcp") in.
func (z firewalldZone) allows(port string) bool {
	if z.acceptsAll() {
		return true
	}
	num, proto, _ := strings.Cut(port, "/")
	n, _ := strconv.Atoi(num)
	if n == 22 && proto == "tcp" && containsString(z.services, "ssh") {
		return true
	}
	for _, p := range z.ports {
		r, pr, _ := strings.Cut(p, "/")
		if pr != proto {
			continue
		}
		lo, hi, isRange := strings.Cut(r, "-")
		a, _ := strconv.Atoi(lo)
		b := a
		if isRange {
			b, _ = strconv.Atoi(hi)
		}
		if a > 0 && n >= a && n <= b {
			return true
		}
	}
	return false
}

func (z firewalldZone) exceptions() string {
	open := append(append([]string{}, z.services...), z.ports...)
	if z.richRules {
		open = append(open, "rich rules")
	}
	if len(open) == 0 {
		return "nothing"
	}
	return strings.Join(open, ", ")
}

// parseActiveZones reads `firewall-cmd --get-active-zones`: zone names at the
// start of a line, their interfaces and sources indented below.
func parseActiveZones(out string) []string {
	var zones []string
	for _, line := range strings.Split(out, "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		if f := strings.Fields(line); len(f) > 0 {
			zones = append(zones, f[0])
		}
	}
	return zones
}

// firewalldZonesInForce returns the zones the running firewalld applies: the
// ones with interfaces or sources, and the default zone, which takes
// everything else.
func (l *linuxOS) firewalldZonesInForce(ctx context.Context) ([]firewalldZone, error) {
	out, err := l.h.Run(ctx, "firewall-cmd", "--get-active-zones")
	if err != nil {
		return nil, err
	}
	names := parseActiveZones(out)
	def, err := l.h.Run(ctx, "firewall-cmd", "--get-default-zone")
	if err != nil || strings.TrimSpace(def) == "" {
		return nil, fmt.Errorf("firewalld did not name its default zone")
	}
	if !containsString(names, strings.TrimSpace(def)) {
		names = append(names, strings.TrimSpace(def))
	}
	sort.Strings(names)
	var zones []firewalldZone
	for _, n := range names {
		out, err := l.h.Run(ctx, "firewall-cmd", "--zone="+n, "--list-all")
		if err != nil {
			return nil, err
		}
		z := parseFirewalldZone(n, out)
		if z.target == "" {
			return nil, fmt.Errorf("firewalld did not describe zone %s", n)
		}
		zones = append(zones, z)
	}
	return zones, nil
}

// firewalldZonesToOpen names every zone a connection to this computer could
// land in once firewalld runs: the default zone, zones with interfaces or
// sources bound in firewalld's own files, and zones that NetworkManager
// connections or ifcfg files ask for.
func (l *linuxOS) firewalldZonesToOpen(ctx context.Context) ([]string, error) {
	def, err := l.h.Run(ctx, "firewall-offline-cmd", "--get-default-zone")
	if err != nil || strings.TrimSpace(def) == "" {
		return nil, errors.New("it could not find out firewalld's default zone")
	}
	set := map[string]bool{strings.TrimSpace(def): true}
	for _, f := range l.h.Glob("/etc/firewalld/zones/*.xml") {
		b, err := l.h.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("it could not read %s", f)
		}
		if strings.Contains(string(b), "<interface") || strings.Contains(string(b), "<source") {
			name := f[strings.LastIndexByte(f, '/')+1:]
			set[strings.TrimSuffix(name, ".xml")] = true
		}
	}
	for _, f := range l.h.Glob("/etc/NetworkManager/system-connections/*") {
		b, err := l.h.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("it could not read %s", f)
		}
		if z := iniValue(string(b), "connection", "zone"); z != "" {
			set[z] = true
		}
	}
	for _, f := range l.h.Glob("/etc/sysconfig/network-scripts/ifcfg-*") {
		b, err := l.h.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("it could not read %s", f)
		}
		if z, ok := confString(string(b), "ZONE", "="); ok && strings.Trim(z, `"'`) != "" {
			set[strings.Trim(z, `"'`)] = true
		}
	}
	zones := make([]string, 0, len(set))
	for z := range set {
		zones = append(zones, z)
	}
	sort.Strings(zones)
	return zones, nil
}

func (l *linuxOS) turnOnFirewalld(ctx context.Context, fw *core.FirewallPolicy, ports, ssh []string, kept, checkedOnly, stays string) (string, bool) {
	zones, err := l.firewalldZonesToOpen(ctx)
	if err != nil {
		return checkedOnly + "it could not make sure that SSH stays reachable: " + err.Error() + stays, false
	}
	for _, z := range zones {
		for _, p := range ports {
			if out, err := l.h.RunAll(ctx, "firewall-offline-cmd", "--zone="+z, "--add-port="+p); err != nil {
				return "did not turn firewalld on: could not keep " + p + " open in zone " + z + ": " + lastLine(out, 200), false
			}
		}
	}
	if out, err := l.h.RunAll(ctx, "systemctl", "enable", "--now", "firewalld.service"); err != nil {
		return "could not turn firewalld on: " + lastLine(out, 200), false
	}
	// Look at the zones that are in force now. If SSH is not provably allowed
	// in each of them, the firewall the agent started a moment ago is stopped.
	inForce, err := l.firewalldZonesInForce(ctx)
	why := ""
	if err != nil {
		why = "firewalld did not report its zones (" + err.Error() + ")"
	}
	for _, z := range inForce {
		for _, p := range ssh {
			if !z.allows(p) && why == "" {
				why = "zone " + z.name + " does not allow SSH (" + p + ")"
			}
		}
	}
	if why != "" {
		if off, err := l.h.RunAll(ctx, "systemctl", "disable", "--now", "firewalld.service"); err != nil {
			return "firewalld is on, but " + why + ", and stopping it again failed (" + lastLine(off, 200) + "). Check that SSH still works on this computer now.", false
		}
		return "started firewalld and stopped it straight away, because " + why + ". The firewall is off as before; the agent only checks it.", false
	}
	in := "zone " + strings.Join(zoneNames(inForce), ", ")
	if fw.BlockIncoming {
		if detail, ok := firewalldBlocks(inForce); !ok {
			return "turned on firewalld (" + in + "; " + kept + "), but " + detail, false
		}
		return "turned on firewalld; it refuses incoming connections by default (" + in + "; " + kept + ")", true
	}
	return "turned on firewalld (" + in + "; " + kept + ")", true
}

func zoneNames(zones []firewalldZone) []string {
	names := make([]string, 0, len(zones))
	for _, z := range zones {
		names = append(names, z.name)
	}
	return names
}

// firewalldBlocks judges block_incoming for the zones in force: every one of
// them has to refuse what it does not explicitly allow.
func firewalldBlocks(zones []firewalldZone) (string, bool) {
	var parts []string
	for _, z := range zones {
		if z.acceptsAll() {
			return "zone " + z.name + " accepts every incoming connection (target ACCEPT), so block_incoming is not in force. The agent does not change zones.", false
		}
		parts = append(parts, "zone "+z.name+" lets in only: "+z.exceptions())
	}
	return strings.Join(parts, "; "), true
}

// verifyBlockIncoming checks, on a firewall that is already on, that incoming
// connections are refused unless something explicitly allows them. The agent
// reads the rules in force and reports; it does not rewrite rules somebody
// else set up. If it cannot read them, block_incoming is reported as not
// enforced.
func (l *linuxOS) verifyBlockIncoming(ctx context.Context, backend string) (string, bool) {
	switch backend {
	case "ufw":
		out, err := l.h.RunAll(ctx, "ufw", "status", "verbose")
		if err != nil {
			return "ufw is on, but the agent could not read its rules, so block_incoming is not confirmed", false
		}
		st := parseUfwVerbose(out)
		if !st.denyIncoming {
			return "ufw is on but allows incoming connections by default; run `ufw default deny incoming`. The agent does not change that default.", false
		}
		open := "nothing"
		if len(st.allowed) > 0 {
			open = strings.Join(st.allowed, ", ")
		}
		return "ufw is on and refuses incoming connections by default; it lets in only: " + open, true
	case "firewalld":
		zones, err := l.firewalldZonesInForce(ctx)
		if err != nil {
			return "firewalld is on, but the agent could not read its zones (" + err.Error() + "), so block_incoming is not confirmed", false
		}
		detail, ok := firewalldBlocks(zones)
		if !ok {
			return "firewalld is on, but " + detail, false
		}
		return "firewalld is on and refuses incoming connections by default; " + detail, true
	case "nftables":
		out, err := l.h.Run(ctx, "nft", "list", "ruleset")
		if err != nil {
			return "nftables rules are loaded, but the agent could not read them, so block_incoming is not confirmed", false
		}
		if nftInputPolicyDrop(out) {
			return "nftables drops incoming connections by default; the agent does not judge the rules that make exceptions", true
		}
		return "nftables rules are loaded but incoming connections are accepted by default", false
	case "iptables":
		out, err := l.h.Run(ctx, "iptables", "-S", "INPUT")
		if err != nil {
			return "iptables rules are loaded, but the agent could not read them, so block_incoming is not confirmed", false
		}
		if strings.Contains(out, "-P INPUT DROP") {
			return "iptables drops incoming connections by default; the agent does not judge the rules that make exceptions", true
		}
		return "iptables rules are loaded but incoming connections are accepted by default", false
	}
	return "a firewall is on, but the agent does not know how to read its rules, so block_incoming is not confirmed", false
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
