package core

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

// fullSpec sets every setting there is.
func fullSpec() PolicySpec {
	yes := true
	return PolicySpec{
		Passcode: &PasscodePolicy{Required: true}, DiskEncryption: &DiskEncryptionPolicy{}, Firewall: &FirewallPolicy{},
		ScreenLock: &ScreenLockPolicy{}, OSUpdates: &OSUpdatePolicy{}, Apps: &AppPolicy{}, Kiosk: &KioskPolicy{},
		WiFi:    []WiFiNetwork{{SSID: "Office", Password: "example-password"}},
		Scripts: []PolicyScript{{}},
		Restrictions: &Restrictions{Camera: &yes, Screenshots: &yes, AppStore: &yes, UnknownSources: &yes, USBStorage: &yes,
			Bluetooth: &yes, AirDrop: &yes, CloudBackup: &yes, FactoryReset: &yes, AddAccounts: &yes, DeveloperOptions: &yes,
			Tethering: &yes, VoiceAssistant: &yes, RemoveManagement: &yes},
		Custom: &CustomPolicy{AppleMobileconfig: []string{"<plist/>"}, AppleDeclarations: []json.RawMessage{json.RawMessage(`{}`)},
			WindowsCSP: []WindowsCSP{{LocURI: "./Vendor/Example", Data: "1"}}, AndroidPolicy: json.RawMessage(`{}`)},
	}
}

// PolicySettings, UsedSettings and Only must agree on every key, or a channel
// would be sent a section it did not ask for, or miss one it enforces.
func TestPolicySettingsStayInSync(t *testing.T) {
	full := fullSpec()
	used := full.UsedSettings()
	want := slices.Clone(PolicySettings)
	slices.Sort(used)
	slices.Sort(want)
	if !reflect.DeepEqual(used, want) {
		t.Fatalf("UsedSettings of a full spec:\n got %v\nwant %v", used, want)
	}
	for _, k := range PolicySettings {
		cut := full.Only([]string{k})
		if got := cut.UsedSettings(); !reflect.DeepEqual(got, []string{k}) {
			t.Errorf("Only(%q) kept %v", k, got)
		}
	}
	all := full.Only(PolicySettings)
	if !reflect.DeepEqual(all, full) {
		t.Errorf("Only(everything) changed the spec")
	}
	var empty PolicySpec
	if got := full.Only(nil); !reflect.DeepEqual(got, empty) {
		t.Errorf("Only(nothing) kept %+v", got)
	}
	// Every field of the spec is covered by some setting key.
	if n := reflect.TypeOf(full).NumField(); n != 11 {
		t.Errorf("PolicySpec has %d sections; update fullSpec, PolicySettings, UsedSettings and Only, then this number", n)
	}
	if n := reflect.TypeOf(Restrictions{}).NumField(); n != 14 {
		t.Errorf("Restrictions has %d fields; update fullSpec, PolicySettings, UsedSettings and Only, then this number", n)
	}
}
