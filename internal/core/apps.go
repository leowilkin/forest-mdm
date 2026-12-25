package core

// App kinds: the file format an app in the library was uploaded as.
const (
	AppKindIPA = "ipa" // iPhone and iPad app, signed for in-house or ad-hoc distribution
)

// App is an app in Forest's library: uploaded once, installed on devices by
// policies that list it, and updated whenever a newer version is uploaded.
type App struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind" jsonschema:"file format: ipa"`
	Identifier string     `json:"identifier" jsonschema:"bundle identifier (Apple) or package name (Android)"`
	Name       string     `json:"name"`
	Platforms  []Platform `json:"platforms" jsonschema:"platforms the app runs on"`
	CreatedAt  Time       `json:"created_at"`
	UpdatedAt  Time       `json:"updated_at"`
	// Latest is the newest version, the one devices are given unless a policy pins another.
	Latest *AppVersion `json:"latest,omitempty"`
	// Versions is filled by apps.get, newest first.
	Versions []AppVersion `json:"versions,omitempty"`
}

// AppVersion is one uploaded build of an app.
type AppVersion struct {
	ID        string      `json:"id"`
	AppID     string      `json:"app_id"`
	Version   string      `json:"version" jsonschema:"the version people see (CFBundleShortVersionString)"`
	Build     string      `json:"build,omitempty" jsonschema:"the build number (CFBundleVersion)"`
	Label     string      `json:"label" jsonschema:"version and build as devices report them, e.g. 1.2 (34)"`
	MinOS     string      `json:"min_os,omitempty" jsonschema:"oldest OS version the app supports"`
	FileName  string      `json:"file_name"`
	Size      int64       `json:"size" jsonschema:"bytes"`
	SHA256    string      `json:"sha256"`
	Signing   *AppSigning `json:"signing,omitempty"`
	CreatedAt Time        `json:"created_at"`
}

// AppSigning is what the provisioning profile inside an iOS app says about
// who may install it.
type AppSigning struct {
	Distribution string `json:"distribution" jsonschema:"enterprise (any device) or ad_hoc / development (only the devices listed in the profile)"`
	Team         string `json:"team,omitempty"`
	TeamID       string `json:"team_id,omitempty"`
	ProfileName  string `json:"profile_name,omitempty"`
	ExpiresAt    Time   `json:"expires_at" jsonschema:"after this the app no longer opens on devices; upload a re-signed build before then"`
	// Devices lists the UDIDs an ad-hoc or development profile allows. Empty for enterprise.
	Devices []string `json:"devices,omitempty"`
}

// AppVersionLabel is how a version is shown and compared with what devices
// report: "1.2 (34)" when the build differs from the version, otherwise "1.2".
func AppVersionLabel(version, build string) string {
	switch {
	case version == "":
		return build
	case build == "" || build == version:
		return version
	}
	return version + " (" + build + ")"
}

// App install states.
const (
	AppInstalling = "installing" // the install was sent; waiting for the device to report the version
	AppInstalled  = "installed"  // the device reports the version it should have
	AppFailed     = "failed"     // the device refused or never installed it; Forest tries again later
)

// AppInstall is where one device stands with one library app.
type AppInstall struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name,omitempty"`
	AppID      string `json:"app_id"`
	VersionID  string `json:"version_id" jsonschema:"the version Forest is installing or installed"`
	Status     string `json:"status" jsonschema:"installing, installed or failed"`
	Detail     string `json:"detail,omitempty"`
	UpdatedAt  Time   `json:"updated_at"`
}
