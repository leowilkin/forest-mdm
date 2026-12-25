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
	Errors   []string `json:"errors,omitempty"`   // contradictions that made Forest refuse part of the policy
	Waiting  []string `json:"waiting,omitempty"`  // parts held back until something happens on the device
}

// customApp is a library APK as the device's policy carries it: installed as
// a CUSTOM app by the Forest companion app through the AMAPI SDK.
type customApp struct {
	AppID       string `json:"-"`
	VersionID   string `json:"-"`
	Package     string `json:"package"`
	VersionCode int64  `json:"version_code"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	Cert        string `json:"-"` // base64 SHA-256 of the signing certificate, as Google wants it
}

// library is what compile needs to know about the device's library apps.
type library struct {
	Apps      map[string]customApp // by Forest app id: the Android APKs the device should have
	Installed map[string]int64     // package -> version code of sideloaded apps on the device
	Companion string               // package of the Forest companion app; empty when not set up
	// WorkProfile is set when Google reports the device as managed through a
	// work profile, where Google does not offer custom apps.
	WorkProfile bool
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
//
// Precedence is per generated field, not per source: whatever a
// higher-priority policy put into the Android policy, through a Forest
// setting or through custom.android_policy, a lower-priority policy cannot
// replace, by either route. Within one policy, custom.android_policy is laid
// over that policy's own settings.
func compile(desired []app.DesiredPolicy, lib library) compiled {
	body := basePolicy()
	out := compiled{Body: body}
	taken := map[string]string{} // Forest setting key -> name of the policy that won it
	owner := map[string]string{} // generated field path, "app:<package>" or "net:<id>" -> policy that set it
	apps := map[string]map[string]any{}
	var appOrder []string
	var networks []any
	oncExtra := false
	custom := map[string]customApp{} // package -> library app the companion installs
	var companionParts []int         // parts that need the companion app

	for _, dp := range desired {
		part := policyPart{ID: dp.ID, Version: dp.Version}
		spec := dp.Spec
		frag := map[string]any{} // what this policy wants, before precedence
		note := func(format string, a ...any) { part.Notes = append(part.Notes, fmt.Sprintf(format, a...)) }
		// claim reports whether this policy wins the Forest setting.
		claim := func(key string) bool {
			if winner, ok := taken[key]; ok {
				note("%s is set by the higher-priority policy %q", key, winner)
				return false
			}
			taken[key] = dp.Name
			return true
		}
		set := func(field string, v any) { frag[field] = v }
		setSub := func(parent, field string, v any) {
			m, _ := frag[parent].(map[string]any)
			if m == nil {
				m = map[string]any{}
				frag[parent] = m
			}
			m[field] = v
		}
		own := func(pkg string) {
			for _, p := range part.Packages {
				if p == pkg {
					return
				}
			}
			part.Packages = append(part.Packages, pkg)
		}
		// setApp sets one field of an app's entry unless a higher-priority
		// policy already decided that field for that app.
		setApp := func(pkg, field string, v any, quiet bool) bool {
			key := "app:" + pkg + "." + field
			if w, ok := owner[key]; ok && w != dp.Name {
				if !quiet {
					note("the app %s: %s is already set by the higher-priority policy %q", pkg, field, w)
				}
				return false
			}
			if apps[pkg] == nil {
				apps[pkg] = map[string]any{"packageName": pkg}
				appOrder = append(appOrder, pkg)
			}
			apps[pkg][field] = v
			owner[key] = dp.Name
			own(pkg)
			return true
		}
		addApp := func(pkg, installType string) bool {
			if w := owner["app:"+pkg+".installType"]; w == dp.Name {
				note("the app %s is listed twice in this policy; the first entry (%s) is used", pkg, apps[pkg]["installType"])
				return false
			}
			return setApp(pkg, "installType", installType, false)
		}
		needsCompanion := false
		// lib reports the library app behind ref, if it is one this device gets.
		fromLibrary := func(a core.AppRef) (customApp, bool) {
			if a.AppID == "" {
				return customApp{}, false
			}
			ca, ok := lib.Apps[a.AppID]
			return ca, ok
		}
		forAndroid := func(list []core.AppRef, what string) []string {
			var pkgs []string
			for _, a := range list {
				if a.AppID != "" {
					// A library app: only APKs this device gets, through the companion app.
					ca, ok := fromLibrary(a)
					if !ok {
						continue
					}
					if lib.WorkProfile {
						part.Errors = append(part.Errors, fmt.Sprintf("%s app %s comes from the Forest app library, which Google installs only on fully managed devices, not on a work profile", what, ca.Package))
						continue
					}
					if lib.Companion == "" {
						part.Errors = append(part.Errors, fmt.Sprintf("%s app %s comes from the Forest app library, which needs the Forest companion app on the device. Publish the companion app as a private app in managed Google Play and enter its package name in Forest's Android settings.", what, ca.Package))
						continue
					}
					if _, seen := custom[ca.Package]; !seen {
						custom[ca.Package] = ca
					}
					needsCompanion = true
					pkgs = append(pkgs, ca.Package)
					continue
				}
				if a.Platform != "" && a.Platform != core.Android {
					continue
				}
				if a.ID == "" {
					continue
				}
				if a.URL != "" {
					note("%s app %s: Android installs from Google Play only, so its installer URL is ignored", what, a.ID)
				}
				pkgs = append(pkgs, a.ID)
			}
			return pkgs
		}
		addNetwork := func(id string, cfg any) bool {
			if w, ok := owner["net:"+id]; ok {
				if w != dp.Name {
					note("the Wi-Fi network %q is set by the higher-priority policy %q", id, w)
				}
				return false
			}
			owner["net:"+id] = dp.Name
			networks = append(networks, cfg)
			return true
		}

		installTypeFor := func(pkg string) string {
			if _, ok := custom[pkg]; ok {
				return "CUSTOM"
			}
			return "FORCE_INSTALLED"
		}
		var kiosk *core.KioskPolicy
		var customPolicy json.RawMessage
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
						note("screen_lock.grace_seconds has no Android equivalent; the screen asks for the passcode as soon as it locks")
					}
				}
			case "os_updates":
				if u := spec.OSUpdates; u != nil && claim(key) {
					switch {
					case u.DeferDays > 0:
						set("systemUpdate", map[string]any{"type": "POSTPONE"})
						if u.DeferDays != 30 {
							note("Android can only postpone system updates by a fixed 30 days")
						}
					case u.AutoInstall:
						set("systemUpdate", map[string]any{"type": "AUTOMATIC"})
					}
					if min := u.MinVersion[core.Android]; min != "" {
						if lvl, ok := apiLevel(min); ok {
							set("minimumApiLevel", lvl)
						} else {
							note("os_updates.min_version %q is not an Android version Forest knows; it is checked against the reported version only", min)
						}
					}
					if u.DeadlineDays > 0 {
						note("os_updates.deadline_days has no Android equivalent")
					}
				}
			case "wifi":
				added := false
				for _, n := range spec.WiFi {
					if n.SSID == "" {
						continue
					}
					cfg, problem := wifiConfig(n)
					if problem != "" {
						note("%s", problem)
						continue
					}
					if addNetwork(n.SSID, cfg) {
						added = true
					}
				}
				if added {
					part.Fields = append(part.Fields, "openNetworkConfiguration")
				}
			case "apps":
				if a := spec.Apps; a != nil {
					for _, pkg := range forAndroid(a.Required, "required") {
						addApp(pkg, installTypeFor(pkg))
					}
					for _, pkg := range forAndroid(a.Blocked, "blocked") {
						addApp(pkg, "BLOCKED")
					}
				}
			case "kiosk":
				// Decided after this policy's own apps, whatever order the keys come in.
				if k := spec.Kiosk; k != nil && k.Enabled && claim(key) {
					kiosk = k
				}
			case "disk_encryption":
				if e := spec.DiskEncryption; e != nil && e.Required && claim(key) {
					part.Encrypt = true
					if e.EscrowKey {
						note("Android has no recovery key to escrow")
					}
				}
			case "custom.android_policy":
				if cu := spec.Custom; cu != nil && len(cu.AndroidPolicy) > 0 {
					part.Custom = true
					customPolicy = cu.AndroidPolicy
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

		if kiosk != nil {
			pkgs := forAndroid(kiosk.Apps, "kiosk")
			// A kiosk needs its apps installed. If any of them is blocked by
			// this or a higher-priority policy the two contradict each other,
			// and neither silently wins: the kiosk is refused and says why.
			var blocked []string
			for _, pkg := range pkgs {
				if a, ok := apps[pkg]; ok && a["installType"] == "BLOCKED" {
					if w := owner["app:"+pkg+".installType"]; w == dp.Name {
						blocked = append(blocked, fmt.Sprintf("%s is blocked by this same policy", pkg))
					} else {
						blocked = append(blocked, fmt.Sprintf("%s is blocked by the higher-priority policy %q", pkg, w))
					}
				}
			}
			switch {
			case len(blocked) > 0:
				part.Errors = append(part.Errors, "kiosk mode was not applied because it needs an app that is blocked: "+strings.Join(blocked, "; ")+". Remove the block or take the app out of the kiosk.")
			case len(pkgs) == 0:
				note("kiosk is enabled but lists no Android app")
			case len(pkgs) == 1:
				// Single-app mode: the app is installed and pinned to the screen.
				// An app a higher-priority policy requires stays installed as
				// the kiosk app, so pinning it does not go against that policy.
				pkg := pkgs[0]
				if _, ok := custom[pkg]; ok {
					// A library app stays CUSTOM and is pinned with the KIOSK
					// role, which Google accepts only once the app is installed.
					if a, ok := apps[pkg]; !ok || a["installType"] == nil {
						setApp(pkg, "installType", "CUSTOM", false)
					} else {
						own(pkg)
					}
					if _, ok := lib.Installed[pkg]; ok {
						apps[pkg]["roles"] = []any{map[string]any{"roleType": "KIOSK"}}
					} else {
						part.Waiting = append(part.Waiting, "kiosk mode starts once the companion app has installed "+pkg)
					}
				} else if a, ok := apps[pkg]; ok && a["installType"] != nil {
					a["installType"] = "KIOSK"
					own(pkg)
				} else {
					setApp(pkg, "installType", "KIOSK", false)
				}
			default:
				// Locked-down launcher showing only these apps.
				set("kioskCustomLauncherEnabled", true)
				for _, pkg := range pkgs {
					if a, ok := apps[pkg]; ok && a["installType"] != nil {
						own(pkg) // installed already, by this or a higher-priority policy
					} else {
						setApp(pkg, "installType", installTypeFor(pkg), false)
					}
				}
			}
		}

		if len(customPolicy) > 0 {
			var extra map[string]any
			if err := json.Unmarshal(customPolicy, &extra); err != nil {
				note("custom.android_policy is not a JSON object and was ignored")
			} else {
				delete(extra, "name")
				delete(extra, "version")
				// Apps and Wi-Fi networks keep their per-item precedence.
				if list, ok := extra["applications"].([]any); ok {
					delete(extra, "applications")
					for _, item := range list {
						m, _ := item.(map[string]any)
						pkg, _ := m["packageName"].(string)
						if pkg == "" {
							note("custom.android_policy: an applications entry without a packageName was ignored")
							continue
						}
						fields := make([]string, 0, len(m))
						for f := range m {
							if f != "packageName" {
								fields = append(fields, f)
							}
						}
						sort.Strings(fields)
						for _, f := range fields {
							if !setApp(pkg, f, m[f], true) {
								note("custom.android_policy: %s of the app %s is already set by the higher-priority policy %q", f, pkg, owner["app:"+pkg+"."+f])
							}
						}
					}
				}
				if onc, ok := extra["openNetworkConfiguration"].(map[string]any); ok {
					if list, ok := onc["NetworkConfigurations"].([]any); ok {
						delete(onc, "NetworkConfigurations")
						for _, item := range list {
							m, _ := item.(map[string]any)
							id, _ := m["Name"].(string)
							if id == "" {
								id, _ = m["GUID"].(string)
							}
							if id == "" {
								note("custom.android_policy: a network without a Name or GUID was ignored")
								continue
							}
							if addNetwork(id, item) {
								part.Fields = append(part.Fields, "openNetworkConfiguration")
							}
						}
					}
					if len(onc) == 0 {
						delete(extra, "openNetworkConfiguration")
					} else {
						oncExtra = true
					}
				}
				mergeJSON(frag, extra)
			}
		}
		layer(body, frag, "", dp.Name, owner, &part)
		part.Fields = dedupe(part.Fields)
		if needsCompanion {
			companionParts = append(companionParts, len(out.Parts))
		}
		out.Parts = append(out.Parts, part)
	}

	if len(networks) > 0 || oncExtra {
		onc, _ := body["openNetworkConfiguration"].(map[string]any)
		if onc == nil {
			onc = map[string]any{}
			body["openNetworkConfiguration"] = onc
		}
		if _, ok := onc["Type"]; !ok {
			onc["Type"] = "UnencryptedConfiguration"
		}
		if len(networks) > 0 {
			onc["NetworkConfigurations"] = networks
		}
	}
	// Library apps a higher-priority policy blocked, or gave as a Google Play
	// app, are not the companion's to install.
	var queue []customApp
	for pkg, ca := range custom {
		if a := apps[pkg]; a != nil && a["installType"] == "CUSTOM" {
			a["signingKeyCerts"] = []any{map[string]any{"signingKeyCertFingerprintSha256": ca.Cert}}
			a["customAppConfig"] = map[string]any{"userUninstallSettings": "DISALLOW_UNINSTALL_BY_USER"}
			queue = append(queue, ca)
		}
	}
	if len(queue) > 0 {
		sort.Slice(queue, func(i, j int) bool { return queue[i].Package < queue[j].Package })
		list, _ := json.Marshal(queue)
		a := apps[lib.Companion]
		if a == nil {
			a = map[string]any{"packageName": lib.Companion}
			apps[lib.Companion] = a
			appOrder = append(appOrder, lib.Companion)
		}
		a["installType"] = "FORCE_INSTALLED"
		a["roles"] = []any{map[string]any{"roleType": "COMPANION_APP"}}
		a["managedConfiguration"] = map[string]any{"apps": string(list)}
		for _, i := range companionParts {
			out.Parts[i].Packages = append(out.Parts[i].Packages, lib.Companion)
		}
	}
	if len(appOrder) > 0 {
		list := make([]any, 0, len(appOrder))
		for _, pkg := range appOrder {
			list = append(list, apps[pkg])
		}
		body["applications"] = list
	}
	return out
}

// layer puts one policy's fields into the Android policy. A field a
// higher-priority policy already set is left alone, with a note; objects are
// descended into so that ownership is per leaf field.
func layer(dst, src map[string]any, prefix, policy string, owner map[string]string, part *policyPart) {
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := src[k]
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if w, ok := owner[p]; ok && w != policy {
			part.Notes = append(part.Notes, fmt.Sprintf("%s is set by the higher-priority policy %q", p, w))
			continue
		}
		if sv, ok := v.(map[string]any); ok {
			if _, owned := owner[p]; !owned {
				dv, isMap := dst[k].(map[string]any)
				if !isMap {
					dv = map[string]any{}
					dst[k] = dv
				}
				layer(dv, sv, p, policy, owner, part)
				continue
			}
		} else if w := ownerBelow(owner, p, policy); w != "" {
			part.Notes = append(part.Notes, fmt.Sprintf("%s has fields set by the higher-priority policy %q", p, w))
			continue
		}
		dst[k] = v
		owner[p] = policy
		part.Fields = append(part.Fields, p)
	}
}

// ownerBelow returns another policy that owns a field underneath path.
func ownerBelow(owner map[string]string, path, policy string) string {
	for p, w := range owner {
		if w != policy && strings.HasPrefix(p, path+".") {
			return w
		}
	}
	return ""
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	out := list[:0]
	for _, v := range list {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func pick(allowed bool, yes, no string) string {
	if allowed {
		return yes
	}
	return no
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
	Name      string `json:"name"`                // enterprises/x/devices/y
	Mode      string `json:"mode,omitempty"`      // DEVICE_OWNER or PROFILE_OWNER, as Google reported it
	Ownership string `json:"ownership,omitempty"` // COMPANY_OWNED or PERSONALLY_OWNED, as Google reported it
	Seen      string `json:"seen,omitempty"`      // fingerprint of the last device report processed

	// Foreign marks a device Forest took in without having enrolled it with
	// one of its own valid links (it was in an enterprise connected later, or
	// an administrator accepted it). Such a device keeps whatever policy it
	// has at Google until an administrator assigns it a Forest policy.
	Foreign bool `json:"foreign,omitempty"`

	PolicyHash    string            `json:"policy_hash,omitempty"`    // what was last written to Google
	PolicyVersion int64             `json:"policy_version,omitempty"` // Google's version of it
	Assigned      bool              `json:"assigned,omitempty"`       // the device was pointed at its policy
	Parts         []policyPart      `json:"parts,omitempty"`          // what each Forest policy contributed
	Reported      map[string]string `json:"reported,omitempty"`       // policy id (or "app:" + app id) -> last result sent to the core

	// Installed holds the version code of every sideloaded app the device
	// last reported, so library apps can be followed between reports.
	Installed map[string]int64 `json:"installed,omitempty"`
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
// sync. g is the device as Google last returned it, or nil.
//
// The caller holds the channel lease, and both the desired policies and the
// stored state are read here, inside it: two replicas can therefore never
// write a device's policy and its recorded hash in different orders.
func (c *Channel) applyPolicy(ctx context.Context, cl *client, l *lease, deviceID, externalID string, g *androidmanagement.Device) error {
	st, err := c.loadState(ctx, externalID)
	if err != nil {
		return err
	}
	desired, err := c.a.DesiredPolicies(ctx, deviceID, ID)
	if err != nil {
		return err
	}
	if st.Foreign && !st.Assigned && len(desired) == 0 {
		// Nobody has assigned this device a Forest policy yet. Replacing the
		// policy it came with could uninstall its apps, so it is left alone.
		return nil
	}
	lib, err := c.library(ctx, deviceID, st)
	if err != nil {
		return err
	}
	comp := compile(desired, lib)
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

	// The device runs a newer version of its policy than the one Forest wrote:
	// something else changed it at Google. Write Forest's again.
	drift := g != nil && st.Assigned && g.AppliedPolicyName == name && g.AppliedPolicyVersion > st.PolicyVersion
	if drift {
		c.a.Log.Warn("android: a device's policy was changed at Google outside Forest; writing it again", "device", deviceID)
	}
	changed := false
	if st.PolicyHash != hash || drift {
		if err := l.holding(ctx); err != nil {
			return err
		}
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
	if c.evaluate(ctx, deviceID, name, st, g) {
		changed = true
	}
	if c.reportApps(ctx, deviceID, lib, st, g) {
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

func nonComplianceLine(nc *androidmanagement.NonComplianceDetail) string {
	what := nc.SettingName
	if nc.PackageName != "" {
		what += " (" + nc.PackageName + ")"
	}
	why := firstNonEmpty(nonComplianceText[nc.NonComplianceReason], strings.ToLower(nc.NonComplianceReason), "not compliant")
	if nc.InstallationFailureReason != "" && nc.InstallationFailureReason != "INSTALLATION_FAILURE_REASON_UNSPECIFIED" {
		why += ", " + strings.ToLower(strings.ReplaceAll(nc.InstallationFailureReason, "_", " "))
	}
	return what + ": " + why
}

// baseFields are the fields every generated policy carries for inventory.
// A device that cannot honor one of them is not failing anybody's policy.
var baseFields = map[string]bool{"statusReportingSettings": true}

// evaluate reports each Forest policy as pending, applied or failed.
//
// A policy Forest refused to translate in full is failed at once. Otherwise
// nothing is called applied until the device says it runs exactly the policy
// version Forest last wrote; until then, and while the device lists something
// of the policy as pending, the policy is reported as pending, also when it
// had been applied before. Failures come from the device's own
// non-compliance details. A detail Forest cannot tie to one policy goes to
// the policy carrying custom.android_policy if there is one, and otherwise
// fails every policy that contributed settings, because hiding it would turn
// a real failure into a success. It returns true if st changed.
func (c *Channel) evaluate(ctx context.Context, deviceID, name string, st *linkState, g *androidmanagement.Device) bool {
	if len(st.Parts) == 0 {
		return false
	}
	current := g != nil && g.AppliedPolicyName == name && g.AppliedPolicyVersion == st.PolicyVersion
	hasCustom := false
	for i := range st.Parts {
		hasCustom = hasCustom || st.Parts[i].Custom
	}
	var stray []string
	if current && !hasCustom {
		for _, nc := range g.NonComplianceDetails {
			if nc.NonComplianceReason != "PENDING" && !baseFields[nc.SettingName] && !ownedByAny(st.Parts, nc) {
				stray = append(stray, nonComplianceLine(nc)+" (the device did not say which policy this belongs to)")
			}
		}
	}
	changed := false
	for i := range st.Parts {
		p := &st.Parts[i]
		var failures, waiting []string
		failures = append(failures, p.Errors...)
		waiting = append(waiting, p.Waiting...)
		switch {
		case g == nil:
			if len(failures) == 0 {
				continue // nothing new is known about the device
			}
		case !current:
			waiting = append(waiting, "the device has not applied this version of its policy yet")
		default:
			for _, nc := range g.NonComplianceDetails {
				mine := p.owns(nc)
				if !mine && p.Custom {
					// Not something Forest generated: it came from a custom policy.
					mine = !baseFields[nc.SettingName] && !ownedByAny(st.Parts, nc)
				}
				if !mine {
					continue
				}
				if nc.NonComplianceReason == "PENDING" {
					what := nc.SettingName
					if nc.PackageName != "" {
						what += " (" + nc.PackageName + ")"
					}
					waiting = append(waiting, what+" is still being applied") // e.g. an app that is installing
					continue
				}
				failures = append(failures, nonComplianceLine(nc))
			}
			if len(p.Fields) > 0 || len(p.Packages) > 0 {
				failures = append(failures, stray...)
			}
			if p.Encrypt {
				switch {
				case g.DeviceSettings == nil:
					waiting = append(waiting, "the device has not reported its encryption state yet")
				case !g.DeviceSettings.IsEncrypted:
					failures = append(failures, "disk_encryption: the device reports that its storage is not encrypted")
				}
			}
		}
		status, detail := core.PolicyApplied, strings.Join(p.Notes, "; ")
		switch {
		case len(failures) > 0:
			sort.Strings(failures)
			status, detail = core.PolicyFailed, strings.Join(failures, "; ")
		case len(waiting) > 0:
			sort.Strings(waiting)
			status, detail = core.PolicyPending, strings.Join(waiting, "; ")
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
