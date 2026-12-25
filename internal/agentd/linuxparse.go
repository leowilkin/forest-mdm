package agentd

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"forestmdm/internal/core"
)

// Parsers for the files and tool output the Linux collectors read. They take
// text and return values, so they are tested with captured samples.

// cleanDMI drops the placeholder values firmware vendors leave in DMI fields.
func cleanDMI(v string) string {
	v = strings.TrimSpace(v)
	switch strings.ToLower(v) {
	case "", "0", "none", "unknown", "n/a", "na", "not specified", "not applicable", "default string", "to be filled by o.e.m.",
		"system serial number", "system product name", "system manufacturer", "system version", "invalid", "chassis serial number",
		"00000000-0000-0000-0000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff", "123456789", "1234567890", "o.e.m.":
		return ""
	}
	if strings.Trim(v, "0") == "" || strings.Trim(strings.ToLower(v), "x") == "" {
		return ""
	}
	return v
}

// parseOSRelease reads /etc/os-release.
func parseOSRelease(text string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		m[k] = strings.NewReplacer(`\"`, `"`, `\$`, `$`, "\\`", "`", `\\`, `\`).Replace(v)
	}
	return m
}

// parseCPUInfo returns the processor name and the number of logical processors.
func parseCPUInfo(text string) (model string, count int) {
	var hardware string
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "processor":
			count++
		case "model name":
			if model == "" {
				model = v
			}
		case "Model", "Hardware", "cpu model", "cpu":
			if hardware == "" {
				hardware = v
			}
		}
	}
	if model == "" {
		model = hardware
	}
	return strings.Join(strings.Fields(model), " "), count
}

// parseMemTotal reads MemTotal from /proc/meminfo, in bytes.
func parseMemTotal(text string) int64 {
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			f := strings.Fields(rest)
			if len(f) >= 1 {
				n, _ := strconv.ParseInt(f[0], 10, 64)
				return n * 1024
			}
		}
	}
	return 0
}

// parseUptime reads the first number of /proc/uptime.
func parseUptime(text string) int64 {
	f := strings.Fields(text)
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	return int64(v)
}

type lsblkDevice struct {
	Name        string        `json:"name"`
	Type        string        `json:"type"`
	FSType      *string       `json:"fstype"`
	Mountpoint  *string       `json:"mountpoint"`
	Mountpoints []*string     `json:"mountpoints"`
	Children    []lsblkDevice `json:"children"`
}

func (d *lsblkDevice) mountedAt(path string) bool {
	if d.Mountpoint != nil && *d.Mountpoint == path {
		return true
	}
	for _, m := range d.Mountpoints {
		if m != nil && *m == path {
			return true
		}
	}
	return false
}

// parseLsblkEncrypted reads `lsblk -J -o NAME,TYPE,FSTYPE,MOUNTPOINT` and
// reports whether the device mounted at / sits on an encrypted (LUKS) layer.
// nil means the root filesystem was not found in the tree.
func parseLsblkEncrypted(data []byte) *bool {
	var tree struct {
		Blockdevices []lsblkDevice `json:"blockdevices"`
	}
	if json.Unmarshal(data, &tree) != nil {
		return nil
	}
	var result *bool
	var walk func(d *lsblkDevice, crypt bool)
	walk = func(d *lsblkDevice, crypt bool) {
		crypt = crypt || d.Type == "crypt" || (d.FSType != nil && *d.FSType == "crypto_LUKS")
		if d.mountedAt("/") && (result == nil || crypt) {
			result = ptr(crypt)
		}
		for i := range d.Children {
			walk(&d.Children[i], crypt)
		}
	}
	for i := range tree.Blockdevices {
		walk(&tree.Blockdevices[i], false)
	}
	return result
}

// ufwActive reads `ufw status`.
func ufwActive(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Status:"); ok {
			return strings.TrimSpace(rest) == "active"
		}
	}
	return false
}

// ufwConfEnabled reads /etc/ufw/ufw.conf, which anyone may read.
func ufwConfEnabled(conf string) bool {
	v, _ := confString(conf, "ENABLED", "=")
	return strings.EqualFold(strings.Trim(v, `"'`), "yes")
}

// ufwDeniesIncoming reads the "Default:" line of `ufw status verbose`.
func ufwDeniesIncoming(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Default:"); ok {
			return strings.Contains(rest, "deny (incoming)") || strings.Contains(rest, "reject (incoming)")
		}
	}
	return false
}

type nftChain struct {
	inputHook  bool
	policyDrop bool
	rules      int
}

// parseNftChains reads `nft list ruleset` far enough to know, for each base
// chain, whether it hooks input, its default policy and whether it has rules.
func parseNftChains(out string) []nftChain {
	var chains []nftChain
	var cur *nftChain
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "chain ") && strings.HasSuffix(line, "{"):
			chains = append(chains, nftChain{})
			cur = &chains[len(chains)-1]
		case cur == nil || line == "":
		case line == "}":
			cur = nil
		case strings.HasPrefix(line, "type "):
			cur.inputHook = strings.Contains(line, "hook input")
			cur.policyDrop = strings.Contains(line, "policy drop")
		case strings.HasPrefix(line, "policy "):
			cur.policyDrop = strings.Contains(line, "drop")
		case strings.HasPrefix(line, "comment "), strings.HasPrefix(line, "#"):
		default:
			cur.rules++
		}
	}
	return chains
}

// nftFiltersInput reports whether the ruleset filters incoming traffic: an
// input chain that drops by default or has at least one rule. An empty
// "policy accept" chain, which iptables-nft creates on every system, does not count.
func nftFiltersInput(out string) bool {
	for _, c := range parseNftChains(out) {
		if c.inputHook && (c.policyDrop || c.rules > 0) {
			return true
		}
	}
	return false
}

func nftInputPolicyDrop(out string) bool {
	for _, c := range parseNftChains(out) {
		if c.inputHook && c.policyDrop {
			return true
		}
	}
	return false
}

// iptablesFiltersInput reads `iptables -S INPUT`.
func iptablesFiltersInput(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "-P INPUT DROP" || line == "-P INPUT REJECT" || strings.HasPrefix(line, "-A INPUT") {
			return true
		}
	}
	return false
}

// parseSSHPorts reads "Port N" lines from sshd_config or "port N" from `sshd -T`.
func parseSSHPorts(text string) []int {
	var ports []int
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.EqualFold(f[0], "port") {
			if n, err := strconv.Atoi(f[1]); err == nil && n > 0 && n < 65536 {
				ports = append(ports, n)
			}
		}
	}
	return ports
}

// parseListeningPorts reads `ss -H -ltnu` and returns the ports, as "22/tcp",
// that accept connections from other computers. Loopback-only listeners and
// short-lived high ports are left out.
func parseListeningPorts(out string) []string {
	seen := map[string]bool{}
	var ports []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || (f[0] != "tcp" && f[0] != "udp") {
			continue
		}
		local := f[4]
		i := strings.LastIndexByte(local, ':')
		if i < 0 {
			continue
		}
		addr, portStr := local[:i], local[i+1:]
		addr = strings.Trim(addr, "[]")
		if j := strings.IndexByte(addr, '%'); j >= 0 {
			addr = addr[:j]
		}
		if strings.HasPrefix(addr, "127.") || addr == "::1" {
			continue
		}
		n, err := strconv.Atoi(portStr)
		if err != nil || n <= 0 || n >= 32768 {
			continue
		}
		p := portStr + "/" + f[0]
		if !seen[p] {
			seen[p] = true
			ports = append(ports, p)
		}
	}
	sort.Strings(ports)
	return ports
}

// emptyPasswordAccounts reports whether every account people sign in to has a
// password. It returns nil when there is no such account, and the names of
// the accounts that have an empty password.
func emptyPasswordAccounts(passwd, shadow string) (*bool, []string) {
	hash := map[string]string{}
	for _, line := range strings.Split(shadow, "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 2 {
			hash[f[0]] = f[1]
		}
	}
	people := 0
	var empty []string
	for _, line := range strings.Split(passwd, "\n") {
		f := strings.Split(line, ":")
		if len(f) < 7 {
			continue
		}
		uid, err := strconv.Atoi(f[2])
		shell := f[6]
		if err != nil || uid < 1000 || uid >= 65534 || strings.HasSuffix(shell, "nologin") || strings.HasSuffix(shell, "/false") {
			continue
		}
		h, known := hash[f[0]]
		if !known {
			continue // not a local account with a shadow entry (directory user)
		}
		people++
		if h == "" {
			empty = append(empty, f[0])
		}
	}
	if people == 0 {
		return nil, nil
	}
	return ptr(len(empty) == 0), empty
}

// confString finds "key<sep>value" in a configuration file, skipping
// comments. sep "" means whitespace. The last occurrence wins.
func confString(text, key, sep string) (string, bool) {
	val, found := "", false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		var k, v string
		if sep == "" {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			k, v = f[0], f[1]
		} else {
			var ok bool
			if k, v, ok = strings.Cut(line, sep); !ok {
				continue
			}
		}
		if strings.TrimSpace(k) == key {
			val, found = strings.TrimSpace(v), true
		}
	}
	return val, found
}

func confInt(text, key, sep string) (int, bool) {
	v, ok := confString(text, key, sep)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	return n, err == nil
}

// iniValue returns the value of key in [section] of an ini-style file.
func iniValue(text, section, key string) string {
	in := false
	val := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
		case line[0] == '[' && line[len(line)-1] == ']':
			in = line[1:len(line)-1] == section
		case in:
			if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
				val = strings.TrimSpace(v)
			}
		}
	}
	return val
}

var aptConfLine = regexp.MustCompile(`^([A-Za-z0-9:_-]+)\s+"(.*)";$`)

// parseAptConfig reads `apt-config dump`.
func parseAptConfig(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if g := aptConfLine.FindStringSubmatch(strings.TrimSpace(line)); g != nil {
			m[g[1]] = g[2]
		}
	}
	return m
}

func countPrefix(out, prefix string) int {
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

func countLines(out string) int {
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// countDnfUpdates reads `dnf -q check-update`: one "name.arch version repo"
// line per update, then possibly a blank line and a list of obsoleted packages.
func countDnfUpdates(out string) int {
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Obsoleting") {
			break
		}
		f := strings.Fields(line)
		if len(f) == 3 && strings.Contains(f[0], ".") && !strings.HasPrefix(line, " ") {
			n++
		}
	}
	return n
}

type loginSession struct {
	id   string
	uid  int
	user string
	seat string
}

// parseLoginctlSessions reads `loginctl list-sessions --no-legend`:
// SESSION UID USER SEAT TTY ... (later columns differ between versions).
func parseLoginctlSessions(out string) []loginSession {
	var list []loginSession
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		uid, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		s := loginSession{id: f[0], uid: uid, user: f[2]}
		if len(f) > 3 && strings.HasPrefix(f[3], "seat") {
			s.seat = f[3]
		}
		list = append(list, s)
	}
	return list
}

// pickSession chooses the session of the person at the computer: one on a
// seat (screen and keyboard) first, any person's session otherwise.
func pickSession(list []loginSession) *loginSession {
	var other *loginSession
	for i := range list {
		s := &list[i]
		if s.uid < 1000 || s.uid >= 65534 {
			continue
		}
		if s.seat != "" {
			return s
		}
		if other == nil {
			other = s
		}
	}
	return other
}

// parseLastUser reads `last` and returns the most recent real login.
func parseLastUser(out string) string {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "reboot", "shutdown", "runlevel", "wtmp", "wtmpdb", "btmp":
			continue
		}
		return f[0]
	}
	return ""
}

// parseDpkg reads `dpkg-query -W -f '${Package}\t${Version}\t${db:Status-Abbrev}\t${Maintainer}\n'`.
func parseDpkg(out string) []core.Software {
	var list []core.Software
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 || !strings.HasPrefix(f[2], "ii") {
			continue // only fully installed packages
		}
		s := core.Software{Name: f[0], Version: f[1], Source: "deb"}
		if len(f) > 3 {
			s.Vendor = strings.TrimSpace(strings.Split(f[3], "<")[0])
		}
		list = append(list, s)
	}
	return list
}

// parseRPM reads `rpm -qa --qf '%{NAME}\t%{VERSION}-%{RELEASE}\t%{VENDOR}\n'`.
func parseRPM(out string) []core.Software {
	var list []core.Software
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 2 || f[0] == "" || f[0] == "gpg-pubkey" {
			continue
		}
		s := core.Software{Name: f[0], Version: f[1], Source: "rpm"}
		if len(f) > 2 && f[2] != "(none)" {
			s.Vendor = f[2]
		}
		list = append(list, s)
	}
	return list
}

// parsePacman reads `pacman -Q`: "name version".
func parsePacman(out string) []core.Software {
	var list []core.Software
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			list = append(list, core.Software{Name: f[0], Version: f[1], Source: "pacman"})
		}
	}
	return list
}

// parseApkDB reads Alpine's /lib/apk/db/installed: blocks separated by blank
// lines with "P:name" and "V:version" lines.
func parseApkDB(text string) []core.Software {
	var list []core.Software
	var cur core.Software
	flush := func() {
		if cur.Name != "" {
			cur.Source = "apk"
			list = append(list, cur)
		}
		cur = core.Software{}
	}
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			flush()
		case strings.HasPrefix(line, "P:"):
			cur.Name = line[2:]
		case strings.HasPrefix(line, "V:"):
			cur.Version = line[2:]
		case strings.HasPrefix(line, "m:"):
			cur.Vendor = strings.TrimSpace(strings.Split(line[2:], "<")[0])
		}
	}
	flush()
	return list
}

// parseSnap reads `snap list`: a header, then "Name Version Rev Tracking Publisher Notes".
func parseSnap(out string) []core.Software {
	var list []core.Software
	for i, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || (i == 0 && f[0] == "Name") {
			continue
		}
		s := core.Software{Name: f[0], Version: f[1], Source: "snap"}
		if len(f) >= 5 && f[4] != "-" {
			s.Vendor = strings.TrimRight(f[4], "*✓")
		}
		list = append(list, s)
	}
	return list
}

// parseFlatpak reads `flatpak list --app --columns=application,name,version,origin` (tab separated).
func parseFlatpak(out string) []core.Software {
	var list []core.Software
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 2 || strings.TrimSpace(f[0]) == "" || f[0] == "Application ID" {
			continue
		}
		s := core.Software{BundleID: strings.TrimSpace(f[0]), Name: strings.TrimSpace(f[1]), Source: "flatpak"}
		if s.Name == "" {
			s.Name = s.BundleID
		}
		if len(f) > 2 {
			s.Version = strings.TrimSpace(f[2])
		}
		if len(f) > 3 {
			s.Vendor = strings.TrimSpace(f[3])
		}
		list = append(list, s)
	}
	return list
}
