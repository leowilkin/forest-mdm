// Package android is the Android channel: phones and tablets managed through
// Google's Android Management API (Android Enterprise).
//
// Forest talks to Google's API from the server with the administrator's own
// Google Cloud service account. Google's Android Device Policy app on the
// device does the enforcing, and there is no device-facing protocol here:
// devices are listed, policies patched and commands issued through the API.
// The one Forest app that may be on such a phone is the companion app, which
// installs library APKs (apps.go); it is configured through the policy too.
//
//	setup.go     operations, the setup guide and the enterprise signup callback
//	client.go    the API client, built from settings on demand
//	enroll.go    enrollment tokens and the QR code / link methods
//	sync.go      the device list loop: enroll, inventory, removal
//	policy.go    core.PolicySpec -> one Android policy per device
//	commands.go  lock, restart, wipe ... and learning how they ended
//	apps.go      library APKs through the Forest companion app
package android

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/store"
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
	// setCompanion is the package of the Forest companion app, published by
	// the administrator as a private app in managed Google Play. Library
	// APKs reach devices through it.
	setCompanion = "android.companion_package"

	bucketState  = "android.state"  // signup in progress, sync lease, last sync
	bucketTokens = "android.tokens" // Google enrollment tokens per Forest token
	bucketOps    = "android.ops"    // issued commands waiting for their result
	bucketKnown  = "android.known"  // devices Forest has enrolled (by Google's id), and ones an administrator approved
	bucketHeld   = "android.held"   // devices waiting for an administrator, one entry each
	bucketDead   = "android.dead"   // when Forest noticed an enrollment link had stopped working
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
	// LeaseTTL is how long the channel's database lease lasts without being
	// renewed. Zero means two minutes.
	LeaseTTL time.Duration
	// TokenTimeout bounds one request for an access token. Zero means twenty
	// seconds.
	TokenTimeout time.Duration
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

	// busy lets one holder of the lease work at a time inside this process;
	// the lease in the database does the same across replicas (lease.go).
	busy sync.Mutex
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
		Description: "Android phones and tablets through Android Enterprise. Forest calls Google's Android Management API with your own Google Cloud service account; devices enroll by scanning a QR code, as company-owned fully managed devices or as personally owned devices with a work profile.",
		Platforms:   platforms,
		Commands:    map[core.Platform][]string{core.Android: commands},
		Settings:    map[core.Platform][]string{core.Android: settings},
		Notes: []string{
			"Needs a Google account for setup and Google Play services on every device. Devices without Google services (AOSP builds, some regions and vendors) are not covered. For those, enroll with the Forest agent for Android instead: its QR code installs Forest's own device-owner app, which needs no Google services.",
			"Device inventory and policies are stored in Google's Android Management API by design: Google sees model, serial number, IMEI, installed apps and the policy of every device. Forest reads devices from Google about once a minute, so changes on a device take a minute or two to show. Commands and policy changes are sent at once, or with the next read if Forest is busy reading.",
			"Two things describe an Android device and they are not the same: who owns it (company-owned or personally owned) and how it is managed (fully managed, or with a work profile). A company-owned device can have a work profile too. Forest's enrollment QR code makes company-owned fully managed devices, and its work profile link makes personally owned devices with a work profile; other combinations come from enterprises connected with existing devices, or from using the work profile code during the first setup of a new device.",
			"wipe removes the device from the enterprise at Google. A fully managed device is factory reset. On a personally owned device only the work profile and everything in it is removed, and Forest cannot erase the whole phone. A company-owned device with a work profile is company-owned: Google documents a wipe as a factory reset for it. Google attempts the wipe the next time the device is online and does not guarantee it for a device that stays offline for a long time.",
			"unenroll does the same removal. Without anything extra it only runs when Google reports the device as personally owned with a work profile, where it deletes the work profile and leaves personal apps and data alone. For every other device (fully managed, company-owned with a work profile, or a kind Google has not reported) it is refused unless the payload says {\"erase\": true}, because the device may be erased. A company-owned device with a work profile can be handed to its user without erasing personal data with Google's RELINQUISH_OWNERSHIP, sent as a raw command.",
			"Forest never removes a device, a work profile or an enterprise on its own judgment, with one exception: a device whose enrollment link Forest's own records prove was already expired, revoked, deleted or used up at the moment Google says the device enrolled is removed from the enterprise again, which erases a company-owned device. When the records cannot prove that either way (the link was revoked around the time of enrollment, the link is not known to this server, the records were lost in a restore, Google gave no enrollment time), the device is held instead: it gets no Forest record and nothing is sent to it, android.status lists it, and an administrator accepts or removes it. When Forest could not read its own database, or lost its turn to another replica while working, it decides nothing: the device stays as it is and is looked at again at the next read. A device still in the setup wizard is never removed.",
			"An enrollment link's expiry, revocation and single use are passed on to Google. A limit above one use cannot be: Forest counts uses when devices appear, oldest enrollment first. A device whose link stopped working between its enrollment and Forest's next read is still enrolled, and joins the link's group.",
			"Deleting a device record in Forest does not remove management. Send unenroll or wipe; otherwise the device is found in Google again at the next sync and comes back without using its enrollment link a second time.",
			"Disconnecting the enterprise (android.enterprise.unbind) only makes Forest forget it: devices and the enterprise stay as they are at Google. Removing the devices or deleting the enterprise are separate, explicit options of that operation, and both erase company-owned devices.",
			"Connecting an enterprise that already has devices (android.enterprise.adopt) changes nothing on them. Such a device, and a held device an administrator accepted, keeps the policy it has at Google until it is assigned a Forest policy. Forest's policy then replaces it, and apps not listed in a Forest policy are uninstalled from the device unless a policy sets restrictions.app_store to true.",
			"restart works on fully managed devices only. Lost mode works on fully managed devices and on company-owned devices with a work profile, not on personally owned ones. Kiosk mode needs a fully managed device. clear_passcode can fail on a work profile until the user has unlocked the device once after enrolling.",
			"Managed devices only see the apps a policy lists in Google Play unless a policy sets restrictions.app_store to true. Google installs apps from Google Play (public or private apps) and never from an installer URL. APKs uploaded to Forest's app library are installed by the Forest companion app instead (android.companion.set): it is published once as a private app in managed Google Play, holds Android's COMPANION_APP role, downloads each APK from Forest and installs it as a custom app. That works on fully managed devices only, needs a public URL Forest can be reached at, and keeps devices on the newest upload unless a policy pins a version. A library app as the single kiosk app is pinned once the device reports it installed, because Google accepts the kiosk role for a custom app only then.",
			"When several policies apply to a device, the higher-priority policy wins field by field, whether a field comes from a Forest setting or from custom.android_policy; within one policy custom.android_policy is laid over that policy's own settings. Policies of the same priority rank by name. A kiosk that needs an app blocked by the same policy, or by one that ranks above it, is not applied, and the kiosk policy is reported as failed with the reason.",
			"A policy is reported as applied only once the device says it runs exactly the version Forest wrote and lists nothing of it as pending or failing. A problem the device reports for a setting that no Forest policy set is not dropped: it is reported on the policy with custom.android_policy if there is one, otherwise on every policy that contributed settings.",
			"Android is always encrypted on current devices: disk_encryption is verified from what the device reports, not switched on. passcode.max_failed_attempts erases the device (or the work profile) after that many wrong attempts. os_updates.defer_days becomes Android's fixed 30-day postponement, and os_updates.deadline_days has no Android equivalent.",
			"Whether a device is rooted is not something Google reports. Forest shows Google's security posture (android_security_posture) and marks a device as not rooted only when the posture is SECURE; AT_RISK and POTENTIALLY_COMPROMISED leave it unknown.",
			"A new passcode sent with clear_passcode (or as newPassword in a raw command) is removed from the stored command once the channel picks the command up, which is normally at once. A command that was canceled or has expired by then is not sent to Google.",
			"Google limits how many devices a new Cloud project may manage and reviews requests for more; see Google's permissible usage page for the Android Management API.",
			"There is no equivalent for restrictions.airdrop, restrictions.voice_assistant or restrictions.remove_management: the owner of a personally owned device can always remove its work profile, and a fully managed device never lets the user remove management.",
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
// is regenerated if its desired set changed. It runs under the channel lease
// and reads the device's link after it has it. If the lease is busy for too
// long (a sync of a large fleet), Notify gives up quietly: every sync issues
// queued commands and brings policies up to date as well.
func (c *Channel) Notify(ctx context.Context, d *core.Device, link *core.DeviceChannel) error {
	cl, err := c.bound(ctx)
	if err != nil {
		return err
	}
	ext := link.ExternalID
	err = c.exclusive(ctx, waitNotify, func(ctx context.Context, l *lease) error {
		if _, err := c.a.Store.ChannelLink(ctx, ID, ext); errors.Is(err, store.ErrNotFound) {
			return nil // the device left in the meantime
		} else if err != nil {
			return err
		}
		c.runCommands(ctx, cl, l, d.ID, ext)
		if _, err := c.a.Store.ChannelLink(ctx, ID, ext); errors.Is(err, store.ErrNotFound) {
			return nil // a wipe or unenroll just removed the device
		} else if err != nil {
			return err
		}
		return c.applyPolicy(ctx, cl, l, d.ID, ext, nil)
	})
	if errors.Is(err, errBusy) {
		c.a.Log.Debug("android: busy; the next sync delivers this", "device", d.ID)
		return nil
	}
	return err
}
