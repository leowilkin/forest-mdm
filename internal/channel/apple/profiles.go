package apple

import (
	"errors"
	"fmt"
	"strings"

	"forestmdm/internal/safeplist"
	"github.com/google/uuid"
	"github.com/micromdm/plist"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

type dict = map[string]any

func (*channel) Info() app.ChannelInfo {
	info := app.ChannelInfo{ID: ID, Name: "Apple devices", Description: "Manage Macs, iPhones, iPads and Apple TVs with Apple MDM.", Platforms: []core.Platform{core.MacOS, core.IOS, core.IPadOS, core.TVOS}, Commands: map[core.Platform][]string{}, Settings: map[core.Platform][]string{},
		Notes: []string{
			"Manual enrollment is removable. Use Apple Business Manager with automated enrollment for mandatory management. Forest currently supports profile enrollment only. Apple TV needs a profile installed separately, for example with Apple Configurator.",
			"Lost Mode, location, kiosk and mobile restart or shutdown require supervision. Enable Lost Mode before locating a device. Clear passcode requires a device unlock token.",
			"On iPhone and iPad, changing account, App Store, alternative app distribution, USB drive, AirDrop and reset restrictions requires supervision. USB storage covers Files. Bluetooth and hotspot modification controls cannot turn those features off.",
			"A Mac lock or erase returns a six-digit PIN on acknowledgement. FileVault begins at user login and is checked in inventory. Recovery key escrow is unavailable.",
			"Minimum OS versions are checked in inventory. Classic update deferrals and Mac automatic updates work through OS 26. Deadlines and mobile automatic installation require declarative management.",
			"Use a custom profile for enterprise Wi-Fi. Forest keeps custom payloads inside one system profile per policy. Acknowledgement means the device accepted a profile, not that every OS version honors each setting.",
			"For install_app supply id (bundle identifier), itunes_store_id (number) or url (HTTPS manifest). Installation may need a license or consent. For raw supply plist (XML command dictionary).",
			"On iPhone and iPad, apps.required installs apps from the Forest app library (uploaded .ipa files signed for Enterprise or Ad Hoc distribution) and moves devices to each new version. Supervised devices install silently; on others the person must agree. App Store apps by identifier are not installed by policy yet. Taking an app out of a policy leaves it on the device; it is removed with its data when the device leaves management. Forest needs a public URL with a certificate devices trust, because iOS downloads apps only over trusted HTTPS.",
			"On a Mac, apps.required installs Mac packages (.pkg) from the library that are signed with a Developer ID Installer certificate and put an app in /Applications, and checks the app's version afterwards; macOS does not report install errors to MDM. Disk images, unsigned packages and packages without an app need the Forest agent, which installs them on Macs it runs on; on a Mac that has the agent, the agent installs every Mac app instead of MDM.",
		}}
	for _, p := range info.Platforms {
		commands := []string{core.CmdRestart, core.CmdWipe, core.CmdRefresh, core.CmdUnenroll, core.CmdInstallApp, core.CmdRaw}
		settings := []string{"wifi", "custom.apple_mobileconfig", "os_updates", "restrictions.camera"}
		if p != core.TVOS {
			commands = append(commands, core.CmdLock, core.CmdShutdown)
			settings = append(settings, "passcode", "screen_lock", "restrictions.screenshots", "restrictions.app_store", "restrictions.unknown_sources", "restrictions.airdrop", "restrictions.factory_reset", "restrictions.add_accounts", "restrictions.voice_assistant")
		}
		switch p {
		case core.MacOS:
			settings = append(settings, "firewall", "disk_encryption", "apps")
		case core.TVOS:
			settings = append(settings, "kiosk")
		default:
			settings = append(settings, "restrictions.usb_storage", "restrictions.cloud_backup", "kiosk", "apps")
			commands = append(commands, core.CmdClearPasscode, core.CmdLostModeOn, core.CmdLostModeOff, core.CmdLocate)
		}
		info.Commands[p], info.Settings[p] = commands, settings
	}
	return info
}

func payload(kind, id, name string, fields dict) dict {
	fields["PayloadType"] = kind
	fields["PayloadVersion"] = 1
	fields["PayloadIdentifier"] = id
	fields["PayloadDisplayName"] = name
	fields["PayloadUUID"] = uuid.NewSHA1(uuid.NameSpaceURL, []byte(id)).String()
	return fields
}
func policyIdentifier(id string) string { return "org.forestmdm.policy." + id }

func restrictions(r *core.Restrictions, d *core.Device, fields dict, add func(string, dict)) error {
	if r == nil {
		return nil
	}
	set := func(key string, v *bool) {
		if v != nil {
			fields[key] = *v
		}
	}
	set("allowCamera", r.Camera)
	if d.Platform == core.TVOS {
		return nil
	}
	set("allowScreenShot", r.Screenshots)
	set("allowAssistant", r.VoiceAssistant)
	set("allowAccountModification", r.AddAccounts)
	set("allowAirDrop", r.AirDrop)
	set("allowEraseContentAndSettings", r.FactoryReset)
	if d.Platform == core.MacOS {
		if r.AppStore != nil {
			add("com.apple.appstore", dict{"restrict-store-softwareupdate-only": !*r.AppStore})
		}
		if r.UnknownSources != nil {
			add("com.apple.systempolicy.control", dict{"EnableAssessment": !*r.UnknownSources, "AllowIdentifiedDevelopers": false})
		}
		return nil
	}
	if !supervised(d) && (r.AppStore != nil || r.UnknownSources != nil || r.AirDrop != nil || r.FactoryReset != nil || r.AddAccounts != nil || r.USBStorage != nil) {
		return errors.New("supervise this device before assigning these restrictions")
	}
	set("allowUIAppInstallation", r.AppStore)
	set("allowEnterpriseAppTrust", r.UnknownSources)
	set("allowMarketplaceAppInstallation", r.UnknownSources)
	set("allowWebDistributionAppInstallation", r.UnknownSources)
	set("allowFilesUSBDriveAccess", r.USBStorage)
	set("allowCloudBackup", r.CloudBackup)
	return nil
}

// compile combines the device-channel payloads into one replaceable system
// profile. Inner custom UUIDs stay intact for cross-payload references.
func compile(p *core.Policy, d *core.Device) ([]byte, error) {
	spec := p.Spec
	id := policyIdentifier(p.ID)
	var content []dict
	counts := map[string]int{}
	add := func(kind string, fields dict) {
		counts[kind]++
		key := fmt.Sprintf("%s.%s.%d", id, kind, counts[kind])
		content = append(content, payload(kind, key, p.Name, fields))
	}
	mac := d.Platform == core.MacOS
	if d.Platform != core.TVOS {
		password := dict{}
		if v := spec.Passcode; v != nil {
			password["forcePIN"] = v.Required
			password["requireAlphanumeric"] = v.RequireAlphanumeric
			if v.RequireComplex {
				password["minComplexChars"] = 1
			}
			for k, n := range map[string]int{"minLength": v.MinLength, "maxPINAgeInDays": v.MaxAgeDays, "maxFailedAttempts": v.MaxFailedAttempts, "pinHistory": v.History} {
				if n > 0 {
					password[k] = n
				}
			}
		}
		if v := spec.ScreenLock; v != nil {
			if mac {
				add("com.apple.screensaver", dict{"moduleName": "Flurry", "idleTime": 60 * v.MaxIdleMinutes, "askForPassword": true, "askForPasswordDelay": v.GraceSeconds})
			} else {
				password["forcePIN"] = true
				password["maxInactivity"] = min(v.MaxIdleMinutes, 15)
				password["maxGracePeriod"] = v.GraceSeconds / 60
			}
		}
		if len(password) > 0 {
			add("com.apple.mobiledevice.passwordpolicy", password)
		}
	}
	if mac {
		if v := spec.Firewall; v != nil {
			add("com.apple.security.firewall", dict{"EnableFirewall": v.Enabled, "BlockAllIncoming": v.BlockIncoming, "EnableStealthMode": v.StealthMode})
		}
		if v := spec.DiskEncryption; v != nil && v.Required {
			add("com.apple.MCX.FileVault2", dict{"Enable": "On", "Defer": true, "DeferForceAtUserLoginMaxBypassAttempts": 0, "UseRecoveryKey": true, "ShowRecoveryKey": true})
		}
	} else if v := spec.Kiosk; v != nil && v.Enabled {
		if !supervised(d) || len(v.Apps) != 1 || v.Apps[0].ID == "" {
			return nil, errors.New("select one installed app and supervise this device for kiosk mode")
		}
		add("com.apple.app.lock", dict{"App": dict{"Identifier": v.Apps[0].ID}})
	}
	access := dict{}
	if err := restrictions(spec.Restrictions, d, access, add); err != nil {
		return nil, err
	}
	if u := spec.OSUpdates; u != nil {
		if u.DeadlineDays > 0 || !mac && u.AutoInstall {
			return nil, errors.New("automatic mobile installs and deadlines need declarative management")
		}
		if (u.DeferDays > 0 || mac && u.AutoInstall) && app.CompareVersions(d.OSVersion, "27") >= 0 {
			return nil, errors.New("OS 27 requires declarative update settings")
		}
		if mac && app.CompareVersions(d.OSVersion, "27") < 0 {
			add("com.apple.SoftwareUpdate", dict{"AutomaticCheckEnabled": true, "AutomaticDownload": u.AutoInstall, "AutomaticallyInstallMacOSUpdates": u.AutoInstall, "CriticalUpdateInstall": u.AutoInstall})
		}
		if u.DeferDays > 0 {
			if u.DeferDays > 90 || !mac && !supervised(d) {
				return nil, errors.New("update deferral needs a Mac or supervised device and at most 90 days")
			}
			access["forceDelayedSoftwareUpdates"] = true
			access["enforcedSoftwareUpdateDelay"] = u.DeferDays
		}
	}
	if len(access) > 0 {
		add("com.apple.applicationaccess", access)
	}
	for _, w := range spec.WiFi {
		encryption := map[string]string{"none": "None", "wpa2": "WPA2", "wpa3": "WPA3"}[strings.ToLower(w.Security)]
		if w.SSID == "" || encryption == "" {
			return nil, errors.New("enter an SSID and use none, WPA2 or WPA3, or supply a custom Wi-Fi profile")
		}
		wifi := dict{"SSID_STR": w.SSID, "EncryptionType": encryption, "HIDDEN_NETWORK": w.Hidden, "AutoJoin": w.AutoJoin}
		if w.Password != "" && encryption != "None" {
			wifi["Password"] = w.Password
		}
		add("com.apple.wifi.managed", wifi)
	}
	if spec.Custom != nil {
		for _, xml := range spec.Custom.AppleMobileconfig {
			var doc struct {
				PayloadType    string
				PayloadContent []dict
			}
			if safeplist.Unmarshal([]byte(xml), &doc) != nil || doc.PayloadType != "Configuration" || len(doc.PayloadContent) == 0 {
				return nil, errors.New("provide a complete XML configuration profile with payloads")
			}
			content = append(content, doc.PayloadContent...)
		}
	}
	if len(content) == 0 {
		return nil, nil
	}
	return plist.Marshal(payload("Configuration", id, p.Name, dict{"PayloadScope": "System", "PayloadContent": content}))
}
