// Package core holds Forest's platform-neutral domain types. Nothing in here
// knows about HTTP, SQL or any device protocol.
package core

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"
)

// Time is a timestamp stored as unix milliseconds and rendered as RFC 3339.
// The zero value is stored as NULL and rendered as JSON null.
type Time struct{ time.Time }

func Now() Time                           { return Time{time.Now().UTC().Truncate(time.Millisecond)} }
func At(t time.Time) Time                 { return Time{t.UTC().Truncate(time.Millisecond)} }
func (t Time) After(d time.Duration) Time { return At(t.Time.Add(d)) }

func (t Time) Value() (driver.Value, error) {
	if t.IsZero() {
		return nil, nil
	}
	return t.UnixMilli(), nil
}

func (t *Time) Scan(v any) error {
	switch x := v.(type) {
	case nil:
		t.Time = time.Time{}
	case int64:
		t.Time = time.UnixMilli(x).UTC()
	default:
		return fmt.Errorf("core.Time: cannot scan %T", v)
	}
	return nil
}

func (t Time) MarshalJSON() ([]byte, error) {
	if t.IsZero() {
		return []byte("null"), nil
	}
	return json.Marshal(t.Time.Format(time.RFC3339))
}

func (t *Time) UnmarshalJSON(b []byte) error {
	if string(b) == "null" || string(b) == `""` {
		t.Time = time.Time{}
		return nil
	}
	return t.Time.UnmarshalJSON(b)
}

// Platform is the operating system family of a device.
type Platform string

const (
	MacOS   Platform = "macos"
	IOS     Platform = "ios"
	IPadOS  Platform = "ipados"
	TVOS    Platform = "tvos"
	Android Platform = "android"
	Windows Platform = "windows"
	Linux   Platform = "linux"
)

var Platforms = []Platform{MacOS, IOS, IPadOS, TVOS, Android, Windows, Linux}

func (p Platform) Valid() bool {
	for _, x := range Platforms {
		if x == p {
			return true
		}
	}
	return false
}

// Device status.
const (
	DevicePending    = "pending"    // enrolled, waiting for approval (if approval is on)
	DeviceEnrolled   = "enrolled"   // managed
	DeviceUnenrolled = "unenrolled" // management removed, record kept
)

// Device is one managed machine, whatever protocol manages it.
type Device struct {
	ID           string          `json:"id"`
	Platform     Platform        `json:"platform"`
	Name         string          `json:"name"`
	Serial       string          `json:"serial,omitempty"`
	HardwareUUID string          `json:"hardware_uuid,omitempty"`
	Model        string          `json:"model,omitempty"`
	Manufacturer string          `json:"manufacturer,omitempty"`
	OSVersion    string          `json:"os_version,omitempty"`
	Status       string          `json:"status" jsonschema:"pending, enrolled or unenrolled"`
	PersonID     string          `json:"person_id,omitempty" jsonschema:"the person this device is assigned to; see people_list"`
	Person       *PersonRef      `json:"person,omitempty" jsonschema:"read-only: name and email of the assigned person"`
	TeamID       string          `json:"team_id,omitempty" jsonschema:"a team the device belongs to directly, for shared devices nobody owns"`
	Team         *TeamRef        `json:"team,omitempty" jsonschema:"read-only: name of the team in team_id"`
	TeamIDs      []string        `json:"team_ids" jsonschema:"read-only: every team the device belongs to: team_id plus the teams of the assigned person"`
	AssignedUser string          `json:"assigned_user,omitempty" jsonschema:"older free-text owner label. Assign a person with person_id instead; doing so clears this label. people_unmatched_labels lists the labels still in use"`
	Notes        string          `json:"notes,omitempty"`
	Facts        Facts           `json:"facts"`
	Channels     []DeviceChannel `json:"channels" jsonschema:"the management channels this device is connected through"`
	Compliant    *bool           `json:"compliant" jsonschema:"null while unknown; false if any assigned policy failed"`
	EnrolledAt   Time            `json:"enrolled_at"`
	LastSeenAt   Time            `json:"last_seen_at"`
	CreatedAt    Time            `json:"created_at"`
	UpdatedAt    Time            `json:"updated_at"`
}

// Online reports whether the device was seen recently enough to be called online.
func (d *Device) Online() bool {
	return !d.LastSeenAt.IsZero() && time.Since(d.LastSeenAt.Time) < 15*time.Minute
}

// DeviceChannel links a device to one management channel (agent, apple, ...).
type DeviceChannel struct {
	DeviceID   string          `json:"-"`
	Channel    string          `json:"channel"`
	ExternalID string          `json:"external_id" jsonschema:"the device's identifier inside that channel, e.g. an Apple UDID"`
	State      json.RawMessage `json:"-"` // channel-private, never exposed
	EnrolledAt Time            `json:"enrolled_at"`
	LastSeenAt Time            `json:"last_seen_at"`
}

// Facts is the normalized inventory every channel maps its data into. Pointer
// fields are tri-state: nil means "this channel cannot tell".
type Facts struct {
	Hostname        string   `json:"hostname,omitempty"`
	OSName          string   `json:"os_name,omitempty" jsonschema:"marketing name, e.g. macOS, Ubuntu, Windows 11 Pro"`
	OSVersion       string   `json:"os_version,omitempty"`
	OSBuild         string   `json:"os_build,omitempty"`
	Kernel          string   `json:"kernel,omitempty"`
	Arch            string   `json:"arch,omitempty"`
	CPU             string   `json:"cpu,omitempty"`
	CPUCores        int      `json:"cpu_cores,omitempty"`
	MemoryBytes     int64    `json:"memory_bytes,omitempty"`
	DiskTotalBytes  int64    `json:"disk_total_bytes,omitempty"`
	DiskFreeBytes   int64    `json:"disk_free_bytes,omitempty"`
	BatteryPercent  *int     `json:"battery_percent,omitempty"`
	DiskEncrypted   *bool    `json:"disk_encrypted,omitempty" jsonschema:"FileVault, BitLocker, LUKS or device encryption"`
	FirewallEnabled *bool    `json:"firewall_enabled,omitempty"`
	PasscodeSet     *bool    `json:"passcode_set,omitempty"`
	ScreenLock      *bool    `json:"screen_lock,omitempty" jsonschema:"screen locks automatically when idle"`
	Supervised      *bool    `json:"supervised,omitempty" jsonschema:"Apple supervised or Android device-owner (fully managed)"`
	SecureBoot      *bool    `json:"secure_boot,omitempty"`
	AutoUpdates     *bool    `json:"auto_updates,omitempty"`
	UpdatesPending  *int     `json:"updates_pending,omitempty"`
	Rooted          *bool    `json:"rooted,omitempty" jsonschema:"jailbroken, rooted or integrity check failed"`
	LastUser        string   `json:"last_user,omitempty"`
	UptimeSeconds   int64    `json:"uptime_seconds,omitempty"`
	IPAddresses     []string `json:"ip_addresses,omitempty"`
	MACAddresses    []string `json:"mac_addresses,omitempty"`
	PublicIP        string   `json:"public_ip,omitempty"`
	IMEI            string   `json:"imei,omitempty"`
	PhoneNumber     string   `json:"phone_number,omitempty"`
	AgentVersion    string   `json:"agent_version,omitempty"`
	// Extra holds channel-specific facts that have no normalized field.
	Extra map[string]any `json:"extra,omitempty"`
}

// Software is one installed application or package on a device.
type Software struct {
	Name     string `json:"name"`
	Version  string `json:"version,omitempty"`
	Source   string `json:"source,omitempty" jsonschema:"where it came from: app, pkg, deb, rpm, snap, flatpak, brew, msi, store, apk ..."`
	BundleID string `json:"bundle_id,omitempty"`
	Vendor   string `json:"vendor,omitempty"`
}

// Group collects devices. Static groups have explicit members; dynamic groups
// are recomputed from a rule whenever devices change.
type Group struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Dynamic     bool       `json:"dynamic"`
	Rule        *GroupRule `json:"rule,omitempty"`
	Builtin     bool       `json:"builtin" jsonschema:"true for the All devices group, which cannot be deleted"`
	DeviceCount int        `json:"device_count"`
	CreatedAt   Time       `json:"created_at"`
}

// AllDevicesGroupID is the built-in group every device belongs to.
const AllDevicesGroupID = "all"

// GroupRule selects devices for a dynamic group. All set fields must match.
type GroupRule struct {
	Platforms            []Platform `json:"platforms,omitempty" jsonschema:"match any of these platforms"`
	NameContains         string     `json:"name_contains,omitempty"`
	ModelContains        string     `json:"model_contains,omitempty"`
	OSVersionMin         string     `json:"os_version_min,omitempty" jsonschema:"dotted version, inclusive"`
	OSVersionMax         string     `json:"os_version_max,omitempty" jsonschema:"dotted version, inclusive"`
	Supervised           *bool      `json:"supervised,omitempty"`
	AssignedUserContains string     `json:"assigned_user_contains,omitempty" jsonschema:"text in the assigned person's name or email, or in the older owner label"`
	PersonIDs            []string   `json:"person_ids,omitempty" jsonschema:"match devices assigned to any of these people"`
	TeamIDs              []string   `json:"team_ids,omitempty" jsonschema:"match devices that belong to any of these teams, directly or through their person"`
}

// Person is someone devices are assigned to. People are not console users:
// they do not sign in, they own devices.
type Person struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Email       string   `json:"email,omitempty" jsonschema:"unique when set; stored in lowercase"`
	ExternalID  string   `json:"external_id,omitempty" jsonschema:"the person's id in another directory, unique when set"`
	TeamIDs     []string `json:"team_ids" jsonschema:"teams this person is on"`
	DeviceCount int      `json:"device_count"`
	CreatedAt   Time     `json:"created_at"`
	UpdatedAt   Time     `json:"updated_at"`
}

// PersonRef is the part of a person shown alongside a device.
type PersonRef struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
}

// TeamRef is the part of a team shown alongside a device.
type TeamRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Team is a set of people. A device belongs to the teams of its person, and
// can also belong to one team directly.
type Team struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	PersonCount int    `json:"person_count"`
	DeviceCount int    `json:"device_count" jsonschema:"devices assigned to the team directly or to its people"`
	CreatedAt   Time   `json:"created_at"`
}

// Policy is a named, versioned set of settings assigned to groups. One policy
// is written once and compiled by each channel into that platform's native form.
type Policy struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Enabled     bool       `json:"enabled"`
	Priority    int        `json:"priority" jsonschema:"when policies overlap, the higher priority wins"`
	Version     int        `json:"version" jsonschema:"bumped on every change to spec"`
	Spec        PolicySpec `json:"spec"`
	GroupIDs    []string   `json:"group_ids" jsonschema:"groups this policy is assigned to"`
	CreatedAt   Time       `json:"created_at"`
	UpdatedAt   Time       `json:"updated_at"`
}

// Policy status of one policy on one device through one channel.
const (
	PolicyPending     = "pending"
	PolicyApplied     = "applied"
	PolicyFailed      = "failed"
	PolicyUnsupported = "unsupported" // nothing in the policy applies to this device
)

type PolicyStatus struct {
	DeviceID  string `json:"device_id"`
	PolicyID  string `json:"policy_id"`
	Channel   string `json:"channel"`
	Version   int    `json:"version"`
	Status    string `json:"status" jsonschema:"pending, applied, failed or unsupported"`
	Detail    string `json:"detail,omitempty"`
	UpdatedAt Time   `json:"updated_at"`
}

// Command status.
const (
	CmdQueued    = "queued"
	CmdSent      = "sent"
	CmdSucceeded = "succeeded"
	CmdFailed    = "failed"
	CmdCanceled  = "canceled"
	CmdExpired   = "expired"
)

// Command types understood across platforms. Channels declare which they support.
const (
	CmdLock          = "lock"
	CmdRestart       = "restart"
	CmdShutdown      = "shutdown"
	CmdWipe          = "wipe"
	CmdRefresh       = "refresh"        // collect inventory now
	CmdRunScript     = "run_script"     // payload: ScriptPayload
	CmdMessage       = "message"        // payload: {"text": "..."}
	CmdUnenroll      = "unenroll"       // remove management
	CmdClearPasscode = "clear_passcode" // mobile
	CmdLostModeOn    = "lost_mode_on"   // payload: {"message","phone","footnote"}
	CmdLostModeOff   = "lost_mode_off"
	CmdLocate        = "locate"
	CmdInstallApp    = "install_app" // payload: channel-specific app reference
	CmdRaw           = "raw"         // payload: channel-native command, see each channel
)

var CommandTypes = []string{CmdLock, CmdRestart, CmdShutdown, CmdWipe, CmdRefresh, CmdRunScript, CmdMessage,
	CmdUnenroll, CmdClearPasscode, CmdLostModeOn, CmdLostModeOff, CmdLocate, CmdInstallApp, CmdRaw}

// Command is one action queued for one device.
type Command struct {
	ID        string          `json:"id"`
	DeviceID  string          `json:"device_id"`
	Channel   string          `json:"channel"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Status    string          `json:"status" jsonschema:"queued, sent, succeeded, failed, canceled or expired"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	CreatedBy string          `json:"created_by,omitempty"`
	CreatedAt Time            `json:"created_at"`
	UpdatedAt Time            `json:"updated_at"`
	ExpiresAt Time            `json:"expires_at"`
	// Output only: set when the caller's role may not read that part.
	PayloadHidden bool `json:"payload_hidden,omitempty" jsonschema:"read-only: the payload exists but your role may not read it"`
	ResultHidden  bool `json:"result_hidden,omitempty" jsonschema:"read-only: the result exists but your role may not read it"`
}

// ScriptPayload is the payload of a run_script command.
type ScriptPayload struct {
	Script         string `json:"script"`
	Interpreter    string `json:"interpreter,omitempty" jsonschema:"sh, bash, zsh, powershell or python; default is sh on unix and powershell on windows"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// ScriptResult is the result of a run_script command.
type ScriptResult struct {
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
}

// EnrollmentToken lets devices join. The same token works for every platform.
type EnrollmentToken struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Secret    string `json:"secret" jsonschema:"the value devices present when enrolling"`
	GroupID   string `json:"group_id,omitempty" jsonschema:"static group new devices are added to"`
	DeviceID  string `json:"device_id,omitempty" jsonschema:"when set, the link connects one more channel to this existing device instead of creating a new one"`
	MaxUses   int    `json:"max_uses" jsonschema:"0 means unlimited"`
	Uses      int    `json:"uses"`
	Revoked   bool   `json:"revoked"`
	ExpiresAt Time   `json:"expires_at"`
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt Time   `json:"created_at"`
}

func (t *EnrollmentToken) Usable() bool {
	if t.Revoked || (t.MaxUses > 0 && t.Uses >= t.MaxUses) {
		return false
	}
	return t.ExpiresAt.IsZero() || time.Now().Before(t.ExpiresAt.Time)
}

// User is a person who signs in to the console.
type User struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	Name         string `json:"name"`
	Role         string `json:"role" jsonschema:"viewer, operator or admin"`
	Disabled     bool   `json:"disabled"`
	PasswordHash string `json:"-"`
	CreatedAt    Time   `json:"created_at"`
	LastLoginAt  Time   `json:"last_login_at"`
}

// APIToken authenticates API and MCP clients.
type APIToken struct {
	Scopes     []string `json:"scopes,omitempty"`
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Role       string   `json:"role" jsonschema:"viewer, operator or admin"`
	Prefix     string   `json:"prefix" jsonschema:"first characters of the token, to tell tokens apart"`
	CreatedBy  string   `json:"created_by,omitempty"`
	CreatedAt  Time     `json:"created_at"`
	LastUsedAt Time     `json:"last_used_at"`
	ExpiresAt  Time     `json:"expires_at"`
}

// AuditEntry records one change made by a person, a token or the system.
type AuditEntry struct {
	ID         string          `json:"id"`
	At         Time            `json:"at"`
	ActorType  string          `json:"actor_type" jsonschema:"user, token, device or system"`
	ActorID    string          `json:"actor_id,omitempty"`
	ActorName  string          `json:"actor_name,omitempty"`
	Action     string          `json:"action" jsonschema:"the operation id, e.g. devices.command"`
	TargetType string          `json:"target_type,omitempty"`
	TargetID   string          `json:"target_id,omitempty"`
	Detail     json.RawMessage `json:"detail,omitempty"`
	IP         string          `json:"ip,omitempty"`
}

// Script is a saved script that can be run on devices.
type Script struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Platforms   []Platform `json:"platforms,omitempty" jsonschema:"platforms the script is meant for; empty means any"`
	Interpreter string     `json:"interpreter,omitempty"`
	Content     string     `json:"content"`
	CreatedAt   Time       `json:"created_at"`
	UpdatedAt   Time       `json:"updated_at"`
}
