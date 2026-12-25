package windows

import (
	"encoding/xml"
	"slices"
	"strings"
	"testing"

	"forestmdm/internal/core"
)

func TestPolicyCoverage(t *testing.T) {
	yes, no := true, false
	spec := core.PolicySpec{
		Passcode:       &core.PasscodePolicy{Required: true, MinLength: 10, RequireComplex: true, MaxAgeDays: 90, MaxFailedAttempts: 8, History: 4},
		ScreenLock:     &core.ScreenLockPolicy{MaxIdleMinutes: 5},
		Firewall:       &core.FirewallPolicy{Enabled: true, BlockIncoming: true, StealthMode: true},
		DiskEncryption: &core.DiskEncryptionPolicy{Required: true},
		OSUpdates:      &core.OSUpdatePolicy{AutoInstall: true, DeadlineDays: 7, DeferDays: 3},
		Restrictions:   &core.Restrictions{Camera: &no, Screenshots: &no, AppStore: &no, UnknownSources: &no, USBStorage: &no, Bluetooth: &yes, CloudBackup: &no, FactoryReset: &no, AddAccounts: &no, DeveloperOptions: &no, Tethering: &no, VoiceAssistant: &no, RemoveManagement: &no},
		WiFi:           []core.WiFiNetwork{{SSID: "Test & Test", Security: "wpa3", Password: "test&<password>", AutoJoin: true, Hidden: true}},
		Custom:         &core.CustomPolicy{WindowsCSP: []core.WindowsCSP{{LocURI: "./Test", Format: "b64", Data: "dGVzdA=="}}},
	}
	for _, key := range spec.UsedSettings() {
		if !slices.Contains(settingKeys, key) {
			t.Error("missing capability", key)
		}
	}
	for _, key := range settingKeys {
		if !slices.Contains(spec.UsedSettings(), key) {
			t.Error("untested capability", key)
		}
	}
	settings, err := compile(spec)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]setting{}
	for _, value := range settings {
		if _, exists := got[value.URI]; exists {
			t.Fatal("duplicate setting", value.URI)
		}
		got[value.URI] = value
	}
	for uri, want := range map[string]string{
		lock + "DevicePasswordEnabled": "0", lock + "MinDevicePasswordLength": "10", lock + "MinDevicePasswordComplexCharacters": "3", lock + "MaxDevicePasswordFailedAttempts": "8", lock + "MaxInactivityTimeDeviceLock": "5",
		"./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption": "1",
		firewall + "DomainProfile/EnableFirewall":                "true", firewall + "PrivateProfile/Shielded": "true", firewall + "PublicProfile/DisableStealthMode": "false",
		config + "Update/AllowAutoUpdate": "2", config + "Update/DeferQualityUpdatesPeriodInDays": "3", config + "Update/ConfigureDeadlineForFeatureUpdates": "7",
		config + "ADMX_WindowsStore/RemoveWindowsStore_2": "<enabled/>", config + "Connectivity/AllowBluetooth": "2", config + "SettingsSync/EnableWindowsBackup": "<disabled/>",
		config + "Experience/AllowManualMDMUnenrollment": "0", config + "Wifi/AllowInternetSharing": "0", config + "System/AllowStorageCard": "0", config + "Camera/AllowCamera": "0", config + "Experience/AllowScreenCapture": "0", config + "System/AllowUserToResetPhone": "0", config + "ApplicationManagement/AllowAllTrustedApps": "0", config + "ApplicationManagement/AllowDeveloperUnlock": "0", config + "Accounts/AllowAddingNonMicrosoftAccountsManually": "0", config + "Experience/AllowCortana": "0",
		"./Test": "dGVzdA==",
	} {
		if got[uri].Data != want {
			t.Errorf("%s: expected %s, got %s", uri, want, got[uri].Data)
		}
	}
	value := got[wifi+"Test%20&%20Test/WlanXml"]
	var profile struct {
		Name string `xml:"name"`
		Key  string `xml:"MSM>security>sharedKey>keyMaterial"`
	}
	if xml.Unmarshal([]byte(value.Data), &profile) != nil || profile.Key != spec.WiFi[0].Password || profile.Name != spec.WiFi[0].SSID || !strings.Contains(value.Data, "WPA3SAE") {
		t.Fatal("bad WLAN profile")
	}
	if _, err := wlan(core.WiFiNetwork{SSID: "Test", Security: "wpa2_enterprise"}); err == nil {
		t.Fatal("unsupported Wi-Fi must not generate an open profile")
	}
}
