package android

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"

	"google.golang.org/api/androidmanagement/v1"

	"forestmdm/internal/core"
)

// Library apps on Android Enterprise devices.
//
// Google installs only Google Play apps itself. An APK from Forest's app
// library goes into the device's policy as a CUSTOM app, and the Forest
// companion app, which holds the COMPANION_APP role, downloads it from Forest
// and hands it to Android Device Policy through the AMAPI SDK. The companion
// learns what to install from its managed configuration, which Forest writes
// into the same policy: a JSON list of package, version code, download URL,
// SHA-256 and size. Whether an install worked is read back from Google's
// application reports, like everything else Forest knows about the device.

// packageName matches an Android application id.
var packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

// library collects the library APKs the device's desired policies list.
func (c *Channel) library(ctx context.Context, deviceID string, st *linkState) (library, error) {
	lib := library{Apps: map[string]customApp{}, Installed: st.Installed, Companion: c.a.Setting(ctx, setCompanion),
		WorkProfile: st.Mode == "PROFILE_OWNER"}
	targets, err := c.a.DesiredApps(ctx, deviceID, ID)
	if err != nil {
		return lib, err
	}
	for _, t := range targets {
		v := t.Version
		if t.App.Kind != core.AppKindAPK || v.Signing == nil || v.Signing.CertSHA256 == "" {
			continue
		}
		cert, err := hex.DecodeString(v.Signing.CertSHA256)
		if err != nil {
			continue
		}
		code, _ := strconv.ParseInt(v.Build, 10, 64)
		lib.Apps[t.App.ID] = customApp{AppID: t.App.ID, VersionID: v.ID, Package: t.App.Identifier, VersionCode: code,
			URL: c.a.AppDownloadURL(ctx, v), SHA256: v.SHA256, Size: v.Size, Cert: base64.StdEncoding.EncodeToString(cert)}
	}
	return lib, nil
}

// reportApps records where the device stands with each library app. It
// returns true if st changed.
func (c *Channel) reportApps(ctx context.Context, deviceID string, lib library, st *linkState, g *androidmanagement.Device) bool {
	changed := false
	for _, ca := range lib.Apps {
		status, detail := core.AppInstalling, "waiting for the Forest companion app to install it"
		have, installed := st.Installed[ca.Package]
		switch {
		case lib.WorkProfile:
			status, detail = core.AppFailed, "this device is managed through a work profile; Google installs apps from outside Google Play only on fully managed devices"
		case lib.Companion == "":
			status, detail = core.AppFailed, "the Forest companion app is not set up; enter its package name in Forest's Android settings"
		case installed && have == ca.VersionCode:
			status, detail = core.AppInstalled, ""
		case installed && have > ca.VersionCode:
			status, detail = core.AppFailed, fmt.Sprintf("the device has a newer build (%d) than the one it should have; Android does not install an older build over a newer one. Remove the app from the device or stop pinning the older version.", have)
		case g != nil:
			for _, nc := range g.NonComplianceDetails {
				if nc.PackageName == ca.Package && nc.NonComplianceReason != "PENDING" && nc.NonComplianceReason != "APP_NOT_INSTALLED" {
					status, detail = core.AppFailed, nonComplianceLine(nc)
				}
			}
		}
		sig := fmt.Sprintf("%s|%s|%s", ca.VersionID, status, detail)
		key := "app:" + ca.AppID
		if st.Reported[key] == sig {
			continue
		}
		if err := c.a.ReportAppInstall(ctx, deviceID, ca.AppID, ca.VersionID, status, detail); err != nil {
			c.a.Log.Warn("android: report app", "device", deviceID, "app", ca.AppID, "err", err)
			continue
		}
		if st.Reported == nil {
			st.Reported = map[string]string{}
		}
		st.Reported[key] = sig
		changed = true
	}
	return changed
}
