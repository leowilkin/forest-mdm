package agentd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"forestmdm/internal/core"
)

// windowsOS implements platform for Windows. Inventory comes from one
// PowerShell script that prints JSON; settings are read and written with
// PowerShell and reg.exe, which exist on every edition including Home.
type windowsOS struct {
	h host
	// cache of the last inventory run, so Facts and Software share one PowerShell start.
	inv   *winInventory
	invAt time.Time
}

func (w *windowsOS) OS() core.Platform { return core.Windows }

func (w *windowsOS) Settings() []string {
	return []string{setFirewall, setOSUpdates, setScreenLock, setDiskEncryption, setPasscode}
}

// winInventoryScript gathers everything in one run. Each part is on its own
// so that one failing query (a missing cmdlet on an old or stripped-down
// Windows) leaves only that value unknown.
const winInventoryScript = `
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
$r = @{}
function Part($name, $block) { try { $r[$name] = & $block } catch { $r[$name] = $null } }
# A list must stay a list: without @() PowerShell turns no item into $null and one item into that item.
function List($name, $block) { try { $r[$name] = @(& $block) } catch { $r[$name] = $null } }
Part 'cs' { $c = Get-CimInstance Win32_ComputerSystem; @{ Manufacturer = [string]$c.Manufacturer; Model = [string]$c.Model; Memory = [int64]$c.TotalPhysicalMemory; User = [string]$c.UserName; Cores = [int]$c.NumberOfLogicalProcessors } }
Part 'serial' { [string](Get-CimInstance Win32_BIOS).SerialNumber }
Part 'uuid' { [string](Get-CimInstance Win32_ComputerSystemProduct).UUID }
Part 'os' { $o = Get-CimInstance Win32_OperatingSystem; @{ Caption = [string]$o.Caption; Version = [string]$o.Version; Build = [string]$o.BuildNumber; Boot = [int64]([DateTimeOffset]$o.LastBootUpTime).ToUnixTimeSeconds() } }
Part 'cv' { $v = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'; @{ DisplayVersion = [string]$v.DisplayVersion; UBR = [int]$v.UBR } }
Part 'cpu' { [string](Get-CimInstance Win32_Processor | Select-Object -First 1).Name }
Part 'disk' { $d = Get-CimInstance Win32_LogicalDisk -Filter "DeviceID='$env:SystemDrive'"; @{ Size = [int64]$d.Size; Free = [int64]$d.FreeSpace } }
Part 'battery' { $b = Get-CimInstance Win32_Battery | Select-Object -First 1; if ($b) { [int]$b.EstimatedChargeRemaining } else { $null } }
Part 'last_user' { [string](Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\LogonUI').LastLoggedOnUser }
Part 'bitlocker' { $v = Get-CimInstance -Namespace 'root/CIMV2/Security/MicrosoftVolumeEncryption' -ClassName Win32_EncryptableVolume -Filter "DriveLetter='$env:SystemDrive'"; if ($v) { [int]$v.ProtectionStatus } else { $null } }
List 'firewall' { Get-NetFirewallProfile | ForEach-Object { @{ Name = [string]$_.Name; Enabled = ([string]$_.Enabled -eq 'True'); Inbound = [string]$_.DefaultInboundAction } } }
Part 'secure_boot' { try { [bool](Confirm-SecureBootUEFI) } catch [System.PlatformNotSupportedException] { $false } }
Part 'au' { $p = Get-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' -ErrorAction SilentlyContinue; $s = Get-CimInstance Win32_Service -Filter "Name='wuauserv'"; @{ NoAutoUpdate = $p.NoAutoUpdate; AUOptions = $p.AUOptions; StartMode = [string]$s.StartMode } }
Part 'inactivity' { (Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System' -ErrorAction SilentlyContinue).InactivityTimeoutSecs }
Part 'pending' { $s = New-Object -ComObject Microsoft.Update.Session; $q = $s.CreateUpdateSearcher(); $q.Online = $false; [int]$q.Search('IsInstalled=0 and IsHidden=0').Updates.Count }
List 'software' {
  if (-not (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall')) { throw 'the list of installed programs is missing' }
  $keys = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*', 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
  Get-ItemProperty $keys -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -and -not $_.SystemComponent -and -not $_.ParentKeyName } | ForEach-Object {
    @{ Name = [string]$_.DisplayName; Version = [string]$_.DisplayVersion; Publisher = [string]$_.Publisher; Msi = ($_.WindowsInstaller -eq 1) } }
}
ConvertTo-Json -InputObject $r -Depth 5 -Compress
`

type winInventory struct {
	CS *struct {
		Manufacturer, Model, User string
		Memory                    int64
		Cores                     int
	} `json:"cs"`
	Serial *string `json:"serial"`
	UUID   *string `json:"uuid"`
	OS     *struct {
		Caption, Version, Build string
		Boot                    int64
	} `json:"os"`
	CV *struct {
		DisplayVersion string
		UBR            int
	} `json:"cv"`
	CPU  *string `json:"cpu"`
	Disk *struct {
		Size, Free int64
	} `json:"disk"`
	Battery    *int                        `json:"battery"`
	LastUser   *string                     `json:"last_user"`
	BitLocker  *int                        `json:"bitlocker"`
	Firewall   winList[winFirewallProfile] `json:"firewall"`
	SecureBoot *bool                       `json:"secure_boot"`
	AU         *struct {
		NoAutoUpdate *int
		AUOptions    *int
		StartMode    string
	} `json:"au"`
	Inactivity *int                `json:"inactivity"`
	Pending    *int                `json:"pending"`
	Software   winList[winProgram] `json:"software"`
}

type winProgram struct {
	Name, Version, Publisher string
	Msi                      bool
}

// winList is a list as PowerShell may print it. Windows PowerShell 5.1 turns
// a list with one item into that item and an empty one into null unless the
// script forces an array, so all three shapes are read. known is false when
// the part is missing or null: it could not be collected.
type winList[T any] struct {
	known bool
	items []T
}

func (l *winList[T]) UnmarshalJSON(b []byte) error {
	*l = winList[T]{}
	switch t := strings.TrimSpace(string(b)); {
	case t == "null" || t == "":
		return nil
	case strings.HasPrefix(t, "["):
		if err := json.Unmarshal(b, &l.items); err != nil {
			return err
		}
	default:
		var one T
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		l.items = []T{one}
	}
	l.known = true
	return nil
}

func parseWinInventory(out string) (*winInventory, error) {
	// PowerShell may print warnings before the JSON; the document is the last line that starts with "{".
	doc := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if strings.HasPrefix(line, "{") {
			doc = line
		}
	}
	if doc == "" {
		return nil, fmt.Errorf("the inventory script printed no JSON")
	}
	var inv winInventory
	if err := json.Unmarshal([]byte(doc), &inv); err != nil {
		return nil, err
	}
	return &inv, nil
}

func (w *windowsOS) inventory(ctx context.Context) *winInventory {
	if w.inv != nil && time.Since(w.invAt) < 30*time.Second {
		return w.inv
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	out, err := w.h.Script(ctx, "powershell", winInventoryScript)
	if err != nil && out == "" {
		return &winInventory{}
	}
	inv, err := parseWinInventory(out)
	if err != nil {
		return &winInventory{}
	}
	w.inv, w.invAt = inv, time.Now()
	return inv
}

func (w *windowsOS) Identity(ctx context.Context) Identity {
	inv := w.inventory(ctx)
	var id Identity
	if inv.CS != nil {
		id.Manufacturer, id.Model = cleanDMI(inv.CS.Manufacturer), cleanDMI(inv.CS.Model)
	}
	if inv.Serial != nil {
		id.Serial = cleanDMI(*inv.Serial)
	}
	if inv.UUID != nil {
		id.HardwareUUID = strings.ToUpper(cleanDMI(*inv.UUID))
	}
	return id
}

func (w *windowsOS) Facts(ctx context.Context) core.Facts {
	return winFacts(w.inventory(ctx), time.Now())
}

// winFacts maps the inventory document into normalized facts. A part that is
// missing leaves its facts unset.
func winFacts(inv *winInventory, now time.Time) core.Facts {
	var f core.Facts
	f.Extra = map[string]any{}
	if inv.OS != nil {
		f.OSName = strings.TrimSpace(strings.TrimPrefix(inv.OS.Caption, "Microsoft "))
		f.OSVersion, f.OSBuild = inv.OS.Version, inv.OS.Build
		if inv.CV != nil && inv.CV.UBR > 0 {
			f.OSVersion += "." + strconv.Itoa(inv.CV.UBR)
			f.OSBuild += "." + strconv.Itoa(inv.CV.UBR)
		}
		f.Kernel = inv.OS.Version
		if inv.OS.Boot > 0 {
			f.UptimeSeconds = max(now.Unix()-inv.OS.Boot, 0)
		}
	}
	if inv.CV != nil && inv.CV.DisplayVersion != "" {
		f.Extra["display_version"] = inv.CV.DisplayVersion
	}
	if inv.CS != nil {
		f.MemoryBytes, f.CPUCores = inv.CS.Memory, inv.CS.Cores
		f.LastUser = inv.CS.User // the person at the console right now
	}
	if f.LastUser == "" && inv.LastUser != nil {
		f.LastUser = *inv.LastUser
	}
	f.LastUser = strings.TrimPrefix(f.LastUser, `.\`)
	if inv.CPU != nil {
		f.CPU = strings.Join(strings.Fields(*inv.CPU), " ")
	}
	if inv.Disk != nil {
		f.DiskTotalBytes, f.DiskFreeBytes = inv.Disk.Size, inv.Disk.Free
	}
	if inv.Battery != nil && *inv.Battery >= 0 && *inv.Battery <= 100 {
		f.BatteryPercent = inv.Battery
	}
	if inv.BitLocker != nil && *inv.BitLocker != 2 { // 2 means "unknown" (locked volume)
		f.DiskEncrypted = ptr(*inv.BitLocker == 1)
	}
	if len(inv.Firewall.items) > 0 {
		all := true
		for _, p := range inv.Firewall.items {
			all = all && p.Enabled
		}
		f.FirewallEnabled = ptr(all) // on only when every profile (domain, private, public) is on
	}
	f.SecureBoot = inv.SecureBoot
	if inv.AU != nil {
		off, _ := winAutoUpdatesOff(inv.AU.NoAutoUpdate, inv.AU.AUOptions, strings.EqualFold(inv.AU.StartMode, "Disabled"))
		f.AutoUpdates = ptr(!off)
	}
	if inv.Inactivity != nil && *inv.Inactivity > 0 {
		f.ScreenLock = ptr(true) // otherwise it depends on each user's screen saver, which the agent cannot see
	}
	f.UpdatesPending = inv.Pending
	if len(f.Extra) == 0 {
		f.Extra = nil
	}
	return f
}

// winAutoUpdatesOff is the one place that decides whether something stops
// Windows from installing updates by itself. The inventory and the policy
// both use it. Windows 10 and 11 install updates on their own unless a policy
// turns that off or only notifies, or the update service is disabled.
func winAutoUpdatesOff(noAutoUpdate, auOptions *int, serviceDisabled bool) (off bool, why string) {
	switch {
	case serviceDisabled:
		return true, "the Windows Update service is disabled"
	case noAutoUpdate != nil && *noAutoUpdate == 1:
		return true, "a Windows Update policy turns automatic updates off (NoAutoUpdate)"
	case auOptions != nil && *auOptions < 4:
		return true, "a Windows Update policy only notifies about updates instead of installing them (AUOptions)"
	}
	return false, ""
}

// Software lists the programs registered for the whole computer. A list that
// could not be collected is an error, never an empty list.
func (w *windowsOS) Software(ctx context.Context) ([]core.Software, error) {
	inv := w.inventory(ctx)
	if !inv.Software.known {
		return nil, errors.New("the list of installed programs could not be read")
	}
	return winSoftware(inv), nil
}

func winSoftware(inv *winInventory) []core.Software {
	out := make([]core.Software, 0, len(inv.Software.items))
	for _, s := range inv.Software.items {
		src := "exe"
		if s.Msi {
			src = "msi"
		}
		out = append(out, core.Software{Name: s.Name, Version: s.Version, Vendor: s.Publisher, Source: src})
	}
	return out
}

// ---- registry through reg.exe ----

var regValueLine = regexp.MustCompile(`(?m)^\s+(\S+)\s+REG_(\w+)\s+(.*)$`)

// parseRegDword reads the answer of `reg query KEY /v NAME` for a DWORD value.
func parseRegDword(out, name string) (int, bool) {
	for _, g := range regValueLine.FindAllStringSubmatch(out, -1) {
		if strings.EqualFold(g[1], name) && g[2] == "DWORD" {
			n, err := strconv.ParseInt(strings.TrimSpace(g[3]), 0, 64)
			return int(n), err == nil
		}
	}
	return 0, false
}

func (w *windowsOS) regGet(ctx context.Context, key, name string) (int, bool) {
	out, err := w.h.Run(ctx, "reg", "query", key, "/v", name)
	if err != nil {
		return 0, false
	}
	return parseRegDword(out, name)
}

// regSet writes a DWORD. What was there before is noted, and stored, first.
func (w *windowsOS) regSet(ctx context.Context, key, name string, value int, rb *rollback) error {
	was := "unset"
	if old, ok := w.regGet(ctx, key, name); ok {
		was = strconv.Itoa(old)
	}
	if err := rb.remember(name, was); err != nil {
		return err
	}
	if out, err := w.h.RunAll(ctx, "reg", "add", key, "/v", name, "/t", "REG_DWORD", "/d", strconv.Itoa(value), "/f"); err != nil {
		return fmt.Errorf("%s", lastLine(out, 200))
	}
	return nil
}

// regRestore puts a value back and forgets the note only after reading the
// registry again shows it is back.
func (w *windowsOS) regRestore(ctx context.Context, key, name string, rb *rollback) error {
	old, noted := rb.mem[name]
	if !noted {
		return nil
	}
	if old == "unset" {
		_, _ = w.h.RunAll(ctx, "reg", "delete", key, "/v", name, "/f")
		if _, still := w.regGet(ctx, key, name); still {
			return fmt.Errorf("could not remove the registry value %s", name)
		}
	} else {
		want, err := strconv.Atoi(old)
		if err != nil {
			rb.forget(name) // not a note the agent writes
			return nil
		}
		_, _ = w.h.RunAll(ctx, "reg", "add", key, "/v", name, "/t", "REG_DWORD", "/d", old, "/f")
		if cur, ok := w.regGet(ctx, key, name); !ok || cur != want {
			return fmt.Errorf("could not set the registry value %s back to %s", name, old)
		}
	}
	rb.forget(name)
	return nil
}

const (
	regAU     = `HKLM\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU`
	regSystem = `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`
	regWU     = `HKLM\SYSTEM\CurrentControlSet\Services\wuauserv`
)

// ---- policy ----

type winFirewallProfile struct {
	Name    string
	Enabled bool
	Inbound string
}

const winFirewallQuery = `$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
ConvertTo-Json -Compress -InputObject @(Get-NetFirewallProfile | ForEach-Object { @{ Name = [string]$_.Name; Enabled = ([string]$_.Enabled -eq 'True'); Inbound = [string]$_.DefaultInboundAction } })`

func (w *windowsOS) firewallProfiles(ctx context.Context) ([]winFirewallProfile, error) {
	out, err := w.h.Script(ctx, "powershell", winFirewallQuery)
	if err != nil {
		return nil, err
	}
	var list winList[winFirewallProfile]
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), "\ufeff"))), &list); err != nil || !list.known {
		return nil, fmt.Errorf("could not read the firewall profiles")
	}
	return list.items, nil
}

func winFirewallMeets(list []winFirewallProfile, block bool) (ok bool, problem string) {
	if len(list) == 0 {
		return false, "no firewall profiles were found"
	}
	var off, open []string
	for _, p := range list {
		if !p.Enabled {
			off = append(off, p.Name)
		} else if block && !strings.EqualFold(p.Inbound, "Block") && !strings.EqualFold(p.Inbound, "NotConfigured") {
			open = append(open, p.Name)
		}
	}
	sort.Strings(off)
	sort.Strings(open)
	switch {
	case len(off) > 0:
		return false, "Windows Defender Firewall is off for: " + strings.Join(off, ", ")
	case len(open) > 0:
		return false, "incoming connections are allowed by default for: " + strings.Join(open, ", ")
	}
	return true, ""
}

func (w *windowsOS) applyFirewall(ctx context.Context, fw *core.FirewallPolicy) (string, bool) {
	if !fw.Enabled {
		return "the policy does not ask for the firewall to be on", true
	}
	list, err := w.firewallProfiles(ctx)
	if err != nil {
		return "cannot read the state of Windows Defender Firewall: " + err.Error(), false
	}
	okText := "Windows Defender Firewall is on for every network profile"
	if fw.BlockIncoming {
		okText += " and blocks incoming connections that no rule allows"
	}
	if ok, _ := winFirewallMeets(list, fw.BlockIncoming); ok {
		return okText, true
	}
	if !w.h.Admin() {
		_, problem := winFirewallMeets(list, fw.BlockIncoming)
		return problem + "; the agent is not running as an administrator, so it cannot change it", false
	}
	cmd := "Set-NetFirewallProfile -All -Enabled True"
	if fw.BlockIncoming {
		cmd += " -DefaultInboundAction Block"
	}
	if _, err := w.h.Script(ctx, "powershell", "$ErrorActionPreference = 'Stop'\n"+cmd); err != nil {
		return "could not turn Windows Defender Firewall on: " + err.Error(), false
	}
	list, err = w.firewallProfiles(ctx)
	if err != nil {
		return "turned the firewall on but could not read it back: " + err.Error(), false
	}
	if ok, problem := winFirewallMeets(list, fw.BlockIncoming); !ok {
		return problem + ". A group policy or another security product may be in control of the firewall.", false
	}
	return okText + " (the agent turned it on)", true
}

// autoUpdatesOff reads what the decision needs straight from the registry.
func (w *windowsOS) autoUpdatesOff(ctx context.Context) (bool, string) {
	var noAuto, opt *int
	if v, ok := w.regGet(ctx, regAU, "NoAutoUpdate"); ok {
		noAuto = &v
	}
	if v, ok := w.regGet(ctx, regAU, "AUOptions"); ok {
		opt = &v
	}
	start, ok := w.regGet(ctx, regWU, "Start")
	return winAutoUpdatesOff(noAuto, opt, ok && start == 4)
}

func (w *windowsOS) applyOSUpdates(ctx context.Context, u *core.OSUpdatePolicy, rb *rollback) (string, bool) {
	if !u.AutoInstall {
		return "the policy does not ask for automatic updates", true
	}
	off, why := w.autoUpdatesOff(ctx)
	if !off {
		return "Windows installs updates automatically", true
	}
	if start, ok := w.regGet(ctx, regWU, "Start"); ok && start == 4 {
		return "the Windows Update service is disabled, so no updates are installed. The agent does not re-enable a service somebody disabled: run `sc config wuauserv start= demand` as an administrator.", false
	}
	if !w.h.Admin() {
		return why + "; the agent is not running as an administrator, so it cannot change it", false
	}
	if err := w.regSet(ctx, regAU, "NoAutoUpdate", 0, rb); err != nil {
		return "could not change the Windows Update policy: " + err.Error(), false
	}
	if err := w.regSet(ctx, regAU, "AUOptions", 4, rb); err != nil {
		return "could not change the Windows Update policy: " + err.Error(), false
	}
	if off, why := w.autoUpdatesOff(ctx); off {
		return "changed the Windows Update policy, but it did not hold: " + why + ". A group policy from a domain may be writing it back.", false
	}
	return "set the Windows Update policy to download and install updates automatically", true
}

func (w *windowsOS) applyScreenLock(ctx context.Context, s *core.ScreenLockPolicy, rb *rollback) (string, bool) {
	if s.MaxIdleMinutes <= 0 {
		return "the policy sets no idle time", true
	}
	want := s.MaxIdleMinutes * 60
	if cur, ok := w.regGet(ctx, regSystem, "InactivityTimeoutSecs"); ok && cur > 0 && cur <= want {
		return fmt.Sprintf("Windows locks the session after %d idle minutes", (cur+59)/60), true
	}
	if !w.h.Admin() {
		return "the machine inactivity limit is not set; the agent is not running as an administrator, so it cannot set it", false
	}
	if err := w.regSet(ctx, regSystem, "InactivityTimeoutSecs", want, rb); err != nil {
		return "could not set the machine inactivity limit: " + err.Error(), false
	}
	if cur, ok := w.regGet(ctx, regSystem, "InactivityTimeoutSecs"); !ok || cur != want {
		return "set the machine inactivity limit, but reading it back shows it did not hold", false
	}
	return fmt.Sprintf("set Windows to lock the session after %d idle minutes (takes effect after the next restart)", s.MaxIdleMinutes), true
}

func (w *windowsOS) applyDiskEncryption(ctx context.Context, d *core.DiskEncryptionPolicy) (string, bool) {
	if !d.Required {
		return "the policy does not require disk encryption", true
	}
	out, err := w.h.Script(ctx, "powershell", `$v = Get-CimInstance -Namespace 'root/CIMV2/Security/MicrosoftVolumeEncryption' -ClassName Win32_EncryptableVolume -Filter "DriveLetter='$env:SystemDrive'"
if ($v) { [int]$v.ProtectionStatus } else { 'none' }`)
	switch strings.TrimSpace(out) {
	case "1":
		return "BitLocker protects the system drive", true
	case "0":
		return "BitLocker is off for the system drive. The agent does not turn it on: enable BitLocker or device encryption in Windows settings, or let Windows management do it and keep the recovery key.", false
	case "none":
		return "the system drive cannot be encrypted with BitLocker on this computer", false
	}
	if err != nil {
		return "cannot read the BitLocker status: " + err.Error(), false
	}
	return "the BitLocker status of the system drive is unknown (the volume may be locked)", false
}

// parseSecedit reads the [System Access] values of `secedit /export`.
func parseSecedit(text string) map[string]int {
	m := map[string]int{}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				m[strings.TrimSpace(k)] = n
			}
		}
	}
	return m
}

// decodeUTF16 turns the UTF-16 files Windows tools write into a string.
func decodeUTF16(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		return string(utf16.Decode(u))
	}
	return string(b)
}

const winSeceditScript = `$f = Join-Path $env:TEMP ('forest-secpol-' + [guid]::NewGuid().ToString() + '.inf')
secedit /export /cfg $f /areas SECURITYPOLICY /quiet | Out-Null
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
Get-Content $f | Where-Object { $_ -match '^(MinimumPasswordLength|PasswordComplexity|MaximumPasswordAge|PasswordHistorySize|LockoutBadCount)\s*=' }
Remove-Item $f -Force -ErrorAction SilentlyContinue`

func (w *windowsOS) applyPasscode(ctx context.Context, p *core.PasscodePolicy) (string, bool) {
	out, err := w.h.Script(ctx, "powershell", winSeceditScript)
	if err != nil {
		return "cannot read the local password policy (the agent must run as an administrator): " + err.Error(), false
	}
	return winPasscodeMeets(parseSecedit(out), p)
}

// winPasscodeMeets compares the local security policy with the policy asked for.
func winPasscodeMeets(pol map[string]int, p *core.PasscodePolicy) (string, bool) {
	if _, ok := pol["MinimumPasswordLength"]; !ok {
		return "the local password policy could not be read", false
	}
	var problems []string
	minLen := p.MinLength
	if p.Required && minLen < 1 {
		minLen = 1
	}
	if minLen > 0 && pol["MinimumPasswordLength"] < minLen {
		if pol["MinimumPasswordLength"] == 0 {
			problems = append(problems, fmt.Sprintf("accounts may have an empty password (minimum length is 0; the policy asks for %d)", minLen))
		} else {
			problems = append(problems, fmt.Sprintf("the minimum password length is %d; the policy asks for %d", pol["MinimumPasswordLength"], minLen))
		}
	}
	if (p.RequireComplex || p.RequireAlphanumeric) && pol["PasswordComplexity"] != 1 {
		problems = append(problems, "password complexity requirements are off")
	}
	if age := pol["MaximumPasswordAge"]; p.MaxAgeDays > 0 && (age <= 0 || age > p.MaxAgeDays) {
		problems = append(problems, fmt.Sprintf("passwords must expire after at most %d days", p.MaxAgeDays))
	}
	if p.History > 0 && pol["PasswordHistorySize"] < p.History {
		problems = append(problems, fmt.Sprintf("the password history is %d; the policy asks for %d", pol["PasswordHistorySize"], p.History))
	}
	if n := pol["LockoutBadCount"]; p.MaxFailedAttempts > 0 && (n == 0 || n > p.MaxFailedAttempts) {
		problems = append(problems, fmt.Sprintf("accounts must lock after at most %d failed attempts", p.MaxFailedAttempts))
	}
	const hint = " The agent checks the local password policy but does not change it; set it with `net accounts` or Windows management. Microsoft accounts follow Microsoft's own rules."
	if len(problems) > 0 {
		return strings.Join(problems, "; ") + "." + hint, false
	}
	return "the local password policy meets the rules", true
}

func (w *windowsOS) Apply(ctx context.Context, key string, spec *core.PolicySpec, rb *rollback) (string, bool) {
	switch key {
	case setFirewall:
		return w.applyFirewall(ctx, spec.Firewall)
	case setOSUpdates:
		return w.applyOSUpdates(ctx, spec.OSUpdates, rb)
	case setScreenLock:
		return w.applyScreenLock(ctx, spec.ScreenLock, rb)
	case setDiskEncryption:
		return w.applyDiskEncryption(ctx, spec.DiskEncryption)
	case setPasscode:
		return w.applyPasscode(ctx, spec.Passcode)
	}
	return "the agent does not handle this setting on Windows", false
}

// Revert restores the registry values the agent changed. The firewall stays on.
func (w *windowsOS) Revert(ctx context.Context, key string, rb *rollback) error {
	switch key {
	case setOSUpdates:
		return errors.Join(w.regRestore(ctx, regAU, "NoAutoUpdate", rb), w.regRestore(ctx, regAU, "AUOptions", rb))
	case setScreenLock:
		return w.regRestore(ctx, regSystem, "InactivityTimeoutSecs", rb)
	}
	rb.forget(keysOf(rb.mem)...)
	return nil
}

// ---- commands ----

func (w *windowsOS) Power(ctx context.Context, restart bool) (string, error) {
	flag, word := "/s", "shut down"
	if restart {
		flag, word = "/r", "restart"
	}
	if out, err := w.h.RunAll(ctx, "shutdown", flag, "/t", "60", "/c", "Requested by your administrator through Forest"); err != nil {
		return "", fmt.Errorf("Windows refused to %s: %s", word, lastLine(out, 200))
	}
	return "the computer will " + word + " in one minute", nil
}

func (w *windowsOS) Lock(ctx context.Context) (string, error) {
	done, total, err := lockSessions()
	switch {
	case total == 0 && err != nil:
		return "", err
	case total == 0:
		return "nobody is signed in, so there is nothing to lock", nil
	case done < total:
		return "", fmt.Errorf("locked %d of %d signed-in sessions; the rest are still open: %v", done, total, err)
	}
	return fmt.Sprintf("disconnected %d signed-in session(s); Windows shows the lock screen and asks for the password", done), nil
}

func (w *windowsOS) Message(ctx context.Context, text string) (string, error) {
	done, total, err := messageSessions("Message from your administrator", text)
	switch {
	case total == 0 && err != nil:
		return "", err
	case total == 0:
		return "", fmt.Errorf("nobody is signed in to show the message to")
	case done < total:
		return "", fmt.Errorf("shown in %d of %d signed-in sessions; not in the rest: %v", done, total, err)
	}
	return fmt.Sprintf("shown as a message box in %d signed-in session(s)", done), nil
}

// winRemoveScript is the PowerShell a helper runs to delete the program file
// once the program itself has ended. It keeps trying for half a minute.
func winRemoveScript(path string) string {
	return "$p = '" + strings.ReplaceAll(path, "'", "''") + "'\n" +
		"for ($i = 0; $i -lt 30; $i++) {\n" +
		"  Start-Sleep -Seconds 1\n" +
		"  try { Remove-Item -LiteralPath $p -Force -ErrorAction Stop; break } catch { if (-not (Test-Path -LiteralPath $p)) { break } }\n" +
		"}\n"
}

// psEncoded turns a script into the value of PowerShell's -EncodedCommand:
// base64 of UTF-16LE. Nothing in it needs quoting on a command line.
func psEncoded(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}
