package core

import "encoding/json"

// PolicySpec is the platform-neutral policy language. Every section is
// optional; an absent section means "leave the device alone". Channels compile
// the sections they can enforce and report the rest as unsupported, so the
// console can show honestly what applies where.
//
// When you add a setting here, also add it to PolicySettings, UsedSettings
// and Only below (TestPolicySettingsStayInSync checks all three) so that
// channels can declare support for it.
type PolicySpec struct {
	Passcode       *PasscodePolicy       `json:"passcode,omitempty"`
	DiskEncryption *DiskEncryptionPolicy `json:"disk_encryption,omitempty"`
	Firewall       *FirewallPolicy       `json:"firewall,omitempty"`
	ScreenLock     *ScreenLockPolicy     `json:"screen_lock,omitempty"`
	OSUpdates      *OSUpdatePolicy       `json:"os_updates,omitempty"`
	Restrictions   *Restrictions         `json:"restrictions,omitempty"`
	WiFi           []WiFiNetwork         `json:"wifi,omitempty"`
	Apps           *AppPolicy            `json:"apps,omitempty"`
	Kiosk          *KioskPolicy          `json:"kiosk,omitempty"`
	Scripts        []PolicyScript        `json:"scripts,omitempty"`
	Custom         *CustomPolicy         `json:"custom,omitempty"`
}

type PasscodePolicy struct {
	Required            bool `json:"required"`
	MinLength           int  `json:"min_length,omitempty"`
	RequireAlphanumeric bool `json:"require_alphanumeric,omitempty"`
	RequireComplex      bool `json:"require_complex,omitempty" jsonschema:"at least one symbol"`
	MaxAgeDays          int  `json:"max_age_days,omitempty" jsonschema:"0 means never expires"`
	MaxFailedAttempts   int  `json:"max_failed_attempts,omitempty" jsonschema:"device is wiped or locked out after this many; 0 means platform default"`
	History             int  `json:"history,omitempty" jsonschema:"number of previous passcodes that cannot be reused"`
}

type DiskEncryptionPolicy struct {
	Required bool `json:"required"`
	// EscrowKey is not supported: no channel stores a recovery key. The field
	// stays so that requests and stored policies that carry it still decode;
	// KeepSecrets clears it before a policy is stored.
	EscrowKey bool `json:"escrow_key,omitempty" jsonschema:"not supported: Forest does not keep recovery keys on any platform. Accepted so that older requests keep working, but ignored and cleared when the policy is saved"`
}

type FirewallPolicy struct {
	Enabled       bool `json:"enabled"`
	BlockIncoming bool `json:"block_incoming,omitempty" jsonschema:"block all incoming connections except essentials"`
	StealthMode   bool `json:"stealth_mode,omitempty"`
}

type ScreenLockPolicy struct {
	MaxIdleMinutes int `json:"max_idle_minutes" jsonschema:"lock the screen after this many idle minutes"`
	// GraceSeconds is how long after locking the passcode is not yet asked for.
	GraceSeconds int `json:"grace_seconds,omitempty"`
}

type OSUpdatePolicy struct {
	AutoInstall bool `json:"auto_install" jsonschema:"download and install OS updates automatically"`
	// MinVersion maps a platform to the lowest OS version that counts as compliant.
	MinVersion map[Platform]string `json:"min_version,omitempty"`
	// DeadlineDays forces installation this many days after an update is published, where the platform supports it.
	DeadlineDays int `json:"deadline_days,omitempty"`
	// DeferDays delays offering new updates, where the platform supports it.
	DeferDays int `json:"defer_days,omitempty"`
}

// Restrictions turn device features off. A nil field leaves the feature alone;
// false disables it; true explicitly allows it.
type Restrictions struct {
	Camera           *bool `json:"camera,omitempty"`
	Screenshots      *bool `json:"screenshots,omitempty"`
	AppStore         *bool `json:"app_store,omitempty" jsonschema:"installing apps from the public app store"`
	UnknownSources   *bool `json:"unknown_sources,omitempty" jsonschema:"sideloading apps from outside the store"`
	USBStorage       *bool `json:"usb_storage,omitempty"`
	Bluetooth        *bool `json:"bluetooth,omitempty"`
	AirDrop          *bool `json:"airdrop,omitempty"`
	CloudBackup      *bool `json:"cloud_backup,omitempty"`
	FactoryReset     *bool `json:"factory_reset,omitempty"`
	AddAccounts      *bool `json:"add_accounts,omitempty"`
	DeveloperOptions *bool `json:"developer_options,omitempty"`
	Tethering        *bool `json:"tethering,omitempty"`
	VoiceAssistant   *bool `json:"voice_assistant,omitempty"`
	RemoveManagement *bool `json:"remove_management,omitempty" jsonschema:"whether the user may remove management; only enforceable on supervised or company-owned devices"`
}

type WiFiNetwork struct {
	SSID     string `json:"ssid"`
	Security string `json:"security" jsonschema:"none, wpa2, wpa3 or wpa2_enterprise"`
	Password string `json:"password,omitempty" jsonschema:"write-only: never returned. Leave empty when updating to keep the stored password"`
	// PasswordSet is output only: true when a password is stored.
	PasswordSet bool `json:"password_set,omitempty" jsonschema:"read-only: a password is stored for this network"`
	Hidden      bool `json:"hidden,omitempty"`
	AutoJoin    bool `json:"auto_join,omitempty"`
}

// AppRef names an app in whatever way its platform needs.
type AppRef struct {
	Platform Platform `json:"platform"`
	// ID is the bundle identifier (Apple), package name (Android), winget/MSI id (Windows) or package name (Linux).
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// URL optionally points at an installer (pkg, msi, apk, deb, rpm) the device downloads.
	URL string `json:"url,omitempty"`
	// AppID names an app in Forest's app library. Forest fills in platform,
	// id and name from it, installs it and keeps it on the newest version.
	AppID string `json:"app_id,omitempty" jsonschema:"an app from the Forest app library (apps.list); Forest installs it and pushes each new version"`
	// VersionID pins a library app to one version instead of the newest.
	VersionID string `json:"version_id,omitempty" jsonschema:"pin a library app to this version (from apps.get) instead of following the newest upload"`
}

type AppPolicy struct {
	Required []AppRef `json:"required,omitempty" jsonschema:"apps that are installed and kept installed"`
	Blocked  []AppRef `json:"blocked,omitempty" jsonschema:"apps that must not be present or runnable"`
}

// KioskPolicy locks a mobile device to a set of apps.
type KioskPolicy struct {
	Enabled bool     `json:"enabled"`
	Apps    []AppRef `json:"apps" jsonschema:"one app for single-app mode, several for a locked-down launcher"`
}

// PolicyScript runs a script on agent-managed computers whenever its content changes, or on an interval.
type PolicyScript struct {
	Name            string     `json:"name"`
	Platforms       []Platform `json:"platforms,omitempty"`
	Interpreter     string     `json:"interpreter,omitempty"`
	Run             string     `json:"run"`
	IntervalMinutes int        `json:"interval_minutes,omitempty" jsonschema:"0 runs once per change"`
	// Hidden is output only: the script text exists but the caller's role may not read it.
	Hidden bool `json:"hidden,omitempty" jsonschema:"read-only: only administrators can read the script text"`
}

// CustomPolicy is the escape hatch: native payloads passed through untouched.
type CustomPolicy struct {
	AppleMobileconfig []string          `json:"apple_mobileconfig,omitempty" jsonschema:"complete .mobileconfig documents (XML)"`
	AppleDeclarations []json.RawMessage `json:"apple_declarations,omitempty" jsonschema:"declarative device management declarations (JSON)"`
	WindowsCSP        []WindowsCSP      `json:"windows_csp,omitempty"`
	AndroidPolicy     json.RawMessage   `json:"android_policy,omitempty" jsonschema:"Android Management API policy JSON merged over the generated one"`
	// Redacted is output only: custom payloads exist but the caller's role may not read them.
	Redacted bool `json:"redacted,omitempty" jsonschema:"read-only: payloads exist but only administrators can read them"`
}

type WindowsCSP struct {
	LocURI string `json:"loc_uri" jsonschema:"OMA-URI, e.g. ./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera"`
	Format string `json:"format,omitempty" jsonschema:"int, chr, bool, b64 or xml; default chr"`
	Data   string `json:"data"`
}

// PolicySettings lists every setting key channels can declare support for.
// Keys are the top-level JSON names of PolicySpec, with restrictions and
// custom payloads broken out individually.
var PolicySettings = []string{
	"passcode", "disk_encryption", "firewall", "screen_lock", "os_updates", "wifi", "apps", "kiosk", "scripts",
	"restrictions.camera", "restrictions.screenshots", "restrictions.app_store", "restrictions.unknown_sources",
	"restrictions.usb_storage", "restrictions.bluetooth", "restrictions.airdrop", "restrictions.cloud_backup",
	"restrictions.factory_reset", "restrictions.add_accounts", "restrictions.developer_options",
	"restrictions.tethering", "restrictions.voice_assistant", "restrictions.remove_management",
	"custom.apple_mobileconfig", "custom.apple_declarations", "custom.windows_csp", "custom.android_policy",
}

// Only returns a copy of the spec holding just the named settings (keys from
// PolicySettings). Channels are handed specs cut down this way, so a device
// never receives sections its channel does not enforce: no Wi-Fi passwords for
// a channel that cannot join networks, no other platform's custom payloads.
func (s PolicySpec) Only(settings []string) PolicySpec {
	var out PolicySpec
	var r Restrictions
	var c CustomPolicy
	hasR, hasC := false, false
	for _, k := range settings {
		switch k {
		case "passcode":
			out.Passcode = s.Passcode
		case "disk_encryption":
			out.DiskEncryption = s.DiskEncryption
		case "firewall":
			out.Firewall = s.Firewall
		case "screen_lock":
			out.ScreenLock = s.ScreenLock
		case "os_updates":
			out.OSUpdates = s.OSUpdates
		case "wifi":
			out.WiFi = s.WiFi
		case "apps":
			out.Apps = s.Apps
		case "kiosk":
			out.Kiosk = s.Kiosk
		case "scripts":
			out.Scripts = s.Scripts
		}
		if s.Restrictions != nil {
			hasR = true
			switch k {
			case "restrictions.camera":
				r.Camera = s.Restrictions.Camera
			case "restrictions.screenshots":
				r.Screenshots = s.Restrictions.Screenshots
			case "restrictions.app_store":
				r.AppStore = s.Restrictions.AppStore
			case "restrictions.unknown_sources":
				r.UnknownSources = s.Restrictions.UnknownSources
			case "restrictions.usb_storage":
				r.USBStorage = s.Restrictions.USBStorage
			case "restrictions.bluetooth":
				r.Bluetooth = s.Restrictions.Bluetooth
			case "restrictions.airdrop":
				r.AirDrop = s.Restrictions.AirDrop
			case "restrictions.cloud_backup":
				r.CloudBackup = s.Restrictions.CloudBackup
			case "restrictions.factory_reset":
				r.FactoryReset = s.Restrictions.FactoryReset
			case "restrictions.add_accounts":
				r.AddAccounts = s.Restrictions.AddAccounts
			case "restrictions.developer_options":
				r.DeveloperOptions = s.Restrictions.DeveloperOptions
			case "restrictions.tethering":
				r.Tethering = s.Restrictions.Tethering
			case "restrictions.voice_assistant":
				r.VoiceAssistant = s.Restrictions.VoiceAssistant
			case "restrictions.remove_management":
				r.RemoveManagement = s.Restrictions.RemoveManagement
			}
		}
		if s.Custom != nil {
			hasC = true
			switch k {
			case "custom.apple_mobileconfig":
				c.AppleMobileconfig = s.Custom.AppleMobileconfig
			case "custom.apple_declarations":
				c.AppleDeclarations = s.Custom.AppleDeclarations
			case "custom.windows_csp":
				c.WindowsCSP = s.Custom.WindowsCSP
			case "custom.android_policy":
				c.AndroidPolicy = s.Custom.AndroidPolicy
			}
		}
	}
	if hasR && r != (Restrictions{}) {
		out.Restrictions = &r
	}
	if hasC && (len(c.AppleMobileconfig) > 0 || len(c.AppleDeclarations) > 0 || len(c.WindowsCSP) > 0 || len(c.AndroidPolicy) > 0) {
		out.Custom = &c
	}
	return out
}

// ForReading returns a copy of the spec that is safe to return from the API:
// Wi-Fi passwords are never sent back (PasswordSet says one is stored), and
// custom native payloads and script text, which often embed credentials, are
// withheld unless the caller is an administrator.
func (s PolicySpec) ForReading(admin bool) PolicySpec {
	if len(s.WiFi) > 0 {
		nets := make([]WiFiNetwork, len(s.WiFi))
		for i, n := range s.WiFi {
			n.PasswordSet, n.Password = n.Password != "", ""
			nets[i] = n
		}
		s.WiFi = nets
	}
	if s.Custom != nil && !admin {
		s.Custom = &CustomPolicy{Redacted: true}
	}
	if len(s.Scripts) > 0 && !admin {
		scripts := make([]PolicyScript, len(s.Scripts))
		for i, x := range s.Scripts {
			x.Run, x.Hidden = "", true
			scripts[i] = x
		}
		s.Scripts = scripts
	}
	return s
}

// KeepSecrets prepares a spec received from the API for storing: a Wi-Fi
// network sent without a password keeps the password stored for the same SSID
// in old, and output-only fields are cleared. So is the recovery key request,
// which no channel can honor: a saved policy must not claim it.
func (s *PolicySpec) KeepSecrets(old *PolicySpec) {
	if s.DiskEncryption != nil {
		s.DiskEncryption.EscrowKey = false
	}
	for i := range s.WiFi {
		n := &s.WiFi[i]
		if n.Password == "" && old != nil {
			for _, o := range old.WiFi {
				if o.SSID == n.SSID {
					n.Password = o.Password
				}
			}
		}
		n.PasswordSet = false
	}
	if s.Custom != nil {
		s.Custom.Redacted = false
	}
	for i := range s.Scripts {
		s.Scripts[i].Hidden = false
	}
}

// UsedSettings returns the setting keys a spec actually sets.
func (s *PolicySpec) UsedSettings() []string {
	var out []string
	add := func(ok bool, k string) {
		if ok {
			out = append(out, k)
		}
	}
	add(s.Passcode != nil, "passcode")
	add(s.DiskEncryption != nil, "disk_encryption")
	add(s.Firewall != nil, "firewall")
	add(s.ScreenLock != nil, "screen_lock")
	add(s.OSUpdates != nil, "os_updates")
	add(len(s.WiFi) > 0, "wifi")
	add(s.Apps != nil, "apps")
	add(s.Kiosk != nil, "kiosk")
	add(len(s.Scripts) > 0, "scripts")
	if r := s.Restrictions; r != nil {
		add(r.Camera != nil, "restrictions.camera")
		add(r.Screenshots != nil, "restrictions.screenshots")
		add(r.AppStore != nil, "restrictions.app_store")
		add(r.UnknownSources != nil, "restrictions.unknown_sources")
		add(r.USBStorage != nil, "restrictions.usb_storage")
		add(r.Bluetooth != nil, "restrictions.bluetooth")
		add(r.AirDrop != nil, "restrictions.airdrop")
		add(r.CloudBackup != nil, "restrictions.cloud_backup")
		add(r.FactoryReset != nil, "restrictions.factory_reset")
		add(r.AddAccounts != nil, "restrictions.add_accounts")
		add(r.DeveloperOptions != nil, "restrictions.developer_options")
		add(r.Tethering != nil, "restrictions.tethering")
		add(r.VoiceAssistant != nil, "restrictions.voice_assistant")
		add(r.RemoveManagement != nil, "restrictions.remove_management")
	}
	if c := s.Custom; c != nil {
		add(len(c.AppleMobileconfig) > 0, "custom.apple_mobileconfig")
		add(len(c.AppleDeclarations) > 0, "custom.apple_declarations")
		add(len(c.WindowsCSP) > 0, "custom.windows_csp")
		add(len(c.AndroidPolicy) > 0, "custom.android_policy")
	}
	return out
}
