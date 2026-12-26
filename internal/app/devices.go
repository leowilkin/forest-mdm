package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

// ---- enrollment ----

// EnrollRequest is what a channel knows about a device at the moment it joins.
type EnrollRequest struct {
	Channel      string
	ExternalID   string // the device's id inside the channel; stable across re-enrollment
	Platform     core.Platform
	Name         string
	Serial       string
	HardwareUUID string
	Model        string
	Manufacturer string
	OSVersion    string
	// Token is the enrollment token presented, if the channel has one at this
	// point. A use is counted and the device joins the token's group.
	Token *core.EnrollmentToken
	// State is channel-private data stored with the link (never exposed by the API).
	State json.RawMessage
	// Reenroll must be set by the channel when ExternalID is already linked and
	// the channel has verified that this really is the same device coming back
	// (for example it proved possession of its previous credentials). Without
	// it, enrolling over an existing link is refused, because the identifier
	// alone is something any holder of an enrollment link could claim.
	Reenroll bool
}

// OnlyChannel returns the id of the channel an Android device is connected
// through, or "" for a device that can still gain a channel.
//
// A Mac can have Apple MDM and the agent side by side. Android has no such
// pair. Both ways in take the device at first setup: Android Enterprise makes
// Google's policy app the device owner, or adds a work profile, and the
// Forest agent becomes device owner itself and does nothing unless it is.
// Android allows one device owner, sets it only during the first setup of an
// erased device, and does not add a work profile to a device that has one. So
// reaching the other channel always ends the first, and a record with both
// would have one connection that is dead.
func OnlyChannel(d *core.Device) string {
	if d.Platform != core.Android || len(d.Channels) == 0 {
		return ""
	}
	return d.Channels[0].Channel
}

// Enroll records that a device joined through a channel.
//
// Identifiers a device reports about itself (serial, hardware UUID, its id in
// the channel) are claims, not proof: anyone holding an enrollment link could
// send someone else's. So Enroll never attaches a new enrollment to an
// existing device on the strength of those values. A second channel for the
// same machine becomes its own record, which an administrator can combine
// with MergeDevices (the console suggests it when serials match). Coming back
// on the same channel id needs Reenroll. The one way to join an existing
// record directly is an enrollment link an administrator made for that device
// (Token.DeviceID): single use, and only for a channel the device lacks.
func (a *App) Enroll(ctx context.Context, r EnrollRequest) (*core.Device, error) {
	if r.Channel == "" || r.ExternalID == "" || !r.Platform.Valid() {
		return nil, fmt.Errorf("enroll: channel, external id and a valid platform are required")
	}
	if r.Token != nil && !r.Token.Usable() {
		return nil, op.Forbidden("this enrollment link is no longer valid")
	}
	now := core.Now()
	var d *core.Device
	created, relink := false, false
	if link, err := a.Store.ChannelLink(ctx, r.Channel, r.ExternalID); err == nil {
		relink = true
		if !r.Reenroll {
			return nil, op.Conflict("this device is already enrolled; remove it from Forest or unenroll it first")
		}
		d, err = a.Store.Device(ctx, link.DeviceID)
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if r.Token != nil && r.Token.DeviceID != "" {
		// The link was made by an administrator for one device: attach to it.
		target, err := a.Store.Device(ctx, r.Token.DeviceID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, op.Forbidden("the device this enrollment link was made for no longer exists")
		} else if err != nil {
			return nil, err
		}
		if d != nil && d.ID != target.ID {
			return nil, op.Conflict("this device is already enrolled as a different device; remove that record first")
		}
		if target.Platform != r.Platform {
			return nil, op.Conflict("this enrollment link was made for a %s device", target.Platform)
		}
		if d == nil {
			if _, err := a.Store.ChannelLinkForDevice(ctx, target.ID, r.Channel); err == nil {
				return nil, op.Conflict("that device is already connected this way; remove the old connection first")
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			if ch := OnlyChannel(target); ch != "" {
				return nil, op.Conflict("that device is already connected through the %s channel, and an Android device can be managed only one way at a time; unenroll it or delete its record in Forest first", ch)
			}
			d = target
		}
	}
	if d == nil {
		d = &core.Device{ID: NewID(), Platform: r.Platform, CreatedAt: now}
		created = true
	}
	setIf := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	setIf(&d.Name, r.Name)
	setIf(&d.Serial, r.Serial)
	setIf(&d.HardwareUUID, r.HardwareUUID)
	setIf(&d.Model, r.Model)
	setIf(&d.Manufacturer, r.Manufacturer)
	setIf(&d.OSVersion, r.OSVersion)
	if d.Name == "" {
		d.Name = firstNonEmpty(r.Serial, string(r.Platform)+" device")
	}
	d.Platform = r.Platform
	d.Status = core.DeviceEnrolled
	d.LastSeenAt, d.UpdatedAt = now, now
	if d.EnrolledAt.IsZero() {
		d.EnrolledAt = now
	}
	// Counting the link's use, saving the device and writing the channel link
	// succeed or fail together. A new link is inserted, never upserted, so two
	// enrollments racing for the same id (or for the same channel of one
	// device) cannot both win: the database keys refuse the second.
	link := &core.DeviceChannel{DeviceID: d.ID, Channel: r.Channel, ExternalID: r.ExternalID, State: r.State, EnrolledAt: now, LastSeenAt: now}
	errSpent := errors.New("enrollment link spent")
	err := a.Store.Tx(ctx, func(tx *store.Tx) error {
		if r.Token != nil {
			if ok, err := a.Store.UseEnrollmentToken(ctx, tx, r.Token.ID); err != nil {
				return err
			} else if !ok {
				return errSpent
			}
		}
		if created {
			if err := a.Store.InsertDevice(ctx, tx, d); err != nil {
				return err
			}
		} else if err := a.Store.SaveDevice(ctx, tx, d); err != nil {
			return err
		}
		if relink {
			return a.Store.UpsertChannelLink(ctx, tx, link)
		}
		return a.Store.InsertChannelLink(ctx, tx, link)
	})
	if errors.Is(err, errSpent) {
		return nil, op.Forbidden("this enrollment link is no longer valid")
	} else if err != nil {
		if !relink {
			// Lost a race: someone else created the link while we were working.
			if _, e := a.Store.ChannelLink(ctx, r.Channel, r.ExternalID); e == nil {
				return nil, op.Conflict("this device is already enrolled; remove it from Forest or unenroll it first")
			}
			if _, e := a.Store.ChannelLinkForDevice(ctx, d.ID, r.Channel); e == nil {
				return nil, op.Conflict("that device is already connected this way; remove the old connection first")
			}
		}
		return nil, err
	}
	// What follows is best effort: the device is enrolled either way. Each
	// step is isolated, so that when a channel has wrapped the whole
	// enrollment in a transaction, a failure here cannot take the enrollment
	// down with it.
	if r.Token != nil && r.Token.GroupID != "" && r.Token.GroupID != core.AllDevicesGroupID {
		err := a.Store.Isolate(ctx, func() error {
			if _, err := a.Store.Group(ctx, r.Token.GroupID); err != nil {
				return err // the link's group was deleted since
			}
			return a.Store.AddGroupMembers(ctx, r.Token.GroupID, []string{d.ID})
		})
		if err != nil {
			a.Log.Warn("enrolled device was not added to the enrollment link's group", "device", d.ID, "group", r.Token.GroupID, "err", err)
		}
	}
	actx := op.WithActor(ctx, &op.Actor{Type: "device", ID: d.ID, Name: d.Name, Role: op.Public, IP: op.ActorFrom(ctx).IP})
	a.Audit(actx, "devices.enroll", "device", d.ID, map[string]any{"channel": r.Channel, "platform": r.Platform, "new": created})
	a.Log.Info("device enrolled", "device", d.ID, "channel", r.Channel, "platform", r.Platform, "new", created)
	if err := a.Store.Isolate(ctx, func() error { return a.DeviceChanged(ctx, d.ID) }); err != nil {
		a.Log.Error("after enroll", "err", err)
	}
	return a.Store.Device(ctx, d.ID)
}

// MergeDevices folds the source device into the target: the source's channel
// links, group memberships and history move to the target and the source
// record is removed. It is how an administrator says "these two records are
// the same machine", for example a Mac enrolled through Apple MDM and through
// the agent. Both devices must be of the same platform, and the target must
// not already be linked through any channel the source uses.
func (a *App) MergeDevices(ctx context.Context, sourceID, targetID string) (*core.Device, error) {
	if sourceID == targetID {
		return nil, op.BadRequest("choose two different devices")
	}
	src, err := a.Store.Device(ctx, sourceID)
	if err != nil {
		return nil, wrapNotFound(err, "source device")
	}
	dst, err := a.Store.Device(ctx, targetID)
	if err != nil {
		return nil, wrapNotFound(err, "target device")
	}
	if src.Platform != dst.Platform {
		return nil, op.Conflict("these devices run different platforms (%s and %s) and cannot be the same machine", src.Platform, dst.Platform)
	}
	for _, sl := range src.Channels {
		for _, dl := range dst.Channels {
			if sl.Channel == dl.Channel {
				return nil, op.Conflict("both devices are connected through the %s channel, so they are two different enrollments", sl.Channel)
			}
		}
	}
	if sc, dc := OnlyChannel(src), OnlyChannel(dst); sc != "" && dc != "" {
		return nil, op.Conflict("these records are connected through different channels (%s and %s), and an Android device can be managed only one way at a time, so they cannot both be live connections of one device. If the device was erased and set up again, delete the record it no longer uses", sc, dc)
	}
	err = a.Store.Tx(ctx, func(tx *store.Tx) error {
		stmts := []string{
			`UPDATE device_channels SET device_id = ? WHERE device_id = ?`,
			`UPDATE commands SET device_id = ? WHERE device_id = ?`,
			`UPDATE device_software SET device_id = ? WHERE device_id = ?`,
		}
		for _, q := range stmts {
			if _, err := tx.Exec(ctx, q, dst.ID, src.ID); err != nil {
				return err
			}
		}
		// Memberships: add the ones the target lacks, the rest go with the source row.
		if _, err := tx.Exec(ctx, `INSERT INTO group_members (group_id, device_id)
			SELECT group_id, ? FROM group_members WHERE device_id = ?
			AND group_id NOT IN (SELECT group_id FROM group_members WHERE device_id = ?)`, dst.ID, src.ID, dst.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM devices WHERE id = ?`, src.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	mergeFacts(&dst.Facts, src.Facts)
	fill := func(d *string, v string) {
		if *d == "" {
			*d = v
		}
	}
	fill(&dst.Serial, src.Serial)
	fill(&dst.HardwareUUID, src.HardwareUUID)
	fill(&dst.Model, src.Model)
	fill(&dst.Manufacturer, src.Manufacturer)
	fill(&dst.PersonID, src.PersonID)
	fill(&dst.TeamID, src.TeamID)
	fill(&dst.AssignedUser, src.AssignedUser)
	if dst.PersonID != "" || dst.TeamID != "" {
		dst.AssignedUser = "" // a person or team replaces the older label
	}
	if src.Notes != "" && src.Notes != dst.Notes {
		dst.Notes = strings.TrimSpace(dst.Notes + "\n" + src.Notes)
	}
	if src.LastSeenAt.Time.After(dst.LastSeenAt.Time) {
		dst.LastSeenAt = src.LastSeenAt
	}
	if err := a.Store.SaveDevice(ctx, a.Store, dst); err != nil {
		return nil, err
	}
	if err := a.DeviceChanged(ctx, dst.ID); err != nil {
		return nil, err
	}
	return a.Store.Device(ctx, dst.ID)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Unenrolled records that a device left a channel (profile removed, agent
// uninstalled, or an unenroll command completed). When its last channel goes
// the device is marked unenrolled but kept for the record.
func (a *App) Unenrolled(ctx context.Context, channel, externalID string) error {
	link, err := a.Store.ChannelLink(ctx, channel, externalID)
	if err != nil {
		return err
	}
	if err := a.Store.DeleteChannelLink(ctx, channel, externalID); err != nil {
		return err
	}
	d, err := a.Store.Device(ctx, link.DeviceID)
	if err != nil {
		return err
	}
	if len(d.Channels) == 0 {
		d.Status = core.DeviceUnenrolled
		d.Compliant = nil
		if err := a.Store.SaveDevice(ctx, a.Store, d); err != nil {
			return err
		}
	}
	actx := op.WithActor(ctx, &op.Actor{Type: "device", ID: d.ID, Name: d.Name})
	a.Audit(actx, "devices.unenroll", "device", d.ID, map[string]any{"channel": channel})
	return nil
}

// ---- inventory ----

// UpdateFacts merges fresh inventory from a channel into the device. Only
// fields the channel filled in are overwritten, so channels complement each
// other. It also marks the device as seen.
func (a *App) UpdateFacts(ctx context.Context, deviceID, channel string, f core.Facts) error {
	d, err := a.Store.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	mergeFacts(&d.Facts, f)
	if f.OSVersion != "" {
		d.OSVersion = f.OSVersion
	}
	if f.Hostname != "" && (d.Name == "" || d.Name == d.Serial || strings.HasSuffix(d.Name, " device")) {
		d.Name = f.Hostname
	}
	d.LastSeenAt = core.Now()
	if err := a.Store.SaveDevice(ctx, a.Store, d); err != nil {
		return err
	}
	_ = a.Store.TouchDevice(ctx, deviceID, channel)
	return a.DeviceChanged(ctx, deviceID)
}

// mergeFacts copies every non-zero field of src over dst. Facts is a flat
// struct of scalars, pointers, slices and one map, so a JSON round trip of the
// non-empty fields is exactly the merge we want.
func mergeFacts(dst *core.Facts, src core.Facts) {
	extra := dst.Extra
	b, _ := json.Marshal(src) // omitempty drops unset fields
	_ = json.Unmarshal(b, dst)
	if len(src.Extra) > 0 {
		if extra == nil {
			extra = map[string]any{}
		}
		for k, v := range src.Extra {
			extra[k] = v
		}
	}
	dst.Extra = extra
}

// Seen marks a device as seen on a channel without changing anything else.
func (a *App) Seen(ctx context.Context, deviceID, channel string) {
	if err := a.Store.TouchDevice(ctx, deviceID, channel); err != nil {
		a.Log.Error("touch", "err", err)
	}
}

// DeviceChanged recomputes everything derived from a device's data: dynamic
// group membership, policy assignment and compliance. Call it after changing
// a device; UpdateFacts and Enroll already do.
func (a *App) DeviceChanged(ctx context.Context, deviceID string) error {
	d, err := a.Store.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	groups, err := a.Store.Groups(ctx)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if !g.Dynamic || g.Rule == nil {
			continue
		}
		if MatchRule(g.Rule, d) {
			err = a.Store.AddGroupMembers(ctx, g.ID, []string{d.ID})
		} else {
			err = a.Store.RemoveGroupMembers(ctx, g.ID, []string{d.ID})
		}
		if err != nil {
			return err
		}
	}
	return a.syncPolicies(ctx, d, false)
}

// MatchRule reports whether a device satisfies a dynamic group rule.
func MatchRule(r *core.GroupRule, d *core.Device) bool {
	has := func(hay, needle string) bool {
		return needle == "" || strings.Contains(strings.ToLower(hay), strings.ToLower(needle))
	}
	if len(r.Platforms) > 0 && !contains(r.Platforms, d.Platform) {
		return false
	}
	if !has(d.Name, r.NameContains) || !has(d.Model, r.ModelContains) {
		return false
	}
	if r.AssignedUserContains != "" {
		owner := has(d.AssignedUser, r.AssignedUserContains)
		if d.Person != nil {
			owner = owner || has(d.Person.Name, r.AssignedUserContains) || has(d.Person.Email, r.AssignedUserContains)
		}
		if !owner {
			return false
		}
	}
	if len(r.PersonIDs) > 0 && (d.PersonID == "" || !contains(r.PersonIDs, d.PersonID)) {
		return false
	}
	if len(r.TeamIDs) > 0 && len(intersect(r.TeamIDs, d.TeamIDs)) == 0 {
		return false
	}
	if r.OSVersionMin != "" && (d.OSVersion == "" || CompareVersions(d.OSVersion, r.OSVersionMin) < 0) {
		return false
	}
	if r.OSVersionMax != "" && (d.OSVersion == "" || CompareVersions(d.OSVersion, r.OSVersionMax) > 0) {
		return false
	}
	if r.Supervised != nil && (d.Facts.Supervised == nil || *d.Facts.Supervised != *r.Supervised) {
		return false
	}
	return true
}

// CompareVersions compares dotted version strings numerically: -1, 0 or 1.
// Non-numeric suffixes inside a part are ignored ("14.6.1-beta" == "14.6.1").
func CompareVersions(x, y string) int {
	xs, ys := strings.Split(x, "."), strings.Split(y, ".")
	for i := 0; i < len(xs) || i < len(ys); i++ {
		var xi, yi int
		if i < len(xs) {
			xi = leadingInt(xs[i])
		}
		if i < len(ys) {
			yi = leadingInt(ys[i])
		}
		if xi != yi {
			if xi < yi {
				return -1
			}
			return 1
		}
	}
	return 0
}

func leadingInt(s string) int {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	n, _ := strconv.Atoi(s[:end])
	return n
}

// RefreshGroup recomputes a dynamic group's members from its rule.
func (a *App) RefreshGroup(ctx context.Context, g *core.Group) error {
	if !g.Dynamic || g.Rule == nil {
		return nil
	}
	devs, _, err := a.Store.Devices(ctx, store.DeviceFilter{})
	if err != nil {
		return err
	}
	var ids []string
	for _, d := range devs {
		if MatchRule(g.Rule, d) {
			ids = append(ids, d.ID)
		}
	}
	if err := a.Store.SetGroupMembers(ctx, g.ID, ids); err != nil {
		return err
	}
	return a.PoliciesChanged(ctx)
}

// ---- commands ----

// QueueCommand queues a command for a device and wakes the device if possible.
// channel may be empty to let Forest choose.
func (a *App) QueueCommand(ctx context.Context, deviceID, cmdType string, payload any, channel string) (*core.Command, error) {
	if !contains(core.CommandTypes, cmdType) {
		return nil, op.Invalid("type", "unknown command type %q", cmdType)
	}
	d, err := a.Store.Device(ctx, deviceID)
	if err != nil {
		return nil, wrapNotFound(err, "device")
	}
	ch, link, err := a.channelFor(d, cmdType, channel)
	if err != nil {
		return nil, err
	}
	now := core.Now()
	c := &core.Command{ID: NewID(), DeviceID: d.ID, Channel: link.Channel, Type: cmdType, Status: core.CmdQueued,
		CreatedBy: op.ActorFrom(ctx).Name, CreatedAt: now, UpdatedAt: now, ExpiresAt: now.After(7 * 24 * time.Hour)}
	switch p := payload.(type) {
	case nil:
	case json.RawMessage:
		c.Payload = p
	default:
		if c.Payload, err = json.Marshal(p); err != nil {
			return nil, err
		}
	}
	if string(c.Payload) == "null" {
		c.Payload = nil
	}
	if err := a.Store.InsertCommand(ctx, c); err != nil {
		return nil, err
	}
	a.notify(ctx, ch, d, link)
	return c, nil
}

func (a *App) notify(ctx context.Context, ch Channel, d *core.Device, link *core.DeviceChannel) {
	a.Wake(d.ID)
	if err := ch.Notify(ctx, d, link); err != nil {
		a.Log.Warn("notify device", "device", d.ID, "channel", link.Channel, "err", err)
	}
}

// ClaimCommands hands a channel the commands queued for a device and marks them sent.
func (a *App) ClaimCommands(ctx context.Context, deviceID, channel string, max int) ([]*core.Command, error) {
	return a.Store.ClaimCommands(ctx, deviceID, channel, max)
}

// FinishCommand records a command's outcome. status is core.CmdSucceeded or
// core.CmdFailed. A finished unenroll on the last channel is handled by the
// channel calling Unenrolled.
func (a *App) FinishCommand(ctx context.Context, commandID, status string, result any, errText string) error {
	var raw json.RawMessage
	switch r := result.(type) {
	case nil:
	case json.RawMessage:
		raw = r
	default:
		raw, _ = json.Marshal(r)
	}
	_, err := a.Store.FinishCommand(ctx, commandID, status, raw, errText)
	return err
}

// CancelCommand withdraws a command that has no outcome yet. A queued command
// never reaches the device. A sent one may already be on the device: Forest
// stops waiting for it, and a channel that still holds it must not deliver it
// (channels check the status before every delivery).
func (a *App) CancelCommand(ctx context.Context, commandID string) error {
	c, err := a.Store.Command(ctx, commandID)
	if err != nil {
		return wrapNotFound(err, "command")
	}
	if c.Status != core.CmdQueued && c.Status != core.CmdSent {
		return op.Conflict("this command is already %s, so there is nothing left to cancel", c.Status)
	}
	note := ""
	if c.Status == core.CmdSent {
		note = "Canceled after the device had taken it. The device may already have carried it out."
	}
	ok, err := a.Store.CancelCommand(ctx, commandID, note)
	if err == nil && !ok {
		return op.Conflict("this command finished while it was being canceled")
	}
	return err
}

// ---- policies ----

// DesiredPolicy is a policy a channel should enforce on a device, with only
// the settings that channel can handle on that platform listed in Settings.
type DesiredPolicy struct {
	*core.Policy
	Settings []string
}

// DesiredPolicies returns the policies a channel should enforce on a device
// right now, highest priority first. Policies with nothing the channel can
// enforce are left out (the core has already marked them unsupported).
// Each spec is cut down to the settings the channel declares for the device's
// platform, so secrets in other sections never leave the server.
func (a *App) DesiredPolicies(ctx context.Context, deviceID, channel string) ([]DesiredPolicy, error) {
	d, err := a.Store.Device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	ch := a.Channel(channel)
	if ch == nil {
		return nil, fmt.Errorf("unknown channel %q", channel)
	}
	pols, err := a.Store.PoliciesForDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	supported := ch.Info().Settings[d.Platform]
	var out []DesiredPolicy
	for _, p := range pols {
		if use := intersect(p.Spec.UsedSettings(), supported); len(use) > 0 {
			cut := *p
			cut.Spec = p.Spec.Only(use)
			out = append(out, DesiredPolicy{Policy: &cut, Settings: use})
		}
	}
	return out, nil
}

func intersect(a, b []string) []string {
	var out []string
	for _, x := range a {
		if contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// ReportPolicy records the result of applying a policy version on a device.
// status is core.PolicyApplied or core.PolicyFailed.
func (a *App) ReportPolicy(ctx context.Context, deviceID, policyID, channel string, version int, status, detail string) error {
	if err := a.Store.SetPolicyStatus(ctx, core.PolicyStatus{DeviceID: deviceID, PolicyID: policyID, Channel: channel,
		Version: version, Status: status, Detail: detail, UpdatedAt: core.Now()}); err != nil {
		return err
	}
	d, err := a.Store.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	return a.updateCompliance(ctx, d)
}

// PoliciesChanged re-derives policy assignment for every device and wakes the
// ones with work to do. Call after changing policies, groups or memberships.
func (a *App) PoliciesChanged(ctx context.Context) error {
	devs, _, err := a.Store.Devices(ctx, store.DeviceFilter{Status: core.DeviceEnrolled})
	if err != nil {
		return err
	}
	for _, d := range devs {
		if err := a.syncPolicies(ctx, d, true); err != nil {
			a.Log.Error("sync policies", "device", d.ID, "err", err)
		}
	}
	return nil
}

// syncPolicies brings a device's policy_status rows in line with what is
// assigned: new or changed policies become pending, policies with nothing a
// channel can enforce become unsupported, and rows for unassigned policies go.
// When anything became pending (or was removed) and wake is set, the device's
// channels are notified.
func (a *App) syncPolicies(ctx context.Context, d *core.Device, wake bool) error {
	pols, err := a.Store.PoliciesForDevice(ctx, d.ID)
	if err != nil {
		return err
	}
	existing, err := a.Store.PolicyStatuses(ctx, d.ID, "")
	if err != nil {
		return err
	}
	have := map[string]core.PolicyStatus{}
	for _, s := range existing {
		have[s.PolicyID+"|"+s.Channel] = s
	}
	keep := make([]string, 0, len(pols))
	changed := map[string]bool{} // channel -> has work
	for _, p := range pols {
		keep = append(keep, p.ID)
		used := p.Spec.UsedSettings()
		for _, l := range d.Channels {
			ch := a.Channel(l.Channel)
			if ch == nil {
				continue
			}
			want := core.PolicyPending
			if len(intersect(used, ch.Info().Settings[d.Platform])) == 0 {
				want = core.PolicyUnsupported
			}
			cur, ok := have[p.ID+"|"+l.Channel]
			if ok && cur.Version == p.Version && (cur.Status == want || (want == core.PolicyPending && cur.Status != core.PolicyUnsupported)) {
				continue // already known at this version
			}
			if err := a.Store.SetPolicyStatus(ctx, core.PolicyStatus{DeviceID: d.ID, PolicyID: p.ID, Channel: l.Channel,
				Version: p.Version, Status: want, UpdatedAt: core.Now()}); err != nil {
				return err
			}
			if want == core.PolicyPending {
				changed[l.Channel] = true
			}
		}
	}
	for _, s := range existing {
		if !contains(keep, s.PolicyID) && s.Status != core.PolicyUnsupported {
			changed[s.Channel] = true // a policy was unassigned: the channel must remove it
		}
	}
	if err := a.Store.DeletePolicyStatusExcept(ctx, d.ID, keep); err != nil {
		return err
	}
	if wake || len(changed) > 0 {
		for i := range d.Channels {
			l := &d.Channels[i]
			if ch := a.Channel(l.Channel); ch != nil && changed[l.Channel] {
				a.notify(ctx, ch, d, l)
			}
		}
	}
	return a.updateCompliance(ctx, d)
}

// ComplianceIssue is one reason a device is not compliant.
type ComplianceIssue struct {
	PolicyID   string `json:"policy_id"`
	PolicyName string `json:"policy_name"`
	Setting    string `json:"setting,omitempty"`
	Message    string `json:"message"`
}

// Compliance evaluates a device against its assigned policies using both what
// channels reported about applying them and what the inventory shows.
// compliant is nil when nothing is assigned or nothing is known yet.
func (a *App) Compliance(ctx context.Context, d *core.Device) (compliant *bool, issues []ComplianceIssue, err error) {
	issues = []ComplianceIssue{}
	if d.Status != core.DeviceEnrolled {
		return nil, issues, nil
	}
	pols, err := a.Store.PoliciesForDevice(ctx, d.ID)
	if err != nil {
		return nil, nil, err
	}
	if len(pols) == 0 {
		return nil, issues, nil
	}
	statuses, err := a.Store.PolicyStatuses(ctx, d.ID, "")
	if err != nil {
		return nil, nil, err
	}
	pending := false
	for _, p := range pols {
		add := func(setting, msg string) {
			issues = append(issues, ComplianceIssue{PolicyID: p.ID, PolicyName: p.Name, Setting: setting, Message: msg})
		}
		for _, s := range statuses {
			if s.PolicyID != p.ID {
				continue
			}
			switch s.Status {
			case core.PolicyFailed:
				add("", firstNonEmpty(s.Detail, "could not be applied")+" ("+s.Channel+")")
			case core.PolicyPending:
				pending = true
			}
		}
		f, sp := d.Facts, p.Spec
		no := func(b *bool) bool { return b != nil && !*b }
		if sp.Passcode != nil && sp.Passcode.Required && no(f.PasscodeSet) {
			add("passcode", "no passcode is set")
		}
		if sp.DiskEncryption != nil && sp.DiskEncryption.Required && no(f.DiskEncrypted) {
			add("disk_encryption", "the disk is not encrypted")
		}
		if sp.Firewall != nil && sp.Firewall.Enabled && no(f.FirewallEnabled) {
			add("firewall", "the firewall is off")
		}
		if sp.ScreenLock != nil && sp.ScreenLock.MaxIdleMinutes > 0 && no(f.ScreenLock) {
			add("screen_lock", "the screen does not lock automatically")
		}
		if sp.OSUpdates != nil {
			if min := sp.OSUpdates.MinVersion[d.Platform]; min != "" && d.OSVersion != "" && CompareVersions(d.OSVersion, min) < 0 {
				add("os_updates", "OS version "+d.OSVersion+" is older than the required "+min)
			}
		}
	}
	if len(issues) > 0 {
		f := false
		return &f, issues, nil
	}
	if pending {
		return nil, issues, nil
	}
	t := true
	return &t, issues, nil
}

func (a *App) updateCompliance(ctx context.Context, d *core.Device) error {
	c, _, err := a.Compliance(ctx, d)
	if err != nil {
		return err
	}
	if (c == nil) == (d.Compliant == nil) && (c == nil || *c == *d.Compliant) {
		return nil
	}
	_, err = a.Store.Exec(ctx, `UPDATE devices SET compliant = ? WHERE id = ?`, c, d.ID)
	return err
}
