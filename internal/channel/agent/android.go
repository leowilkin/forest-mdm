package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/store"
)

// The Forest Android agent is an app (android/ in the repository) that
// becomes the device owner of a factory-reset device through QR
// provisioning. It speaks the agent protocol, and on top of it receives the
// library apps it should install (wire.App) and reports on them
// (wire.AppReport).

// AndroidAPK is the file name of the Android agent in FOREST_AGENT_DIR.
const AndroidAPK = "forest-agent-android.apk"

// androidPath is where devices download the Android agent while they are
// being set up. It needs no credentials: the setup screen has none.
const androidPath = "/agent/android.apk"

// androidAdmin is the device admin receiver inside the app, relative to its
// package, as Android's provisioning extras name it.
const androidAdmin = ".AdminReceiver"

var androidCommands = []string{core.CmdRefresh, core.CmdLock, core.CmdRestart, core.CmdWipe, core.CmdMessage, core.CmdUnenroll}

var androidNotes = []string{
	"Android: the Forest agent app becomes device owner when a factory-reset device scans the enrollment QR code on its first screen. It works without Google services, so it also covers devices Android Enterprise cannot. A device that is already set up cannot be enrolled this way; Android allows a device owner only during first setup.",
	"Android apps: the agent downloads APKs from the Forest app library and installs them silently, and installs each new version as it is uploaded. Android refuses an update signed with a different certificate and refuses to go back to an older version; Forest checks the first when an APK is uploaded and the agent reports the second.",
	"Android kiosk: with a kiosk policy the agent pins the device to the listed apps with Android's lock task mode and makes itself the home screen, so the device starts into the app. Apps listed by package name must already be on the device.",
	"Android settings: passcode rules, the screen lock timeout, automatic system updates and these restrictions are enforced: camera, screenshots, factory reset, adding accounts, USB file transfer, unknown sources, developer options, Bluetooth and tethering. Wi-Fi networks and custom Android Management API policies are not; those come from Android Enterprise.",
	"Unenroll on Android removes the Forest agent as device owner and leaves the apps it installed. Wipe erases the device and returns it to the first setup screen.",
}

// androidBuild caches what the Android agent APK says about itself.
type androidBuild struct {
	mu       sync.Mutex
	size     int64
	modTime  time.Time
	pkg      string
	checksum string
	err      error
}

// androidAgent reads the Android agent build: its package name and the
// signature checksum QR provisioning needs. The error says in words for the
// console why the server has no usable build.
func (c *Channel) androidAgent() (pkg, checksum string, err error) {
	path := filepath.Join(c.a.Config.AgentDir, AndroidAPK)
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", "", errors.New("this server has no Android agent build (" + AndroidAPK + " in " + c.a.Config.AgentDir + ")")
	}
	b := &c.android
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.size == st.Size() && b.modTime.Equal(st.ModTime()) {
		return b.pkg, b.checksum, b.err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	b.size, b.modTime = st.Size(), st.ModTime()
	b.pkg, b.checksum, b.err = app.APKSignatureChecksum(f, st.Size())
	if b.err != nil {
		b.err = errors.New("the Android agent build in " + c.a.Config.AgentDir + " cannot be read: " + b.err.Error())
	}
	return b.pkg, b.checksum, b.err
}

func (c *Channel) handleAndroidDownload(w http.ResponseWriter, r *http.Request) {
	if _, _, err := c.androidAgent(); err != nil {
		fail(w, 404, "not_found", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", `attachment; filename="`+AndroidAPK+`"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, filepath.Join(c.a.Config.AgentDir, AndroidAPK))
}

// Provisioning extras, from android.app.admin.DevicePolicyManager.
const (
	extraAdminComponent = "android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME"
	extraDownload       = "android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION"
	extraChecksum       = "android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM"
	extraKeepSystemApps = "android.app.extra.PROVISIONING_LEAVE_ALL_SYSTEM_APPS_ENABLED"
	extraAdminBundle    = "android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE"
	extraForestServer   = "forest_server"
	extraForestToken    = "forest_token"
)

// AndroidQR is the provisioning QR code payload for an enrollment token.
func AndroidQR(base, token, pkg, checksum string) string {
	b, _ := json.Marshal(map[string]any{
		extraAdminComponent: pkg + "/" + androidAdmin,
		extraDownload:       base + androidPath,
		extraChecksum:       checksum,
		extraKeepSystemApps: true,
		extraAdminBundle:    map[string]string{extraForestServer: base, extraForestToken: token},
	})
	return string(b)
}

// androidEnrollment is the QR code method, offered once the server has an
// Android agent build and an address.
func (c *Channel) androidEnrollment(base string, tok *core.EnrollmentToken) *app.EnrollmentMethod {
	m := &app.EnrollmentMethod{ID: "agent-android", Channel: ID, Platforms: []core.Platform{core.Android},
		Title: "Set up with the Forest agent (no Google)", Summary: "For a new or factory-reset phone or tablet. Scan a QR code on the first screen; works without Google services."}
	pkg, sum, err := c.androidAgent()
	if err != nil || base == "" {
		return nil // the guide says what is missing
	}
	m.Blocks = []app.Block{
		app.Text("1. Switch the device on, or factory-reset it. On the first screen (*Welcome* or *Hi there*), tap the same empty spot **six times**.\n2. A QR reader opens. If the device asks for Wi-Fi first, connect it.\n3. Scan this code. The device downloads the Forest agent from this server, makes it the device owner and enrolls."),
		app.QR("Scan from the device's first screen", AndroidQR(base, tok.Secret, pkg, sum)),
		app.Text("Android 7 and newer. A device that is already set up cannot be enrolled this way: Android lets an app become device owner only during first setup."),
	}
	if strings.HasPrefix(base, "http://") {
		m.Blocks = append(m.Blocks, app.Note("warning", "This server's address is not encrypted (`http://`). A release build of the Forest agent for Android only talks HTTPS, so devices set up from this code will not reach the server; only a debug build of the agent accepts plain HTTP, for test networks. Put Forest behind HTTPS before enrolling devices."))
	}
	return m
}

// libraryApps returns the library apps an Android device or a Mac should
// have, or nil for a device on another platform.
func (c *Channel) libraryApps(ctx context.Context, deviceID string) ([]wire.App, error) {
	d, err := c.a.Store.Device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	switch d.Platform {
	case core.Android:
	case core.MacOS:
		return c.macApps(ctx, deviceID)
	default:
		return nil, nil
	}
	targets, err := c.a.DesiredApps(ctx, deviceID, ID)
	if err != nil {
		return nil, err
	}
	out := []wire.App{}
	for _, t := range targets {
		if t.App.Kind != core.AppKindAPK {
			continue
		}
		v := t.Version
		code, _ := strconv.ParseInt(v.Build, 10, 64)
		minSDK, _ := strconv.Atoi(v.MinOS)
		wa := wire.App{ID: t.App.ID, Package: t.App.Identifier, Name: t.App.Name, VersionID: v.ID, Version: v.Version,
			VersionCode: code, MinSDK: minSDK, URL: c.a.AppDownloadURL(ctx, v), SHA256: v.SHA256, Size: v.Size}
		if v.Signing != nil {
			wa.CertSHA256 = v.Signing.CertSHA256
		}
		out = append(out, wa)
	}
	return out, nil
}

// macApps returns the Mac packages and disk images a Mac should have.
func (c *Channel) macApps(ctx context.Context, deviceID string) ([]wire.App, error) {
	targets, err := c.a.DesiredApps(ctx, deviceID, ID)
	if err != nil {
		return nil, err
	}
	out := []wire.App{}
	for _, t := range targets {
		if t.App.Kind != core.AppKindPKG && t.App.Kind != core.AppKindDMG {
			continue
		}
		v := t.Version
		out = append(out, wire.App{ID: t.App.ID, Kind: t.App.Kind, Package: t.App.Identifier, Name: t.App.Name,
			VersionID: v.ID, Version: v.Version, Label: v.Label, Mac: v.Mac,
			URL: c.a.AppDownloadURL(ctx, v), SHA256: v.SHA256, Size: v.Size})
	}
	return out, nil
}

// storeAppReports records what an agent says about library apps.
func (c *Channel) storeAppReports(ctx context.Context, deviceID string, reports []wire.AppReport) error {
	for _, r := range reports {
		switch r.Status {
		case core.AppInstalling, core.AppInstalled, core.AppFailed:
		default:
			continue
		}
		v, err := c.a.Store.AppVersion(ctx, r.VersionID)
		if errors.Is(err, store.ErrNotFound) {
			continue // deleted meanwhile
		}
		if err != nil {
			return err
		}
		if v.AppID != r.ID {
			continue
		}
		detail := r.Detail
		if len(detail) > 2000 {
			detail = strings.ToValidUTF8(detail[:2000], "")
		}
		if err := c.a.ReportAppInstall(ctx, deviceID, r.ID, r.VersionID, r.Status, detail); err != nil {
			return err
		}
	}
	return nil
}
