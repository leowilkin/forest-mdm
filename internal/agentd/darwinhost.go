package agentd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/core"
)

// darwinOS implements platform for macOS.
type darwinOS struct{ h host }

func (d *darwinOS) OS() core.Platform { return core.MacOS }

// Settings: macOS accepts passcode rules only from a configuration profile,
// so the agent neither sets nor checks them; add Apple management for those.
func (d *darwinOS) Settings() []string {
	return []string{setFirewall, setOSUpdates, setScreenLock, setDiskEncryption}
}

const (
	socketFilterFW  = "/usr/libexec/ApplicationFirewall/socketfilterfw"
	suPrefs         = "/Library/Preferences/com.apple.SoftwareUpdate"
	suManagedPrefs  = "/Library/Managed Preferences/com.apple.SoftwareUpdate.plist"
	loginWindowPref = "/Library/Preferences/com.apple.loginwindow.plist"
)

// ---- identity and facts ----

type spHardware struct {
	SPHardwareDataType []struct {
		ChipType     string `json:"chip_type"`
		CPUType      string `json:"cpu_type"`
		MachineModel string `json:"machine_model"`
		MachineName  string `json:"machine_name"`
		Serial       string `json:"serial_number"`
		UUID         string `json:"platform_UUID"`
	} `json:"SPHardwareDataType"`
}

func (d *darwinOS) hardware(ctx context.Context) (hw spHardware) {
	if out, err := d.h.Run(ctx, "system_profiler", "SPHardwareDataType", "-json"); err == nil {
		_ = json.Unmarshal([]byte(out), &hw)
	}
	return hw
}

func (d *darwinOS) Identity(ctx context.Context) Identity {
	id := Identity{Manufacturer: "Apple"}
	if hw := d.hardware(ctx); len(hw.SPHardwareDataType) > 0 {
		h := hw.SPHardwareDataType[0]
		id.Serial, id.HardwareUUID = h.Serial, strings.ToUpper(h.UUID)
		id.Model = h.MachineName
		if h.MachineModel != "" {
			id.Model = strings.TrimSpace(h.MachineName + " (" + h.MachineModel + ")")
		}
	}
	if id.Serial == "" || id.HardwareUUID == "" {
		if out, err := d.h.Run(ctx, "ioreg", "-rd1", "-c", "IOPlatformExpertDevice"); err == nil {
			reg := parseIoreg(out)
			if id.Serial == "" {
				id.Serial = reg["IOPlatformSerialNumber"]
			}
			if id.HardwareUUID == "" {
				id.HardwareUUID = strings.ToUpper(reg["IOPlatformUUID"])
			}
			if id.Model == "" {
				id.Model = reg["model"]
			}
		}
	}
	return id
}

func (d *darwinOS) Facts(ctx context.Context) core.Facts {
	var f core.Facts
	f.Extra = map[string]any{}
	f.OSName = "macOS"
	if b, err := d.h.ReadFile("/System/Library/CoreServices/SystemVersion.plist"); err == nil {
		v := plistDict(b)
		if n := plistString(v, "ProductName"); n != "" {
			f.OSName = n
		}
		f.OSVersion, f.OSBuild = plistString(v, "ProductVersion"), plistString(v, "ProductBuildVersion")
	}
	if out, err := d.h.Run(ctx, "sysctl", "kern.osrelease", "machdep.cpu.brand_string", "hw.ncpu", "hw.memsize", "kern.boottime", "hw.optional.arm64"); err == nil || out != "" {
		sc := parseSysctl(out)
		f.Kernel, f.CPU = sc["kern.osrelease"], sc["machdep.cpu.brand_string"]
		f.CPUCores, _ = strconv.Atoi(sc["hw.ncpu"])
		f.MemoryBytes, _ = strconv.ParseInt(sc["hw.memsize"], 10, 64)
		if boot := parseBootTime(sc["kern.boottime"]); boot > 0 {
			f.UptimeSeconds = max(time.Now().Unix()-boot, 0)
		}
		if sc["hw.optional.arm64"] == "1" {
			f.Arch = "arm64" // also when the agent itself runs translated
		}
	}
	if out, err := d.h.Run(ctx, "pmset", "-g", "batt"); err == nil {
		f.BatteryPercent = parseBatteryPercent(out)
	}
	if u := d.consoleUser(ctx); u.name != "" {
		f.LastUser = u.name
	} else if b, err := d.h.ReadFile(loginWindowPref); err == nil {
		f.LastUser = plistString(plistDict(b), "lastUserName")
	}
	if out, err := d.h.RunAll(ctx, "fdesetup", "status"); err == nil || out != "" {
		f.DiskEncrypted = parseFileVault(out)
	}
	if fw := d.firewall(ctx); fw.known {
		f.FirewallEnabled = ptr(fw.state > 0)
		f.Extra["firewall_block_all"] = fw.state == 2
	}
	if sl := d.screenLock(ctx); sl.known {
		f.ScreenLock = ptr(sl.locks())
	}
	if out, err := d.h.Run(ctx, "system_profiler", "SPiBridgeDataType", "-json"); err == nil {
		if level := parseSecureBootLevel(out); level != "" {
			f.Extra["secure_boot_level"] = level
			f.SecureBoot = ptr(!strings.Contains(level, "No Security") && !strings.Contains(level, "Permissive"))
		}
	}
	su := d.softwareUpdatePrefs()
	f.AutoUpdates, f.UpdatesPending = su.auto, su.pending
	if out, err := d.h.RunAll(ctx, "csrutil", "status"); err == nil {
		if strings.Contains(out, "status: enabled") {
			f.Extra["sip_enabled"] = true
		} else if strings.Contains(out, "status: disabled") {
			f.Extra["sip_enabled"] = false
		}
	}
	if out, _ := d.h.RunAll(ctx, "spctl", "--status"); strings.Contains(out, "assessments enabled") {
		f.Extra["gatekeeper_enabled"] = true
	} else if strings.Contains(out, "assessments disabled") {
		f.Extra["gatekeeper_enabled"] = false
	}
	if len(f.Extra) == 0 {
		f.Extra = nil
	}
	return f
}

type consoleUser struct {
	uid  int
	name string
}

// consoleUser is the person signed in at the screen; empty at the login window.
func (d *darwinOS) consoleUser(ctx context.Context) consoleUser {
	out, err := d.h.Run(ctx, "stat", "-f", "%u %Su", "/dev/console")
	if err != nil {
		return consoleUser{}
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return consoleUser{}
	}
	uid, err := strconv.Atoi(fields[0])
	if err != nil || uid == 0 || fields[1] == "root" {
		return consoleUser{}
	}
	return consoleUser{uid, fields[1]}
}

// asConsoleUser runs a tool as the person at the screen, inside their session.
func (d *darwinOS) asConsoleUser(ctx context.Context, start bool, name string, args ...string) (string, error) {
	u := d.consoleUser(ctx)
	if u.name == "" {
		return "", errNoConsoleUser
	}
	if d.h.UID() != u.uid {
		if !d.h.Admin() {
			return "", fmt.Errorf("the agent is not running as root, so it cannot act in %s's session", u.name)
		}
		args = append([]string{"asuser", strconv.Itoa(u.uid), "sudo", "-u", u.name, "--", name}, args...)
		name = "launchctl"
	}
	if start {
		return "", d.h.Start(ctx, name, args...)
	}
	return d.h.RunAll(ctx, name, args...)
}

var errNoConsoleUser = fmt.Errorf("nobody is signed in at this Mac")

type macFirewall struct {
	known bool
	state int // 0 off, 1 on, 2 on and blocking all incoming connections
}

func (d *darwinOS) firewall(ctx context.Context) macFirewall {
	out, err := d.h.RunAll(ctx, socketFilterFW, "--getglobalstate")
	if err != nil && out == "" {
		return macFirewall{}
	}
	state, ok := parseSocketFilterState(out)
	return macFirewall{known: ok, state: state}
}

type macScreenLock struct {
	known        bool
	passwordOff  bool // no password is asked after sleep or screen saver
	delaySeconds int  // time after sleep before the password is asked
	idleSeconds  int  // idle time until the display sleeps or the screen saver starts; 0 means never
}

func (s macScreenLock) locks() bool { return !s.passwordOff && s.idleSeconds > 0 }

// screenLock reads the lock settings of the person signed in. They live in
// that user's session, so nothing is known at the login window.
func (d *darwinOS) screenLock(ctx context.Context) macScreenLock {
	out, err := d.asConsoleUser(ctx, false, "sysadminctl", "-screenLock", "status")
	if err != nil && out == "" {
		return macScreenLock{}
	}
	off, delay, ok := parseScreenLockStatus(out)
	if !ok {
		return macScreenLock{}
	}
	s := macScreenLock{known: true, passwordOff: off, delaySeconds: delay}
	if out, err := d.h.Run(ctx, "pmset", "-g"); err == nil {
		if m := parsePmsetValue(out, "displaysleep"); m > 0 {
			s.idleSeconds = m * 60
		}
	}
	if out, err := d.asConsoleUser(ctx, false, "defaults", "-currentHost", "read", "com.apple.screensaver", "idleTime"); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(out)); err == nil && n > 0 && (s.idleSeconds == 0 || n < s.idleSeconds) {
			s.idleSeconds = n
		}
	}
	return s
}

type macSoftwareUpdate struct {
	auto    *bool
	pending *int
}

// softwareUpdatePrefs reads the update settings. A managed (profile) value
// wins over the local one, as it does on the Mac itself.
func (d *darwinOS) softwareUpdatePrefs() macSoftwareUpdate {
	var out macSoftwareUpdate
	b, err := d.h.ReadFile(suPrefs + ".plist")
	if err != nil {
		return out
	}
	local := plistDict(b)
	if local == nil {
		return out
	}
	managed := map[string]any{}
	if mb, err := d.h.ReadFile(suManagedPrefs); err == nil {
		if m := plistDict(mb); m != nil {
			managed = m
		}
	}
	get := func(key string) (bool, bool) {
		if v, ok := plistBool(managed, key); ok {
			return v, true
		}
		return plistBool(local, key)
	}
	if install, ok := get("AutomaticallyInstallMacOSUpdates"); ok {
		check, checkSet := get("AutomaticCheckEnabled")
		out.auto = ptr(install && (check || !checkSet))
	}
	if list, ok := local["RecommendedUpdates"].([]any); ok {
		out.pending = ptr(len(list))
	}
	return out
}

// ---- policy ----

func (d *darwinOS) applyFirewall(ctx context.Context, fw *core.FirewallPolicy, rb *rollback) (string, bool) {
	if !fw.Enabled {
		return "the policy does not ask for the firewall to be on", true
	}
	st := d.firewall(ctx)
	if !st.known {
		return "cannot read the state of the macOS firewall", false
	}
	wantBlock := fw.BlockIncoming
	stealthOut, _ := d.h.RunAll(ctx, socketFilterFW, "--getstealthmode")
	stealthOn := strings.Contains(stealthOut, "is on") || strings.Contains(stealthOut, "enabled")
	needs := st.state == 0 || (wantBlock && st.state != 2) || (fw.StealthMode && !stealthOn) || (!wantBlock && rb.has("block_all"))
	if needs && !d.h.Admin() {
		return "the macOS firewall does not match the policy and the agent is not running as root, so it cannot change it", false
	}
	var did []string
	set := func(flag, value, what string) (string, bool) {
		if out, err := d.h.RunAll(ctx, socketFilterFW, flag, value); err != nil {
			return "could not " + what + ": " + lastLine(out, 200), false
		}
		did = append(did, what)
		return "", true
	}
	if st.state == 0 {
		if msg, ok := set("--setglobalstate", "on", "turn the firewall on"); !ok {
			return msg, false
		}
	}
	if wantBlock && st.state != 2 {
		if err := rb.remember("block_all", "off"); err != nil {
			return "incoming connections are not all blocked; " + err.Error(), false
		}
		if msg, ok := set("--setblockall", "on", "block all incoming connections"); !ok {
			return msg, false
		}
	}
	if !wantBlock && rb.has("block_all") {
		// The policy used to ask for it and the agent turned it on: lift it again.
		if msg, ok := set("--setblockall", "off", "stop blocking all incoming connections"); !ok {
			return msg, false
		}
		if now := d.firewall(ctx); now.known && now.state != 2 {
			rb.forget("block_all")
		}
	}
	if fw.StealthMode && !stealthOn {
		if msg, ok := set("--setstealthmode", "on", "turn stealth mode on"); !ok {
			return msg, false
		}
	}
	now := d.firewall(ctx)
	if !now.known || now.state == 0 || (wantBlock && now.state != 2) {
		return "the macOS firewall did not take the setting. On a Mac with a firewall profile from an MDM, only that profile can change it.", false
	}
	detail := "the macOS firewall is on"
	if now.state == 2 {
		detail += " and blocks all incoming connections"
	}
	if len(did) > 0 {
		detail += " (the agent had to: " + strings.Join(did, ", ") + ")"
	}
	return detail, true
}

var suAutoKeys = []string{"AutomaticCheckEnabled", "AutomaticDownload", "AutomaticallyInstallMacOSUpdates", "CriticalUpdateInstall", "ConfigDataInstall"}

// suRead reads one software update preference through cfprefsd, which also
// sees values that are not written to disk yet. ok is false when it is not set.
func (d *darwinOS) suRead(ctx context.Context, key string) (value, ok bool) {
	out, err := d.h.Run(ctx, "defaults", "read", suPrefs, key)
	if err != nil {
		return false, false
	}
	switch strings.TrimSpace(out) {
	case "1", "true", "YES":
		return true, true
	case "0", "false", "NO":
		return false, true
	}
	return false, false
}

func (d *darwinOS) applyOSUpdates(ctx context.Context, u *core.OSUpdatePolicy, rb *rollback) (string, bool) {
	if !u.AutoInstall {
		return "the policy does not ask for automatic updates", true
	}
	var off []string
	for _, key := range suAutoKeys {
		if v, set := d.suRead(ctx, key); !v {
			// Not set is fine for the check itself (it is on by default), not for installing.
			if set || key == "AutomaticallyInstallMacOSUpdates" || key == "AutomaticDownload" {
				off = append(off, key)
			}
		}
	}
	if len(off) == 0 {
		return "macOS downloads and installs updates automatically", true
	}
	if !d.h.Admin() {
		return "automatic updates are not fully on (" + strings.Join(off, ", ") + ") and the agent is not running as root, so it cannot turn them on", false
	}
	for _, key := range off {
		was := "unset"
		if v, set := d.suRead(ctx, key); set {
			was = strconv.FormatBool(v)
		}
		if err := rb.remember(key, was); err != nil {
			return "automatic updates are not fully on; " + err.Error(), false
		}
		if out, err := d.h.RunAll(ctx, "defaults", "write", suPrefs, key, "-bool", "true"); err != nil {
			return "could not turn on " + key + ": " + lastLine(out, 200), false
		}
	}
	for _, key := range off {
		if v, _ := d.suRead(ctx, key); !v {
			return "macOS did not take the setting " + key + "; a configuration profile may be overriding it", false
		}
	}
	return "turned on automatic download and installation of macOS updates", true
}

func (d *darwinOS) applyScreenLock(ctx context.Context, s *core.ScreenLockPolicy) (string, bool) {
	if s.MaxIdleMinutes <= 0 {
		return "the policy sets no idle time", true
	}
	const hint = " macOS takes this setting only from a configuration profile or from the user; the agent checks it but cannot set it."
	sl := d.screenLock(ctx)
	if !sl.known {
		if u := d.consoleUser(ctx); u.name == "" {
			return "nobody is signed in, so the screen lock settings cannot be read; they are checked at the next pass", false
		}
		return "could not read the screen lock settings of the signed-in user", false
	}
	limit := s.MaxIdleMinutes * 60
	switch {
	case sl.passwordOff:
		return "no password is asked after the screen saver or display sleep." + hint, false
	case sl.idleSeconds == 0:
		return "the display never sleeps and no screen saver starts, so the screen never locks." + hint, false
	case sl.idleSeconds > limit:
		return fmt.Sprintf("the screen locks after %d idle minutes; the policy asks for %d.", int(math.Ceil(float64(sl.idleSeconds)/60)), s.MaxIdleMinutes) + hint, false
	case sl.delaySeconds > max(s.GraceSeconds, 0):
		return fmt.Sprintf("the password is asked only %d seconds after the screen turns off; the policy allows %d.", sl.delaySeconds, s.GraceSeconds) + hint, false
	}
	return fmt.Sprintf("the screen locks after %d idle minutes", int(math.Ceil(float64(sl.idleSeconds)/60))), true
}

func (d *darwinOS) applyDiskEncryption(ctx context.Context, p *core.DiskEncryptionPolicy) (string, bool) {
	if !p.Required {
		return "the policy does not require disk encryption", true
	}
	out, _ := d.h.RunAll(ctx, "fdesetup", "status")
	switch enc := parseFileVault(out); {
	case enc == nil:
		return "cannot read the FileVault status", false
	case !*enc:
		return "FileVault is off. The agent does not turn it on: the user does that in System Settings, or Apple management can require it and keep the recovery key.", false
	}
	return "FileVault is on", true
}

func (d *darwinOS) Apply(ctx context.Context, key string, spec *core.PolicySpec, rb *rollback) (string, bool) {
	switch key {
	case setFirewall:
		return d.applyFirewall(ctx, spec.Firewall, rb)
	case setOSUpdates:
		return d.applyOSUpdates(ctx, spec.OSUpdates, rb)
	case setScreenLock:
		return d.applyScreenLock(ctx, spec.ScreenLock)
	case setDiskEncryption:
		return d.applyDiskEncryption(ctx, spec.DiskEncryption)
	}
	return "the agent does not handle this setting on macOS", false
}

// Revert puts the software update preferences back and lifts "block all
// incoming" if the agent had set it. The firewall itself and stealth mode
// stay on. Each note is forgotten only after reading the setting back.
func (d *darwinOS) Revert(ctx context.Context, key string, rb *rollback) error {
	var problems []string
	switch key {
	case setFirewall:
		if rb.has("block_all") {
			out, err := d.h.RunAll(ctx, socketFilterFW, "--setblockall", "off")
			now := d.firewall(ctx)
			switch {
			case now.known && now.state != 2:
				rb.forget("block_all")
			case err != nil:
				problems = append(problems, "could not stop blocking all incoming connections: "+lastLine(out, 200))
			default:
				problems = append(problems, "the macOS firewall still blocks all incoming connections")
			}
		}
	case setOSUpdates:
		for _, k := range suAutoKeys {
			was, noted := rb.mem[k]
			if !noted {
				continue
			}
			switch was {
			case "unset":
				_, _ = d.h.RunAll(ctx, "defaults", "delete", suPrefs, k)
				if _, set := d.suRead(ctx, k); set {
					problems = append(problems, "could not remove the update setting "+k)
					continue
				}
			case "false":
				_, _ = d.h.RunAll(ctx, "defaults", "write", suPrefs, k, "-bool", "false")
				if v, set := d.suRead(ctx, k); !set || v {
					problems = append(problems, "could not turn the update setting "+k+" back off")
					continue
				}
			}
			rb.forget(k)
		}
	default:
		rb.forget(keysOf(rb.mem)...)
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// ---- commands ----

func (d *darwinOS) Power(ctx context.Context, restart bool) (string, error) {
	if !d.h.Admin() {
		return "", fmt.Errorf("the agent is not running as root, so it cannot restart or shut down the Mac")
	}
	flag, word := "-h", "shut down"
	if restart {
		flag, word = "-r", "restart"
	}
	if err := d.h.Start(ctx, "shutdown", flag, "+1"); err != nil {
		return "", err
	}
	return "the Mac will " + word + " in one minute", nil
}

// Lock: macOS has no supported way for a background program to lock the
// screen. Putting the display to sleep locks it exactly when the user's
// settings ask for the password right away, so that is checked first.
func (d *darwinOS) Lock(ctx context.Context) (string, error) {
	if u := d.consoleUser(ctx); u.name == "" {
		return "nobody is signed in; the Mac is at the login window", nil
	}
	sl := d.screenLock(ctx)
	if !sl.known {
		return "", fmt.Errorf("could not read the lock settings of the signed-in user, so the agent cannot be sure the screen would lock. Use the lock command of Apple management for a guaranteed lock.")
	}
	if sl.passwordOff || sl.delaySeconds != 0 {
		return "", fmt.Errorf("this Mac does not ask for the password right after the display turns off, so the agent has no reliable way to lock it. Use the lock command of Apple management, or require an immediate password with a screen lock policy.")
	}
	if out, err := d.h.RunAll(ctx, "pmset", "displaysleepnow"); err != nil {
		return "", fmt.Errorf("could not turn the display off: %s", lastLine(out, 200))
	}
	return "the display was turned off; the Mac asks for the password to wake", nil
}

func (d *darwinOS) Message(ctx context.Context, text string) (string, error) {
	_, err := d.asConsoleUser(ctx, true, "osascript",
		"-e", "on run argv",
		"-e", `display dialog (item 1 of argv) with title "Message from your administrator" buttons {"OK"} default button 1 with icon note giving up after 3600`,
		"-e", "end run", "--", text)
	if err != nil {
		return "", fmt.Errorf("could not show the message: %w", err)
	}
	return "shown as a dialog to the signed-in user", nil
}

// ---- software ----

func (d *darwinOS) Software(ctx context.Context) ([]core.Software, error) {
	// /Applications is never empty on a Mac; nothing there means it could
	// not be read, and a list without it would look as if every app was removed.
	if len(d.h.ReadDir("/Applications")) == 0 {
		return nil, errors.New("/Applications could not be read")
	}
	out := []core.Software{}
	seen := map[string]bool{}
	// Applications in a home folder belong to that user, and the agent reads
	// them as root: those files are opened without following links.
	var scan func(root, dir string, depth int)
	scan = func(root, dir string, depth int) {
		for _, name := range d.h.ReadDir(dir) {
			path := dir + "/" + name
			if strings.HasPrefix(name, ".") || seen[path] {
				continue
			}
			seen[path] = true
			if !strings.HasSuffix(name, ".app") {
				if depth < 1 && !strings.Contains(name, ".") {
					scan(root, path, depth+1) // one level of folders, e.g. /Applications/Utilities
				}
				continue
			}
			var b []byte
			var err error
			if root == "" {
				b, err = d.h.ReadFile(path + "/Contents/Info.plist")
			} else {
				b, err = d.h.ReadUserFile(root, strings.TrimPrefix(path, root+"/")+"/Contents/Info.plist")
			}
			if err != nil {
				continue
			}
			info := plistDict(b)
			if info == nil {
				continue
			}
			sw := core.Software{Name: strings.TrimSuffix(name, ".app"), Source: "app", BundleID: plistString(info, "CFBundleIdentifier"),
				Version: plistString(info, "CFBundleShortVersionString")}
			if sw.Version == "" {
				sw.Version = plistString(info, "CFBundleVersion")
			}
			if d.h.Exists(path + "/Contents/_MASReceipt/receipt") {
				sw.Source = "store"
			}
			out = append(out, sw)
		}
	}
	scan("", "/Applications", 0)
	for _, dir := range d.h.Glob("/Users/*/Applications") {
		scan(dir, dir, 0)
	}
	// Homebrew keeps one directory per formula or cask and one per installed
	// version inside it. Reading them needs no brew, which must not run as root.
	for _, prefix := range []string{"/opt/homebrew", "/usr/local"} {
		for _, kind := range []string{"Cellar", "Caskroom"} {
			for _, name := range d.h.ReadDir(prefix + "/" + kind) {
				if strings.HasPrefix(name, ".") {
					continue
				}
				var versions []string
				for _, v := range d.h.ReadDir(prefix + "/" + kind + "/" + name) {
					if !strings.HasPrefix(v, ".") {
						versions = append(versions, v)
					}
				}
				if len(versions) == 0 {
					continue
				}
				sort.Strings(versions)
				out = append(out, core.Software{Name: name, Version: versions[len(versions)-1], Source: "brew"})
			}
		}
	}
	return out, nil
}

// ---- parsers ----

var ioregLine = regexp.MustCompile(`"([^"]+)"\s*=\s*<?"([^"]*)"`)

// parseIoreg reads the string properties of `ioreg -rd1 -c IOPlatformExpertDevice`.
func parseIoreg(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if g := ioregLine.FindStringSubmatch(line); g != nil {
			m[g[1]] = g[2]
		}
	}
	return m
}

// parseSysctl reads "name: value" lines.
func parseSysctl(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}

var bootSec = regexp.MustCompile(`sec\s*=\s*(\d+)`)

// parseBootTime reads "{ sec = 1700000000, usec = 0 } ..." into unix seconds.
func parseBootTime(v string) int64 {
	if g := bootSec.FindStringSubmatch(v); g != nil {
		n, _ := strconv.ParseInt(g[1], 10, 64)
		return n
	}
	return 0
}

var battPercent = regexp.MustCompile(`InternalBattery[^\n]*?(\d{1,3})%`)

// parseBatteryPercent reads `pmset -g batt`; nil when the Mac has no battery.
func parseBatteryPercent(out string) *int {
	if g := battPercent.FindStringSubmatch(out); g != nil {
		if n, err := strconv.Atoi(g[1]); err == nil && n <= 100 {
			return &n
		}
	}
	return nil
}

// parseFileVault reads `fdesetup status`.
func parseFileVault(out string) *bool {
	switch {
	case strings.Contains(out, "FileVault is On"):
		return ptr(true)
	case strings.Contains(out, "FileVault is Off"):
		return ptr(false)
	}
	return nil
}

var socketFilterStateRE = regexp.MustCompile(`State = (\d)`)

// parseSocketFilterState reads `socketfilterfw --getglobalstate`:
// 0 off, 1 on, 2 blocking all incoming connections.
func parseSocketFilterState(out string) (int, bool) {
	if g := socketFilterStateRE.FindStringSubmatch(out); g != nil {
		n, _ := strconv.Atoi(g[1])
		return n, true
	}
	switch {
	case strings.Contains(out, "Firewall is disabled"):
		return 0, true
	case strings.Contains(out, "blocking all"):
		return 2, true
	case strings.Contains(out, "Firewall is enabled"):
		return 1, true
	}
	return 0, false
}

var lockDelay = regexp.MustCompile(`screenLock delay is ([0-9.]+) seconds`)

// parseScreenLockStatus reads `sysadminctl -screenLock status`.
func parseScreenLockStatus(out string) (off bool, delaySeconds int, ok bool) {
	switch {
	case strings.Contains(out, "screenLock is off"):
		return true, 0, true
	case strings.Contains(out, "screenLock delay is immediate"):
		return false, 0, true
	}
	if g := lockDelay.FindStringSubmatch(out); g != nil {
		f, _ := strconv.ParseFloat(g[1], 64)
		return false, int(math.Round(f)), true
	}
	return false, 0, false
}

// parsePmsetValue reads one setting from `pmset -g`, e.g. " displaysleep 10 (...)".
func parsePmsetValue(out, key string) int {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == key {
			n, _ := strconv.Atoi(f[1])
			return n
		}
	}
	return 0
}

// parseSecureBootLevel reads `system_profiler SPiBridgeDataType -json`:
// "Full Security", "Reduced Security", "Permissive Security" on Apple silicon,
// "Full Security", "Medium Security", "No Security" on Macs with a T2 chip.
func parseSecureBootLevel(out string) string {
	var v struct {
		SPiBridgeDataType []struct {
			SecureBoot string `json:"ibridge_secure_boot"`
		} `json:"SPiBridgeDataType"`
	}
	if json.Unmarshal([]byte(out), &v) != nil || len(v.SPiBridgeDataType) == 0 {
		return ""
	}
	return v.SPiBridgeDataType[0].SecureBoot
}
