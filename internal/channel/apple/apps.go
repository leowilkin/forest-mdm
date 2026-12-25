package apple

import (
	"context"
	"crypto/hmac"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/micromdm/plist"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

// appState is where one device stands with one library app. It is kept in
// the device state so every replica sees the same thing; app_installs is the
// copy people read.
type appState struct {
	VersionID string
	Status    string
	Checks    int       // version checks since the install was sent
	CheckAt   time.Time // when to ask the device for the version next
	RetryAt   time.Time // when to send the install again after a failure; zero means only for a new version
}

// After the device accepts InstallApplication it downloads and installs on
// its own, so Forest asks for the app's version a few times, further and
// further apart, and calls the install failed when the version never shows.
var appChecks = []time.Duration{2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour}

const appRetry = 6 * time.Hour

func (s *deviceState) appCheckDue(now time.Time) bool {
	for _, st := range s.Apps {
		if st.Status == core.AppInstalling && !st.CheckAt.After(now) {
			return true
		}
		if st.Status == core.AppFailed && !st.RetryAt.IsZero() && !st.RetryAt.After(now) {
			return true
		}
	}
	return false
}

// soonest moves the next wake forward so a due version check is not held
// back by the half-hourly wake.
func (s *deviceState) soonest(t time.Time) {
	if s.NextWake.IsZero() || t.Before(s.NextWake) {
		s.NextWake = t
	}
}

func udidOf(d *core.Device) string {
	for _, l := range d.Channels {
		if l.Channel == ID {
			return l.ExternalID
		}
	}
	return ""
}

// nextApp returns the next app install or version check for the device, or
// nil when every library app it should have is in place.
func (c *channel) nextApp(ctx context.Context, d *core.Device, s *deviceState) (*job, error) {
	targets, err := c.a.DesiredApps(ctx, d.ID, ID)
	if err != nil {
		return nil, err
	}
	if s.Apps == nil {
		s.Apps = map[string]appState{}
	}
	software, err := c.a.Store.DeviceSoftware(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	installed := map[string]string{}
	for _, sw := range software {
		if sw.BundleID != "" {
			installed[sw.BundleID] = sw.Version
		}
	}
	now := time.Now()
	want := map[string]bool{}
	var check *job
	set := func(t app.AppTarget, st appState, detail string) error {
		s.Apps[t.App.ID] = st
		return c.a.ReportAppInstall(ctx, d.ID, t.App.ID, st.VersionID, st.Status, detail)
	}
	for _, t := range targets {
		want[t.App.ID] = true
		st, v := s.Apps[t.App.ID], t.Version
		if installed[t.App.Identifier] == v.Label {
			if st.VersionID != v.ID || st.Status != core.AppInstalled {
				if err := set(t, appState{VersionID: v.ID, Status: core.AppInstalled}, ""); err != nil {
					return nil, err
				}
			}
			continue
		}
		if st.VersionID == v.ID {
			switch st.Status {
			case core.AppInstalling:
				if now.Before(st.CheckAt) {
					continue
				}
				if st.Checks >= len(appChecks) {
					have := "does not have the app"
					if l := installed[t.App.Identifier]; l != "" {
						have = "reports version " + l
					}
					st.Status, st.RetryAt = core.AppFailed, now.Add(appRetry)
					detail := fmt.Sprintf("The device accepted the install but still %s. On a device that is not supervised the person using it must agree to the install; otherwise check that the device can reach %s. Forest tries again in %d hours.", have, c.a.PublicURL(ctx), int(appRetry.Hours()))
					if err := set(t, st, detail); err != nil {
						return nil, err
					}
					continue
				}
				if check == nil {
					check = &job{}
				}
				check.AppIDs = append(check.AppIDs, t.App.ID)
				check.AppCheck = append(check.AppCheck, t.App.Identifier)
				continue
			case core.AppFailed:
				if st.RetryAt.IsZero() || now.Before(st.RetryAt) {
					continue
				}
			}
		}
		// Refuse what the device would refuse anyway, with the reason.
		if sg := v.Signing; sg != nil && len(sg.Devices) > 0 && !slices.Contains(sg.Devices, udidOf(d)) {
			detail := fmt.Sprintf("Version %s is signed with an ad hoc profile that does not list this device (UDID %s). Add the device to the profile in the Apple Developer site, re-sign the app and upload it again.", v.Label, udidOf(d))
			if err := set(t, appState{VersionID: v.ID, Status: core.AppFailed}, detail); err != nil {
				return nil, err
			}
			continue
		}
		if v.MinOS != "" && d.OSVersion != "" && app.CompareVersions(d.OSVersion, v.MinOS) < 0 {
			detail := fmt.Sprintf("Version %s needs iOS %s or later and the device runs %s.", v.Label, v.MinOS, d.OSVersion)
			if err := set(t, appState{VersionID: v.ID, Status: core.AppFailed}, detail); err != nil {
				return nil, err
			}
			continue
		}
		j := &job{AppIDs: []string{t.App.ID}, AppVersionID: v.ID}
		return j, j.encode(dict{"RequestType": "InstallApplication",
			"ManifestURL": c.manifestURL(ctx, v.ID),
			// Remove the app with its data when the device leaves management.
			"ManagementFlags": 1,
			// An app the person installed themselves becomes managed.
			"ChangeManagementState": "Managed",
		})
	}
	for id := range s.Apps {
		if !want[id] {
			delete(s.Apps, id)
			if err := c.a.Store.DeleteAppInstall(ctx, d.ID, id); err != nil {
				return nil, err
			}
		}
	}
	if check != nil {
		return check, check.encode(dict{"RequestType": appList, "Identifiers": check.AppCheck})
	}
	return nil, nil
}

// appResult handles the reply to an install or a version check.
func (c *channel) appResult(ctx context.Context, d *core.Device, s *deviceState, j *job, raw []byte, failure string) error {
	now := time.Now()
	if s.Apps == nil {
		s.Apps = map[string]appState{}
	}
	if j.AppCheck != nil {
		if failure == "" {
			var resp struct{ InstalledApplicationList []application }
			if err := plist.Unmarshal(raw, &resp); err != nil {
				return err
			}
			var list []core.Software
			for _, item := range resp.InstalledApplicationList {
				if slices.Contains(j.AppCheck, item.Identifier) {
					list = append(list, softwareOf(item))
				}
			}
			if err := c.a.Store.UpdateSoftware(ctx, d.ID, j.AppCheck, list); err != nil {
				return err
			}
		}
		for _, id := range j.AppIDs {
			st, ok := s.Apps[id]
			if !ok || st.Status != core.AppInstalling {
				continue
			}
			if st.Checks < len(appChecks) {
				st.CheckAt = now.Add(appChecks[st.Checks])
			}
			st.Checks++
			s.Apps[id] = st
			s.soonest(st.CheckAt)
		}
		return nil
	}
	id := j.AppIDs[0]
	st := appState{VersionID: j.AppVersionID, Status: core.AppInstalling, CheckAt: now.Add(appChecks[0])}
	detail := ""
	if failure != "" {
		st = appState{VersionID: j.AppVersionID, Status: core.AppFailed, RetryAt: now.Add(appRetry)}
		detail = failure + fmt.Sprintf(" Forest tries again in %d hours.", int(appRetry.Hours()))
	} else {
		s.soonest(st.CheckAt)
	}
	s.Apps[id] = st
	return c.a.ReportAppInstall(ctx, d.ID, id, j.AppVersionID, st.Status, detail)
}

func softwareOf(item application) core.Software {
	return core.Software{Name: first(item.Name, item.Identifier), BundleID: item.Identifier, Version: core.AppVersionLabel(first(item.ShortVersion, item.Version), item.Version), Source: "app"}
}

func (c *channel) manifestURL(ctx context.Context, versionID string) string {
	return c.a.PublicURL(ctx) + "/mdm/apple/apps/" + versionID + "/" + c.a.AppDownloadToken(versionID) + "/manifest.plist"
}

// manifest answers the iOS installer with the plist that names the .ipa.
// Like the file itself it is reached with the version's signed URL.
func (c *channel) manifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("version")
	if !hmac.Equal([]byte(r.PathValue("token")), []byte(c.a.AppDownloadToken(id))) {
		http.Error(w, "This download link is not valid.", http.StatusNotFound)
		return
	}
	ctx := r.Context()
	v, err := c.a.Store.AppVersion(ctx, id)
	var x *core.App
	if err == nil {
		x, err = c.a.Store.App(ctx, v.AppID)
	}
	if err != nil || x.Kind != core.AppKindIPA {
		http.Error(w, "This app version is no longer in the library.", http.StatusNotFound)
		return
	}
	asset := dict{"kind": "software-package", "url": c.a.AppDownloadURL(ctx, v)}
	version := first(v.Version, v.Build)
	body, err := plist.MarshalIndent(dict{"items": []dict{{
		"assets":   []dict{asset},
		"metadata": dict{"bundle-identifier": x.Identifier, "bundle-version": version, "kind": "software", "title": x.Name},
	}}}, "  ")
	if err != nil {
		http.Error(w, "Try again.", 500)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}
