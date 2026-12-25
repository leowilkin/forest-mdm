// Package agent is the server side of the Forest agent channel: a small
// program installed on Linux, macOS and Windows computers that checks in over
// HTTPS, reports inventory, runs commands and enforces policy. It is the only
// channel for Linux and complements native MDM on macOS and Windows.
//
// The agent itself is internal/agentd; the JSON both sides exchange is
// internal/agentd/wire. docs/agent.md describes the protocol.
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
}

type fileHash struct {
	size    int64
	modTime time.Time
	sum     string
}

func New() *Channel { return &Channel{hashes: map[string]fileHash{}} }

var computers = []core.Platform{core.Linux, core.MacOS, core.Windows}

func (c *Channel) Info() app.ChannelInfo {
	cmds := []string{core.CmdRefresh, core.CmdRunScript, core.CmdRestart, core.CmdShutdown, core.CmdLock, core.CmdMessage, core.CmdUnenroll}
	info := app.ChannelInfo{ID: ID, Name: "Forest agent",
		Description: "A small program for Linux, macOS and Windows computers. Reports inventory, runs scripts and commands, checks settings and enforces the ones it safely can.",
		Platforms:   computers, Commands: map[core.Platform][]string{}, Settings: map[core.Platform][]string{},
		Notes: []string{
			"Scripts run as root on Linux and macOS and as SYSTEM on Windows. A policy script runs once per version of its text, and again on its interval if it has one.",
			"Enforced on Linux: the firewall is turned on when ufw or firewalld is installed (SSH and the ports in use stay open); automatic updates on apt and dnf systems; the GNOME screen lock. With only nftables or iptables, another package manager or another desktop, the agent checks and reports.",
			"Enforced on macOS: the firewall and automatic updates. The screen lock is only checked, because macOS takes that setting from the user or from Apple management. The lock command works only on a Mac that asks for its password as soon as the display turns off.",
			"Enforced on Windows: Windows Defender Firewall, automatic updates and the screen lock after idle time, through local policy.",
			"Checked and reported, never changed: disk encryption (LUKS, FileVault, BitLocker) on every platform, and password rules on Linux and Windows. The agent does not check password rules on macOS; use Apple management for those.",
			"The agent never turns a firewall off and cannot erase a computer. On macOS and Windows, add native management for wipe and for settings the system only accepts from an MDM.",
		}}
	for _, p := range computers {
		info.Commands[p], info.Settings[p] = cmds, wire.Settings(p)
	}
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
			app.Copy("Windows, in an elevated PowerShell", windowsInstallCommand(base, "TOKEN")))
	}
	install.Blocks = append(install.Blocks,
		app.Text("The command downloads the agent, installs it as a system service (systemd or OpenRC, a LaunchDaemon, a Windows service) and enrolls the computer. It needs root or an administrator, and `curl` or `wget` on Linux."),
		app.Status("Computers enrolled with the agent", enrolled > 0, countText(enrolled, online)))
	if enrolled == 0 {
		install.Blocks = append(install.Blocks, app.Wait("Waiting for the first computer to enroll"))
	}

	verify := app.Step{ID: "verify", Title: "Check, update and remove", Optional: true, Blocks: []app.Block{
		app.Text("**Check.** A new computer appears under **Devices** within seconds and its inventory fills in within a minute. On the computer itself:"),
		app.Copy("Linux and macOS", "sudo forest-agent status"),
		app.Copy("Windows (elevated)", "& \"$env:ProgramFiles\\Forest\\forest-agent.exe\" status"),
		app.Text("**Update.** Run the install command again on the computer, with or without a token. An enrolled computer keeps its enrollment and its record; only the program is replaced."),
		app.Text("**Remove.** Send the *Unenroll* command from the device page, or run `sudo forest-agent uninstall` on the computer. Both undo the settings the agent put in place where that is safe (a firewall it turned on stays on) and remove the service."),
		app.Text("What the agent collects, what it enforces on each system and how it talks to this server is written down in `docs/agent.md`."),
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
	return []app.EnrollmentMethod{
		{ID: "agent-linux", Channel: ID, Platforms: []core.Platform{core.Linux}, Title: "Install the Forest agent",
			Summary: "Run one command in a terminal.", Blocks: []app.Block{
				app.Text("Open a terminal on the computer and run:"), app.Copy("Install command", unix),
				app.Text("It downloads the agent from this server, checks the download, installs it as a system service and enrolls the computer. It needs `sudo` and `curl`."), again}},
		{ID: "agent-macos", Channel: ID, Platforms: []core.Platform{core.MacOS}, Title: "Install the Forest agent",
			Summary: "Run one command in Terminal. Adds inventory and scripts; works alongside Apple management.", Blocks: []app.Block{
				app.Text("Open **Terminal** and run the command. It asks for the password of an administrator of this Mac."), app.Copy("Install command", unix), again}},
		{ID: "agent-windows", Channel: ID, Platforms: []core.Platform{core.Windows}, Title: "Install the Forest agent",
			Summary: "Run one command in PowerShell as administrator. Works on every edition, including Home.", Blocks: []app.Block{
				app.Text("Right-click **Start**, choose **Terminal (Admin)** and run:"), app.Copy("Install command", win), again}},
	}, nil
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
		fail(w, 500, "internal", "enrollment failed")
		return
	}
	writeJSON(w, 200, EnrollResponse{DeviceID: d.ID, Secret: secret})
}

// authenticate resolves the device behind a check-in.
func (c *Channel) authenticate(r *http.Request) (*core.DeviceChannel, bool) {
	secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	installID := r.Header.Get(wire.HeaderInstall)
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
		unenrolled(w)
		return
	}
	var req CheckinRequest
	if !readJSON(w, r, maxCheckinBody, &req) {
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
	if wait := min(req.WaitSeconds, wire.MaxWaitSeconds); wait > 0 && len(resp.Commands) == 0 && resp.Policies == nil {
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

// unenrolled is the 401 that tells an agent it is no longer enrolled: it
// stops working and waits to be enrolled again.
func unenrolled(w http.ResponseWriter) {
	fail(w, 401, wire.ErrorUnenrolled, "this computer is not enrolled")
}

// handleStatus tells an agent whether its credentials are still good. Unlike
// a check-in it hands out no work, so the installer can ask before deciding
// whether a computer needs to enroll again.
func (c *Channel) handleStatus(w http.ResponseWriter, r *http.Request) {
	link, ok := c.authenticate(r)
	if !ok {
		unenrolled(w)
		return
	}
	writeJSON(w, 200, wire.StatusResponse{DeviceID: link.DeviceID})
}

// handleLeave is `forest-agent uninstall` saying goodbye.
func (c *Channel) handleLeave(w http.ResponseWriter, r *http.Request) {
	link, ok := c.authenticate(r)
	if !ok {
		unenrolled(w)
		return
	}
	if err := c.a.Unenrolled(r.Context(), ID, link.ExternalID); err != nil && !errors.Is(err, store.ErrNotFound) {
		c.a.Log.Error("agent leave", "err", err)
		fail(w, 500, "internal", "could not record that the agent was removed")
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
