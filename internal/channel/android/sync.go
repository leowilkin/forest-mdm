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
	Held     int `json:"held" jsonschema:"devices in the enterprise that Forest did not enroll because their enrollment link no longer works and Forest has no record of them; android.status lists them and android.devices.accept or android.devices.remove settles each one"`
}

// HeldDevice is a device Google lists that Forest will not enroll on its own.
type HeldDevice struct {
	ID         string `json:"id" jsonschema:"Google's id for the device; pass it to android.devices.accept or android.devices.remove"`
	Name       string `json:"name"`
	Serial     string `json:"serial,omitempty"`
	Mode       string `json:"mode,omitempty" jsonschema:"DEVICE_OWNER (fully managed) or PROFILE_OWNER (work profile)"`
	EnrolledAt string `json:"enrolled_at,omitempty"`
	Reason     string `json:"reason"`
}

// errSyncBusy means another sync holds the lease.
var errSyncBusy = errors.New("another sync is running")

// syncLease is how long one sync may hold the lease before another replica
// may assume it died. It is longer than the longest sync is allowed to run.
const syncLease = 6 * time.Minute

type lastSync struct {
	At      core.Time `json:"at"`
	Problem string    `json:"problem,omitempty"`
}

// A device that turns up with an enrollment link that no longer works is
// removed again if it enrolled this recently. An older one may be a device
// Forest lost track of (the server was restored from a backup), and erasing it
// for that would be wrong, so it is held for an administrator to decide.
const rejectWindow = time.Hour

// loop reads the device list on an interval. Every replica runs it; a lease in
// the database lets one of them do the work each round.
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
		if _, err := c.syncOnce(ctx, 0); err != nil && !errors.Is(err, errSyncBusy) && ctx.Err() == nil {
			c.a.Log.Warn("android: sync failed", "err", err)
		}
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
//
// One sync runs at a time, in this process and across replicas: deciding
// whether a device may use an enrollment link, and removing one that may not,
// must not interleave with another sync counting the same link. SyncNow waits
// a short while for a sync that is already running and then gives up.
func (c *Channel) SyncNow(ctx context.Context) (*SyncResult, error) {
	res, err := c.syncOnce(ctx, 20*time.Second)
	if errors.Is(err, errSyncBusy) {
		return nil, op.Conflict("a sync is already running; try again in a moment")
	}
	return res, err
}

// syncOnce takes the sync lease, waiting up to wait for it, runs one sync and
// gives the lease back.
func (c *Channel) syncOnce(ctx context.Context, wait time.Duration) (*SyncResult, error) {
	deadline := time.Now().Add(wait)
	if wait <= 0 {
		if !c.syncing.TryLock() {
			return nil, errSyncBusy
		}
	} else {
		for !c.syncing.TryLock() {
			if time.Now().After(deadline) {
				return nil, errSyncBusy
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	defer c.syncing.Unlock()
	for {
		ok, err := c.a.Store.KVAcquire(ctx, bucketState, "sync_lease", c.holder, syncLease)
		if err != nil {
			return nil, err
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			return nil, errSyncBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	defer func() {
		// Released even if the caller went away, so the next sync need not
		// wait for the lease to run out.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := c.a.Store.KVRelease(rctx, bucketState, "sync_lease", c.holder); err != nil {
			c.a.Log.Warn("android: release sync lease", "err", err)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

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
	held := []HeldDevice{}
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
			d, verdict, err := c.enrollNew(ctx, cl, g)
			if err != nil {
				// Includes Forest refusing the enrollment, for example a link
				// made for one existing device that is already connected.
				c.a.Log.Warn("android: device not enrolled", "device", ext, "err", err)
				continue
			}
			switch verdict {
			case verdictRejected:
				res.Rejected++
				res.Devices--
				continue
			case verdictHeld:
				res.Held++
				held = append(held, heldDevice(g))
				continue
			case verdictWait:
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
	// Forget approvals and enrollment records of devices that no longer exist.
	if keys, err := c.a.Store.KVKeys(ctx, bucketKnown, ""); err == nil {
		for _, k := range keys {
			if !present[k] {
				_ = c.a.Store.KVDelete(ctx, bucketKnown, k)
			}
		}
	}
	raw, _ := json.Marshal(held)
	_ = c.a.Store.KVSet(ctx, bucketState, "held", raw)
	c.cleanupTokens(ctx, cl)
	return res, nil
}

// forget records that a device left the enterprise and removes its policy.
func (c *Channel) forget(ctx context.Context, cl *client, deviceID, ext string) {
	if err := c.a.Unenrolled(ctx, ID, ext); err != nil && !errors.Is(err, store.ErrNotFound) {
		c.a.Log.Warn("android: unenroll", "device", deviceID, "err", err)
	}
	_ = c.a.Store.KVDelete(ctx, bucketKnown, ext)
	if _, err := cl.svc.Enterprises.Policies.Delete(policyName(cl, deviceID)).Context(ctx).Do(); err != nil && !isNotFound(err) {
		c.a.Log.Debug("android: delete policy", "device", deviceID, "err", err)
	}
}

// What enrollNew decided about a device Forest does not know.
const (
	verdictEnrolled = iota
	verdictRejected // removed from the enterprise again
	verdictHeld     // left alone until an administrator decides
	verdictWait     // still in the setup wizard
)

const (
	knownEnrolled = "enrolled" // Forest enrolled this device itself
	knownAccepted = "accepted" // an administrator accepted it with android.devices.accept
)

func heldDevice(g *androidmanagement.Device) HeldDevice {
	h := HeldDevice{ID: path.Base(g.Name), Name: deviceLabel(g), Mode: g.ManagementMode, EnrolledAt: g.EnrollmentTime,
		Reason: "It enrolled with an enrollment link that is revoked, expired or used up, and Forest has no record of enrolling it."}
	if g.HardwareInfo != nil {
		h.Serial = g.HardwareInfo.SerialNumber
	}
	return h
}

// held returns the devices the last sync left for an administrator.
func (c *Channel) held(ctx context.Context) []HeldDevice {
	out := []HeldDevice{}
	if raw, err := c.a.Store.KVGet(ctx, bucketState, "held"); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

// enrollNew creates the Forest record for a device Google lists and Forest
// does not know. The device name comes from Google's authenticated API, and
// so does the enrollment token data that ties the device to a Forest link:
// nothing here is taken from the device's word.
//
// A device whose Forest link no longer works (revoked, expired, used up) is
// only taken in on evidence that it was legitimately enrolled before:
//
//   - Forest's own record that it enrolled this device (its Forest record was
//     deleted while Google still manages it), or an administrator's explicit
//     acceptance;
//   - it enrolled before an existing enterprise was connected with
//     android.enterprise.adopt, so the link belonged to an earlier server.
//
// Without that, a device that enrolled within the last hour is removed from
// the enterprise again, and an older one is held: it gets no Forest record
// and no Forest policy until an administrator accepts or removes it. A device
// enrolled without any Forest link data was enrolled with a token made
// directly with the project's credentials, and is taken in.
//
// A device that was erased and enrolled again gets a new name from Google and
// therefore a new Forest record; the old one is marked unenrolled when its
// name disappears from the list.
func (c *Channel) enrollNew(ctx context.Context, cl *client, g *androidmanagement.Device) (d *core.Device, verdict int, err error) {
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
			return nil, 0, err
		}
	}
	if g.State == "PROVISIONING" {
		// Still in the setup wizard, with nothing to report yet. A link that
		// is already known to be dead is refused now, not after setup.
		if stale && c.vouched(ctx, ext, g) == "" && fresh(g) {
			return c.reject(ctx, cl, g)
		}
		return nil, verdictWait, nil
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
		if err == nil {
			_ = c.a.Store.KVSet(ctx, bucketKnown, ext, []byte(knownEnrolled))
			return d, verdictEnrolled, nil
		}
		if !errors.As(err, &oe) || oe.Status != 403 {
			return nil, 0, err
		}
		// The link ran out of uses between the check and the count.
	}
	why := c.vouched(ctx, ext, g)
	if why == "" {
		if !fresh(g) {
			c.a.Log.Warn("android: holding a device whose enrollment link is no longer valid", "device", ext)
			return nil, verdictHeld, nil
		}
		// Removing a device erases it, so make sure nothing enrolled it in
		// the meantime before doing that.
		if l, lerr := c.a.Store.ChannelLink(ctx, ID, ext); lerr == nil && l != nil {
			return nil, verdictWait, nil
		} else if lerr != nil && !errors.Is(lerr, store.ErrNotFound) {
			return nil, 0, lerr
		}
		return c.reject(ctx, cl, g)
	}
	// Taken in without counting a use of the dead link.
	req.Token = nil
	if d, err = c.a.Enroll(ctx, req); err != nil {
		return nil, 0, err
	}
	c.a.Log.Info("android: took in a device enrolled earlier", "device", ext, "because", why)
	c.a.Audit(ctx, "android.device.adopt", "device", d.ID, map[string]any{"because": why})
	_ = c.a.Store.KVSet(ctx, bucketKnown, ext, []byte(knownEnrolled))
	return d, verdictEnrolled, nil
}

// vouched says why a device with a dead enrollment link may still be taken
// in, or "" if nothing vouches for it.
func (c *Channel) vouched(ctx context.Context, ext string, g *androidmanagement.Device) string {
	if v, err := c.a.Store.KVGet(ctx, bucketKnown, ext); err == nil {
		if string(v) == knownAccepted {
			return "an administrator accepted it"
		}
		return "Forest enrolled it before"
	}
	before, err1 := time.Parse(time.RFC3339, c.a.Setting(ctx, setAdoptBefore))
	enrolled, err2 := time.Parse(time.RFC3339, g.EnrollmentTime)
	if err1 == nil && err2 == nil && enrolled.Before(before) {
		return "it enrolled before this enterprise was connected to this server"
	}
	return ""
}

// fresh reports whether the device enrolled within the reject window.
func fresh(g *androidmanagement.Device) bool {
	t, err := time.Parse(time.RFC3339, g.EnrollmentTime)
	return err == nil && time.Since(t) < rejectWindow
}

// reject removes a device from the enterprise: a fully managed device is
// factory reset, a work profile is deleted.
func (c *Channel) reject(ctx context.Context, cl *client, g *androidmanagement.Device) (*core.Device, int, error) {
	c.a.Log.Warn("android: removing a device that enrolled with a link that is no longer valid", "device", path.Base(g.Name))
	_, err := cl.svc.Enterprises.Devices.Delete(g.Name).WipeReasonMessage("This enrollment code is no longer valid. Ask your administrator for a new one.").Context(ctx).Do()
	if err != nil && !isNotFound(err) {
		return nil, 0, err
	}
	c.a.Audit(ctx, "android.device.reject", "android", path.Base(g.Name), nil)
	return nil, verdictRejected, nil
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
