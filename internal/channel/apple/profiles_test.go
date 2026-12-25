package apple

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/micromdm/plist"

	"forestmdm/internal/core"
)

func TestProfilePayloads(t *testing.T) {
	no, yes := false, true
	const custom = `<plist version="1.0"><dict><key>PayloadType</key><string>Configuration</string><key>PayloadContent</key><array><dict><key>PayloadType</key><string>test.custom</string><key>PayloadUUID</key><string>TEST-ID</string><key>Setting</key><true/></dict></array></dict></plist>`
	spec := core.PolicySpec{
		Passcode:       &core.PasscodePolicy{Required: true, MinLength: 8, RequireComplex: true, RequireAlphanumeric: true, MaxAgeDays: 60, History: 5, MaxFailedAttempts: 10},
		ScreenLock:     &core.ScreenLockPolicy{MaxIdleMinutes: 3, GraceSeconds: 60},
		Restrictions:   &core.Restrictions{Camera: &no, Screenshots: &yes, AppStore: &no, AirDrop: &no, USBStorage: &no, UnknownSources: &no, AddAccounts: &no, FactoryReset: &no, VoiceAssistant: &no, CloudBackup: &no},
		Firewall:       &core.FirewallPolicy{Enabled: true, BlockIncoming: true, StealthMode: true},
		DiskEncryption: &core.DiskEncryptionPolicy{Required: true},
		OSUpdates:      &core.OSUpdatePolicy{DeferDays: 7},
		WiFi:           []core.WiFiNetwork{{SSID: "Test network", Security: "wpa3", Password: "test-only", AutoJoin: true}},
		Kiosk:          &core.KioskPolicy{Enabled: true, Apps: []core.AppRef{{ID: "test.example.app"}}},
		Custom:         &core.CustomPolicy{AppleMobileconfig: []string{custom}},
	}
	for _, platform := range []core.Platform{core.IOS, core.IPadOS, core.MacOS, core.TVOS} {
		t.Run(string(platform), func(t *testing.T) {
			d := &core.Device{Platform: platform, OSVersion: "26", Facts: core.Facts{Supervised: &yes}}
			policy := &core.Policy{ID: "demo", Name: "Baseline", Spec: spec.Only(New().Info().Settings[platform])}
			raw, err := compile(policy, d)
			check(t, err)
			policy.Version++
			next, err := compile(policy, d)
			check(t, err)
			if !bytes.Equal(next, raw) {
				t.Fatal("unstable profile")
			}
			var doc struct {
				PayloadIdentifier string
				PayloadContent    []dict
			}
			check(t, plist.Unmarshal(raw, &doc))
			if doc.PayloadIdentifier != "org.forestmdm.policy.demo" {
				t.Fatal(doc.PayloadIdentifier)
			}
			got := map[string]dict{}
			for _, item := range doc.PayloadContent {
				kind := item["PayloadType"].(string)
				delete(item, "PayloadType")
				if kind != "test.custom" {
					for _, key := range []string{"PayloadVersion", "PayloadIdentifier", "PayloadDisplayName", "PayloadUUID"} {
						if item[key] == nil {
							t.Fatal("missing " + key)
						}
						delete(item, key)
					}
				}
				got[kind] = item
			}
			access := dict{"allowCamera": false, "forceDelayedSoftwareUpdates": true, "enforcedSoftwareUpdateDelay": 7}
			want := map[string]dict{
				"com.apple.applicationaccess": access,
				"test.custom":                 {"PayloadUUID": "TEST-ID", "Setting": true},
				"com.apple.wifi.managed":      {"SSID_STR": "Test network", "Password": "test-only", "HIDDEN_NETWORK": false, "AutoJoin": true, "EncryptionType": "WPA3"},
			}
			pass := dict{"forcePIN": true, "minLength": 8, "minComplexChars": 1, "requireAlphanumeric": true, "maxPINAgeInDays": 60, "pinHistory": 5, "maxFailedAttempts": 10}
			if platform != core.TVOS {
				want["com.apple.mobiledevice.passwordpolicy"] = pass
				access["allowScreenShot"] = true
				for _, key := range []string{"allowAssistant", "allowAirDrop", "allowEraseContentAndSettings", "allowAccountModification"} {
					access[key] = false
				}
			}
			if platform == core.MacOS {
				want["com.apple.appstore"] = dict{"restrict-store-softwareupdate-only": true}
				want["com.apple.systempolicy.control"] = dict{"EnableAssessment": true, "AllowIdentifiedDevelopers": false}
				want["com.apple.security.firewall"] = dict{"EnableFirewall": true, "BlockAllIncoming": true, "EnableStealthMode": true}
				want["com.apple.MCX.FileVault2"] = dict{"Enable": "On", "Defer": true, "DeferForceAtUserLoginMaxBypassAttempts": 0, "UseRecoveryKey": true, "ShowRecoveryKey": true}
				want["com.apple.screensaver"] = dict{"moduleName": "Flurry", "idleTime": 180, "askForPassword": true, "askForPasswordDelay": 60}
				want["com.apple.SoftwareUpdate"] = dict{"AutomaticCheckEnabled": true, "AutomaticDownload": false, "AutomaticallyInstallMacOSUpdates": false, "CriticalUpdateInstall": false}
			} else {
				want["com.apple.app.lock"] = dict{"App": dict{"Identifier": "test.example.app"}}
				if platform != core.TVOS {
					pass["maxInactivity"] = 3
					pass["maxGracePeriod"] = 1
					for _, key := range []string{"allowUIAppInstallation", "allowEnterpriseAppTrust", "allowMarketplaceAppInstallation", "allowWebDistributionAppInstallation", "allowFilesUSBDriveAccess", "allowCloudBackup"} {
						access[key] = false
					}
				}
			}
			a, err := json.Marshal(got)
			check(t, err)
			b, err := json.Marshal(want)
			check(t, err)
			if !bytes.Equal(a, b) || len(doc.PayloadContent) != len(want) {
				t.Fatalf("got %s\nwant %s", a, b)
			}
		})
	}
}

func TestCommandMappings(t *testing.T) {
	yes := true
	d := &core.Device{Platform: core.IOS, Facts: core.Facts{Supervised: &yes}}
	s := &deviceState{UnlockToken: []byte("test")}
	for name, request := range map[string]string{
		core.CmdLock: "DeviceLock", core.CmdWipe: "EraseDevice", core.CmdRestart: "RestartDevice", core.CmdShutdown: "ShutDownDevice",
		core.CmdClearPasscode: "ClearPasscode", core.CmdLocate: "DeviceLocation", core.CmdLostModeOn: "EnableLostMode", core.CmdLostModeOff: "DisableLostMode",
		core.CmdUnenroll: "RemoveProfile", core.CmdInstallApp: "InstallApplication", core.CmdRaw: "ProfileList",
	} {
		body, err := json.Marshal(dict{"message": "Return device", "id": "test.example.app", "plist": "<plist><dict><key>RequestType</key><string>ProfileList</string></dict></plist>"})
		check(t, err)
		j, err := adminJob(&core.Command{Type: name, Payload: body}, d, s)
		check(t, err)
		var decoded wire
		check(t, plist.Unmarshal(j.Wire, &decoded))
		if decoded.Command["RequestType"] != request {
			t.Fatal(name)
		}
	}
	d.Facts.Supervised = nil
	if _, err := adminJob(&core.Command{Type: core.CmdLocate}, d, s); err == nil {
		t.Fatal("unsupervised location")
	}
	if _, err := compile(&core.Policy{Spec: core.PolicySpec{Kiosk: &core.KioskPolicy{Enabled: true}}}, d); err == nil {
		t.Fatal("unsupervised kiosk")
	}
	info := New().Info()
	if !reflect.DeepEqual(info.Settings[core.IOS], info.Settings[core.IPadOS]) || slices.Contains(info.Commands[core.TVOS], core.CmdLock) || slices.Contains(info.Settings[core.MacOS], "kiosk") {
		t.Fatal("wrong platform capabilities")
	}
}
