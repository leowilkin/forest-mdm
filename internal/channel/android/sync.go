package android

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"google.golang.org/api/androidmanagement/v1"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

// SyncResult says what one read of the device list changed.
type SyncResult struct {
	Devices  int `json:"devices" jsonschema:"devices Google lists for the enterprise"`
	Enrolled int `json:"enrolled" jsonschema:"devices that were new to Forest"`
	Updated  int `json:"updated" jsonschema:"known devices whose report had changed"`
	Removed  int `json:"removed" jsonschema:"devices that are gone from Google and were marked unenrolled"`
	Rejected int `json:"rejected" jsonschema:"devices removed from the enterprise again because Forest's records prove their enrollment link was already invalid when they enrolled"`
	Held     int `json:"held" jsonschema:"devices in the enterprise that Forest did not enroll and did not remove, because it cannot prove either way whether their enrollment link was valid; android.status lists them and android.devices.accept or android.devices.remove settles each one"`
}

// HeldDevice is a device Google lists that Forest will neither enroll nor
// remove on its own.
type HeldDevice struct {
	ID         string `json:"id" jsonschema:"Google's id for the device; pass it to android.devices.accept or android.devices.remove"`
	Name       string `json:"name"`
	Serial     string `json:"serial,omitempty"`
	Mode       string `json:"mode,omitempty" jsonschema:"DEVICE_OWNER (fully managed) or PROFILE_OWNER (work profile), as Google reports it"`
	Ownership  string `json:"ownership,omitempty" jsonschema:"COMPANY_OWNED or PERSONALLY_OWNED, as Google reports it"`
	EnrolledAt string `json:"enrolled_at,omitempty"`
	Reason     string `json:"reason"`
	NeedsErase bool   `json:"needs_erase" jsonschema:"true unless Google reports a personally owned device with a work profile. android.devices.remove then needs erase=true, because removing the device can erase all of it"`
}

type lastSync struct {
	At      core.Time `json:"at"`
	Problem string    `json:"problem,omitempty"`
}

// clockGrace allows for Google's clock and Forest's disagreeing when an
// enrollment time is compared with a moment Forest recorded.
const clockGrace = 5 * time.Minute

// loop reads the device list on an interval. Every replica runs it; the lease
// lets one of them do the work each round.
func (c *Channel) loop(ctx context.Context) {
	every := c.opt.SyncInterval
	if every == 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !c.Ready(ctx) {
			continue
		}
		if _, err := c.syncOnce(ctx, 0); err != nil && !errors.Is(err, errBusy) && ctx.Err() == nil {
			c.a.Log.Warn("android: sync failed", "err", err)
		}
	}
}

func listDevices(ctx context.Context, cl *client) ([]*androidmanagement.Device, error) {
	var out []*androidmanagement.Device
	err := cl.svc.Enterprises.Devices.List(cl.enterprise).PageSize(100).Pages(ctx, func(r *androidmanagement.ListDevicesResponse) error {
		out = append(out, r.Devices...)
		return nil
	})
	return out, err
}

// SyncNow reads the enterprise's devices from Google and reconciles Forest
// with them: new devices are enrolled, known ones get fresh inventory, queued
// commands and policy results, and devices Google no longer lists are marked
// unenrolled. It waits a while for the lease if something else holds it.
func (c *Channel) SyncNow(ctx context.Context) (*SyncResult, error) {
	res, err := c.syncOnce(ctx, waitInteractive)
	return res, busyError(err)
}

func (c *Channel) syncOnce(ctx context.Context, wait time.Duration) (*SyncResult, error) {
	var res *SyncResult
	err := c.exclusive(ctx, wait, func(ctx context.Context, l *lease) error {
		var err error
		res, err = c.syncLocked(ctx, l)
		return err
	})
	return res, err
}

// syncLocked is one sync. The caller holds the lease.
func (c *Channel) syncLocked(ctx context.Context, l *lease) (*SyncResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	res, err := c.sync(ctx, l)
	ls := lastSync{At: core.Now()}
	if err != nil {
		ls.Problem = explain(err, c.a.Setting(ctx, setProject)).Message
	}
	raw, _ := json.Marshal(ls)
	_ = c.a.Store.KVSet(context.WithoutCancel(ctx), bucketState, "last_sync", raw)
	return res, err
}

func (c *Channel) sync(ctx context.Context, l *lease) (*SyncResult, error) {
	cl, err := c.bound(ctx)
	if err != nil {
		return nil, err
	}
	c.pollOperations(ctx, cl)
	// Before any device is judged: note which links have stopped working.
	if err := c.markDeadLinks(ctx); err != nil {
		return nil, err
	}

	listed, err := listDevices(ctx, cl)
	if err != nil {
		return nil, err
	}
	known, _, err := c.a.Store.Devices(ctx, store.DeviceFilter{Channel: ID})
	if err != nil {
		return nil, err
	}
	links := map[string]string{} // external id -> Forest device id
	for _, d := range known {
		for _, dl := range d.Channels {
			if dl.Channel == ID {
				links[dl.ExternalID] = d.ID
			}
		}
	}
	// Oldest enrollment first, so that when several new devices used one
	// link, its uses go to the ones that enrolled first.
	sort.SliceStable(listed, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339, listed[i].EnrollmentTime)
		tj, ej := time.Parse(time.RFC3339, listed[j].EnrollmentTime)
		if ei != nil || ej != nil {
			return ei == nil && ej != nil
		}
		return ti.Before(tj)
	})

	res := &SyncResult{}
	held := map[string]bool{}
	present := map[string]bool{}
	for _, g := range listed {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		ext := path.Base(g.Name)
		if g.State == "DELETED" {
			continue // being removed: treated as gone below
		}
		res.Devices++
		present[ext] = true
		deviceID, isKnown := links[ext]
		if !isKnown {
			d, verdict, reason, err := c.intake(ctx, cl, l, g)
			if err != nil {
				// A decision that could not be made safely is not made: the
				// device is looked at again at the next sync. This includes
				// Forest refusing the enrollment, for example a link made for
				// one existing device that is already connected.
				c.a.Log.Warn("android: device left for the next sync", "device", ext, "err", err)
				continue
			}
			switch verdict {
			case verdictRejected:
				res.Rejected++
				res.Devices--
				continue
			case verdictHeld:
				res.Held++
				held[ext] = true
				raw, _ := json.Marshal(heldDevice(g, reason))
				if err := c.a.Store.KVSet(ctx, bucketHeld, ext, raw); err != nil {
					c.a.Log.Warn("android: record held device", "device", ext, "err", err)
				}
				continue
			case verdictWait:
				continue
			}
			deviceID = d.ID
			res.Enrolled++
		}
		if c.report(ctx, deviceID, ext, g) && isKnown {
			res.Updated++
		}
		// Commands a Notify could not deliver are issued here.
		if queued, err := c.a.Store.HasQueuedCommands(ctx, deviceID, ID); err != nil {
			c.a.Log.Warn("android: look for queued commands", "device", deviceID, "err", err)
		} else if queued {
			c.runCommands(ctx, cl, l, deviceID, ext)
			if _, err := c.a.Store.ChannelLink(ctx, ID, ext); err != nil {
				continue // a wipe or unenroll just removed it, or it cannot be read now
			}
		}
		if err := c.applyPolicy(ctx, cl, l, deviceID, ext, g); err != nil {
			c.a.Log.Warn("android: apply policy", "device", deviceID, "err", err)
		}
	}
	// The whole list was read without error, so a linked device that is not
	// in it has left the enterprise. This only updates Forest's own records.
	for ext, deviceID := range links {
		if present[ext] {
			continue
		}
		c.forget(ctx, cl, deviceID, ext)
		res.Removed++
	}
	// Forget enrollment records and held entries of devices that no longer
	// exist, and held entries of devices that are no longer held.
	if keys, err := c.a.Store.KVKeys(ctx, bucketKnown, ""); err == nil {
		for _, k := range keys {
			if !present[k] {
				_ = c.a.Store.KVDelete(ctx, bucketKnown, k)
			}
		}
	}
	if keys, err := c.a.Store.KVKeys(ctx, bucketHeld, ""); err == nil {
		for _, k := range keys {
			if !held[k] {
				_ = c.a.Store.KVDelete(ctx, bucketHeld, k)
			}
		}
	}
	c.cleanupTokens(ctx, cl)
	return res, nil
}

// forget records that a device left the enterprise and removes the policy
// Forest generated for it.
func (c *Channel) forget(ctx context.Context, cl *client, deviceID, ext string) {
	if err := c.a.Unenrolled(ctx, ID, ext); err != nil && !errors.Is(err, store.ErrNotFound) {
		c.a.Log.Warn("android: unenroll", "device", deviceID, "err", err)
	}
	_ = c.a.Store.KVDelete(ctx, bucketKnown, ext)
	if _, err := cl.svc.Enterprises.Policies.Delete(policyName(cl, deviceID)).Context(ctx).Do(); err != nil && !isNotFound(err) {
		c.a.Log.Debug("android: delete policy", "device", deviceID, "err", err)
	}
}

// ---- taking new devices in ----

// What intake decided about a device Forest does not know.
const (
	verdictEnrolled = iota
	verdictRejected // removed from the enterprise again
	verdictHeld     // left alone until an administrator decides
	verdictWait     // looked at again at the next sync
)

const (
	knownEnrolled = "enrolled" // Forest enrolled this device itself
	knownAccepted = "accepted" // an administrator accepted it with android.devices.accept
)

// knownDevice is Forest's own record of a device it took in, kept apart from
// the device record so that it survives the record being deleted. It is also
// the evidence for how many devices used a link before another one enrolled.
type knownDevice struct {
	How   string `json:"how"`
	Token string `json:"token,omitempty"` // the Forest link whose use this device counted as
	At    string `json:"at,omitempty"`    // Google's enrollment time for the device
}

// known returns Forest's record of a device, or nil if there is none. An
// error means the record could not be read, which is not the same thing.
func (c *Channel) known(ctx context.Context, ext string) (*knownDevice, error) {
	raw, err := c.a.Store.KVGet(ctx, bucketKnown, ext)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var k knownDevice
	if json.Unmarshal(raw, &k) != nil || k.How == "" {
		k = knownDevice{How: string(raw)} // written before records carried details
	}
	return &k, nil
}

// deadLink is when Forest noticed that a link had stopped working (revoked,
// deleted, expired or used up) and when it had last seen it working.
type deadLink struct {
	LastUsable time.Time `json:"last_usable"` // zero if Forest never saw it working
	FirstDead  time.Time `json:"first_dead"`
}

func (c *Channel) deadLink(ctx context.Context, tokenID string) (*deadLink, error) {
	raw, err := c.a.Store.KVGet(ctx, bucketDead, tokenID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var d deadLink
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// markDeadLinks notes, for every Forest link that has a Google enrollment
// token, the first sync at which the link no longer worked. Forest does not
// record when a link was revoked or deleted, so this bracket (working at the
// previous sync, dead at this one) is what later decides whether a device
// enrolled while its link was valid.
func (c *Channel) markDeadLinks(ctx context.Context) error {
	now := time.Now().UTC()
	var prev time.Time
	if raw, err := c.a.Store.KVGet(ctx, bucketState, "links_checked"); err == nil {
		_ = prev.UnmarshalText(raw)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	keys, err := c.a.Store.KVKeys(ctx, bucketTokens, "")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, key := range keys {
		id, _, _ := strings.Cut(key, "/")
		if seen[id] {
			continue
		}
		seen[id] = true
		tok, err := c.a.Store.EnrollmentToken(ctx, id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil && tok.Usable() {
			continue
		}
		if d, err := c.deadLink(ctx, id); err != nil {
			return err
		} else if d != nil {
			continue
		}
		raw, _ := json.Marshal(deadLink{LastUsable: prev, FirstDead: now})
		if err := c.a.Store.KVSet(ctx, bucketDead, id, raw); err != nil {
			return err
		}
	}
	// Old notes are of no use once no device can still turn up with the link.
	if dead, err := c.a.Store.KVKeys(ctx, bucketDead, ""); err == nil {
		for _, id := range dead {
			if d, err := c.deadLink(ctx, id); err == nil && d != nil && now.Sub(d.FirstDead) > 90*24*time.Hour {
				_ = c.a.Store.KVDelete(ctx, bucketDead, id)
			}
		}
	}
	stamp, _ := now.MarshalText()
	return c.a.Store.KVSet(ctx, bucketState, "links_checked", stamp)
}

func needsErase(mode, ownership string) bool {
	return !(mode == "PROFILE_OWNER" && ownership == "PERSONALLY_OWNED")
}

func heldDevice(g *androidmanagement.Device, reason string) HeldDevice {
	h := HeldDevice{ID: path.Base(g.Name), Name: deviceLabel(g), Mode: g.ManagementMode, Ownership: g.Ownership,
		EnrolledAt: g.EnrollmentTime, Reason: reason, NeedsErase: needsErase(g.ManagementMode, g.Ownership)}
	if g.HardwareInfo != nil {
		h.Serial = g.HardwareInfo.SerialNumber
	}
	return h
}

// held returns the devices waiting for an administrator.
func (c *Channel) held(ctx context.Context) []HeldDevice {
	out := []HeldDevice{}
	keys, err := c.a.Store.KVKeys(ctx, bucketHeld, "")
	if err != nil {
		return out
	}
	sort.Strings(keys)
	for _, k := range keys {
		if h, err := c.heldOne(ctx, k); err == nil {
			out = append(out, *h)
		}
	}
	return out
}

func (c *Channel) heldOne(ctx context.Context, ext string) (*HeldDevice, error) {
	raw, err := c.a.Store.KVGet(ctx, bucketHeld, ext)
	if err != nil {
		return nil, err
	}
	var h HeldDevice
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// assessment is what Forest's records say about a device it does not know.
type assessment struct {
	verdict  int
	reason   string                // why it is held or rejected
	token    *core.EnrollmentToken // the link to count a use of
	group    string                // group to join when the link can no longer be counted
	foreign  bool                  // keeps the policy it has until one is assigned
	accepted bool                  // an administrator accepted it
	recorded bool                  // Forest already has its record of this device, which is kept as it is
	why      string                // why it is taken in without counting a link
}

// assess decides what to do with a device Google lists and Forest does not
// know. The device name, the enrollment time and the token data all come
// from Google's authenticated API; nothing is taken from the device's word.
//
// The rule: a device is removed only when Forest's own stored records prove
// that its link was already invalid at the moment Google says it enrolled.
// Everything short of proof (a record that cannot be read, a time Google did
// not report, a link revoked at an unknown moment, uses Forest cannot
// account for) holds the device for an administrator, or returns an error so
// that the next sync looks again. Nothing here removes anything by itself.
func (c *Channel) assess(ctx context.Context, ext string, g *androidmanagement.Device) (assessment, error) {
	if g.State == "PROVISIONING" {
		return assessment{verdict: verdictWait}, nil // still in the setup wizard
	}
	// What Forest already knows comes first, before any link is looked at, so
	// that a device it enrolled before never costs a second use.
	k, err := c.known(ctx, ext)
	if err != nil {
		return assessment{}, err
	}
	if k != nil {
		if k.How == knownAccepted {
			return assessment{foreign: true, accepted: true, recorded: true, why: "an administrator accepted it"}, nil
		}
		return assessment{recorded: true, why: "Forest enrolled it before"}, nil
	}
	var data tokenData
	if g.EnrollmentTokenData == "" || json.Unmarshal([]byte(g.EnrollmentTokenData), &data) != nil || data.ForestToken == "" {
		// Enrolled with a token that was not made for a Forest link: only
		// someone holding the project's credentials can make one.
		return assessment{foreign: true, why: "it was enrolled without a Forest enrollment link"}, nil
	}
	at, atErr := time.Parse(time.RFC3339, g.EnrollmentTime)
	timed := atErr == nil
	before, _, err := c.a.Store.Setting(ctx, setAdoptBefore)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return assessment{}, err
	}
	if cut, perr := time.Parse(time.RFC3339, before); perr == nil && timed && at.Before(cut) {
		return assessment{foreign: true, why: "it enrolled before this enterprise was connected to this server"}, nil
	}
	dead, err := c.deadLink(ctx, data.ForestToken)
	if err != nil {
		return assessment{}, err
	}
	tok, err := c.a.Store.EnrollmentToken(ctx, data.ForestToken)
	if errors.Is(err, store.ErrNotFound) {
		if dead != nil && timed && at.After(dead.FirstDead.Add(clockGrace)) {
			return assessment{verdict: verdictRejected, reason: "its enrollment link had been deleted before it enrolled"}, nil
		}
		return assessment{verdict: verdictHeld, reason: "Its enrollment link has been deleted, and Forest cannot tell whether that was before or after the device enrolled."}, nil
	}
	if err != nil {
		return assessment{}, err
	}
	if !timed {
		if tok.Usable() {
			return assessment{token: tok}, nil
		}
		return assessment{verdict: verdictHeld, reason: "Its enrollment link no longer works, and Google did not report when the device enrolled."}, nil
	}
	if tok.Revoked {
		switch {
		case dead == nil:
			return assessment{verdict: verdictHeld, reason: "Its enrollment link is revoked, and Forest has no record of when."}, nil
		case at.After(dead.FirstDead.Add(clockGrace)):
			return assessment{verdict: verdictRejected, reason: "its enrollment link had been revoked before it enrolled"}, nil
		case dead.LastUsable.IsZero() || at.After(dead.LastUsable):
			return assessment{verdict: verdictHeld, reason: "Its enrollment link was revoked around the time it enrolled, and Forest cannot tell which came first."}, nil
		}
	}
	if !tok.ExpiresAt.IsZero() && at.After(tok.ExpiresAt.Add(clockGrace)) {
		return assessment{verdict: verdictRejected, reason: "its enrollment link had expired before it enrolled"}, nil
	}
	// As far as revocation and expiry go, the link was valid when it enrolled.
	if tok.MaxUses > 0 && tok.Uses >= tok.MaxUses {
		return c.overLimit(ctx, tok, ext, at)
	}
	if tok.Usable() {
		return assessment{token: tok}, nil
	}
	// The link stopped working between the enrollment and this sync. The
	// device is legitimate; only the use can no longer be counted.
	if tok.DeviceID != "" {
		return assessment{verdict: verdictHeld, reason: "Its enrollment link was made to connect one existing device and stopped working before Forest saw this device, so Forest cannot attach it by itself."}, nil
	}
	return assessment{group: tok.GroupID, why: "its enrollment link was valid when it enrolled and stopped working before Forest read the device list"}, nil
}

// overLimit judges a device whose link has no uses left. It is over the limit
// for certain only if Forest's records show that the link's uses all went to
// devices that enrolled before this one.
func (c *Channel) overLimit(ctx context.Context, tok *core.EnrollmentToken, ext string, at time.Time) (assessment, error) {
	keys, err := c.a.Store.KVKeys(ctx, bucketKnown, "")
	if err != nil {
		return assessment{}, err
	}
	earlier := 0
	for _, k := range keys {
		if k == ext {
			continue
		}
		kd, err := c.known(ctx, k)
		if err != nil {
			return assessment{}, err
		}
		if kd == nil || kd.Token != tok.ID {
			continue
		}
		if t, err := time.Parse(time.RFC3339, kd.At); err == nil && t.Before(at) {
			earlier++
		}
	}
	if earlier >= tok.MaxUses {
		return assessment{verdict: verdictRejected, reason: fmt.Sprintf("its enrollment link allows %d device(s), and %d had enrolled with it before this one", tok.MaxUses, earlier)}, nil
	}
	return assessment{verdict: verdictHeld, reason: "Its enrollment link has no uses left, and Forest's records do not show that they were all used before this device enrolled."}, nil
}

// intake acts on assess for one device: enroll it, hold it, or remove it.
func (c *Channel) intake(ctx context.Context, cl *client, l *lease, g *androidmanagement.Device) (*core.Device, int, string, error) {
	ext := path.Base(g.Name)
	as, err := c.assess(ctx, ext, g)
	if err != nil {
		return nil, 0, "", err
	}
	if as.verdict == verdictEnrolled {
		d, err := c.enroll(ctx, ext, g, as)
		var oe *op.Error
		if err == nil {
			return d, verdictEnrolled, "", nil
		}
		if as.token == nil || !errors.As(err, &oe) || oe.Status != 403 {
			return nil, 0, "", err
		}
		// The link's last use went elsewhere between the check and the count.
		tok, terr := c.a.Store.EnrollmentToken(ctx, as.token.ID)
		if terr != nil {
			return nil, 0, "", terr
		}
		at, perr := time.Parse(time.RFC3339, g.EnrollmentTime)
		if perr != nil || tok.MaxUses == 0 || tok.Uses < tok.MaxUses {
			return nil, verdictHeld, "Forest refused its enrollment link, and cannot tell from its records whether the link was valid when the device enrolled.", nil
		}
		if as, err = c.overLimit(ctx, tok, ext, at); err != nil {
			return nil, 0, "", err
		}
	}
	switch as.verdict {
	case verdictRejected:
		if err := c.reject(ctx, cl, l, g, as.reason); err != nil {
			return nil, 0, "", err
		}
	case verdictHeld:
		c.a.Log.Warn("android: holding a device for an administrator", "device", ext, "because", as.reason)
	}
	return nil, as.verdict, as.reason, nil
}

// enroll creates the Forest record for a device.
//
// A device that was erased and enrolled again gets a new name from Google and
// therefore a new Forest record; the old one is marked unenrolled when its
// name disappears from the list.
func (c *Channel) enroll(ctx context.Context, ext string, g *androidmanagement.Device, as assessment) (*core.Device, error) {
	req := app.EnrollRequest{Channel: ID, ExternalID: ext, Platform: core.Android, Name: deviceLabel(g), Token: as.token}
	if hw := g.HardwareInfo; hw != nil {
		req.Serial, req.Model, req.Manufacturer = hw.SerialNumber, hw.Model, hw.Manufacturer
	}
	if sw := g.SoftwareInfo; sw != nil {
		req.OSVersion = sw.AndroidVersion
	}
	req.State, _ = json.Marshal(linkState{Name: g.Name, Mode: g.ManagementMode, Ownership: g.Ownership, Foreign: as.foreign})
	d, err := c.a.Enroll(ctx, req)
	if err != nil {
		return nil, err
	}
	if !as.recorded {
		// The record of a device Forest took in before is left alone: it says
		// which link the device counted against, which this pass does not know.
		rec := knownDevice{How: knownEnrolled, At: g.EnrollmentTime}
		if as.token != nil {
			rec.Token = as.token.ID
		}
		raw, _ := json.Marshal(rec)
		if err := c.a.Store.KVSet(ctx, bucketKnown, ext, raw); err != nil {
			// Without the record a later over-limit device is held, not removed.
			c.a.Log.Warn("android: record enrollment", "device", ext, "err", err)
		}
	}
	if as.token == nil && as.group != "" && as.group != core.AllDevicesGroupID {
		if err := c.a.Store.AddGroupMembers(ctx, as.group, []string{d.ID}); err != nil {
			c.a.Log.Warn("android: add device to its link's group", "device", d.ID, "err", err)
		}
	}
	if as.why != "" {
		c.a.Log.Info("android: took in a device without counting an enrollment link", "device", ext, "because", as.why)
		c.a.Audit(ctx, "android.device.adopt", "device", d.ID, map[string]any{"because": as.why})
	}
	return d, nil
}

// reject removes a device from the enterprise, which factory-resets a
// company-owned device and deletes the work profile on a personal one. It is
// the only removal Forest does without being asked, and only on proof (see
// assess). Right before it, everything the decision rested on is read again:
// the lease must still be held, and nothing may have enrolled or accepted the
// device in the meantime. Any doubt is an error and the device stays.
func (c *Channel) reject(ctx context.Context, cl *client, l *lease, g *androidmanagement.Device, reason string) error {
	ext := path.Base(g.Name)
	if err := l.holding(ctx); err != nil {
		return err
	}
	if _, err := c.a.Store.ChannelLink(ctx, ID, ext); err == nil {
		return errors.New("the device was enrolled in the meantime")
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if k, err := c.known(ctx, ext); err != nil {
		return err
	} else if k != nil {
		return errors.New("the device was accepted in the meantime")
	}
	c.a.Log.Warn("android: removing a device whose enrollment link was invalid when it enrolled", "device", ext, "because", reason)
	_, err := cl.svc.Enterprises.Devices.Delete(g.Name).WipeReasonMessage("This enrollment code is no longer valid. Ask your administrator for a new one.").Context(ctx).Do()
	if err != nil && !isNotFound(err) {
		return err
	}
	c.a.Audit(ctx, "android.device.reject", "android", ext, map[string]any{"because": reason})
	_ = c.a.Store.KVDelete(ctx, bucketHeld, ext)
	return nil
}

func deviceLabel(g *androidmanagement.Device) string {
	hw := g.HardwareInfo
	if hw == nil {
		return "Android device"
	}
	maker := firstNonEmpty(hw.Brand, hw.Manufacturer)
	if maker != "" && !strings.HasPrefix(strings.ToLower(hw.Model), strings.ToLower(maker)) {
		return strings.TrimSpace(strings.ToUpper(maker[:1]) + maker[1:] + " " + hw.Model)
	}
	return firstNonEmpty(hw.Model, "Android device")
}

// report stores the device's inventory if its report changed since the last
// one processed. It returns true when something was stored.
func (c *Channel) report(ctx context.Context, deviceID, ext string, g *androidmanagement.Device) bool {
	seen := fmt.Sprintf("%s|%s|%s|%s|%d|%t", g.LastStatusReportTime, g.LastPolicySyncTime, g.State, g.AppliedState, g.AppliedPolicyVersion, g.PolicyCompliant)
	st, err := c.loadState(ctx, ext)
	if err != nil || st.Seen == seen {
		return false
	}
	st.Seen, st.Name, st.Mode = seen, g.Name, firstNonEmpty(g.ManagementMode, st.Mode)
	if g.ApplicationReports != nil {
		st.Installed = sideloaded(g)
	}
	if g.Ownership != "" && g.Ownership != "OWNERSHIP_UNSPECIFIED" {
		st.Ownership = g.Ownership
	}
	if err = c.saveState(ctx, ext, st); err != nil {
		c.a.Log.Warn("android: save device state", "device", deviceID, "err", err)
	}
	if g.ApplicationReports != nil {
		if err := c.a.Store.ReplaceSoftware(ctx, deviceID, software(g)); err != nil {
			c.a.Log.Warn("android: software", "device", deviceID, "err", err)
		}
	}
	if err := c.a.UpdateFacts(ctx, deviceID, ID, facts(g)); err != nil {
		c.a.Log.Warn("android: facts", "device", deviceID, "err", err)
	}
	return true
}

func ptr[T any](v T) *T { return &v }

// facts maps Google's device resource onto Forest's inventory. Fields Google
// did not report are left alone.
func facts(g *androidmanagement.Device) core.Facts {
	f := core.Facts{OSName: "Android", Extra: map[string]any{}}
	extra := func(k, v string) {
		if v != "" {
			f.Extra["android_"+k] = v
		}
	}
	if sw := g.SoftwareInfo; sw != nil {
		f.OSVersion, f.OSBuild, f.Kernel = sw.AndroidVersion, sw.AndroidBuildNumber, sw.DeviceKernelVersion
		extra("security_patch_level", sw.SecurityPatchLevel)
		extra("device_policy_version", sw.AndroidDevicePolicyVersionName)
		extra("bootloader", sw.BootloaderVersion)
		if u := sw.SystemUpdateInfo; u != nil {
			switch u.UpdateStatus {
			case "UP_TO_DATE":
				f.UpdatesPending = ptr(0)
			case "UNKNOWN_UPDATE_AVAILABLE", "SECURITY_UPDATE_AVAILABLE", "OS_UPDATE_AVAILABLE":
				f.UpdatesPending = ptr(1)
			}
			extra("update_status", u.UpdateStatus)
		}
	}
	if hw := g.HardwareInfo; hw != nil {
		f.CPU = hw.Hardware
		extra("brand", hw.Brand)
		extra("baseband", hw.DeviceBasebandVersion)
		extra("enterprise_specific_id", hw.EnterpriseSpecificId)
	}
	if m := g.MemoryInfo; m != nil {
		f.MemoryBytes, f.DiskTotalBytes = m.TotalRam, m.TotalInternalStorage
	}
	// Events are reported oldest first; the last measurement is the current one.
	for _, e := range g.MemoryEvents {
		if e.EventType == "INTERNAL_STORAGE_MEASURED" {
			f.DiskFreeBytes = e.ByteCount
		}
	}
	for _, e := range g.PowerManagementEvents {
		if e.EventType == "BATTERY_LEVEL_COLLECTED" {
			f.BatteryPercent = ptr(int(e.BatteryLevel + 0.5))
		}
	}
	if s := g.DeviceSettings; s != nil {
		f.DiskEncrypted = ptr(s.IsEncrypted)
		f.PasscodeSet = ptr(s.IsDeviceSecure)
		f.Extra["android_adb_enabled"] = s.AdbEnabled
		f.Extra["android_developer_settings_enabled"] = s.DevelopmentSettingsEnabled
		f.Extra["android_unknown_sources_enabled"] = s.UnknownSourcesEnabled
		f.Extra["android_verify_apps_enabled"] = s.VerifyAppsEnabled
		extra("encryption_status", s.EncryptionStatus)
	}
	switch g.ManagementMode {
	case "DEVICE_OWNER":
		f.Supervised = ptr(true)
	case "PROFILE_OWNER":
		f.Supervised = ptr(false)
	}
	if p := g.SecurityPosture; p != nil {
		// Google's posture is a risk rating, not a root check: SECURE rules
		// out a known compromise, but AT_RISK and POTENTIALLY_COMPROMISED do
		// not establish rooting, so they leave it unknown. The posture
		// itself is kept for the administrator to read.
		if p.DevicePosture == "SECURE" {
			f.Rooted = ptr(false)
		}
		extra("security_posture", p.DevicePosture)
	}
	if n := g.NetworkInfo; n != nil {
		f.IMEI = n.Imei
		if n.WifiMacAddress != "" {
			f.MACAddresses = []string{n.WifiMacAddress}
		}
		extra("meid", n.Meid)
		extra("carrier", n.NetworkOperatorName)
		for _, t := range n.TelephonyInfos {
			if t.PhoneNumber != "" && f.PhoneNumber == "" {
				f.PhoneNumber = t.PhoneNumber
			}
		}
	}
	extra("management_mode", g.ManagementMode)
	extra("ownership", g.Ownership)
	extra("state", g.State)
	extra("applied_state", g.AppliedState)
	extra("last_status_report", g.LastStatusReportTime)
	extra("last_policy_sync", g.LastPolicySyncTime)
	if g.ApiLevel > 0 {
		f.Extra["android_api_level"] = g.ApiLevel
	}
	f.Extra["android_policy_compliant"] = g.PolicyCompliant
	return f
}

func software(g *androidmanagement.Device) []core.Software {
	out := make([]core.Software, 0, len(g.ApplicationReports))
	for _, a := range g.ApplicationReports {
		if a.State != "" && a.State != "INSTALLED" {
			continue
		}
		src := "apk"
		switch {
		case a.ApplicationSource == "INSTALLED_FROM_PLAY_STORE":
			src = "store"
		case strings.HasPrefix(a.ApplicationSource, "SYSTEM_APP"):
			src = "system"
		}
		out = append(out, core.Software{Name: firstNonEmpty(a.DisplayName, a.PackageName), Version: a.VersionName, Source: src, BundleID: a.PackageName})
	}
	return out
}

// sideloaded lists the installed apps that came neither from Google Play nor
// with the system, by package, with their version codes. Library apps the
// companion installed are among them.
func sideloaded(g *androidmanagement.Device) map[string]int64 {
	out := map[string]int64{}
	for _, a := range g.ApplicationReports {
		if a.State != "" && a.State != "INSTALLED" {
			continue
		}
		if a.ApplicationSource == "INSTALLED_FROM_PLAY_STORE" || strings.HasPrefix(a.ApplicationSource, "SYSTEM_APP") {
			continue
		}
		out[a.PackageName] = a.VersionCode
	}
	return out
}
