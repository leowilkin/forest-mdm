package agentd

import (
	"context"
	"net"
	"os"
	"runtime"
	"sort"
	"strings"

	"forestmdm/internal/core"
)

// Identity is what a computer says about its own hardware. The server shows
// it and uses it to suggest merging records; it is never used as proof.
type Identity struct {
	Serial       string
	HardwareUUID string
	Model        string
	Manufacturer string
}

// memory is what the agent remembers about a setting it changed, so that it
// can put things back when the policy goes away.
type memory map[string]string

// platform is one operating system: how to read its inventory, carry out
// commands and keep policy settings in place.
type platform interface {
	OS() core.Platform
	Identity(ctx context.Context) Identity
	Facts(ctx context.Context) core.Facts
	Software(ctx context.Context) []core.Software

	// Power restarts or shuts down the computer after a short delay and
	// returns what was scheduled.
	Power(ctx context.Context, restart bool) (string, error)
	Lock(ctx context.Context) (string, error)
	Message(ctx context.Context, text string) (string, error)

	// Settings lists the policy setting keys this platform handles, besides scripts.
	Settings() []string
	// Apply enforces or verifies one setting. ok is false when the computer
	// does not meet the policy; detail says what was done or what is wrong.
	Apply(ctx context.Context, key string, spec *core.PolicySpec, mem memory) (detail string, ok bool)
	// Revert undoes what Apply changed, as far as that is safe.
	Revert(ctx context.Context, key string, mem memory)
}

// newPlatform returns the platform the agent is running on.
func newPlatform(h host) platform {
	switch runtime.GOOS {
	case "darwin":
		return &darwinOS{h: h}
	case "windows":
		return &windowsOS{h: h}
	}
	return &linuxOS{h: h}
}

// Setting keys the agent knows.
const (
	setScripts        = "scripts"
	setFirewall       = "firewall"
	setOSUpdates      = "os_updates"
	setScreenLock     = "screen_lock"
	setDiskEncryption = "disk_encryption"
	setPasscode       = "passcode"
)

// SettingsFor lists the setting keys the agent's own code handles on a
// platform. It must equal wire.Settings, which is what the server declares.
func SettingsFor(p core.Platform) []string {
	switch p {
	case core.Linux:
		return append([]string{setScripts}, (&linuxOS{}).Settings()...)
	case core.MacOS:
		return append([]string{setScripts}, (&darwinOS{}).Settings()...)
	case core.Windows:
		return append([]string{setScripts}, (&windowsOS{}).Settings()...)
	}
	return nil
}

// specHas reports whether a spec sets the section behind a setting key.
func specHas(s *core.PolicySpec, key string) bool {
	switch key {
	case setScripts:
		return len(s.Scripts) > 0
	case setFirewall:
		return s.Firewall != nil
	case setOSUpdates:
		return s.OSUpdates != nil
	case setScreenLock:
		return s.ScreenLock != nil
	case setDiskEncryption:
		return s.DiskEncryption != nil
	case setPasscode:
		return s.Passcode != nil
	}
	return false
}

// trimSpec keeps only the sections the agent acts on. Wi-Fi passwords and
// native payloads meant for other channels are never written to disk here.
func trimSpec(s core.PolicySpec) core.PolicySpec {
	return core.PolicySpec{Passcode: s.Passcode, DiskEncryption: s.DiskEncryption, Firewall: s.Firewall,
		ScreenLock: s.ScreenLock, OSUpdates: s.OSUpdates, Scripts: s.Scripts}
}

// collectFacts gathers the full inventory: what the platform knows plus the
// parts that are the same everywhere.
func collectFacts(ctx context.Context, p platform) core.Facts {
	f := p.Facts(ctx)
	if f.Hostname == "" {
		f.Hostname, _ = os.Hostname()
	}
	if f.Arch == "" {
		f.Arch = runtime.GOARCH
	}
	if f.CPUCores == 0 {
		f.CPUCores = runtime.NumCPU()
	}
	if f.DiskTotalBytes == 0 {
		f.DiskTotalBytes, f.DiskFreeBytes = diskUsage(rootPath())
	}
	f.IPAddresses, f.MACAddresses = networkFacts()
	f.AgentVersion = Version
	return f
}

func rootPath() string {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("SystemDrive"); d != "" {
			return d + `\`
		}
		return `C:\`
	}
	return "/"
}

// virtualInterface reports interface names that are not the computer's own
// network cards: containers, bridges, tunnels and Apple's peer-to-peer links.
func virtualInterface(name string) bool {
	n := strings.ToLower(name)
	for _, p := range []string{"lo", "docker", "veth", "br-", "virbr", "cni", "flannel", "cali", "tun", "tap", "utun", "awdl", "llw",
		"bridge", "vmnet", "vboxnet", "anpi", "ap", "gif", "stf", "zt", "wg", "tailscale", "vethernet", "loopback", "isatap", "teredo"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// networkFacts lists the addresses of the interfaces that are up.
func networkFacts() (ips, macs []string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, nil
	}
	seenIP, seenMAC := map[string]bool{}, map[string]bool{}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || virtualInterface(ifc.Name) {
			continue
		}
		addrs, _ := ifc.Addrs()
		var mine []string
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || !ipn.IP.IsGlobalUnicast() {
				continue
			}
			mine = append(mine, ipn.IP.String())
		}
		if len(mine) == 0 {
			continue // not connected
		}
		for _, ip := range mine {
			if !seenIP[ip] {
				seenIP[ip] = true
				ips = append(ips, ip)
			}
		}
		if mac := ifc.HardwareAddr.String(); mac != "" && !seenMAC[mac] {
			seenMAC[mac] = true
			macs = append(macs, mac)
		}
	}
	sort.Strings(ips)
	sort.Strings(macs)
	return ips, macs
}

// normalizeSoftware tidies a software list so the same set of programs always
// produces the same list: trimmed, without duplicates, sorted, bounded.
func normalizeSoftware(list []core.Software) []core.Software {
	const maxItems, maxField = 20000, 200
	clip := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) > maxField {
			s = s[:maxField]
		}
		return strings.ToValidUTF8(s, "")
	}
	seen := map[core.Software]bool{}
	out := make([]core.Software, 0, len(list))
	for _, s := range list {
		s = core.Software{Name: clip(s.Name), Version: clip(s.Version), Source: clip(s.Source), BundleID: clip(s.BundleID), Vendor: clip(s.Vendor)}
		if s.Name == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Source != y.Source {
			return x.Source < y.Source
		}
		if x.Name != y.Name {
			return x.Name < y.Name
		}
		return x.Version < y.Version
	})
	if len(out) > maxItems {
		out = out[:maxItems]
	}
	return out
}

func ptr[T any](v T) *T { return &v }
