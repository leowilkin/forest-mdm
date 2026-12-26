// Package wire holds the JSON types the Forest agent and the server's agent
// channel exchange. It depends on nothing but core, so the agent binary does
// not link the server. The protocol is described in docs/platforms/agent.md.
package wire

import (
	"encoding/json"

	"forestmdm/internal/core"
)

// Paths of the agent endpoints, relative to the server address.
const (
	PathEnroll  = "/agent/v1/enroll"
	PathCheckin = "/agent/v1/checkin"
	PathLeave   = "/agent/v1/leave"
	PathStatus  = "/agent/v1/status"
)

// HeaderInstall carries the install id next to the bearer secret.
const HeaderInstall = "X-Forest-Install"

// ErrorUnenrolled is the error code of the 401 that tells an agent it is no
// longer enrolled.
const ErrorUnenrolled = "unenrolled"

// ErrorAlreadyEnrolled is the error code of the 409 that refuses an install
// id which is enrolled and was not proven with PreviousSecret.
const ErrorAlreadyEnrolled = "already_enrolled"

// ErrorUnavailable is the error code of the 503 the server answers when it
// could not look something up or store a report. It says nothing about the
// enrollment: the agent keeps what it wanted to report and tries again.
const ErrorUnavailable = "unavailable"

// MaxWaitSeconds is the longest the server holds a check-in open.
const MaxWaitSeconds = 50

// Size limits of one check-in answer. The server never claims a command it
// could not fit into an answer of MaxResponseBytes, and the agent reads
// answers up to MaxResponseRead, which leaves room to spare.
const (
	MaxResponseBytes = 8 << 20
	MaxResponseRead  = 16 << 20
	// MaxCommandBytes is the largest command the server hands to an agent. A
	// bigger one fails on the server with a message instead of being sent.
	MaxCommandBytes = 4 << 20
	// MaxPoliciesBytes is the room the policy set may take in an answer.
	MaxPoliciesBytes = 3 << 20
)

// Where the agent program is installed. The server's guide prints these.
const (
	LinuxBin = "/opt/forest-agent/forest-agent"
	MacBin   = "/Library/PrivilegedHelperTools/forest-agent"
)

// EnrollRequest is sent once by a freshly installed agent.
type EnrollRequest struct {
	Token        string        `json:"token"`
	InstallID    string        `json:"install_id"` // random id the agent generates once and keeps
	Platform     core.Platform `json:"platform"`
	Hostname     string        `json:"hostname"`
	Serial       string        `json:"serial,omitempty"`
	HardwareUUID string        `json:"hardware_uuid,omitempty"`
	Model        string        `json:"model,omitempty"`
	Manufacturer string        `json:"manufacturer,omitempty"`
	OSVersion    string        `json:"os_version,omitempty"`
	AgentVersion string        `json:"agent_version,omitempty"`
	// PreviousSecret proves that an install id which is already enrolled
	// belongs to this agent. Without it the server refuses to re-enroll the
	// id, because an install id alone could be copied.
	PreviousSecret string `json:"previous_secret,omitempty"`
}

type EnrollResponse struct {
	DeviceID string `json:"device_id"`
	Secret   string `json:"secret"` // bearer secret for check-ins; shown once
}

// CheckinRequest is sent on every check-in. All report fields are optional.
type CheckinRequest struct {
	Facts *core.Facts `json:"facts,omitempty"`
	// Software is the complete list. It is null (a nil slice) when the list
	// is unchanged or could not be collected; a list that is there but empty
	// (`[]`) means the computer has no software the agent can see, and
	// clears what the server holds. Hence no omitempty.
	Software []core.Software `json:"software"`
	Results  []CommandResult `json:"results,omitempty"`
	Policies []PolicyReport  `json:"policies,omitempty"`
	// Apps reports where the device stands with library apps it was given.
	// Only agents that install apps (Android, macOS) send it.
	Apps []AppReport `json:"apps,omitempty"`
	// PolicyHash is the hash the agent last received; the server sends
	// policies again only when the desired set differs.
	PolicyHash string `json:"policy_hash,omitempty"`
	// WaitSeconds asks the server to hold the request open until there is work (long poll).
	WaitSeconds int `json:"wait_seconds,omitempty"`
	// ReportsOnly asks the server to store the reports and hand out nothing:
	// no commands are claimed and no policies are sent. An agent that is
	// stopping uses it, because it could not carry out what it was given.
	ReportsOnly bool `json:"reports_only,omitempty"`
}

type CommandResult struct {
	ID       string `json:"id"`
	OK       bool   `json:"ok"`
	ExitCode int    `json:"exit_code,omitempty"`
	Output   string `json:"output,omitempty"`
	Error    string `json:"error,omitempty"`
}

type PolicyReport struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	OK      bool   `json:"ok"`
	Detail  string `json:"detail,omitempty"`
}

// AppReport is where a device stands with one library app.
type AppReport struct {
	ID        string `json:"id"`         // library app id
	VersionID string `json:"version_id"` // the version the report is about
	Status    string `json:"status"`     // core.AppInstalling, core.AppInstalled or core.AppFailed
	Detail    string `json:"detail,omitempty"`
}

type CheckinResponse struct {
	Commands []Command `json:"commands"`
	// Policies is the full desired set, present only when PolicyHash changed.
	// A present but empty list means "remove everything you enforced".
	Policies *[]Policy `json:"policies,omitempty"`
	// Apps is the full set of library apps the device should have, sent with
	// Policies (PolicyHash covers both) and only to agents that install apps.
	// An app that leaves the set is left installed.
	Apps            *[]App `json:"apps,omitempty"`
	PolicyHash      string `json:"policy_hash"`
	IntervalSeconds int    `json:"interval_seconds"` // how long to wait before the next check-in when the server did not hold this one open
}

type Command struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type Policy struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Version  int             `json:"version"`
	Priority int             `json:"priority"`
	Settings []string        `json:"settings"` // the setting keys the agent is expected to handle
	Spec     core.PolicySpec `json:"spec"`
}

// App is a library app the device should have, at the version it should have.
type App struct {
	ID string `json:"id"` // library app id
	// Kind is the file: pkg or dmg on a Mac; empty for an Android APK.
	Kind        string `json:"kind,omitempty"`
	Package     string `json:"package"` // Android package name, or Mac bundle identifier
	Name        string `json:"name"`
	VersionID   string `json:"version_id"`
	Version     string `json:"version"`      // versionName, or CFBundleShortVersionString
	VersionCode int64  `json:"version_code"` // what Android compares
	// Label is the Mac version as Info.plist states it, e.g. "1.2 (34)".
	Label string `json:"label,omitempty"`
	// Mac says what a package or disk image installs.
	Mac    *core.MacContents `json:"mac,omitempty"`
	MinSDK int               `json:"min_sdk,omitempty"`
	URL    string            `json:"url"` // download address; needs no credentials
	SHA256 string            `json:"sha256"`
	Size   int64             `json:"size"`
	// CertSHA256 is the SHA-256 of the signing certificate, in hex.
	CertSHA256 string `json:"cert_sha256,omitempty"`
}

// StatusResponse answers GET /agent/v1/status: the agent's credentials are valid.
type StatusResponse struct {
	DeviceID string `json:"device_id"`
}

// ErrorResponse is the body of every non-200 answer.
type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

// Settings lists the policy setting keys the agent acts on for a platform.
// The server declares exactly this list, so it sends the agent only the
// policy sections the agent handles; the agent's own code is checked against
// it in a test. What "acts on" means per key and platform (enforced, or only
// verified and reported) is in docs/platforms/agent.md.
func Settings(p core.Platform) []string {
	switch p {
	case core.Linux, core.Windows:
		return []string{"scripts", "firewall", "os_updates", "screen_lock", "disk_encryption", "passcode"}
	case core.MacOS:
		// No passcode: macOS only accepts password rules from an MDM
		// profile, and the agent has no honest way to check them.
		return []string{"scripts", "firewall", "os_updates", "screen_lock", "disk_encryption", "apps"}
	case core.Android:
		// The Forest Android agent, as device owner.
		return []string{"apps", "kiosk", "passcode", "screen_lock", "os_updates",
			"restrictions.camera", "restrictions.screenshots", "restrictions.factory_reset", "restrictions.add_accounts",
			"restrictions.usb_storage", "restrictions.unknown_sources", "restrictions.developer_options",
			"restrictions.bluetooth", "restrictions.tethering"}
	}
	return nil
}
