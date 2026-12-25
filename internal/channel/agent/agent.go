// Package agent is the server side of the Forest agent channel: a small
// program installed on Linux, macOS and Windows computers that checks in over
// HTTPS, reports inventory, runs commands and enforces policy. It is the only
// channel for Linux and complements native MDM on macOS and Windows.
//
// Protocol (JSON over HTTPS, see docs/agent-protocol.md):
//
//	POST /agent/v1/enroll    token -> device id + secret
//	POST /agent/v1/checkin   Bearer secret; reports in, commands and policies out
package agent

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

const ID = "agent"

// Channel implements app.Channel.
type Channel struct {
	a *app.App
}

func New() *Channel { return &Channel{} }

var computers = []core.Platform{core.Linux, core.MacOS, core.Windows}

func (c *Channel) Info() app.ChannelInfo {
	cmds := []string{core.CmdRefresh, core.CmdRunScript, core.CmdRestart, core.CmdShutdown, core.CmdLock, core.CmdMessage, core.CmdUnenroll}
	settings := []string{"scripts", "firewall", "disk_encryption", "screen_lock", "os_updates", "passcode"}
	info := app.ChannelInfo{ID: ID, Name: "Forest agent",
		Description: "A small program for Linux, macOS and Windows computers. Reports inventory, runs scripts and commands, checks and enforces settings.",
		Platforms:   computers, Commands: map[core.Platform][]string{}, Settings: map[core.Platform][]string{},
		Notes: []string{
			"The agent cannot erase a computer. On macOS and Windows, add native management for wipe and for settings the system only accepts from an MDM.",
			"Disk encryption and passcode rules are checked and reported; the agent does not turn encryption on by itself.",
		}}
	for _, p := range computers {
		info.Commands[p], info.Settings[p] = cmds, settings
	}
	return info
}

func (c *Channel) Start(ctx context.Context, a *app.App) error { c.a = a; return nil }
func (c *Channel) Operations(r *op.Registry)                   {}

func (c *Channel) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /agent/v1/enroll", c.handleEnroll)
	mux.HandleFunc("POST /agent/v1/checkin", c.handleCheckin)
	mux.HandleFunc("GET /agent/v1/download/{os}/{arch}", c.handleDownload)
}

func (c *Channel) Ready(ctx context.Context) bool { return c.a.PublicURL(ctx) != "" }

// Notify has nothing to push: the core already wakes the device's long poll.
func (c *Channel) Notify(ctx context.Context, d *core.Device, link *core.DeviceChannel) error {
	return nil
}

// binaries lists the agent builds available for download.
func (c *Channel) binaries() []string {
	entries, _ := os.ReadDir(c.a.Config.AgentDir)
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "forest-agent-") {
			out = append(out, e.Name())
		}
	}
	return out
}

func (c *Channel) Guide(ctx context.Context) (*app.Guide, error) {
	base := c.a.PublicURL(ctx)
	bins := c.binaries()
	g := &app.Guide{ID: ID, Title: "Computers with the Forest agent", Platforms: computers,
		Summary: "Install a small agent on Linux, macOS and Windows computers. No accounts or certificates from anyone else are needed."}
	g.Steps = []app.Step{
		{ID: "address", Title: "Server address", State: stepState(base != ""), Blocks: []app.Block{
			app.Status("Server address is set", base != "", base),
			app.Text("The agent connects to this address. Set it in the Forest setup guide if it is missing."),
		}},
		{ID: "binaries", Title: "Agent downloads", State: stepState(len(bins) > 0), Blocks: []app.Block{
			app.Status("Agent builds available on this server", len(bins) > 0, strings.Join(bins, ", ")),
			app.Text("The official container image ships the agent for every platform. If you built Forest yourself, run `make agents` and point `FOREST_AGENT_DIR` at the output."),
		}},
		{ID: "install", Title: "Install on a computer", Optional: true, Blocks: []app.Block{
			app.Text("Create an enrollment link under **Enrollment** and open it on the computer, or run the install command it shows. The computer appears under **Devices** within a few seconds."),
		}},
	}
	return g.Finish(), nil
}

func stepState(done bool) string {
	if done {
		return app.StepDone
	}
	return ""
}

func (c *Channel) Enrollment(ctx context.Context, tok *core.EnrollmentToken) ([]app.EnrollmentMethod, error) {
	base := c.a.PublicURL(ctx)
	unix := "curl -fsSL " + base + "/agent/install.sh | sudo sh -s -- " + tok.Secret
	win := "$env:FOREST_TOKEN='" + tok.Secret + "'; irm " + base + "/agent/install.ps1 | iex"
	return []app.EnrollmentMethod{
		{ID: "agent-linux", Channel: ID, Platforms: []core.Platform{core.Linux}, Title: "Install the Forest agent",
			Summary: "Run one command in a terminal.", Blocks: []app.Block{
				app.Text("Open a terminal on the computer and run:"), app.Copy("Install command", unix),
				app.Text("It downloads the agent from this server, installs it as a system service and enrolls the computer.")}},
		{ID: "agent-macos", Channel: ID, Platforms: []core.Platform{core.MacOS}, Title: "Install the Forest agent",
			Summary: "Run one command in Terminal. Adds inventory and scripts; works alongside Apple management.", Blocks: []app.Block{
				app.Text("Open **Terminal** and run:"), app.Copy("Install command", unix)}},
		{ID: "agent-windows", Channel: ID, Platforms: []core.Platform{core.Windows}, Title: "Install the Forest agent",
			Summary: "Run one command in PowerShell as administrator. Works on every edition, including Home.", Blocks: []app.Block{
				app.Text("Right-click **Start**, choose **Terminal (Admin)** and run:"), app.Copy("Install command", win)}},
	}, nil
}

// ---- protocol ----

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
	Facts    *core.Facts     `json:"facts,omitempty"`
	Software []core.Software `json:"software,omitempty"` // full list; omit when unchanged
	Results  []CommandResult `json:"results,omitempty"`
	Policies []PolicyReport  `json:"policies,omitempty"`
	// PolicyHash is the hash the agent last received; the server sends
	// policies again only when the desired set differs.
	PolicyHash string `json:"policy_hash,omitempty"`
	// WaitSeconds asks the server to hold the request open until there is work (long poll).
	WaitSeconds int `json:"wait_seconds,omitempty"`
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

type CheckinResponse struct {
	Commands []Command `json:"commands"`
	// Policies is the full desired set, present only when PolicyHash changed.
	// A present but empty list means "remove everything you enforced".
	Policies        *[]Policy `json:"policies,omitempty"`
	PolicyHash      string    `json:"policy_hash"`
	IntervalSeconds int       `json:"interval_seconds"` // how long to wait before the next check-in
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

type linkState struct {
	SecretHash string `json:"secret_hash"`
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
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
	if !readJSON(w, r, &req) {
		return
	}
	if req.InstallID == "" || !contains(computers, req.Platform) {
		fail(w, 400, "bad_request", "install_id and a platform of linux, macos or windows are required")
		return
	}
	tok, err := c.a.Store.EnrollmentTokenBySecret(r.Context(), req.Token)
	if err != nil || !tok.Usable() {
		fail(w, 403, "bad_token", "this enrollment link is not valid any more")
		return
	}
	reenroll := false
	if link, err := c.a.Store.ChannelLink(r.Context(), ID, req.InstallID); err == nil {
		var st linkState
		_ = json.Unmarshal(link.State, &st)
		if req.PreviousSecret == "" || st.SecretHash == "" ||
			subtle.ConstantTimeCompare([]byte(st.SecretHash), []byte(app.HashSecret(req.PreviousSecret))) != 1 {
			fail(w, 409, "already_enrolled", "this install id is already enrolled; a reinstalled agent must start with a new install id")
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
		fail(w, 500, "internal", "enrollment failed")
		return
	}
	writeJSON(w, 200, EnrollResponse{DeviceID: d.ID, Secret: secret})
}

// authenticate resolves the device behind a check-in.
func (c *Channel) authenticate(r *http.Request) (*core.DeviceChannel, bool) {
	secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	installID := r.Header.Get("X-Forest-Install")
	if secret == "" || installID == "" {
		return nil, false
	}
	link, err := c.a.Store.ChannelLink(r.Context(), ID, installID)
	if err != nil {
		return nil, false
	}
	var st linkState
	_ = json.Unmarshal(link.State, &st)
	if st.SecretHash == "" || subtle.ConstantTimeCompare([]byte(st.SecretHash), []byte(app.HashSecret(secret))) != 1 {
		return nil, false
	}
	return link, true
}

func (c *Channel) handleCheckin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	link, ok := c.authenticate(r)
	if !ok {
		// 401 tells the agent it is no longer enrolled: it stops and waits to be re-enrolled.
		fail(w, 401, "unenrolled", "this computer is not enrolled")
		return
	}
	var req CheckinRequest
	if !readJSON(w, r, &req) {
		return
	}
	deviceID := link.DeviceID
	c.a.Seen(ctx, deviceID, ID)

	for _, res := range req.Results {
		cmd, err := c.a.Store.Command(ctx, res.ID)
		if err != nil || cmd.DeviceID != deviceID {
			continue
		}
		status := core.CmdSucceeded
		if !res.OK {
			status = core.CmdFailed
		}
		if err := c.a.FinishCommand(ctx, res.ID, status, core.ScriptResult{ExitCode: res.ExitCode, Output: res.Output}, res.Error); err != nil {
			c.a.Log.Error("finish command", "err", err)
		}
		if cmd.Type == core.CmdUnenroll && res.OK {
			if err := c.a.Unenrolled(ctx, ID, link.ExternalID); err != nil {
				c.a.Log.Error("unenroll", "err", err)
			}
			writeJSON(w, 200, CheckinResponse{Commands: []Command{}})
			return
		}
	}
	for _, p := range req.Policies {
		status := core.PolicyApplied
		if !p.OK {
			status = core.PolicyFailed
		}
		if err := c.a.ReportPolicy(ctx, deviceID, p.ID, ID, p.Version, status, p.Detail); err != nil && !errors.Is(err, store.ErrNotFound) {
			c.a.Log.Warn("report policy", "err", err)
		}
	}
	if req.Software != nil {
		if err := c.a.Store.ReplaceSoftware(ctx, deviceID, req.Software); err != nil {
			c.a.Log.Error("software", "err", err)
		}
	}
	if req.Facts != nil {
		if err := c.a.UpdateFacts(ctx, deviceID, ID, *req.Facts); err != nil {
			c.a.Log.Error("facts", "err", err)
		}
	}

	resp, err := c.work(ctx, deviceID, req.PolicyHash)
	if err != nil {
		c.a.Log.Error("agent checkin", "err", err)
		fail(w, 500, "internal", "check-in failed")
		return
	}
	// Long poll: nothing to do yet, so wait for a wake-up, checking the
	// database now and then in case another replica queued the work.
	if wait := min(req.WaitSeconds, 50); wait > 0 && len(resp.Commands) == 0 && resp.Policies == nil {
		deadline := time.Now().Add(time.Duration(wait) * time.Second)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			c.a.WaitWake(ctx, deviceID, min(5*time.Second, time.Until(deadline)))
			if resp, err = c.work(ctx, deviceID, req.PolicyHash); err != nil || len(resp.Commands) > 0 || resp.Policies != nil {
				break
			}
		}
		if err != nil {
			fail(w, 500, "internal", "check-in failed")
			return
		}
	}
	writeJSON(w, 200, resp)
}

// work gathers what the device should do now: queued commands and, if the
// desired policy set changed since policyHash, the policies.
func (c *Channel) work(ctx context.Context, deviceID, policyHash string) (*CheckinResponse, error) {
	resp := &CheckinResponse{Commands: []Command{}, IntervalSeconds: 60}
	cmds, err := c.a.ClaimCommands(ctx, deviceID, ID, 20)
	if err != nil {
		return nil, err
	}
	for _, cmd := range cmds {
		resp.Commands = append(resp.Commands, Command{ID: cmd.ID, Type: cmd.Type, Payload: cmd.Payload})
	}
	desired, err := c.a.DesiredPolicies(ctx, deviceID, ID)
	if err != nil {
		return nil, err
	}
	pols := make([]Policy, 0, len(desired))
	for _, d := range desired {
		pols = append(pols, Policy{ID: d.ID, Name: d.Name, Version: d.Version, Priority: d.Priority, Settings: d.Settings, Spec: d.Spec})
	}
	b, _ := json.Marshal(pols)
	resp.PolicyHash = app.HashSecret(string(b))[:16]
	if resp.PolicyHash != policyHash {
		resp.Policies = &pols
	}
	return resp, nil
}

// handleDownload serves an agent build: /agent/v1/download/linux/amd64.
func (c *Channel) handleDownload(w http.ResponseWriter, r *http.Request) {
	goos, arch := r.PathValue("os"), r.PathValue("arch")
	name := "forest-agent-" + goos + "-" + arch
	if goos == "windows" {
		name += ".exe"
	}
	if strings.ContainsAny(goos+arch, "/\\.") {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(c.a.Config.AgentDir, name)
	if _, err := os.Stat(path); err != nil {
		fail(w, 404, "not_found", "no agent build for "+goos+"/"+arch+" on this server")
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeFile(w, r, path)
}

func contains[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
