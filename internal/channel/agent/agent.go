// Package agent is the server side of the Forest agent channel: a small
// program installed on Linux, macOS and Windows computers that checks in over
// HTTPS, reports inventory, runs commands and enforces policy. It is the only
// channel for Linux and complements native MDM on macOS and Windows.
//
// The same protocol serves the Forest Android agent (android/ in the
// repository), an app that becomes device owner through QR provisioning and
// installs library apps without Google Play. android.go holds what is
// particular to it.
//
// The computer agent is internal/agentd; the JSON both sides exchange is
// internal/agentd/wire. docs/platforms/agent.md describes the protocol.
package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

const ID = "agent"

// Channel implements app.Channel.
type Channel struct {
	a *app.App

	mu     sync.Mutex
	hashes map[string]fileHash // agent builds by path

	// claims keeps two check-ins of one device from claiming at once.
	claims [64]sync.Mutex

	android androidBuild // the Android agent's APK, read once per file change
}

type fileHash struct {
	size    int64
	modTime time.Time
	sum     string
}

func New() *Channel { return &Channel{hashes: map[string]fileHash{}} }

var computers = []core.Platform{core.Linux, core.MacOS, core.Windows}

// platforms are the platforms that may enroll: the computers and Android.
var platforms = []core.Platform{core.Linux, core.MacOS, core.Windows, core.Android}

func (c *Channel) Info() app.ChannelInfo {
	cmds := []string{core.CmdRefresh, core.CmdRunScript, core.CmdRestart, core.CmdShutdown, core.CmdLock, core.CmdMessage, core.CmdUnenroll}
	info := app.ChannelInfo{ID: ID, Name: "Forest agent",
		Description: "A small program for Linux, macOS and Windows computers. Reports inventory, runs scripts and commands, checks settings and enforces the ones it safely can. On Android, an app that manages a factory-reset device as its device owner, without Google: it installs apps from the Forest library, keeps them updated and can lock the device to one app.",
		Platforms:   platforms, Commands: map[core.Platform][]string{}, Settings: map[core.Platform][]string{},
		Notes: []string{
			"Scripts run as root on Linux and macOS and as SYSTEM on Windows. A policy script runs once per version of its text; one that fails is tried again an hour later, three times in all, and then left until its text changes. A script with an interval runs again every interval whether it succeeded or not.",
			"Linux firewall: the agent turns on ufw or firewalld only when it can read from the system which port SSH uses and then sees SSH allowed in the rules in force; the ports in use stay open. If it cannot establish that, or only nftables or iptables is there, it leaves the firewall alone and reports what it found.",
			"`block_incoming` is reported as met only after the agent has read the rules in force. On Linux it means the firewall refuses incoming connections unless a rule allows them; the agent lists what ufw or firewalld lets in, never changes the default or removes a rule, and reports the setting as not in force when it cannot read the rules. On macOS it turns on \"block all incoming connections\", which also blocks Remote Login (SSH) and screen sharing. On Windows it sets the default for incoming connections to Block on every profile; existing allow rules keep working.",
			"Also enforced on Linux: automatic updates on apt (unattended-upgrades) and dnf (dnf-automatic) systems when that package is installed, and the GNOME screen lock. With another package manager or desktop the agent checks and reports.",
			"Enforced on macOS: the firewall and automatic updates. The screen lock is only checked, because macOS takes that setting from the user or from Apple management. The lock command works only on a Mac that asks for its password immediately when the display turns off.",
			"Enforced on Windows: Windows Defender Firewall, automatic updates (unless the Windows Update service is disabled, which the agent reports and does not undo) and the screen lock after idle time, through local policy.",
			"Checked and reported, never changed: disk encryption (LUKS, FileVault, BitLocker) on every platform, and password rules on Linux and Windows. The agent does not check password rules on macOS; use Apple management for those.",
			"When a policy goes away the agent puts back what it changed and keeps a note of anything it could not put back, to try again. It never turns a firewall off and cannot erase a computer. On macOS and Windows, add native management for wipe and for settings the system only accepts from an MDM.",
		}}
	info.Notes = append(info.Notes, androidNotes...)
	for _, p := range computers {
		info.Commands[p], info.Settings[p] = cmds, wire.Settings(p)
	}
	info.Commands[core.Android], info.Settings[core.Android] = androidCommands, wire.Settings(core.Android)
	return info
}

func (c *Channel) Start(ctx context.Context, a *app.App) error { c.a = a; return nil }
func (c *Channel) Operations(r *op.Registry)                   {}

func (c *Channel) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+wire.PathEnroll, c.handleEnroll)
	mux.HandleFunc("POST "+wire.PathCheckin, c.handleCheckin)
	mux.HandleFunc("GET "+wire.PathStatus, c.handleStatus)
	mux.HandleFunc("POST "+wire.PathLeave, c.handleLeave)
	mux.HandleFunc("GET /agent/v1/download/{os}/{arch}", c.handleDownload)
	mux.HandleFunc("GET /agent/v1/download/{os}/{arch}/sha256", c.handleDownloadSum)
	mux.HandleFunc("GET /agent/install.sh", c.handleInstallSh)
	mux.HandleFunc("GET /agent/install.ps1", c.handleInstallPs1)
	mux.HandleFunc("GET "+androidPath, c.handleAndroidDownload)
}

func (c *Channel) Ready(ctx context.Context) bool { return c.a.PublicURL(ctx) != "" }

// Notify has nothing to push: the core already wakes the device's long poll.
func (c *Channel) Notify(ctx context.Context, d *core.Device, link *core.DeviceChannel) error {
	return nil
}

// builds are the agent programs a complete server offers.
var builds = []struct {
	Platform core.Platform
	OS, Arch string
	Label    string
}{
	{core.Linux, "linux", "amd64", "Linux, x86-64"},
	{core.Linux, "linux", "arm64", "Linux, ARM64"},
	{core.MacOS, "darwin", "arm64", "macOS, Apple silicon"},
	{core.MacOS, "darwin", "amd64", "macOS, Intel"},
	{core.Windows, "windows", "amd64", "Windows, x64"},
	{core.Windows, "windows", "arm64", "Windows, ARM64"},
}

func buildName(goos, arch string) string {
	name := "forest-agent-" + goos + "-" + arch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

func (c *Channel) hasBuild(goos, arch string) bool {
	st, err := os.Stat(filepath.Join(c.a.Config.AgentDir, buildName(goos, arch)))
	return err == nil && st.Mode().IsRegular()
}

// The one-line install commands. The enrollment methods, the guide and the
// usage text inside the scripts all come from here.
func unixInstallCommand(base, token string) string {
	return "curl -fsSL " + base + "/agent/install.sh | sudo sh -s -- " + token
}

// unixInstallCommandWget is the same for a Linux computer without curl.
func unixInstallCommandWget(base, token string) string {
	return "wget -qO- " + base + "/agent/install.sh | sudo sh -s -- " + token
}

func windowsInstallCommand(base, token string) string {
	return "$env:FOREST_TOKEN='" + token + "'; irm " + base + "/agent/install.ps1 | iex"
}

func (c *Channel) Guide(ctx context.Context) (*app.Guide, error) {
	base := c.a.PublicURL(ctx)
	g := &app.Guide{ID: ID, Title: "Computers with the Forest agent", Platforms: computers,
		Summary: "Install a small agent on Linux, macOS and Windows computers. No accounts or certificates from anyone else are needed."}

	address := app.Step{ID: "address", Title: "Server address", State: stepState(base != ""), Blocks: []app.Block{
		app.Status("Server address is set", base != "", base),
		app.Text("Every agent connects to this address, so it has to be reachable from wherever the computers are. Set it in the Forest setup guide if it is missing."),
	}}
	if strings.HasPrefix(base, "http://") {
		address.Blocks = append(address.Blocks, app.Note("warning", "This address is not encrypted (`http://`). Enrollment tokens, scripts and their output would cross the network in the clear. Put Forest behind HTTPS before enrolling computers outside a test network."))
	}

	have := 0
	downloads := app.Step{ID: "binaries", Title: "Agent downloads"}
	var missing []string
	for _, b := range builds {
		ok := c.hasBuild(b.OS, b.Arch)
		if ok {
			have++
		} else {
			missing = append(missing, b.Label)
		}
		downloads.Blocks = append(downloads.Blocks, app.Status(b.Label, ok, buildName(b.OS, b.Arch)))
	}
	if _, _, err := c.androidAgent(); err == nil {
		downloads.Blocks = append(downloads.Blocks, app.Status("Android agent", true, AndroidAPK))
	} else {
		downloads.Blocks = append(downloads.Blocks, app.Status("Android agent", false, err.Error()+". Build it with `make android`; without it, enrollment links offer no Android method."))
	}
	downloads.State = stepState(have > 0)
	switch {
	case have == 0:
		downloads.Blocks = append(downloads.Blocks, app.Text("This server has no agent builds, so the install commands cannot download anything yet. The official container image ships all six. If you built Forest yourself, run `make agents` and start the server with `FOREST_AGENT_DIR` pointing at `bin/agents`. Looking in: `"+c.a.Config.AgentDir+"`."))
	case len(missing) > 0:
		downloads.Blocks = append(downloads.Blocks, app.Note("warning", "Missing: "+strings.Join(missing, "; ")+". The install command fails with a clear message on those computers. Run `make agents` to build every platform into `"+c.a.Config.AgentDir+"`."))
	default:
		downloads.Blocks = append(downloads.Blocks, app.Text("The install commands download the right build from this server and check it against the checksum this server publishes."))
	}

	enrolled, online := 0, 0
	if devs, total, err := c.a.Store.Devices(ctx, store.DeviceFilter{Channel: ID, Limit: 500}); err == nil {
		enrolled = total
		for _, d := range devs {
			if d.Online() {
				online++
			}
		}
	}
	install := app.Step{ID: "install", Title: "Install on a computer", State: stepState(enrolled > 0), Blocks: []app.Block{
		app.Text("Create an enrollment link under **Enrollment**. It shows the command below with a real token in place of `TOKEN`. Tokens are secrets: anyone who has one can enroll a computer."),
	}}
	if base != "" {
		install.Blocks = append(install.Blocks,
			app.Copy("Linux and macOS, in a terminal", unixInstallCommand(base, "TOKEN")),
			app.Copy("Linux without curl", unixInstallCommandWget(base, "TOKEN")),
			app.Copy("Windows, in an elevated PowerShell", windowsInstallCommand(base, "TOKEN")))
	}
	install.Blocks = append(install.Blocks,
		app.Text("The command downloads the agent, installs it as a system service (systemd or OpenRC, a LaunchDaemon, a Windows service) and enrolls the computer. It needs root or an administrator. On a Linux computer with neither systemd nor OpenRC it installs and enrolls but cannot start the agent by itself, and says so."),
		app.Status("Computers enrolled with the agent", enrolled > 0, countText(enrolled, online)))
	if enrolled == 0 {
		install.Blocks = append(install.Blocks, app.Wait("Waiting for the first computer to enroll"))
	}

	verify := app.Step{ID: "verify", Title: "Check, update and remove", Optional: true, Blocks: []app.Block{
		app.Text("**Check.** A new computer appears under **Devices** within seconds and its inventory fills in within a minute. On the computer itself:"),
		app.Copy("Linux", "sudo "+wire.LinuxBin+" status"),
		app.Copy("macOS", "sudo "+wire.MacBin+" status"),
		app.Copy("Windows (elevated)", "& \"$env:ProgramFiles\\Forest\\forest-agent.exe\" status"),
		app.Text("**Update.** Run the install command again on the computer, with or without a token. An enrolled computer keeps its enrollment and its record; only the program is replaced."),
		app.Text("**Remove.** Send the *Unenroll* command from the device page, or run the same program with `uninstall` in place of `status` on the computer. Both put back the settings the agent changed where that is safe (a firewall it turned on stays on), say which ones they could not put back, and remove the service. *Unenroll* leaves the program file on the computer; `uninstall` removes it too."),
		app.Text("What the agent collects, what it enforces on each system and how it talks to this server is written down in `docs/platforms/agent.md`."),
	}}

	g.Steps = []app.Step{address, downloads, install, verify}
	return g.Finish(), nil
}

func countText(enrolled, online int) string {
	switch {
	case enrolled == 0:
		return "none yet"
	case enrolled > 500:
		return fmt.Sprintf("%d enrolled", enrolled)
	}
	return fmt.Sprintf("%d enrolled, %d seen in the last 15 minutes", enrolled, online)
}

func stepState(done bool) string {
	if done {
		return app.StepDone
	}
	return ""
}

func (c *Channel) Enrollment(ctx context.Context, tok *core.EnrollmentToken) ([]app.EnrollmentMethod, error) {
	base := c.a.PublicURL(ctx)
	unix := unixInstallCommand(base, tok.Secret)
	win := windowsInstallCommand(base, tok.Secret)
	again := app.Text("Running the command again later upgrades the agent and keeps this computer's record.")
	methods := []app.EnrollmentMethod{
		{ID: "agent-linux", Channel: ID, Platforms: []core.Platform{core.Linux}, Title: "Install the Forest agent",
			Summary: "Run one command in a terminal.", Blocks: []app.Block{
				app.Text("Open a terminal on the computer and run:"), app.Copy("Install command", unix),
				app.Text("It downloads the agent from this server, checks the download, installs it as a system service and enrolls the computer. It needs `sudo`."),
				app.Copy("Without curl", unixInstallCommandWget(base, tok.Secret)), again}},
		{ID: "agent-macos", Channel: ID, Platforms: []core.Platform{core.MacOS}, Title: "Install the Forest agent",
			Summary: "Run one command in Terminal. Adds inventory and scripts; works alongside Apple management.", Blocks: []app.Block{
				app.Text("Open **Terminal** and run the command. It asks for the password of an administrator of this Mac."), app.Copy("Install command", unix), again}},
		{ID: "agent-windows", Channel: ID, Platforms: []core.Platform{core.Windows}, Title: "Install the Forest agent",
			Summary: "Run one command in PowerShell as administrator. Works on every edition, including Home.", Blocks: []app.Block{
				app.Text("Right-click **Start**, choose **Terminal (Admin)** and run:"), app.Copy("Install command", win), again}},
	}
	if m := c.androidEnrollment(base, tok); m != nil {
		methods = append(methods, *m)
	}
	return methods, nil
}

// ---- protocol ----

// The JSON types live in internal/agentd/wire so the agent can use them
// without linking the server.
type (
	EnrollRequest   = wire.EnrollRequest
	EnrollResponse  = wire.EnrollResponse
	CheckinRequest  = wire.CheckinRequest
	CommandResult   = wire.CommandResult
	PolicyReport    = wire.PolicyReport
	CheckinResponse = wire.CheckinResponse
	Command         = wire.Command
	Policy          = wire.Policy
)

type linkState struct {
	SecretHash string `json:"secret_hash"`
}

// Body limits. An enrollment request comes from anyone, so it is kept small;
// a check-in comes from an enrolled agent and carries its software list.
const (
	maxEnrollBody  = 1 << 20
	maxCheckinBody = 32 << 20
)

func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || json.Unmarshal(body, v) != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": code, "message": msg})
}

func (c *Channel) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var req EnrollRequest
	if !readJSON(w, r, maxEnrollBody, &req) {
		return
	}
	if req.InstallID == "" || !contains(platforms, req.Platform) {
		fail(w, 400, "bad_request", "install_id and a platform of linux, macos, windows or android are required")
		return
	}
	tok, err := c.a.Store.EnrollmentTokenBySecret(r.Context(), req.Token)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		c.a.Log.Error("agent enroll: cannot look up the token", "err", err)
		unavailable(w)
		return
	}
	if err != nil || !tok.Usable() {
		fail(w, 403, "bad_token", "this enrollment link is not valid any more")
		return
	}
	reenroll := false
	link, err := c.a.Store.ChannelLink(r.Context(), ID, req.InstallID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		c.a.Log.Error("agent enroll: cannot look up the install id", "err", err)
		unavailable(w)
		return
	}
	if err == nil {
		var st linkState
		_ = json.Unmarshal(link.State, &st)
		if req.PreviousSecret == "" || st.SecretHash == "" ||
			subtle.ConstantTimeCompare([]byte(st.SecretHash), []byte(app.HashSecret(req.PreviousSecret))) != 1 {
			fail(w, 409, wire.ErrorAlreadyEnrolled, "this install id is already enrolled; a reinstalled agent must start with a new install id")
			return
		}
		reenroll = true
	}
	secret := app.NewSecret(32)
	state, _ := json.Marshal(linkState{SecretHash: app.HashSecret(secret)})
	d, err := c.a.Enroll(r.Context(), app.EnrollRequest{Channel: ID, ExternalID: req.InstallID, Platform: req.Platform,
		Name: req.Hostname, Serial: req.Serial, HardwareUUID: req.HardwareUUID, Model: req.Model, Manufacturer: req.Manufacturer,
		OSVersion: req.OSVersion, Token: tok, State: state, Reenroll: reenroll})
	if err != nil {
		var oe *op.Error
		if errors.As(err, &oe) {
			fail(w, oe.Status, oe.Code, oe.Message)
			return
		}
		c.a.Log.Error("agent enroll", "err", err)
		unavailable(w)
		return
	}
	writeJSON(w, 200, EnrollResponse{DeviceID: d.ID, Secret: secret})
}

// How a request's credentials turned out.
const (
	authOK          = iota
	authUnenrolled  // the server positively does not know these credentials
	authMissing     // the request carries none
	authUnavailable // the server could not find out
)

// authenticate resolves the device behind a request. Only a link that is
// positively missing or a secret that positively does not match is
// "unenrolled": that answer makes an agent stop managing its computer, so a
// database that cannot be read must never produce it.
func (c *Channel) authenticate(r *http.Request) (*core.DeviceChannel, int) {
	secret, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	installID := r.Header.Get(wire.HeaderInstall)
	if !bearer || secret == "" || installID == "" {
		return nil, authMissing
	}
	link, err := c.a.Store.ChannelLink(r.Context(), ID, installID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, authUnenrolled
	case err != nil:
		c.a.Log.Error("agent: cannot look up an install id", "err", err)
		return nil, authUnavailable
	}
	var st linkState
	if err := json.Unmarshal(link.State, &st); err != nil || st.SecretHash == "" {
		c.a.Log.Error("agent: a device's stored credentials cannot be read", "device", link.DeviceID, "err", err)
		return nil, authUnavailable
	}
	if subtle.ConstantTimeCompare([]byte(st.SecretHash), []byte(app.HashSecret(secret))) != 1 {
		return nil, authUnenrolled
	}
	return link, authOK
}

// refuse answers a request whose credentials did not check out.
func refuse(w http.ResponseWriter, auth int) {
	switch auth {
	case authUnenrolled:
		// The 401 that tells an agent it is no longer enrolled.
		fail(w, 401, wire.ErrorUnenrolled, "this computer is not enrolled")
	case authMissing:
		fail(w, 400, "bad_request", "the request carries no agent credentials")
	default:
		unavailable(w)
	}
}

// unavailable is the answer when the server could not look something up or
// store a report. The agent keeps what it sent and tries again.
func unavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "30")
	fail(w, 503, wire.ErrorUnavailable, "the server cannot answer right now; try again shortly")
}

// storeReports records everything a check-in reports. It returns an error
// when something could not be stored; nothing is acknowledged then, and the
// agent sends the same reports again. Every step can be repeated safely: a
// command is finished once, the rest replaces what was there.
func (c *Channel) storeReports(ctx context.Context, link *core.DeviceChannel, req *CheckinRequest) (left bool, err error) {
	deviceID := link.DeviceID
	for _, res := range req.Results {
		cmd, err := c.a.Store.Command(ctx, res.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("read command: %w", err)
		}
		if cmd.DeviceID != deviceID {
			continue
		}
		status := core.CmdSucceeded
		if !res.OK {
			status = core.CmdFailed
		}
		// Only a command that is still open changes, so a result that arrives
		// twice is recorded once.
		if err := c.a.FinishCommand(ctx, res.ID, status, core.ScriptResult{ExitCode: res.ExitCode, Output: res.Output}, res.Error); err != nil {
			return false, fmt.Errorf("finish command: %w", err)
		}
		if cmd.Type == core.CmdUnenroll && res.OK {
			left = true
		}
	}
	for _, p := range req.Policies {
		// A policy that was deleted meanwhile has nothing to report to.
		if _, err := c.a.Store.Policy(ctx, p.ID); errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return false, fmt.Errorf("read policy: %w", err)
		}
		status := core.PolicyApplied
		if !p.OK {
			status = core.PolicyFailed
		}
		if err := c.a.ReportPolicy(ctx, deviceID, p.ID, ID, p.Version, status, p.Detail); err != nil && !errors.Is(err, store.ErrNotFound) {
			return false, fmt.Errorf("report policy: %w", err)
		}
	}
	if err := c.storeAppReports(ctx, deviceID, req.Apps); err != nil {
		return false, err
	}
	if req.Software != nil {
		if err := c.a.Store.ReplaceSoftware(ctx, deviceID, req.Software); err != nil {
			return false, fmt.Errorf("software: %w", err)
		}
	}
	if req.Facts != nil {
		if err := c.a.UpdateFacts(ctx, deviceID, ID, *req.Facts); err != nil {
			return false, fmt.Errorf("facts: %w", err)
		}
	}
	if left {
		if err := c.a.Unenrolled(ctx, ID, link.ExternalID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return false, fmt.Errorf("unenroll: %w", err)
		}
	}
	return left, nil
}

func (c *Channel) handleCheckin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	link, auth := c.authenticate(r)
	if auth != authOK {
		refuse(w, auth)
		return
	}
	var req CheckinRequest
	if !readJSON(w, r, maxCheckinBody, &req) {
		return
	}
	deviceID := link.DeviceID
	c.a.Seen(ctx, deviceID, ID)

	left, err := c.storeReports(ctx, link, &req)
	if err != nil {
		c.a.Log.Error("agent: a check-in's reports could not be stored", "device", deviceID, "err", err)
		unavailable(w)
		return
	}
	if left || req.ReportsOnly {
		// An agent that has left or is stopping gets no work: it could not
		// carry it out, and a claimed command would never run.
		writeJSON(w, 200, CheckinResponse{Commands: []Command{}, PolicyHash: req.PolicyHash, IntervalSeconds: 60})
		return
	}

	resp, err := c.work(ctx, deviceID, req.PolicyHash, true)
	// Long poll: nothing to do yet, so wait for a wake-up, checking the
	// database now and then in case another replica queued the work.
	if wait := min(req.WaitSeconds, wire.MaxWaitSeconds); err == nil && wait > 0 && len(resp.Commands) == 0 && resp.Policies == nil && resp.Apps == nil {
		deadline := time.Now().Add(time.Duration(wait) * time.Second)
		for time.Now().Before(deadline) {
			c.a.WaitWake(ctx, deviceID, min(5*time.Second, time.Until(deadline)))
			if ctx.Err() != nil {
				return // the agent hung up: claim nothing for it
			}
			if resp, err = c.work(ctx, deviceID, req.PolicyHash, false); err != nil || len(resp.Commands) > 0 || resp.Policies != nil || resp.Apps != nil {
				break
			}
		}
	}
	if err != nil {
		c.a.Log.Error("agent: check-in", "device", deviceID, "err", err)
		unavailable(w)
		return
	}
	writeJSON(w, 200, resp)
}

// work gathers what the device should do now: the policies, if the desired
// set changed since policyHash, and queued commands. Commands are claimed
// last and only as far as they fit into the answer, because a claimed command
// that does not reach the agent never runs.
func (c *Channel) work(ctx context.Context, deviceID, policyHash string, reportOversize bool) (*CheckinResponse, error) {
	resp := &CheckinResponse{Commands: []Command{}, IntervalSeconds: 60}
	desired, err := c.a.DesiredPolicies(ctx, deviceID, ID)
	if err != nil {
		return nil, err
	}
	pols := make([]Policy, 0, len(desired))
	room := wire.MaxPoliciesBytes
	for _, d := range desired { // highest priority first
		p := Policy{ID: d.ID, Name: d.Name, Version: d.Version, Priority: d.Priority, Settings: d.Settings, Spec: d.Spec}
		size := encodedSize(p)
		if size > room {
			if reportOversize {
				detail := fmt.Sprintf("not sent to the agent: this policy takes %d KB and the policies of one computer may take %d KB together. Shorten its scripts or split them into commands.", size>>10, wire.MaxPoliciesBytes>>10)
				if err := c.a.ReportPolicy(ctx, deviceID, p.ID, ID, p.Version, core.PolicyFailed, detail); err != nil && !errors.Is(err, store.ErrNotFound) {
					return nil, err
				}
			}
			continue
		}
		room -= size
		pols = append(pols, p)
	}
	b, _ := json.Marshal(pols)
	apps, err := c.libraryApps(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	hashed := b
	if apps != nil {
		// A new app version changes the hash as a policy change does.
		ab, _ := json.Marshal(apps)
		hashed = append(append(append([]byte{}, b...), '\n'), ab...)
	}
	resp.PolicyHash = app.HashSecret(string(hashed))[:16]
	budget := wire.MaxResponseBytes - 4096
	if resp.PolicyHash != policyHash {
		resp.Policies = &pols
		budget -= len(hashed)
		if apps != nil {
			resp.Apps = &apps
		}
	}
	if resp.Commands, err = c.claim(ctx, deviceID, budget); err != nil {
		return nil, err
	}
	return resp, nil
}

func encodedSize(v any) int {
	b, _ := json.Marshal(v)
	return len(b) + 1
}

// maxCommandsPerAnswer is how many commands one check-in hands out.
const maxCommandsPerAnswer = 20

// claim hands out the oldest queued commands that fit into budget bytes. It
// looks at the queue first and claims only what it has measured; a command
// too large for any answer fails here with a message instead of being marked
// sent and lost.
func (c *Channel) claim(ctx context.Context, deviceID string, budget int) ([]Command, error) {
	out := []Command{}
	lock := &c.claims[fnv32(deviceID)%uint32(len(c.claims))]
	lock.Lock()
	defer lock.Unlock()

	queued, _, err := c.a.Store.Commands(ctx, store.CommandFilter{DeviceID: deviceID, Status: core.CmdQueued, Limit: 200})
	if err != nil {
		return nil, err
	}
	if len(queued) == 0 {
		return out, nil
	}
	sort.SliceStable(queued, func(i, j int) bool { // oldest first, as ClaimCommands hands them out
		if !queued[i].CreatedAt.Equal(queued[j].CreatedAt.Time) {
			return queued[i].CreatedAt.Before(queued[j].CreatedAt.Time)
		}
		return queued[i].ID < queued[j].ID
	})
	now := time.Now()
	planned := map[string]int{}
	left := budget
	for _, cmd := range queued {
		if cmd.Channel != ID || (!cmd.ExpiresAt.IsZero() && cmd.ExpiresAt.Before(now)) {
			continue
		}
		size := encodedSize(Command{ID: cmd.ID, Type: cmd.Type, Payload: cmd.Payload})
		if size > wire.MaxCommandBytes {
			msg := fmt.Sprintf("this command is too large to send to the agent: %d KB, and the limit is %d KB. Send a shorter script, or have the script download what it needs.", size>>10, wire.MaxCommandBytes>>10)
			if err := c.a.FinishCommand(ctx, cmd.ID, core.CmdFailed, nil, msg); err != nil {
				return nil, err
			}
			continue
		}
		if size > left || len(planned) == maxCommandsPerAnswer {
			break // the rest waits for the next check-in
		}
		left -= size
		planned[cmd.ID] = size
	}
	// Claiming also expires what is overdue, so it runs even for nothing.
	cmds, err := c.a.ClaimCommands(ctx, deviceID, ID, len(planned))
	if err != nil {
		return nil, err
	}
	used := 0
	for _, cmd := range cmds {
		wc := Command{ID: cmd.ID, Type: cmd.Type, Payload: cmd.Payload}
		size, known := planned[cmd.ID]
		if !known {
			// Another server claimed what was measured and this one got a
			// newer command instead. It is sent if it fits.
			size = encodedSize(wc)
		}
		if size > wire.MaxCommandBytes || used+size > budget {
			msg := "the server could not fit this command into one answer to the agent, so it was not sent. Send it again."
			if err := c.a.FinishCommand(ctx, cmd.ID, core.CmdFailed, nil, msg); err != nil {
				c.a.Log.Error("agent: a claimed command could be neither sent nor failed", "command", cmd.ID, "err", err)
			}
			continue
		}
		used += size
		out = append(out, wc)
	}
	return out, nil
}

func fnv32(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h = (h ^ uint32(s[i])) * 16777619
	}
	return h
}

// handleStatus tells an agent whether its credentials are still good. Unlike
// a check-in it hands out no work, so the installer can ask before deciding
// whether a computer needs to enroll again.
func (c *Channel) handleStatus(w http.ResponseWriter, r *http.Request) {
	link, auth := c.authenticate(r)
	if auth != authOK {
		refuse(w, auth)
		return
	}
	writeJSON(w, 200, wire.StatusResponse{DeviceID: link.DeviceID})
}

// handleLeave is `forest-agent uninstall` saying goodbye.
func (c *Channel) handleLeave(w http.ResponseWriter, r *http.Request) {
	link, auth := c.authenticate(r)
	if auth != authOK {
		refuse(w, auth)
		return
	}
	if err := c.a.Unenrolled(r.Context(), ID, link.ExternalID); err != nil && !errors.Is(err, store.ErrNotFound) {
		c.a.Log.Error("agent leave", "err", err)
		unavailable(w)
		return
	}
	writeJSON(w, 200, struct{}{})
}

// buildPath resolves /agent/v1/download/{os}/{arch} to a file, or "".
func (c *Channel) buildPath(w http.ResponseWriter, r *http.Request) (path, name string) {
	goos, arch := r.PathValue("os"), r.PathValue("arch")
	if strings.ContainsAny(goos+arch, "/\\.") {
		http.NotFound(w, r)
		return "", ""
	}
	name = buildName(goos, arch)
	path = filepath.Join(c.a.Config.AgentDir, name)
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		fail(w, 404, "not_found", "this server has no agent build for "+goos+"/"+arch)
		return "", ""
	}
	return path, name
}

// handleDownload serves an agent build: /agent/v1/download/linux/amd64.
func (c *Channel) handleDownload(w http.ResponseWriter, r *http.Request) {
	path, name := c.buildPath(w, r)
	if path == "" {
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, path)
}

// handleDownloadSum serves the SHA-256 of a build in sha256sum's format. It
// lets the installer notice a damaged or cut-off download. It is not a
// signature: it comes from the same server as the build.
func (c *Channel) handleDownloadSum(w http.ResponseWriter, r *http.Request) {
	path, name := c.buildPath(w, r)
	if path == "" {
		return
	}
	sum, err := c.sum(path)
	if err != nil {
		fail(w, 500, "internal", "could not read the agent build")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, sum+"  "+name+"\n")
}

func (c *Channel) sum(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	h, ok := c.hashes[path]
	c.mu.Unlock()
	if ok && h.size == st.Size() && h.modTime.Equal(st.ModTime()) {
		return h.sum, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}
	h = fileHash{size: st.Size(), modTime: st.ModTime(), sum: hex.EncodeToString(hash.Sum(nil))}
	c.mu.Lock()
	c.hashes[path] = h
	c.mu.Unlock()
	return h.sum, nil
}

// ---- install scripts ----

//go:embed install.sh.tmpl
var installSh string

//go:embed install.ps1.tmpl
var installPs1 string

// serverURL is the address a script rendered for this request should use:
// the configured public address, or, before one is set, the address the
// request itself came to.
func (c *Channel) serverURL(r *http.Request) string {
	if base := c.a.PublicURL(r.Context()); base != "" {
		return base
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// plainURL reports whether a server address is safe to print inside a
// script comment and a quoted string: no quotes, spaces or control characters.
func plainURL(u string) bool {
	if u == "" {
		return false
	}
	for _, r := range u {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune("'\"`$\\;|&<>(){}", r) {
			return false
		}
	}
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")
}

func (c *Channel) renderInstall(w http.ResponseWriter, r *http.Request, tmpl, contentType string) {
	base := c.serverURL(r)
	if !plainURL(base) {
		http.Error(w, "The server address of this Forest server is not set to a plain http(s) address. Set it in the Forest console under Setup.\n", http.StatusServiceUnavailable)
		return
	}
	out := strings.ReplaceAll(tmpl, "__SERVER_PLAIN__", base)
	out = strings.ReplaceAll(out, "__SERVER__", "'"+base+"'")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, out)
}

func (c *Channel) handleInstallSh(w http.ResponseWriter, r *http.Request) {
	c.renderInstall(w, r, installSh, "text/x-shellscript; charset=utf-8")
}

func (c *Channel) handleInstallPs1(w http.ResponseWriter, r *http.Request) {
	c.renderInstall(w, r, installPs1, "text/plain; charset=utf-8")
}

func contains[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
