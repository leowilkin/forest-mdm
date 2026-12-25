package android

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/api/androidmanagement/v1"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

// The Android Management API applies exactly one policy to a device. Forest
// therefore generates one Android policy per Forest device by merging the
// device's desired Forest policies, highest priority first: for every setting
// the first policy that sets it wins. Lists (Wi-Fi networks, apps) are merged
// item by item instead, so two policies can each add networks or apps.

// policyPart remembers what one Forest policy contributed to the generated
// Android policy, so that Google's per-setting compliance report can be turned
// back into a result per Forest policy.
type policyPart struct {
	ID       string   `json:"id"`
	Version  int      `json:"version"`
	Fields   []string `json:"fields,omitempty"`   // Android policy field paths this policy set
	Packages []string `json:"packages,omitempty"` // app packages this policy added
	Custom   bool     `json:"custom,omitempty"`   // carries custom.android_policy
	Encrypt  bool     `json:"encrypt,omitempty"`  // asks for disk encryption, which is verified
	Notes    []string `json:"notes,omitempty"`    // things that could not be expressed
}

type compiled struct {
	Body  map[string]any
	Parts []policyPart
}

func policyName(cl *client, deviceID string) string {
	return cl.enterprise + "/policies/forest-" + deviceID
}

func defaultPolicyName(cl *client) string { return cl.enterprise + "/policies/forest-default" }

// basePolicy is what every generated policy starts from: the status reports
// the device sync needs for inventory.
func basePolicy() map[string]any {
	return map[string]any{"statusReportingSettings": map[string]any{
		"applicationReportsEnabled":    true,
		"deviceSettingsEnabled":        true,
		"softwareInfoEnabled":          true,
		"memoryInfoEnabled":            true,
		"networkInfoEnabled":           true,
		"displayInfoEnabled":           true,
		"powerManagementEventsEnabled": true,
		"hardwareStatusEnabled":        true,
	}}
}

// ensureDefaultPolicy writes the policy devices get at the moment they enroll,
// before Forest has seen them. A device enrolled without any policy would be
// blocked by Google and reset after a few minutes.
func (c *Channel) ensureDefaultPolicy(ctx context.Context, cl *client) error {
	body, _ := json.Marshal(basePolicy())
	_, err := cl.patchPolicy(ctx, defaultPolicyName(cl), body)
	return err
}

// androidAPILevels maps Android versions to API levels for os_updates.min_version.
var androidAPILevels = map[string]int{"5": 21, "5.0": 21, "5.1": 22, "6": 23, "6.0": 23, "7": 24, "7.0": 24, "7.1": 25, "8": 26, "8.0": 26, "8.1": 27,
	"9": 28, "10": 29, "11": 30, "12": 31, "12.1": 32, "12L": 32, "13": 33, "14": 34, "15": 35, "16": 36}

func apiLevel(version string) (int, bool) {
	v := strings.TrimSpace(version)
	if n, ok := androidAPILevels[v]; ok {
		return n, true
	}
	major, _, _ := strings.Cut(v, ".")
	n, ok := androidAPILevels[major]
	return n, ok
}

// compile merges the desired Forest policies into one Android policy.
// desired is ordered highest priority first, as app.DesiredPolicies returns it.
func compile(desired []app.DesiredPolicy) compiled {
	body := basePolicy()
	out := compiled{Body: body}
	taken := map[string]string{} // setting key (or item) -> name of the policy that won it
	apps := map[string]map[string]any{}
	var appOrder []string
	var networks []any
	type customPart struct {
		raw  json.RawMessage
		part int
	}
	var customs []customPart

	sub := func(key string) map[string]any {
		m, _ := body[key].(map[string]any)
		if m == nil {
			m = map[string]any{}
			body[key] = m
		}
		return m
	}

	for _, dp := range desired {
		part := policyPart{ID: dp.ID, Version: dp.Version}
		spec := dp.Spec
		// claim reports whether this policy wins the setting.
		claim := func(key string) bool {
			if winner, ok := taken[key]; ok {
				part.Notes = append(part.Notes, fmt.Sprintf("%s is set by the higher-priority policy %q", key, winner))
				return false
			}
			taken[key] = dp.Name
			return true
		}
		set := func(field string, v any) {
			body[field] = v
			part.Fields = append(part.Fields, field)
		}
		setSub := func(parent, field string, v any) {
			sub(parent)[field] = v
			part.Fields = append(part.Fields, parent+"."+field)
		}
		addApp := func(pkg, installType string) bool {
			if _, ok := apps[pkg]; ok {
				part.Notes = append(part.Notes, fmt.Sprintf("the app %s is already set by a higher-priority policy", pkg))
				return false
			}
			apps[pkg] = map[string]any{"packageName": pkg, "installType": installType}
			appOrder = append(appOrder, pkg)
			part.Packages = append(part.Packages, pkg)
			return true
		}
		forAndroid := func(list []core.AppRef, what string) []string {
			var pkgs []string
			for _, a := range list {
				if a.Platform != "" && a.Platform != core.Android {
					continue
				}
				if a.ID == "" {
					continue
				}
				if a.URL != "" {
					part.Notes = append(part.Notes, fmt.Sprintf("%s app %s: Android installs from Google Play only, so its installer URL is ignored", what, a.ID))
				}
				pkgs = append(pkgs, a.ID)
			}
			return pkgs
		}

		for _, key := range dp.Settings {
			switch key {
			case "passcode":
				if p := spec.Passcode; p != nil && claim(key) {
					if req := passwordRequirements(p); req != nil {
						set("passwordPolicies", []any{req})
					}
				}
			case "screen_lock":
				if s := spec.ScreenLock; s != nil && claim(key) {
					if s.MaxIdleMinutes > 0 {
						// int64 values are strings in Google's JSON.
						set("maximumTimeToLock", strconv.FormatInt(int64(s.MaxIdleMinutes)*60_000, 10))
					}
					if s.GraceSeconds > 0 {
						part.Notes = append(part.Notes, "screen_lock.grace_seconds has no Android equivalent; the screen asks for the passcode as soon as it locks")
					}
				}
			case "os_updates":
				if u := spec.OSUpdates; u != nil && claim(key) {
					switch {
					case u.DeferDays > 0:
						set("systemUpdate", map[string]any{"type": "POSTPONE"})
						if u.DeferDays != 30 {
							part.Notes = append(part.Notes, "Android can only postpone system updates by a fixed 30 days")
						}
					case u.AutoInstall:
						set("systemUpdate", map[string]any{"type": "AUTOMATIC"})
					}
					if min := u.MinVersion[core.Android]; min != "" {
						if lvl, ok := apiLevel(min); ok {
							set("minimumApiLevel", lvl)
						} else {
							part.Notes = append(part.Notes, fmt.Sprintf("os_updates.min_version %q is not an Android version Forest knows; it is checked against the reported version only", min))
						}
					}
					if u.DeadlineDays > 0 {
						part.Notes = append(part.Notes, "os_updates.deadline_days has no Android equivalent")
					}
				}
			case "wifi":
				added := false
				for _, n := range spec.WiFi {
					if n.SSID == "" {
						continue
					}
					if winner, ok := taken["wifi:"+n.SSID]; ok {
						part.Notes = append(part.Notes, fmt.Sprintf("the Wi-Fi network %q is set by the higher-priority policy %q", n.SSID, winner))
						continue
					}
					cfg, note := wifiConfig(n)
					if note != "" {
						part.Notes = append(part.Notes, note)
						continue
					}
					taken["wifi:"+n.SSID] = dp.Name
					networks = append(networks, cfg)
					added = true
				}
				if added {
					part.Fields = append(part.Fields, "openNetworkConfiguration")
				}
			case "apps":
				if a := spec.Apps; a != nil {
					for _, pkg := range forAndroid(a.Required, "required") {
						addApp(pkg, "FORCE_INSTALLED")
					}
					for _, pkg := range forAndroid(a.Blocked, "blocked") {
						addApp(pkg, "BLOCKED")
					}
				}
			case "kiosk":
				if k := spec.Kiosk; k != nil && k.Enabled && claim(key) {
					pkgs := forAndroid(k.Apps, "kiosk")
					switch {
					case len(pkgs) == 1:
						// Single-app mode: the app is installed and pinned to the screen.
						delete(apps, pkgs[0])
						appOrder = remove(appOrder, pkgs[0])
						addApp(pkgs[0], "KIOSK")
					case len(pkgs) > 1:
						// Locked-down launcher showing only these apps.
						set("kioskCustomLauncherEnabled", true)
						for _, pkg := range pkgs {
							if _, ok := apps[pkg]; !ok {
								addApp(pkg, "FORCE_INSTALLED")
							} else {
								part.Packages = append(part.Packages, pkg)
							}
						}
					default:
						part.Notes = append(part.Notes, "kiosk is enabled but lists no Android app")
					}
				}
			case "disk_encryption":
				if e := spec.DiskEncryption; e != nil && e.Required && claim(key) {
					part.Encrypt = true
					if e.EscrowKey {
						part.Notes = append(part.Notes, "Android has no recovery key to escrow")
					}
				}
			case "custom.android_policy":
				if cu := spec.Custom; cu != nil && len(cu.AndroidPolicy) > 0 {
					part.Custom = true
					customs = append(customs, customPart{raw: cu.AndroidPolicy, part: len(out.Parts)})
				}
			default:
				r := spec.Restrictions
				if r == nil || !strings.HasPrefix(key, "restrictions.") {
					continue
				}
				switch key {
				case "restrictions.camera":
					if r.Camera != nil && claim(key) {
						set("cameraAccess", pick(*r.Camera, "CAMERA_ACCESS_USER_CHOICE", "CAMERA_ACCESS_DISABLED"))
					}
				case "restrictions.screenshots":
					if r.Screenshots != nil && claim(key) {
						set("screenCaptureDisabled", !*r.Screenshots)
					}
				case "restrictions.app_store":
					// WHITELIST: Google Play offers only the apps this policy lists.
					if r.AppStore != nil && claim(key) {
						set("playStoreMode", pick(*r.AppStore, "BLACKLIST", "WHITELIST"))
					}
				case "restrictions.unknown_sources":
					if r.UnknownSources != nil && claim(key) {
						setSub("advancedSecurityOverrides", "untrustedAppsPolicy", pick(*r.UnknownSources, "ALLOW_INSTALL_DEVICE_WIDE", "DISALLOW_INSTALL"))
					}
				case "restrictions.usb_storage":
					if r.USBStorage != nil && claim(key) {
						set("mountPhysicalMediaDisabled", !*r.USBStorage)
						setSub("deviceConnectivityManagement", "usbDataAccess", pick(*r.USBStorage, "ALLOW_USB_DATA_TRANSFER", "DISALLOW_USB_FILE_TRANSFER"))
					}
				case "restrictions.bluetooth":
					if r.Bluetooth != nil && claim(key) {
						set("bluetoothDisabled", !*r.Bluetooth)
					}
				case "restrictions.cloud_backup":
					if r.CloudBackup != nil && claim(key) {
						set("backupService", pick(*r.CloudBackup, "BACKUP_SERVICE_USER_CHOICE", "BACKUP_SERVICE_DISABLED"))
					}
				case "restrictions.factory_reset":
					if r.FactoryReset != nil && claim(key) {
						set("factoryResetDisabled", !*r.FactoryReset)
					}
				case "restrictions.add_accounts":
					if r.AddAccounts != nil && claim(key) {
						set("modifyAccountsDisabled", !*r.AddAccounts)
					}
				case "restrictions.developer_options":
					if r.DeveloperOptions != nil && claim(key) {
						setSub("advancedSecurityOverrides", "developerSettings", pick(*r.DeveloperOptions, "DEVELOPER_SETTINGS_ALLOWED", "DEVELOPER_SETTINGS_DISABLED"))
					}
				case "restrictions.tethering":
					if r.Tethering != nil && claim(key) {
						setSub("deviceConnectivityManagement", "tetheringSettings", pick(*r.Tethering, "ALLOW_ALL_TETHERING", "DISALLOW_ALL_TETHERING"))
					}
				}
			}
		}
		out.Parts = append(out.Parts, part)
	}

	if len(networks) > 0 {
		body["openNetworkConfiguration"] = map[string]any{"Type": "UnencryptedConfiguration", "NetworkConfigurations": networks}
	}
	if len(appOrder) > 0 {
		list := make([]any, 0, len(appOrder))
		for _, pkg := range appOrder {
			list = append(list, apps[pkg])
		}
		body["applications"] = list
	}
	// Custom policy JSON goes on last, lowest priority first so that the
	// highest-priority policy has the final word.
	for i := len(customs) - 1; i >= 0; i-- {
		var extra map[string]any
		if err := json.Unmarshal(customs[i].raw, &extra); err != nil {
			p := &out.Parts[customs[i].part]
			p.Notes = append(p.Notes, "custom.android_policy is not a JSON object and was ignored")
			continue
		}
		delete(extra, "name")
		delete(extra, "version")
		mergeJSON(body, extra)
	}
	return out
}

func pick(allowed bool, yes, no string) string {
	if allowed {
		return yes
	}
	return no
}

func remove(list []string, v string) []string {
	out := list[:0]
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// passwordRequirements maps a passcode policy onto Android's device password
// rules. It returns nil when the policy asks for nothing.
func passwordRequirements(p *core.PasscodePolicy) map[string]any {
	req := map[string]any{"passwordScope": "SCOPE_DEVICE"}
	quality := ""
	switch {
	case p.RequireComplex:
		quality = "COMPLEX"
		req["passwordMinimumSymbols"] = 1
	case p.RequireAlphanumeric:
		quality = "ALPHANUMERIC"
	case p.MinLength > 0:
		quality = "NUMERIC"
	case p.Required:
		quality = "SOMETHING"
	}
	if quality != "" {
		req["passwordQuality"] = quality
	}
	if p.MinLength > 0 {
		req["passwordMinimumLength"] = p.MinLength
	}
	if p.MaxAgeDays > 0 {
		req["passwordExpirationTimeout"] = fmt.Sprintf("%ds", p.MaxAgeDays*86400)
	}
	if p.MaxFailedAttempts > 0 {
		req["maximumFailedPasswordsForWipe"] = p.MaxFailedAttempts
	}
	if p.History > 0 {
		req["passwordHistoryLength"] = p.History
	}
	if len(req) == 1 {
		return nil
	}
	return req
}

// wifiConfig turns a Wi-Fi network into an Open Network Configuration entry.
func wifiConfig(n core.WiFiNetwork) (map[string]any, string) {
	wifi := map[string]any{"SSID": n.SSID, "AutoConnect": n.AutoJoin}
	if n.Hidden {
		wifi["HiddenSSID"] = true
	}
	switch strings.ToLower(n.Security) {
	case "", "none", "open":
		wifi["Security"] = "None"
	case "wpa2", "wpa3", "wpa", "wpa-psk":
		// Android's WPA-PSK setting joins WPA2 and WPA3 personal networks alike.
		wifi["Security"] = "WPA-PSK"
		wifi["Passphrase"] = n.Password
	default:
		return nil, fmt.Sprintf("the Wi-Fi network %q uses %s, which needs certificate or EAP settings Forest's wifi setting does not carry; add it as openNetworkConfiguration under custom.android_policy", n.SSID, n.Security)
	}
	sum := sha256.Sum256([]byte(n.SSID))
	return map[string]any{"GUID": "forest-" + hex.EncodeToString(sum[:8]), "Name": n.SSID, "Type": "WiFi", "WiFi": wifi}, ""
}

// mergeJSON lays src over dst: objects are merged key by key, everything else
// is replaced. The applications list is merged by package name, so a custom
// policy can adjust one app without restating the generated list.
func mergeJSON(dst, src map[string]any) {
	for k, v := range src {
		switch sv := v.(type) {
		case map[string]any:
			if dv, ok := dst[k].(map[string]any); ok {
				mergeJSON(dv, sv)
				continue
			}
		case []any:
			if dv, ok := dst[k].([]any); ok && k == "applications" {
				dst[k] = mergeApps(dv, sv)
				continue
			}
		}
		dst[k] = v
	}
}

func mergeApps(dst, src []any) []any {
	index := map[string]int{}
	for i, a := range dst {
		if m, ok := a.(map[string]any); ok {
			if pkg, _ := m["packageName"].(string); pkg != "" {
				index[pkg] = i
			}
		}
	}
	for _, a := range src {
		m, ok := a.(map[string]any)
		pkg, _ := m["packageName"].(string)
		if i, found := index[pkg]; ok && found && pkg != "" {
			mergeJSON(dst[i].(map[string]any), m)
			continue
		}
		dst = append(dst, a)
	}
	return dst
}

// ---- applying ----

// linkState is the channel-private state kept with a device's link.
type linkState struct {
	Name string `json:"name"`           // enterprises/x/devices/y
	Mode string `json:"mode,omitempty"` // DEVICE_OWNER or PROFILE_OWNER
	Seen string `json:"seen,omitempty"` // fingerprint of the last device report processed

	PolicyHash    string            `json:"policy_hash,omitempty"`    // what was last written to Google
	PolicyVersion int64             `json:"policy_version,omitempty"` // Google's version of it
	Assigned      bool              `json:"assigned,omitempty"`       // the device was pointed at its policy
	Parts         []policyPart      `json:"parts,omitempty"`          // what each Forest policy contributed
	Reported      map[string]string `json:"reported,omitempty"`       // policy id -> last result sent to the core
}

func (c *Channel) loadState(ctx context.Context, externalID string) (*linkState, error) {
	link, err := c.a.Store.ChannelLink(ctx, ID, externalID)
	if err != nil {
		return nil, err
	}
	var st linkState
	_ = json.Unmarshal(link.State, &st)
	return &st, nil
}

func (c *Channel) saveState(ctx context.Context, externalID string, st *linkState) error {
	raw, _ := json.Marshal(st)
	return c.a.Store.SetChannelState(ctx, ID, externalID, raw)
}

// applyPolicy brings the device's Android policy in line with its desired
// Forest policies. It writes to Google only when the generated policy differs
// from the last one written, so it is cheap to call from Notify and from every
// sync, on every replica. g is the device as Google last returned it, or nil.
func (c *Channel) applyPolicy(ctx context.Context, cl *client, deviceID, externalID string, g *androidmanagement.Device) error {
	desired, err := c.a.DesiredPolicies(ctx, deviceID, ID)
	if err != nil {
		return err
	}
	comp := compile(desired)
	body, err := json.Marshal(comp.Body)
	if err != nil {
		return err
	}
	h := sha256.New()
	h.Write(body)
	for _, p := range comp.Parts {
		fmt.Fprintf(h, "|%s:%d", p.ID, p.Version)
	}
	hash := hex.EncodeToString(h.Sum(nil))
	name := policyName(cl, deviceID)

	c.work.Lock()
	defer c.work.Unlock()
	st, err := c.loadState(ctx, externalID)
	if err != nil {
		return err
	}
	changed := false
	if st.PolicyHash != hash {
		// The body can hold Wi-Fi passwords: it is never logged.
		version, err := cl.patchPolicy(ctx, name, body)
		if err != nil {
			return explain(err, cl.project)
		}
		st.PolicyHash, st.PolicyVersion, st.Parts, st.Reported = hash, version, comp.Parts, nil
		changed = true
	}
	if !st.Assigned || (g != nil && g.PolicyName != name) {
		if _, err := cl.svc.Enterprises.Devices.Patch(cl.deviceName(externalID), &androidmanagement.Device{PolicyName: name}).
			UpdateMask("policyName").Context(ctx).Do(); err != nil {
			if changed {
				_ = c.saveState(ctx, externalID, st)
			}
			return explain(err, cl.project)
		}
		st.Assigned = true
		changed = true
	}
	if g != nil && c.evaluate(ctx, deviceID, name, st, g) {
		changed = true
	}
	if !changed {
		return nil
	}
	return c.saveState(ctx, externalID, st)
}

var nonComplianceText = map[string]string{
	"API_LEVEL":           "this Android version is too old for the setting",
	"MANAGEMENT_MODE":     "not available in this management mode (for example on a work profile)",
	"USER_ACTION":         "waiting for the person using the device to act",
	"INVALID_VALUE":       "the device rejected the value",
	"APP_NOT_INSTALLED":   "the app is not installed",
	"UNSUPPORTED":         "this device does not support the setting",
	"APP_INSTALLED":       "a blocked app is installed",
	"APP_INCOMPATIBLE":    "the app is not compatible with the device",
	"APP_NOT_UPDATED":     "the app is installed but older than required",
	"DEVICE_INCOMPATIBLE": "the device is not compatible with the setting",
}

func (p *policyPart) owns(nc *androidmanagement.NonComplianceDetail) bool {
	if nc.PackageName != "" {
		for _, pkg := range p.Packages {
			if pkg == nc.PackageName {
				return true
			}
		}
	}
	for _, f := range p.Fields {
		top, _, _ := strings.Cut(f, ".")
		if f == nc.SettingName || (nc.FieldPath != "" && strings.HasPrefix(nc.FieldPath, f)) || (nc.FieldPath == "" && top == nc.SettingName) {
			return true
		}
	}
	return false
}

// evaluate reports each Forest policy as applied or failed once the device
// says it runs the policy version Forest last wrote, using the device's own
// non-compliance details for failures. It returns true if st changed.
func (c *Channel) evaluate(ctx context.Context, deviceID, name string, st *linkState, g *androidmanagement.Device) bool {
	if len(st.Parts) == 0 || g.AppliedPolicyName != name || g.AppliedPolicyVersion < st.PolicyVersion {
		return false // the device has not picked this version up yet: still pending
	}
	changed := false
	for i := range st.Parts {
		p := &st.Parts[i]
		var failures []string
		pending := false
		for _, nc := range g.NonComplianceDetails {
			mine := p.owns(nc)
			if !mine && p.Custom {
				// Not something Forest generated: it came from a custom policy.
				mine = !ownedByAny(st.Parts, nc)
			}
			if !mine {
				continue
			}
			if nc.NonComplianceReason == "PENDING" {
				pending = true // e.g. an app that is still installing
				continue
			}
			what := nc.SettingName
			if nc.PackageName != "" {
				what += " (" + nc.PackageName + ")"
			}
			why := firstNonEmpty(nonComplianceText[nc.NonComplianceReason], strings.ToLower(nc.NonComplianceReason), "not compliant")
			if nc.InstallationFailureReason != "" && nc.InstallationFailureReason != "INSTALLATION_FAILURE_REASON_UNSPECIFIED" {
				why += ", " + strings.ToLower(strings.ReplaceAll(nc.InstallationFailureReason, "_", " "))
			}
			failures = append(failures, what+": "+why)
		}
		if p.Encrypt {
			switch {
			case g.DeviceSettings == nil:
				pending = true // verified from the device's report, which has not arrived
			case !g.DeviceSettings.IsEncrypted:
				failures = append(failures, "disk_encryption: the device reports that its storage is not encrypted")
			}
		}
		status, detail := core.PolicyApplied, strings.Join(p.Notes, "; ")
		switch {
		case len(failures) > 0:
			sort.Strings(failures)
			status, detail = core.PolicyFailed, strings.Join(failures, "; ")
		case pending:
			continue
		}
		sig := fmt.Sprintf("%s|%d|%s", status, p.Version, detail)
		if st.Reported[p.ID] == sig {
			continue
		}
		if err := c.a.ReportPolicy(ctx, deviceID, p.ID, ID, p.Version, status, detail); err != nil {
			c.a.Log.Warn("android: report policy", "device", deviceID, "policy", p.ID, "err", err)
			continue
		}
		if st.Reported == nil {
			st.Reported = map[string]string{}
		}
		st.Reported[p.ID] = sig
		changed = true
	}
	return changed
}

func ownedByAny(parts []policyPart, nc *androidmanagement.NonComplianceDetail) bool {
	for i := range parts {
		if parts[i].owns(nc) {
			return true
		}
	}
	return false
}
