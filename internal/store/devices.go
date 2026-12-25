package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"forestmdm/internal/core"
)

func nowMillis() int64 { return time.Now().UnixMilli() }

const deviceCols = `id, platform, name, serial, hardware_uuid, model, manufacturer, os_version, status,
	assigned_user, notes, facts, compliant, enrolled_at, last_seen_at, created_at, updated_at, person_id, team_id`

func scanDevice(sc scanner) (*core.Device, error) {
	var d core.Device
	var facts string
	var compliant sql.NullBool
	var person, team sql.NullString
	err := sc.Scan(&d.ID, &d.Platform, &d.Name, &d.Serial, &d.HardwareUUID, &d.Model, &d.Manufacturer, &d.OSVersion,
		&d.Status, &d.AssignedUser, &d.Notes, &facts, &compliant, &d.EnrolledAt, &d.LastSeenAt, &d.CreatedAt, &d.UpdatedAt, &person, &team)
	if err != nil {
		return nil, err
	}
	d.PersonID = person.String
	d.TeamID = team.String
	d.TeamIDs = []string{}
	_ = json.Unmarshal([]byte(facts), &d.Facts)
	if compliant.Valid {
		d.Compliant = &compliant.Bool
	}
	d.Channels = []core.DeviceChannel{}
	return &d, nil
}

func (s *Store) InsertDevice(ctx context.Context, q Q, d *core.Device) error {
	facts, _ := json.Marshal(d.Facts)
	_, err := q.Exec(ctx, `INSERT INTO devices (`+deviceCols+`) VALUES (`+placeholders(19)+`)`,
		d.ID, d.Platform, d.Name, d.Serial, d.HardwareUUID, d.Model, d.Manufacturer, d.OSVersion, d.Status,
		d.AssignedUser, d.Notes, string(facts), d.Compliant, d.EnrolledAt, d.LastSeenAt, d.CreatedAt, d.UpdatedAt, nullIfEmpty(d.PersonID), nullIfEmpty(d.TeamID))
	return err
}

// SaveDevice writes every mutable column of d.
func (s *Store) SaveDevice(ctx context.Context, q Q, d *core.Device) error {
	facts, _ := json.Marshal(d.Facts)
	d.UpdatedAt = core.Now()
	_, err := q.Exec(ctx, `UPDATE devices SET platform = ?, name = ?, serial = ?, hardware_uuid = ?, model = ?,
		manufacturer = ?, os_version = ?, status = ?, assigned_user = ?, notes = ?, facts = ?, compliant = ?,
		enrolled_at = ?, last_seen_at = ?, updated_at = ?, person_id = ?, team_id = ? WHERE id = ?`,
		d.Platform, d.Name, d.Serial, d.HardwareUUID, d.Model, d.Manufacturer, d.OSVersion, d.Status, d.AssignedUser,
		d.Notes, string(facts), d.Compliant, d.EnrolledAt, d.LastSeenAt, d.UpdatedAt, nullIfEmpty(d.PersonID), nullIfEmpty(d.TeamID), d.ID)
	return err
}

// nullIfEmpty stores an empty optional reference as NULL, which a foreign key accepts.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Device loads one device with its channels.
func (s *Store) Device(ctx context.Context, id string) (*core.Device, error) {
	d, err := scanDevice(s.QueryRow(ctx, `SELECT `+deviceCols+` FROM devices WHERE id = ?`, id))
	if err != nil {
		return nil, notFound(err)
	}
	if d.Channels, err = s.DeviceChannels(ctx, id); err != nil {
		return nil, err
	}
	return d, s.attachPeople(ctx, []*core.Device{d})
}

// DeviceFilter narrows a device listing. Zero fields do not filter.
type DeviceFilter struct {
	Search    string // matches name, serial, model, the person's name and email, and the old owner label
	Platform  core.Platform
	PersonID  string // a person's id, or PersonNone for devices assigned to nobody
	TeamID    string
	Status    string
	GroupID   string
	Compliant *bool
	Channel   string
	// Sort is a column key from deviceSorts, prefixed with "-" for descending.
	// Empty or unknown keys fall back to newest first.
	Sort   string
	Limit  int
	Offset int
}

// deviceSorts maps the sort keys the API accepts to columns. Only these reach
// SQL. Times that may be missing sort as zero, so SQLite and PostgreSQL agree
// on where a device that was never seen goes.
var deviceSorts = map[string]string{
	"name":       "LOWER(d.name)",
	"platform":   "d.platform",
	"os_version": "d.os_version",
	"model":      "LOWER(d.model)",
	"status":     "d.status",
	"user":       "LOWER(COALESCE((SELECT p.name FROM people p WHERE p.id = d.person_id), d.assigned_user))",
	"last_seen":  "COALESCE(d.last_seen_at, 0)",
	"enrolled":   "COALESCE(d.enrolled_at, 0)",
	"created":    "d.created_at",
}

// DeviceSortKeys lists the accepted sort keys, for validation and documentation.
var DeviceSortKeys = []string{"name", "platform", "os_version", "model", "status", "user", "last_seen", "enrolled", "created"}

func (f DeviceFilter) orderBy() string {
	key, dir := strings.TrimPrefix(f.Sort, "-"), "ASC"
	if strings.HasPrefix(f.Sort, "-") {
		dir = "DESC"
	}
	col, ok := deviceSorts[key]
	if !ok {
		return ` ORDER BY d.created_at DESC, d.id`
	}
	return ` ORDER BY ` + col + ` ` + dir + `, d.id`
}

func (f DeviceFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.Search != "" {
		p := like(f.Search)
		conds = append(conds, `(LOWER(d.name) LIKE ? ESCAPE '\' OR LOWER(d.serial) LIKE ? ESCAPE '\' OR LOWER(d.model) LIKE ? ESCAPE '\' OR LOWER(d.assigned_user) LIKE ? ESCAPE '\'
			OR d.person_id IN (SELECT id FROM people WHERE LOWER(name) LIKE ? ESCAPE '\' OR email LIKE ? ESCAPE '\'))`)
		args = append(args, p, p, p, p, p, p)
	}
	switch f.PersonID {
	case "":
	case PersonNone:
		conds = append(conds, `d.person_id IS NULL`)
	default:
		conds = append(conds, `d.person_id = ?`)
		args = append(args, f.PersonID)
	}
	if f.TeamID != "" {
		conds = append(conds, `(d.team_id = ? OR d.person_id IN (SELECT person_id FROM team_members WHERE team_id = ?))`)
		args = append(args, f.TeamID, f.TeamID)
	}
	if f.Platform != "" {
		conds = append(conds, `d.platform = ?`)
		args = append(args, f.Platform)
	}
	if f.Status != "" {
		conds = append(conds, `d.status = ?`)
		args = append(args, f.Status)
	}
	if f.GroupID != "" && f.GroupID != core.AllDevicesGroupID {
		conds = append(conds, `d.id IN (SELECT device_id FROM group_members WHERE group_id = ?)`)
		args = append(args, f.GroupID)
	}
	if f.Compliant != nil {
		conds = append(conds, `d.compliant = ?`)
		args = append(args, *f.Compliant)
	}
	if f.Channel != "" {
		conds = append(conds, `d.id IN (SELECT device_id FROM device_channels WHERE channel = ?)`)
		args = append(args, f.Channel)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// Devices lists devices matching f, newest first, with their channels attached.
func (s *Store) Devices(ctx context.Context, f DeviceFilter) ([]*core.Device, int, error) {
	where, args := f.where()
	var total int
	if err := s.QueryRow(ctx, `SELECT COUNT(*) FROM devices d`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT ` + prefixCols("d", deviceCols) + ` FROM devices d` + where + f.orderBy()
	if f.Limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, f.Limit, f.Offset)
	}
	rows, err := s.Query(ctx, q, args...)
	devs, err := collect(rows, err, scanDevice)
	if err != nil {
		return nil, 0, err
	}
	if err := s.attachChannels(ctx, devs); err != nil {
		return nil, 0, err
	}
	if err := s.attachPeople(ctx, devs); err != nil {
		return nil, 0, err
	}
	return devs, total, nil
}

func prefixCols(alias, cols string) string {
	parts := strings.Split(cols, ",")
	for i, p := range parts {
		parts[i] = alias + "." + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

func scanChannel(sc scanner) (core.DeviceChannel, error) {
	var c core.DeviceChannel
	var state string
	err := sc.Scan(&c.DeviceID, &c.Channel, &c.ExternalID, &state, &c.EnrolledAt, &c.LastSeenAt)
	c.State = json.RawMessage(state)
	return c, err
}

const channelCols = `device_id, channel, external_id, state, enrolled_at, last_seen_at`

func (s *Store) DeviceChannels(ctx context.Context, deviceID string) ([]core.DeviceChannel, error) {
	rows, err := s.Query(ctx, `SELECT `+channelCols+` FROM device_channels WHERE device_id = ? ORDER BY channel`, deviceID)
	return collect(rows, err, scanChannel)
}

func (s *Store) attachChannels(ctx context.Context, devs []*core.Device) error {
	if len(devs) == 0 {
		return nil
	}
	byID := map[string]*core.Device{}
	ids := make([]string, 0, len(devs))
	for _, d := range devs {
		byID[d.ID] = d
		ids = append(ids, d.ID)
	}
	rows, err := s.Query(ctx, `SELECT `+channelCols+` FROM device_channels WHERE device_id IN (`+placeholders(len(ids))+`) ORDER BY channel`, anySlice(ids)...)
	chans, err := collect(rows, err, scanChannel)
	if err != nil {
		return err
	}
	for _, c := range chans {
		if d := byID[c.DeviceID]; d != nil {
			d.Channels = append(d.Channels, c)
		}
	}
	return nil
}

// ChannelLink finds the link for a channel-side identifier.
func (s *Store) ChannelLink(ctx context.Context, channel, externalID string) (*core.DeviceChannel, error) {
	c, err := scanChannel(s.QueryRow(ctx, `SELECT `+channelCols+` FROM device_channels WHERE channel = ? AND external_id = ?`, channel, externalID))
	if err != nil {
		return nil, notFound(err)
	}
	return &c, nil
}

// ChannelLinkForDevice finds a device's link on one channel.
func (s *Store) ChannelLinkForDevice(ctx context.Context, deviceID, channel string) (*core.DeviceChannel, error) {
	c, err := scanChannel(s.QueryRow(ctx, `SELECT `+channelCols+` FROM device_channels WHERE device_id = ? AND channel = ?`, deviceID, channel))
	if err != nil {
		return nil, notFound(err)
	}
	return &c, nil
}

// InsertChannelLink records a new link. It fails if the channel id is already
// linked or the device already has a link on that channel.
func (s *Store) InsertChannelLink(ctx context.Context, q Q, c *core.DeviceChannel) error {
	state := string(c.State)
	if state == "" {
		state = "{}"
	}
	_, err := q.Exec(ctx, `INSERT INTO device_channels (channel, external_id, device_id, state, enrolled_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?)`, c.Channel, c.ExternalID, c.DeviceID, state, c.EnrolledAt, c.LastSeenAt)
	return err
}

// UpsertChannelLink rewrites an existing link when a device re-enrolls.
func (s *Store) UpsertChannelLink(ctx context.Context, q Q, c *core.DeviceChannel) error {
	state := string(c.State)
	if state == "" {
		state = "{}"
	}
	_, err := q.Exec(ctx, `INSERT INTO device_channels (channel, external_id, device_id, state, enrolled_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (channel, external_id) DO UPDATE SET device_id = excluded.device_id, state = excluded.state,
		enrolled_at = excluded.enrolled_at, last_seen_at = excluded.last_seen_at`,
		c.Channel, c.ExternalID, c.DeviceID, state, c.EnrolledAt, c.LastSeenAt)
	return err
}

func (s *Store) SetChannelState(ctx context.Context, channel, externalID string, state json.RawMessage) error {
	_, err := s.Exec(ctx, `UPDATE device_channels SET state = ? WHERE channel = ? AND external_id = ?`, string(state), channel, externalID)
	return err
}

func (s *Store) DeleteChannelLink(ctx context.Context, channel, externalID string) error {
	_, err := s.Exec(ctx, `DELETE FROM device_channels WHERE channel = ? AND external_id = ?`, channel, externalID)
	return err
}

// TouchDevice records that a device was just seen on a channel.
func (s *Store) TouchDevice(ctx context.Context, deviceID, channel string) error {
	now := nowMillis()
	if _, err := s.Exec(ctx, `UPDATE devices SET last_seen_at = ? WHERE id = ?`, now, deviceID); err != nil {
		return err
	}
	_, err := s.Exec(ctx, `UPDATE device_channels SET last_seen_at = ? WHERE device_id = ? AND channel = ?`, now, deviceID, channel)
	return err
}

// SameHardware returns other devices of the same platform that report the
// same serial number or hardware UUID as d: likely the same machine enrolled
// through another channel. Self-reported, so a hint for people, never proof.
func (s *Store) SameHardware(ctx context.Context, d *core.Device) ([]string, error) {
	if d.Serial == "" && d.HardwareUUID == "" {
		return []string{}, nil
	}
	rows, err := s.Query(ctx, `SELECT id FROM devices WHERE id <> ? AND platform = ?
		AND ((serial <> '' AND serial = ?) OR (hardware_uuid <> '' AND hardware_uuid = ?)) ORDER BY created_at`,
		d.ID, d.Platform, d.Serial, d.HardwareUUID)
	return collect(rows, err, func(sc scanner) (string, error) {
		var id string
		return id, sc.Scan(&id)
	})
}

func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	n, err := s.Exec(ctx, `DELETE FROM devices WHERE id = ?`, id)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// DeviceCounts returns device totals per platform and overall status figures for the dashboard.
type DeviceCounts struct {
	Total        int            `json:"total"`
	ByPlatform   map[string]int `json:"by_platform"`
	ByStatus     map[string]int `json:"by_status"`
	Online       int            `json:"online" jsonschema:"seen in the last 15 minutes"`
	Compliant    int            `json:"compliant"`
	NonCompliant int            `json:"non_compliant"`
}

func (s *Store) DeviceCounts(ctx context.Context) (*DeviceCounts, error) {
	c := &DeviceCounts{ByPlatform: map[string]int{}, ByStatus: map[string]int{}}
	rows, err := s.Query(ctx, `SELECT platform, status, compliant, last_seen_at FROM devices`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cutoff := time.Now().Add(-15 * time.Minute)
	for rows.Next() {
		var platform, status string
		var compliant sql.NullBool
		var seen core.Time
		if err := rows.Scan(&platform, &status, &compliant, &seen); err != nil {
			return nil, err
		}
		c.Total++
		c.ByPlatform[platform]++
		c.ByStatus[status]++
		if !seen.IsZero() && seen.Time.After(cutoff) {
			c.Online++
		}
		if compliant.Valid && status == core.DeviceEnrolled {
			if compliant.Bool {
				c.Compliant++
			} else {
				c.NonCompliant++
			}
		}
	}
	return c, rows.Err()
}

// ---- software ----

// ReplaceSoftware swaps a device's software inventory for a new list.
func (s *Store) ReplaceSoftware(ctx context.Context, deviceID string, list []core.Software) error {
	return s.Tx(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM device_software WHERE device_id = ?`, deviceID); err != nil {
			return err
		}
		for _, sw := range list {
			if sw.Name == "" {
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO device_software (device_id, name, version, source, bundle_id, vendor) VALUES (?, ?, ?, ?, ?, ?)`,
				deviceID, sw.Name, sw.Version, sw.Source, sw.BundleID, sw.Vendor); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) DeviceSoftware(ctx context.Context, deviceID string) ([]core.Software, error) {
	rows, err := s.Query(ctx, `SELECT name, version, source, bundle_id, vendor FROM device_software WHERE device_id = ? ORDER BY LOWER(name), version`, deviceID)
	return collect(rows, err, func(sc scanner) (core.Software, error) {
		var sw core.Software
		return sw, sc.Scan(&sw.Name, &sw.Version, &sw.Source, &sw.BundleID, &sw.Vendor)
	})
}

// SoftwareTitle is one name+version across the fleet.
type SoftwareTitle struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Source      string `json:"source"`
	DeviceCount int    `json:"device_count"`
}

func (s *Store) SoftwareTitles(ctx context.Context, search string, limit, offset int) ([]SoftwareTitle, int, error) {
	where, args := "", []any{}
	if search != "" {
		where, args = ` WHERE LOWER(name) LIKE ? ESCAPE '\'`, []any{like(search)}
	}
	var total int
	if err := s.QueryRow(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM device_software`+where+` GROUP BY name, version, source) t`, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.Query(ctx, `SELECT name, version, source, COUNT(DISTINCT device_id) FROM device_software`+where+
		` GROUP BY name, version, source ORDER BY LOWER(name), version LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	out, err := collect(rows, err, func(sc scanner) (SoftwareTitle, error) {
		var t SoftwareTitle
		return t, sc.Scan(&t.Name, &t.Version, &t.Source, &t.DeviceCount)
	})
	return out, total, err
}

// UpdateSoftware replaces the inventory rows of the given bundle identifiers
// with list, leaving the rest of the device's software alone. Channels use it
// after asking a device about a few apps only.
func (s *Store) UpdateSoftware(ctx context.Context, deviceID string, bundleIDs []string, list []core.Software) error {
	return s.Tx(ctx, func(tx *Tx) error {
		for _, id := range bundleIDs {
			if _, err := tx.Exec(ctx, `DELETE FROM device_software WHERE device_id = ? AND bundle_id = ?`, deviceID, id); err != nil {
				return err
			}
		}
		for _, sw := range list {
			if sw.Name == "" {
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO device_software (device_id, name, version, source, bundle_id, vendor) VALUES (?, ?, ?, ?, ?, ?)`,
				deviceID, sw.Name, sw.Version, sw.Source, sw.BundleID, sw.Vendor); err != nil {
				return err
			}
		}
		return nil
	})
}
