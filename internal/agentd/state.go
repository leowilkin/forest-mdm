package agentd

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Layout says where the agent lives on this operating system.
type Layout struct {
	Bin      string // installed program, in a directory only root or administrators can write to
	Link     string // convenience name on the PATH that points at Bin; "" for none
	StateDir string // enrollment, policy state, temporary scripts; root/SYSTEM only
	LogFile  string // "" when the service manager keeps the log (systemd journal)
}

// DefaultLayout is the conventional layout for an operating system.
func DefaultLayout(goos string) Layout {
	switch goos {
	case "darwin":
		// Not /usr/local/bin: Homebrew hands that directory to a normal
		// user on many Macs, and the service runs this file as root.
		return Layout{Bin: "/Library/PrivilegedHelperTools/forest-agent", Link: "/usr/local/bin/forest-agent",
			StateDir: "/Library/Application Support/ForestAgent", LogFile: "/Library/Logs/ForestAgent/agent.log"}
	case "windows":
		pf, pd := os.Getenv("ProgramFiles"), os.Getenv("ProgramData")
		if pf == "" {
			pf = `C:\Program Files`
		}
		if pd == "" {
			pd = `C:\ProgramData`
		}
		return Layout{Bin: filepath.Join(pf, "Forest", "forest-agent.exe"), StateDir: filepath.Join(pd, "Forest", "Agent"),
			LogFile: filepath.Join(pd, "Forest", "Agent", "agent.log")}
	}
	// /usr/local/bin is writable by a group on some distributions, so the
	// program the service runs as root lives in /opt and is only linked there.
	return Layout{Bin: "/opt/forest-agent/forest-agent", Link: "/usr/local/bin/forest-agent", StateDir: "/var/lib/forest-agent"}
}

// State is the agent's enrollment. The install id and the secret are kept
// together in one file only root or SYSTEM can read: the secret is the proof
// that this install id belongs to this computer.
type State struct {
	ServerURL string `json:"server_url"`
	InstallID string `json:"install_id"`
	DeviceID  string `json:"device_id"`
	Secret    string `json:"secret"`
	// Unenrolled is set when the server said this computer is no longer
	// enrolled. The agent then stays idle until it is enrolled again.
	Unenrolled bool      `json:"unenrolled,omitempty"`
	EnrolledAt time.Time `json:"enrolled_at"`
}

// Enrolled reports whether the agent has credentials it believes are valid.
func (s *State) Enrolled() bool {
	return s != nil && s.ServerURL != "" && s.InstallID != "" && s.Secret != "" && !s.Unenrolled
}

const (
	stateFile  = "agent.json"
	policyFile = "policy.json"
	statusFile = "status.json"
)

// errNoState means the computer has never been enrolled (or was unenrolled and cleaned up).
var errNoState = errors.New("this computer is not enrolled")

func loadState(dir string) (*State, error) {
	b, err := os.ReadFile(filepath.Join(dir, stateFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNoState
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, errors.New("the enrollment file " + filepath.Join(dir, stateFile) + " is damaged: " + err.Error())
	}
	return &s, nil
}

func saveState(dir string, s *State) error {
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	return writeJSONFile(filepath.Join(dir, stateFile), s)
}

// ensurePrivateDir creates dir so only its owner can enter it. On Windows the
// installer additionally restricts the ACL to SYSTEM and Administrators.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'), 0o600)
}

func readJSONFile(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// newInstallID returns a random id. It is never derived from the serial
// number or any other inventory value, so it cannot be guessed.
func newInstallID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Status is what `forest-agent status` shows about the running service.
type Status struct {
	Version     string    `json:"version"`
	PID         int       `json:"pid"`
	StartedAt   time.Time `json:"started_at"`
	LastCheckin time.Time `json:"last_checkin"`
	LastError   string    `json:"last_error,omitempty"`
	LastErrorAt time.Time `json:"last_error_at"`
}
