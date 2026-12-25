package android

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"google.golang.org/api/androidmanagement/v1"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

// SyncResult says what one read of the device list changed.
type SyncResult struct {
	Devices  int `json:"devices" jsonschema:"devices Google lists for the enterprise"`
	Enrolled int `json:"enrolled" jsonschema:"devices that were new to Forest"`
	Updated  int `json:"updated" jsonschema:"known devices whose report had changed"`
	Removed  int `json:"removed" jsonschema:"devices that are gone from Google and were marked unenrolled"`
	Rejected int `json:"rejected" jsonschema:"devices removed again because their enrollment link was revoked, expired or used up"`
}

type lastSync struct {
	At      core.Time `json:"at"`
	Problem string    `json:"problem,omitempty"`
}

// A device that turns up with an enrollment link that no longer works is only
// removed again if it enrolled this recently. An older one is a device Forest
// lost track of (its record was deleted, or the server was restored), and
// erasing it for that would be wrong.
const rejectWindow = time.Hour

// loop reads the device list on an interval. Every replica runs it; a lease in
// the database lets one of them do the work each round, and the work itself is
// idempotent, so a lost lease costs a duplicate read and nothing else.
func (c *Channel) loop(ctx context.Context) {
	every := c.opt.SyncInterval
	if every == 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !c.Ready(ctx) {
			continue
		}
		if ok, err := c.a.Store.KVAcquire(ctx, bucketState, "sync_lease", c.holder, 3*every); err != nil || !ok {
			continue
		}
		sctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		if _, err := c.SyncNow(sctx); err != nil && ctx.Err() == nil {
			c.a.Log.Warn("android: sync failed", "err", err)
		}
		cancel()
	}
}

func listDevices(ctx context.Context, cl *client) ([]*androidmanagement.Device, error) {
	var out []*androidmanagement.Device
	err := cl.svc.Enterprises.Devices.List(cl.enterprise).PageSize(100).Pages(ctx, func(r *androidmanagement.ListDevicesResponse) error {
		out = append(out, r.Devices...)
		return nil
	})
	return out, err
}

// SyncNow reads the enterprise's devices from Google and reconciles Forest
// with them: new devices are enrolled, known ones get fresh inventory and
// policy results, and devices Google no longer lists are marked unenrolled.
func (c *Channel) SyncNow(ctx context.Context) (*SyncResult, error) {
	res, err := c.sync(ctx)
	ls := lastSync{At: core.Now()}
	if err != nil {
		ls.Problem = explain(err, c.a.Setting(ctx, setProject)).Message
	}
	raw, _ := json.Marshal(ls)
	_ = c.a.Store.KVSet(ctx, bucketState, "last_sync", raw)
	return res, err
}

func (c *Channel) sync(ctx context.Context) (*SyncResult, error) {
	cl, err := c.bound(ctx)
	if err != nil {
		return nil, err
	}
	c.pollOperations(ctx, cl)

	listed, err := listDevices(ctx, cl)
	if err != nil {
		return nil, err
	}
	known, _, err := c.a.Store.Devices(ctx, store.DeviceFilter{Channel: ID})
	if err != nil {
		return nil, err
	}
	links := map[string]string{} // external id -> Forest device id
	for _, d := range known {
		for _, l := range d.Channels {
			if l.Channel == ID {
				links[l.ExternalID] = d.ID
			}
		}
	}

	res := &SyncResult{}
	present := map[string]bool{}
	for _, g := range listed {
		ext := path.Base(g.Name)
		if g.State == "DELETED" {
			continue // being removed: treated as gone below
		}
		res.Devices++
		present[ext] = true
		deviceID, isKnown := links[ext]
		if !isKnown {
			if g.State == "PROVISIONING" {
				continue // still in the setup wizard; it has nothing to report yet
			}
			d, rejected, err := c.enrollNew(ctx, cl, g)
			if err != nil {
				c.a.Log.Warn("android: enroll device", "device", ext, "err", err)
				continue
			}
			if rejected {
				res.Rejected++
				res.Devices--
				continue
			}
			deviceID = d.ID
			res.Enrolled++
		}
		if c.report(ctx, deviceID, ext, g) && isKnown {
			res.Updated++
		}
		if err := c.applyPolicy(ctx, cl, deviceID, ext, g); err != nil {
			c.a.Log.Warn("android: apply policy", "device", deviceID, "err", err)
		}
	}
	// The whole list was read without error, so a linked device that is not
	// in it has left the enterprise.
	for ext, deviceID := range links {
		if present[ext] {
			continue
		}
		c.forget(ctx, cl, deviceID, ext)
		res.Removed++
	}
	c.cleanupTokens(ctx, cl)
	return res, nil
}

// forget records that a device left the enterprise and removes its policy.
func (c *Channel) forget(ctx context.Context, cl *client, deviceID, ext string) {
	if err := c.a.Unenrolled(ctx, ID, ext); err != nil && !errors.Is(err, store.ErrNotFound) {
		c.a.Log.Warn("android: unenroll", "device", deviceID, "err", err)
	}
	if _, err := cl.svc.Enterprises.Policies.Delete(policyName(cl, deviceID)).Context(ctx).Do(); err != nil && !isNotFound(err) {
		c.a.Log.Debug("android: delete policy", "device", deviceID, "err", err)
	}
}

// enrollNew creates the Forest record for a device Google lists and Forest
// does not know. The device name comes from Google's authenticated API, and
// so does the enrollment token data that ties the device to a Forest link:
// nothing here is taken from the device's word.
//
// A device that was erased and enrolled again gets a new name from Google and
// therefore a new Forest record; the old one is marked unenrolled when its
// name disappears from the list.
func (c *Channel) enrollNew(ctx context.Context, cl *client, g *androidmanagement.Device) (d *core.Device, rejected bool, err error) {
	ext := path.Base(g.Name)
	var tok *core.EnrollmentToken
	stale := false
	var data tokenData
	if g.EnrollmentTokenData != "" && json.Unmarshal([]byte(g.EnrollmentTokenData), &data) == nil && data.ForestToken != "" {
		t, err := c.a.Store.EnrollmentToken(ctx, data.ForestToken)
		switch {
		case err == nil && t.Usable():
			tok = t
		case err == nil || errors.Is(err, store.ErrNotFound):
			stale = true
		default:
			return nil, false, err
		}
	}
	req := app.EnrollRequest{Channel: ID, ExternalID: ext, Platform: core.Android, Name: deviceLabel(g), Token: tok}
	if hw := g.HardwareInfo; hw != nil {
		req.Serial, req.Model, req.Manufacturer = hw.SerialNumber, hw.Model, hw.Manufacturer
	}
	if sw := g.SoftwareInfo; sw != nil {
		req.OSVersion = sw.AndroidVersion
	}
	req.State, _ = json.Marshal(linkState{Name: g.Name, Mode: g.ManagementMode})

	if !stale {
		d, err = c.a.Enroll(ctx, req)
		var oe *op.Error
		if err == nil || !errors.As(err, &oe) || oe.Status != 403 {
			return d, false, err
		}
		// The link ran out of uses between the check and the count.
	}
	enrolledAt, perr := time.Parse(time.RFC3339, g.EnrollmentTime)
	if perr == nil && time.Since(enrolledAt) < rejectWindow {
		c.a.Log.Warn("android: removing a device that enrolled with a link that is no longer valid", "device", ext)
		_, err := cl.svc.Enterprises.Devices.Delete(g.Name).WipeReasonMessage("This enrollment code is no longer valid. Ask your administrator for a new one.").Context(ctx).Do()
		if err != nil && !isNotFound(err) {
			return nil, false, err
		}
		return nil, true, nil
	}
	// Managed for a while already: adopt it without counting a use.
	req.Token = nil
	d, err = c.a.Enroll(ctx, req)
	return d, false, err
}

func deviceLabel(g *androidmanagement.Device) string {
	hw := g.HardwareInfo
	if hw == nil {
		return "Android device"
	}
	maker := firstNonEmpty(hw.Brand, hw.Manufacturer)
	if maker != "" && !strings.HasPrefix(strings.ToLower(hw.Model), strings.ToLower(maker)) {
		return strings.TrimSpace(strings.ToUpper(maker[:1]) + maker[1:] + " " + hw.Model)
	}
	return firstNonEmpty(hw.Model, "Android device")
}

// report stores the device's inventory if its report changed since the last
// one processed. It returns true when something was stored.
func (c *Channel) report(ctx context.Context, deviceID, ext string, g *androidmanagement.Device) bool {
	seen := fmt.Sprintf("%s|%s|%s|%s|%d|%t", g.LastStatusReportTime, g.LastPolicySyncTime, g.State, g.AppliedState, g.AppliedPolicyVersion, g.PolicyCompliant)
	c.work.Lock()
	st, err := c.loadState(ctx, ext)
	if err != nil || st.Seen == seen {
		c.work.Unlock()
		return false
	}
	st.Seen, st.Name, st.Mode = seen, g.Name, firstNonEmpty(g.ManagementMode, st.Mode)
	err = c.saveState(ctx, ext, st)
	c.work.Unlock()
	if err != nil {
		c.a.Log.Warn("android: save device state", "device", deviceID, "err", err)
	}
	if g.ApplicationReports != nil {
		if err := c.a.Store.ReplaceSoftware(ctx, deviceID, software(g)); err != nil {
			c.a.Log.Warn("android: software", "device", deviceID, "err", err)
		}
	}
	if err := c.a.UpdateFacts(ctx, deviceID, ID, facts(g)); err != nil {
		c.a.Log.Warn("android: facts", "device", deviceID, "err", err)
	}
	return true
}

func ptr[T any](v T) *T { return &v }

// facts maps Google's device resource onto Forest's inventory. Fields Google
// did not report are left alone.
func facts(g *androidmanagement.Device) core.Facts {
	f := core.Facts{OSName: "Android", Extra: map[string]any{}}
	extra := func(k, v string) {
		if v != "" {
			f.Extra["android_"+k] = v
		}
	}
	if sw := g.SoftwareInfo; sw != nil {
		f.OSVersion, f.OSBuild, f.Kernel = sw.AndroidVersion, sw.AndroidBuildNumber, sw.DeviceKernelVersion
		extra("security_patch_level", sw.SecurityPatchLevel)
		extra("device_policy_version", sw.AndroidDevicePolicyVersionName)
		extra("bootloader", sw.BootloaderVersion)
		if u := sw.SystemUpdateInfo; u != nil {
			switch u.UpdateStatus {
			case "UP_TO_DATE":
				f.UpdatesPending = ptr(0)
			case "UNKNOWN_UPDATE_AVAILABLE", "SECURITY_UPDATE_AVAILABLE", "OS_UPDATE_AVAILABLE":
				f.UpdatesPending = ptr(1)
			}
			extra("update_status", u.UpdateStatus)
		}
	}
	if hw := g.HardwareInfo; hw != nil {
		f.CPU = hw.Hardware
		extra("brand", hw.Brand)
		extra("baseband", hw.DeviceBasebandVersion)
		extra("enterprise_specific_id", hw.EnterpriseSpecificId)
	}
	if m := g.MemoryInfo; m != nil {
		f.MemoryBytes, f.DiskTotalBytes = m.TotalRam, m.TotalInternalStorage
	}
	// Events are reported oldest first; the last measurement is the current one.
	for _, e := range g.MemoryEvents {
		if e.EventType == "INTERNAL_STORAGE_MEASURED" {
			f.DiskFreeBytes = e.ByteCount
		}
	}
	for _, e := range g.PowerManagementEvents {
		if e.EventType == "BATTERY_LEVEL_COLLECTED" {
			f.BatteryPercent = ptr(int(e.BatteryLevel + 0.5))
		}
	}
	if s := g.DeviceSettings; s != nil {
		f.DiskEncrypted = ptr(s.IsEncrypted)
		f.PasscodeSet = ptr(s.IsDeviceSecure)
		f.Extra["android_adb_enabled"] = s.AdbEnabled
		f.Extra["android_developer_settings_enabled"] = s.DevelopmentSettingsEnabled
		f.Extra["android_unknown_sources_enabled"] = s.UnknownSourcesEnabled
		f.Extra["android_verify_apps_enabled"] = s.VerifyAppsEnabled
		extra("encryption_status", s.EncryptionStatus)
	}
	switch g.ManagementMode {
	case "DEVICE_OWNER":
		f.Supervised = ptr(true)
	case "PROFILE_OWNER":
		f.Supervised = ptr(false)
	}
	if p := g.SecurityPosture; p != nil {
		switch p.DevicePosture {
		case "SECURE":
			f.Rooted = ptr(false)
		case "POTENTIALLY_COMPROMISED":
			f.Rooted = ptr(true)
		}
		extra("security_posture", p.DevicePosture)
	}
	if n := g.NetworkInfo; n != nil {
		f.IMEI = n.Imei
		if n.WifiMacAddress != "" {
			f.MACAddresses = []string{n.WifiMacAddress}
		}
		extra("meid", n.Meid)
		extra("carrier", n.NetworkOperatorName)
		for _, t := range n.TelephonyInfos {
			if t.PhoneNumber != "" && f.PhoneNumber == "" {
				f.PhoneNumber = t.PhoneNumber
			}
		}
	}
	extra("management_mode", g.ManagementMode)
	extra("ownership", g.Ownership)
	extra("state", g.State)
	extra("applied_state", g.AppliedState)
	extra("last_status_report", g.LastStatusReportTime)
	extra("last_policy_sync", g.LastPolicySyncTime)
	if g.ApiLevel > 0 {
		f.Extra["android_api_level"] = g.ApiLevel
	}
	f.Extra["android_policy_compliant"] = g.PolicyCompliant
	return f
}

func software(g *androidmanagement.Device) []core.Software {
	out := make([]core.Software, 0, len(g.ApplicationReports))
	for _, a := range g.ApplicationReports {
		if a.State != "" && a.State != "INSTALLED" {
			continue
		}
		src := "apk"
		switch {
		case a.ApplicationSource == "INSTALLED_FROM_PLAY_STORE":
			src = "store"
		case strings.HasPrefix(a.ApplicationSource, "SYSTEM_APP"):
			src = "system"
		}
		out = append(out, core.Software{Name: firstNonEmpty(a.DisplayName, a.PackageName), Version: a.VersionName, Source: src, BundleID: a.PackageName})
	}
	return out
}
