package windows

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"forestmdm/internal/core"
)

var settingKeys = []string{
	"passcode", "screen_lock", "disk_encryption", "firewall", "os_updates", "wifi", "custom.windows_csp",
	"restrictions.camera", "restrictions.screenshots", "restrictions.app_store", "restrictions.unknown_sources",
	"restrictions.usb_storage", "restrictions.bluetooth", "restrictions.cloud_backup", "restrictions.factory_reset", "restrictions.add_accounts",
	"restrictions.developer_options", "restrictions.tethering", "restrictions.voice_assistant", "restrictions.remove_management",
}

const (
	config   = "./Device/Vendor/MSFT/Policy/Config/"
	lock     = config + "DeviceLock/"
	firewall = "./Vendor/MSFT/Firewall/MdmStore/"
	wifi     = "./Device/Vendor/MSFT/WiFi/Profile/"
)

type owner struct {
	ID      string
	Version int
}
type setting struct{ URI, Format, Data string }

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

func compile(spec core.PolicySpec) ([]setting, error) {
	var out []setting
	integer := func(uri string, n int) { out = append(out, setting{uri, "int", strconv.Itoa(n)}) }
	if p := spec.Passcode; p != nil {
		// DeviceLock inverts these flags. Write parent settings first, because
		// setting them resets dependent values such as minimum length.
		integer(lock+"DevicePasswordEnabled", flag(!p.Required))
		if p.Required {
			if p.RequireAlphanumeric || p.RequireComplex {
				integer(lock+"AlphanumericDevicePasswordRequired", 0)
			}
			if p.RequireComplex {
				integer(lock+"MinDevicePasswordComplexCharacters", 3)
			}
			if p.MinLength > 0 {
				integer(lock+"MinDevicePasswordLength", p.MinLength)
			}
			integer(lock+"DevicePasswordExpiration", p.MaxAgeDays)
			if p.MaxFailedAttempts > 0 {
				integer(lock+"MaxDevicePasswordFailedAttempts", p.MaxFailedAttempts)
			}
			if p.History > 0 {
				integer(lock+"DevicePasswordHistory", p.History)
			}
		}
	}
	if p := spec.ScreenLock; p != nil {
		if spec.Passcode == nil && p.MaxIdleMinutes > 0 {
			integer(lock+"DevicePasswordEnabled", 0)
		}
		integer(lock+"MaxInactivityTimeDeviceLock", p.MaxIdleMinutes)
	}
	if p := spec.DiskEncryption; p != nil {
		integer("./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption", flag(p.Required))
	}
	if p := spec.Firewall; p != nil {
		for _, name := range []string{"DomainProfile", "PrivateProfile", "PublicProfile"} {
			base := firewall + name + "/"
			out = append(out, setting{base + "EnableFirewall", "bool", strconv.FormatBool(p.Enabled)},
				setting{base + "Shielded", "bool", strconv.FormatBool(p.BlockIncoming)}, setting{base + "DisableStealthMode", "bool", strconv.FormatBool(!p.StealthMode)})
		}
	}
	if p := spec.OSUpdates; p != nil {
		integer(config+"Update/AllowAutoUpdate", 2*flag(p.AutoInstall))
		for _, kind := range []string{"QualityUpdates", "FeatureUpdates"} {
			if p.DeadlineDays > 0 {
				integer(config+"Update/ConfigureDeadlineFor"+kind, p.DeadlineDays)
			}
			if p.DeferDays > 0 {
				integer(config+"Update/Defer"+kind+"PeriodInDays", p.DeferDays)
			}
		}
	}
	if r := spec.Restrictions; r != nil {
		allow := func(value *bool, path string) {
			if value != nil {
				integer(config+path, flag(*value))
			}
		}
		allow(r.Camera, "Camera/AllowCamera")
		allow(r.Screenshots, "Experience/AllowScreenCapture")
		if r.AppStore != nil {
			value := "<enabled/>"
			if *r.AppStore {
				value = "<disabled/>"
			}
			out = append(out, setting{config + "ADMX_WindowsStore/RemoveWindowsStore_2", "chr", value})
		}
		allow(r.UnknownSources, "ApplicationManagement/AllowAllTrustedApps")
		allow(r.USBStorage, "System/AllowStorageCard")
		if r.Bluetooth != nil {
			integer(config+"Connectivity/AllowBluetooth", 2*flag(*r.Bluetooth))
		}
		if r.CloudBackup != nil {
			value := "<disabled/>"
			if *r.CloudBackup {
				value = "<enabled/>"
			}
			out = append(out, setting{config + "SettingsSync/EnableWindowsBackup", "chr", value})
		}
		allow(r.FactoryReset, "System/AllowUserToResetPhone")
		allow(r.AddAccounts, "Accounts/AllowAddingNonMicrosoftAccountsManually")
		allow(r.AddAccounts, "Accounts/AllowMicrosoftAccountConnection")
		allow(r.DeveloperOptions, "ApplicationManagement/AllowDeveloperUnlock")
		allow(r.Tethering, "Wifi/AllowInternetSharing")
		allow(r.VoiceAssistant, "Experience/AllowCortana")
		allow(r.RemoveManagement, "Experience/AllowManualMDMUnenrollment")
	}
	for _, network := range spec.WiFi {
		profile, err := wlan(network)
		if err != nil {
			return nil, err
		}
		out = append(out, setting{wifi + url.PathEscape(network.SSID) + "/WlanXml", "chr", profile})
	}
	if spec.Custom != nil {
		for _, v := range spec.Custom.WindowsCSP {
			if !strings.HasPrefix(v.LocURI, "./") {
				return nil, errors.New("start each Windows CSP path with ./")
			}
			if v.Format == "" {
				v.Format = "chr"
			}
			out = append(out, setting{v.LocURI, v.Format, v.Data})
		}
	}
	return out, nil
}

func wlan(n core.WiFiNetwork) (string, error) {
	if n.SSID == "" || len(n.SSID) > 32 || n.SSID == "." || n.SSID == ".." {
		return "", errors.New("use a Wi-Fi network name of 1 to 32 bytes")
	}
	mode := "manual"
	if n.AutoJoin {
		mode = "auto"
	}
	auth, enc, key := "open", "none", ""
	switch n.Security {
	case "none":
	case "wpa2", "wpa3":
		auth, enc = "WPA2PSK", "AES"
		if n.Security == "wpa3" {
			auth = "WPA3SAE"
		}
		if n.Password == "" {
			return "", errors.New("provide the Wi-Fi password")
		}
		key = "<sharedKey><keyType>passPhrase</keyType><protected>false</protected><keyMaterial>" + escape(n.Password) + "</keyMaterial></sharedKey>"
	default:
		return "", errors.New("use open, WPA2 Personal or WPA3 Personal Wi-Fi, or supply a custom WLAN profile")
	}
	name := escape(n.SSID)
	return fmt.Sprintf(`<WLANProfile xmlns="http://www.microsoft.com/networking/WLAN/profile/v1"><name>%s</name><SSIDConfig><SSID><name>%s</name></SSID><nonBroadcast>%t</nonBroadcast></SSIDConfig><connectionType>ESS</connectionType><connectionMode>%s</connectionMode><MSM><security><authEncryption><authentication>%s</authentication><encryption>%s</encryption><useOneX>false</useOneX></authEncryption>%s</security></MSM></WLANProfile>`, name, name, n.Hidden, mode, auth, enc, key), nil
}

// Do not recreate a policy_status row for a policy removed or revised
// while Windows was processing its previous version.
func (c *channel) policyError(ctx context.Context, device string, p pending, detail string) error {
	desired, err := c.a.DesiredPolicies(ctx, device, ID)
	if err != nil {
		return err
	}
	for _, d := range desired {
		if d.ID == p.Policy.ID && d.Version == p.Policy.Version {
			return c.a.ReportPolicy(ctx, device, d.ID, ID, d.Version, core.PolicyFailed, detail)
		}
	}
	return nil
}

type change struct {
	pending
	Format, Data string
}

func (c *channel) policies(ctx context.Context, device string, s *session, b *response) error {
	desired, err := c.a.DesiredPolicies(ctx, device, ID)
	if err != nil {
		return err
	}
	statuses, err := c.a.Store.PolicyStatuses(ctx, device, "")
	if err != nil {
		return err
	}
	applied := map[owner]bool{}
	for _, ps := range statuses {
		if ps.Channel == ID && ps.Status == core.PolicyApplied {
			applied[owner{ps.PolicyID, ps.Version}] = true
		}
	}
	wanted := map[string]owner{}
	changed := map[string]bool{}
	for _, p := range s.Pending {
		if p.Policy.ID != "" {
			changed[p.Policy.ID] = true
		}
	}
	var changes []change
	for _, d := range desired {
		o := owner{d.ID, d.Version}
		settings, err := compile(d.Spec)
		if err != nil {
			if !s.Attempted[d.ID] {
				if err = c.a.ReportPolicy(ctx, device, d.ID, ID, d.Version, core.PolicyFailed, err.Error()); err != nil {
					return err
				}
				s.Attempted[d.ID] = true
			}
			// Preserve earlier settings until the invalid revision is corrected.
			for uri, old := range s.Installed {
				if old.ID == d.ID && wanted[uri].ID == "" {
					wanted[uri] = old
				}
			}
			continue
		}
		for _, v := range settings {
			if wanted[v.URI].ID != "" {
				continue
			} // highest priority first
			wanted[v.URI] = o
			previous, exists := s.Installed[v.URI]
			if previous == o || s.Attempted[d.ID] {
				continue
			}
			kind := "Replace"
			if strings.HasPrefix(v.URI, wifi) && !exists {
				kind = "Add"
			}
			changes = append(changes, change{pending{Kind: kind, URI: v.URI, Policy: o}, v.Format, v.Data})
			changed[d.ID] = true
		}
	}
	for uri, old := range s.Installed {
		if wanted[uri].ID != "" || s.Attempted[old.ID] {
			continue
		}
		if strings.HasPrefix(uri, firewall) {
			delete(s.Installed, uri)
			continue
		}
		for _, d := range desired {
			if d.ID == old.ID {
				old.Version = d.Version
			}
		}
		changes = append(changes, change{pending: pending{Kind: "Delete", URI: uri, Policy: old}})
		changed[old.ID] = true
	}
	for _, d := range desired {
		if !changed[d.ID] && !s.Attempted[d.ID] && !applied[owner{d.ID, d.Version}] {
			if err := c.a.ReportPolicy(ctx, device, d.ID, ID, d.Version, core.PolicyApplied, ""); err != nil {
				return err
			}
		}
	}
	if b == nil {
		return nil
	}
	// DeviceLock requires Atomic. Keep optional CSPs outside it so one
	// unsupported setting cannot roll back unrelated policy sections.
	var atomic []change
	for _, v := range changes {
		if strings.HasPrefix(v.URI, lock) {
			atomic = append(atomic, v)
			continue
		}
		b.send(s, v.pending, v.Format, v.Data)
	}
	if len(atomic) > 0 {
		slices.SortStableFunc(atomic, func(x, y change) int { return flag(x.Kind != "Delete") - flag(y.Kind != "Delete") })
		id := b.id()
		b.WriteString("<Atomic><CmdID>" + id + "</CmdID>")
		group := pending{Kind: "Atomic", Msg: b.msg}
		for _, v := range atomic {
			group.Children = append(group.Children, b.send(s, v.pending, v.Format, v.Data))
		}
		b.WriteString("</Atomic>")
		s.Pending[id] = group
	}
	return nil
}
