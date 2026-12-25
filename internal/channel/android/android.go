// Package android is the Android channel: phones and tablets managed through
// Google's Android Management API (Android Enterprise).
//
// Forest talks to Google's API from the server with the administrator's own
// Google Cloud service account. Google's Android Device Policy app on the
// device does the enforcing, so there is no Forest app on the phone and no
// device-facing protocol here: devices are listed, policies patched and
// commands issued through the API.
//
//	setup.go     operations, the setup guide and the enterprise signup callback
//	client.go    the API client, built from settings on demand
//	enroll.go    enrollment tokens and the QR code / link methods
//	sync.go      the device list loop: enroll, inventory, removal
//	policy.go    core.PolicySpec -> one Android policy per device
//	commands.go  lock, restart, wipe ... and learning how they ended
package android

import (
	"context"
	"net/http"
	"sync"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

const ID = "android"

// Setting keys and kv buckets, all prefixed with the channel id.
const (
	setKey            = "android.service_account_key" // secret: the JSON key file
	setProject        = "android.project_id"
	setAccount        = "android.service_account"
	setEnterprise     = "android.enterprise" // enterprises/LC...
	setEnterpriseName = "android.enterprise_display"
	// setAdoptBefore is set when an existing enterprise is connected: devices
	// enrolled in it before that moment are taken over as they are.
	setAdoptBefore = "android.adopt_before"

	bucketState  = "android.state"  // signup in progress, sync lease, last sync
	bucketTokens = "android.tokens" // Google enrollment tokens per Forest token
	bucketOps    = "android.ops"    // issued commands waiting for their result
	bucketKnown  = "android.known"  // devices Forest has enrolled (by Google's id), and ones an administrator approved
)

// Options change how the channel reaches Google. The zero value is production;
// tests point Endpoint and TokenURL at a fake.
type Options struct {
	Endpoint   string       // API base URL; empty means Google's
	TokenURL   string       // OAuth token endpoint; empty means Google's
	HTTPClient *http.Client // transport for API and token requests; nil means the default
	// SyncInterval is how often the device list is read. Zero means one
	// minute; a negative value turns the background loop off.
	SyncInterval time.Duration
}

// Channel implements app.Channel.
type Channel struct {
	a      *app.App
	opt    Options
	holder string // this process, for the sync lease

	// mu guards the memoized client and health check. Both are derived purely
	// from settings, so every replica computes the same thing.
	mu     sync.Mutex
	cl     *client
	clKey  string
	health healthMemo

	// work serializes changes to one device's policy state inside this process.
	work sync.Mutex
	// syncing lets one sync run at a time in this process; a lease in the
	// database does the same across replicas.
	syncing sync.Mutex
}

// New returns the channel as the server uses it.
func New() app.Channel { return NewWith(Options{}) }

// NewWith returns the channel with non-default options.
func NewWith(o Options) *Channel { return &Channel{opt: o, holder: app.NewSecret(8)} }

var platforms = []core.Platform{core.Android}

// settings lists exactly the policy setting keys compile (policy.go) handles.
var settings = []string{
	"passcode", "screen_lock", "os_updates", "wifi", "apps", "kiosk", "disk_encryption",
	"restrictions.camera", "restrictions.screenshots", "restrictions.app_store", "restrictions.unknown_sources",
	"restrictions.usb_storage", "restrictions.bluetooth", "restrictions.cloud_backup", "restrictions.factory_reset",
	"restrictions.add_accounts", "restrictions.developer_options", "restrictions.tethering",
	"custom.android_policy",
}

var commands = []string{core.CmdLock, core.CmdRestart, core.CmdClearPasscode, core.CmdLostModeOn, core.CmdLostModeOff,
	core.CmdWipe, core.CmdUnenroll, core.CmdRaw}

func (c *Channel) Info() app.ChannelInfo {
	return app.ChannelInfo{ID: ID, Name: "Android devices",
		Description: "Android phones and tablets through Android Enterprise. Forest calls Google's Android Management API with your own Google Cloud service account; devices enroll by scanning a QR code, fully managed or with a work profile.",
		Platforms:   platforms,
		Commands:    map[core.Platform][]string{core.Android: commands},
		Settings:    map[core.Platform][]string{core.Android: settings},
		Notes: []string{
			"Needs a Google account for setup and Google Play services on every device. Devices without Google services (AOSP builds, some regions and vendors) are not covered. They would need a Forest device-owner app sideloaded by QR code, in the style of Headwind MDM; that is on the roadmap and not built.",
			"Device inventory and policies are stored in Google's Android Management API by design: Google sees model, serial number, IMEI, installed apps and the policy of every device. Forest reads devices from Google about once a minute, so changes on a device take a minute or two to show.",
			"A fully managed (company-owned) device can only leave management by being erased. wipe factory-resets it, and so does unenroll, which therefore asks for {\"erase\": true} in its payload on these devices.",
			"On a personal device with a work profile, wipe and unenroll both remove the work profile and everything in it. Personal apps and data are not touched, and Forest cannot erase the whole phone.",
			"Deleting a device record in Forest does not remove management. Send unenroll or wipe; otherwise the device is found in Google again at the next sync.",
			"restart, lost mode and kiosk mode work on fully managed devices only. clear_passcode can fail on a work profile until the user has unlocked the device once after enrolling.",
			"Managed devices only see the apps a policy lists in Google Play unless a policy sets restrictions.app_store to true. Apps are installed from Google Play (public or private apps); installing an APK from a URL is not possible through this API.",
			"Android is always encrypted on current devices: disk_encryption is verified from what the device reports, not switched on. passcode.max_failed_attempts erases the device (or the work profile) after that many wrong attempts. os_updates.defer_days becomes Android's fixed 30-day postponement, and os_updates.deadline_days has no Android equivalent.",
			"An enrollment link's expiry, revocation and single use are passed on to Google. A limit above one use cannot be: Forest counts uses when devices appear and removes a device that enrolled after the limit was reached, which erases a fully managed device.",
			"A device that turns up with a link that stopped working more than an hour before Forest first saw it is not erased and not enrolled: it is held, listed in android.status, and an administrator accepts or removes it. This mostly happens after restoring Forest from an older backup.",
			"A new passcode sent with clear_passcode is removed from the stored command once Google has it. Until the channel picks the command up (normally at once) it is stored like any other command payload.",
			"Google limits how many devices a new Cloud project may manage and reviews requests for more; see Google's permissible usage page for the Android Management API.",
			"There is no equivalent for restrictions.airdrop, restrictions.voice_assistant or restrictions.remove_management: a work profile can always be removed by its owner, and a fully managed device never lets the user remove management.",
		}}
}

func (c *Channel) Start(ctx context.Context, a *app.App) error {
	c.a = a
	if c.opt.SyncInterval >= 0 {
		go c.loop(ctx)
	}
	return nil
}

func (c *Channel) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /android/signup/callback", c.handleSignupCallback)
}

// Ready: a working key was uploaded and an enterprise is bound.
func (c *Channel) Ready(ctx context.Context) bool {
	return c.a.Setting(ctx, setKey) != "" && c.a.Setting(ctx, setEnterprise) != ""
}

// Notify does the work itself, because Android devices do not check in with
// Forest: queued commands are issued through the API and the device's policy
// is regenerated if its desired set changed.
func (c *Channel) Notify(ctx context.Context, d *core.Device, link *core.DeviceChannel) error {
	cl, err := c.bound(ctx)
	if err != nil {
		return err
	}
	c.runCommands(ctx, cl, d, link.ExternalID)
	if _, err := c.a.Store.ChannelLink(ctx, ID, link.ExternalID); err != nil {
		return nil // a wipe or unenroll just removed the device
	}
	return c.applyPolicy(ctx, cl, d.ID, link.ExternalID, nil)
}
