package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"forestmdm/internal/core"
)

// ---- groups ----

const groupCols = `g.id, g.name, g.description, g.dynamic, g.rule, g.builtin, g.created_at`

func scanGroup(sc scanner) (*core.Group, error) {
	var g core.Group
	var rule string
	if err := sc.Scan(&g.ID, &g.Name, &g.Description, &g.Dynamic, &rule, &g.Builtin, &g.CreatedAt, &g.DeviceCount); err != nil {
		return nil, err
	}
	if rule != "" {
		g.Rule = &core.GroupRule{}
		_ = json.Unmarshal([]byte(rule), g.Rule)
	}
	return &g, nil
}

const groupSelect = `SELECT ` + groupCols + `,
	CASE WHEN g.id = 'all' THEN (SELECT COUNT(*) FROM devices)
	     ELSE (SELECT COUNT(*) FROM group_members m WHERE m.group_id = g.id) END
	FROM device_groups g`

func (s *Store) Groups(ctx context.Context) ([]*core.Group, error) {
	rows, err := s.Query(ctx, groupSelect+` ORDER BY g.builtin DESC, LOWER(g.name)`)
	return collect(rows, err, scanGroup)
}

func (s *Store) Group(ctx context.Context, id string) (*core.Group, error) {
	g, err := scanGroup(s.QueryRow(ctx, groupSelect+` WHERE g.id = ?`, id))
	return g, notFound(err)
}

func ruleJSON(r *core.GroupRule) string {
	if r == nil {
		return ""
	}
	b, _ := json.Marshal(r)
	return string(b)
}

func (s *Store) InsertGroup(ctx context.Context, g *core.Group) error {
	_, err := s.Exec(ctx, `INSERT INTO device_groups (id, name, description, dynamic, rule, builtin, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.Name, g.Description, g.Dynamic, ruleJSON(g.Rule), g.Builtin, g.CreatedAt)
	return err
}

// EnsureGroup inserts a built-in group unless it already exists. Replicas
// starting together all call it; only one insert lands.
func (s *Store) EnsureGroup(ctx context.Context, g *core.Group) error {
	_, err := s.Exec(ctx, `INSERT INTO device_groups (id, name, description, dynamic, rule, builtin, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO NOTHING`,
		g.ID, g.Name, g.Description, g.Dynamic, ruleJSON(g.Rule), g.Builtin, g.CreatedAt)
	return err
}

func (s *Store) UpdateGroup(ctx context.Context, g *core.Group) error {
	_, err := s.Exec(ctx, `UPDATE device_groups SET name = ?, description = ?, dynamic = ?, rule = ? WHERE id = ?`,
		g.Name, g.Description, g.Dynamic, ruleJSON(g.Rule), g.ID)
	return err
}

func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	_, err := s.Exec(ctx, `DELETE FROM device_groups WHERE id = ? AND builtin = FALSE`, id)
	return err
}

func (s *Store) AddGroupMembers(ctx context.Context, groupID string, deviceIDs []string) error {
	for _, id := range deviceIDs {
		if _, err := s.Exec(ctx, `INSERT INTO group_members (group_id, device_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, groupID, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) RemoveGroupMembers(ctx context.Context, groupID string, deviceIDs []string) error {
	for _, id := range deviceIDs {
		if _, err := s.Exec(ctx, `DELETE FROM group_members WHERE group_id = ? AND device_id = ?`, groupID, id); err != nil {
			return err
		}
	}
	return nil
}

// SetGroupMembers replaces the membership of a group (used for dynamic groups).
func (s *Store) SetGroupMembers(ctx context.Context, groupID string, deviceIDs []string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM group_members WHERE group_id = ?`, groupID); err != nil {
			return err
		}
		for _, id := range deviceIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO group_members (group_id, device_id) VALUES (?, ?)`, groupID, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeviceGroupIDs returns the groups a device is in, always including "all".
func (s *Store) DeviceGroupIDs(ctx context.Context, deviceID string) ([]string, error) {
	rows, err := s.Query(ctx, `SELECT group_id FROM group_members WHERE device_id = ?`, deviceID)
	ids, err := collect(rows, err, func(sc scanner) (string, error) {
		var id string
		return id, sc.Scan(&id)
	})
	return append([]string{core.AllDevicesGroupID}, ids...), err
}

// GroupDeviceIDs returns the devices in a group.
func (s *Store) GroupDeviceIDs(ctx context.Context, groupID string) ([]string, error) {
	q, args := `SELECT device_id FROM group_members WHERE group_id = ?`, []any{groupID}
	if groupID == core.AllDevicesGroupID {
		q, args = `SELECT id FROM devices`, nil
	}
	rows, err := s.Query(ctx, q, args...)
	return collect(rows, err, func(sc scanner) (string, error) {
		var id string
		return id, sc.Scan(&id)
	})
}

// ---- policies ----

const policyCols = `id, name, description, enabled, priority, version, spec, created_at, updated_at`

const sealedPrefix = "sealed:"

func (s *Store) scanPolicy(sc scanner) (*core.Policy, error) {
	var p core.Policy
	var spec string
	if err := sc.Scan(&p.ID, &p.Name, &p.Description, &p.Enabled, &p.Priority, &p.Version, &spec, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	raw := []byte(spec)
	if strings.HasPrefix(spec, sealedPrefix) {
		if s.Open == nil {
			return nil, errors.New("policy is encrypted but the store has no key")
		}
		var err error
		if raw, err = s.Open(strings.TrimPrefix(spec, sealedPrefix)); err != nil {
			return nil, fmt.Errorf("policy %s: cannot decrypt; was FOREST_SECRET_KEY changed? %w", p.ID, err)
		}
	}
	if err := json.Unmarshal(raw, &p.Spec); err != nil {
		return nil, fmt.Errorf("policy %s: %w", p.ID, err)
	}
	p.GroupIDs = []string{}
	return &p, nil
}

func (s *Store) attachPolicyGroups(ctx context.Context, ps []*core.Policy) error {
	if len(ps) == 0 {
		return nil
	}
	byID := map[string]*core.Policy{}
	for _, p := range ps {
		byID[p.ID] = p
	}
	rows, err := s.Query(ctx, `SELECT policy_id, group_id FROM policy_groups ORDER BY group_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var pid, gid string
		if err := rows.Scan(&pid, &gid); err != nil {
			return err
		}
		if p := byID[pid]; p != nil {
			p.GroupIDs = append(p.GroupIDs, gid)
		}
	}
	return rows.Err()
}

func (s *Store) Policies(ctx context.Context) ([]*core.Policy, error) {
	rows, err := s.Query(ctx, `SELECT `+policyCols+` FROM policies ORDER BY priority DESC, LOWER(name)`)
	ps, err := collect(rows, err, s.scanPolicy)
	if err != nil {
		return nil, err
	}
	return ps, s.attachPolicyGroups(ctx, ps)
}

func (s *Store) Policy(ctx context.Context, id string) (*core.Policy, error) {
	p, err := s.scanPolicy(s.QueryRow(ctx, `SELECT `+policyCols+` FROM policies WHERE id = ?`, id))
	if err != nil {
		return nil, notFound(err)
	}
	return p, s.attachPolicyGroups(ctx, []*core.Policy{p})
}

// SavePolicy inserts or updates a policy and its group assignments.
func (s *Store) SavePolicy(ctx context.Context, p *core.Policy) error {
	specJSON, _ := json.Marshal(p.Spec)
	spec := string(specJSON)
	if s.Seal != nil {
		spec = sealedPrefix + s.Seal(specJSON)
	}
	return s.Tx(ctx, func(tx *Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO policies (`+policyCols+`) VALUES (`+placeholders(9)+`)
			ON CONFLICT (id) DO UPDATE SET name = excluded.name, description = excluded.description, enabled = excluded.enabled,
			priority = excluded.priority, version = excluded.version, spec = excluded.spec, updated_at = excluded.updated_at`,
			p.ID, p.Name, p.Description, p.Enabled, p.Priority, p.Version, spec, p.CreatedAt, p.UpdatedAt)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM policy_groups WHERE policy_id = ?`, p.ID); err != nil {
			return err
		}
		for _, gid := range p.GroupIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO policy_groups (policy_id, group_id) VALUES (?, ?)`, p.ID, gid); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) DeletePolicy(ctx context.Context, id string) error {
	_, err := s.Exec(ctx, `DELETE FROM policies WHERE id = ?`, id)
	return err
}

// PoliciesForDevice returns the enabled policies assigned to a device through
// any of its groups, highest priority first.
func (s *Store) PoliciesForDevice(ctx context.Context, deviceID string) ([]*core.Policy, error) {
	rows, err := s.Query(ctx, `SELECT `+policyCols+` FROM policies WHERE enabled = TRUE AND id IN (
		SELECT policy_id FROM policy_groups WHERE group_id = 'all' OR group_id IN (SELECT group_id FROM group_members WHERE device_id = ?))
		ORDER BY priority DESC, LOWER(name)`, deviceID)
	return collect(rows, err, s.scanPolicy)
}

func scanPolicyStatus(sc scanner) (core.PolicyStatus, error) {
	var p core.PolicyStatus
	return p, sc.Scan(&p.DeviceID, &p.PolicyID, &p.Channel, &p.Version, &p.Status, &p.Detail, &p.UpdatedAt)
}

const policyStatusCols = `device_id, policy_id, channel, version, status, detail, updated_at`

func (s *Store) SetPolicyStatus(ctx context.Context, ps core.PolicyStatus) error {
	_, err := s.Exec(ctx, `INSERT INTO policy_status (`+policyStatusCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (device_id, policy_id, channel) DO UPDATE SET version = excluded.version, status = excluded.status,
		detail = excluded.detail, updated_at = excluded.updated_at`,
		ps.DeviceID, ps.PolicyID, ps.Channel, ps.Version, ps.Status, ps.Detail, ps.UpdatedAt)
	return err
}

// PolicyStatuses lists statuses filtered by device and/or policy (either may be empty).
func (s *Store) PolicyStatuses(ctx context.Context, deviceID, policyID string) ([]core.PolicyStatus, error) {
	var conds []string
	var args []any
	if deviceID != "" {
		conds, args = append(conds, `device_id = ?`), append(args, deviceID)
	}
	if policyID != "" {
		conds, args = append(conds, `policy_id = ?`), append(args, policyID)
	}
	q := `SELECT ` + policyStatusCols + ` FROM policy_status`
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, " AND ")
	}
	rows, err := s.Query(ctx, q+` ORDER BY updated_at DESC`, args...)
	return collect(rows, err, scanPolicyStatus)
}

// DeletePolicyStatusExcept removes a device's statuses for policies no longer assigned to it.
func (s *Store) DeletePolicyStatusExcept(ctx context.Context, deviceID string, keepPolicyIDs []string) error {
	q, args := `DELETE FROM policy_status WHERE device_id = ?`, []any{deviceID}
	if len(keepPolicyIDs) > 0 {
		q += ` AND policy_id NOT IN (` + placeholders(len(keepPolicyIDs)) + `)`
		args = append(args, anySlice(keepPolicyIDs)...)
	}
	_, err := s.Exec(ctx, q, args...)
	return err
}

// ---- commands ----

const commandCols = `id, device_id, channel, type, payload, status, result, error, created_by, created_at, updated_at, expires_at`

// seal encrypts a value for storage when the store has a key.
func (s *Store) seal(v []byte) string {
	if s.Seal == nil || len(v) == 0 {
		return string(v)
	}
	return sealedPrefix + s.Seal(v)
}

// unseal reverses seal; values stored before sealing existed pass through.
func (s *Store) unseal(v string) ([]byte, error) {
	if !strings.HasPrefix(v, sealedPrefix) {
		return []byte(v), nil
	}
	if s.Open == nil {
		return nil, errors.New("value is encrypted but the store has no key")
	}
	return s.Open(strings.TrimPrefix(v, sealedPrefix))
}

// Command payloads, results and error text are sealed at rest: payloads carry
// new passcodes and scripts, results and errors carry script output.
func (s *Store) scanCommand(sc scanner) (*core.Command, error) {
	var c core.Command
	var payload, result string
	if err := sc.Scan(&c.ID, &c.DeviceID, &c.Channel, &c.Type, &payload, &c.Status, &result, &c.Error, &c.CreatedBy,
		&c.CreatedAt, &c.UpdatedAt, &c.ExpiresAt); err != nil {
		return nil, err
	}
	for _, f := range []struct {
		raw string
		dst *json.RawMessage
	}{{payload, &c.Payload}, {result, &c.Result}} {
		if f.raw == "" {
			continue
		}
		b, err := s.unseal(f.raw)
		if err != nil {
			return nil, fmt.Errorf("command %s: cannot decrypt; was FOREST_SECRET_KEY changed? %w", c.ID, err)
		}
		*f.dst = json.RawMessage(b)
	}
	if c.Error != "" {
		b, err := s.unseal(c.Error)
		if err != nil {
			return nil, fmt.Errorf("command %s: cannot decrypt; was FOREST_SECRET_KEY changed? %w", c.ID, err)
		}
		c.Error = string(b)
	}
	return &c, nil
}

func (s *Store) InsertCommand(ctx context.Context, c *core.Command) error {
	_, err := s.Exec(ctx, `INSERT INTO commands (`+commandCols+`) VALUES (`+placeholders(12)+`)`,
		c.ID, c.DeviceID, c.Channel, c.Type, s.seal(c.Payload), c.Status, s.seal(c.Result), s.seal([]byte(c.Error)), c.CreatedBy,
		c.CreatedAt, c.UpdatedAt, c.ExpiresAt)
	return err
}

// SetCommandPayload replaces a command's stored payload, for example to drop
// a secret once the channel has delivered it.
func (s *Store) SetCommandPayload(ctx context.Context, id string, payload json.RawMessage) error {
	_, err := s.Exec(ctx, `UPDATE commands SET payload = ? WHERE id = ?`, s.seal(payload), id)
	return err
}

func (s *Store) Command(ctx context.Context, id string) (*core.Command, error) {
	c, err := s.scanCommand(s.QueryRow(ctx, `SELECT `+commandCols+` FROM commands WHERE id = ?`, id))
	return c, notFound(err)
}

// CommandFilter narrows a command listing.
type CommandFilter struct {
	DeviceID string
	Status   string
	Type     string
	Limit    int
	Offset   int
}

func (s *Store) Commands(ctx context.Context, f CommandFilter) ([]*core.Command, int, error) {
	var conds []string
	var args []any
	if f.DeviceID != "" {
		conds, args = append(conds, `device_id = ?`), append(args, f.DeviceID)
	}
	if f.Status != "" {
		conds, args = append(conds, `status = ?`), append(args, f.Status)
	}
	if f.Type != "" {
		conds, args = append(conds, `type = ?`), append(args, f.Type)
	}
	where := ""
	if len(conds) > 0 {
		where = ` WHERE ` + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.QueryRow(ctx, `SELECT COUNT(*) FROM commands`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.Query(ctx, `SELECT `+commandCols+` FROM commands`+where+` ORDER BY created_at DESC, id LIMIT ? OFFSET ?`,
		append(args, f.Limit, f.Offset)...)
	out, err := collect(rows, err, s.scanCommand)
	return out, total, err
}

// ClaimCommands atomically moves a device's queued commands on one channel to
// "sent" and returns them, oldest first. Safe with several server replicas.
func (s *Store) ClaimCommands(ctx context.Context, deviceID, channel string, max int) ([]*core.Command, error) {
	var out []*core.Command
	err := s.Tx(ctx, func(tx *Tx) error {
		now := nowMillis()
		if _, err := tx.Exec(ctx, `UPDATE commands SET status = ?, updated_at = ? WHERE device_id = ? AND channel = ? AND status = ? AND expires_at IS NOT NULL AND expires_at < ?`,
			core.CmdExpired, now, deviceID, channel, core.CmdQueued, now); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+commandCols+` FROM commands WHERE device_id = ? AND channel = ? AND status = ? ORDER BY created_at, id LIMIT ?`,
			deviceID, channel, core.CmdQueued, max)
		cmds, err := collect(rows, err, s.scanCommand)
		if err != nil {
			return err
		}
		for _, c := range cmds {
			n, err := tx.Exec(ctx, `UPDATE commands SET status = ?, updated_at = ? WHERE id = ? AND status = ?`, core.CmdSent, now, c.ID, core.CmdQueued)
			if err != nil {
				return err
			}
			if n == 1 {
				c.Status = core.CmdSent
				out = append(out, c)
			}
		}
		return nil
	})
	return out, err
}

// HasQueuedCommands reports whether a device has commands waiting on a channel.
func (s *Store) HasQueuedCommands(ctx context.Context, deviceID, channel string) (bool, error) {
	var n int
	err := s.QueryRow(ctx, `SELECT COUNT(*) FROM commands WHERE device_id = ? AND channel = ? AND status = ?`, deviceID, channel, core.CmdQueued).Scan(&n)
	return n > 0, err
}

// FinishCommand records the outcome of a command that is still open.
func (s *Store) FinishCommand(ctx context.Context, id, status string, result json.RawMessage, errText string) (bool, error) {
	// An expired or canceled command can still be finished: a device that
	// answers late did what it says it did, and that is worth more than
	// "expired" or "canceled". (A command canceled while still queued is never
	// handed to a device, so nothing can answer for it.)
	n, err := s.Exec(ctx, `UPDATE commands SET status = ?, result = ?, error = ?, updated_at = ? WHERE id = ? AND status IN (?, ?, ?, ?)`,
		status, s.seal(result), s.seal([]byte(errText)), nowMillis(), id, core.CmdQueued, core.CmdSent, core.CmdExpired, core.CmdCanceled)
	return n == 1, err
}

// SetSentCommandResult stores a result for a command a device has taken and
// not answered yet, and leaves the command open. A channel uses it for
// something the administrator must be able to read even if the device never
// answers, such as the PIN that unlocks a locked Mac. It reports false when
// the command is no longer waiting for the device.
func (s *Store) SetSentCommandResult(ctx context.Context, id string, result json.RawMessage) (bool, error) {
	n, err := s.Exec(ctx, `UPDATE commands SET result = ?, updated_at = ? WHERE id = ? AND status = ?`,
		s.seal(result), nowMillis(), id, core.CmdSent)
	return n == 1, err
}

// CancelCommand marks a queued or sent command canceled, with a note. It
// reports false when the command had an outcome already.
func (s *Store) CancelCommand(ctx context.Context, id, note string) (bool, error) {
	n, err := s.Exec(ctx, `UPDATE commands SET status = ?, error = ?, updated_at = ? WHERE id = ? AND status IN (?, ?)`,
		core.CmdCanceled, s.seal([]byte(note)), nowMillis(), id, core.CmdQueued, core.CmdSent)
	return n == 1, err
}

// ExpireCommands marks every command past its expiry as expired: the ones no
// device picked up and the ones a device took and never answered. It returns
// how many changed. Safe to run on every replica.
func (s *Store) ExpireCommands(ctx context.Context) (int64, error) {
	now := nowMillis()
	var total int64
	for _, c := range []struct{ status, why string }{
		{core.CmdQueued, "The device did not pick this command up before it expired."},
		{core.CmdSent, "The device took this command and did not answer before it expired. It may or may not have run."},
	} {
		n, err := s.Exec(ctx, `UPDATE commands SET status = ?, error = ?, updated_at = ? WHERE status = ? AND expires_at IS NOT NULL AND expires_at < ?`,
			core.CmdExpired, s.seal([]byte(c.why)), now, c.status, now)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// ---- enrollment tokens ----

const tokenCols = `id, name, secret, group_id, device_id, max_uses, uses, revoked, expires_at, created_by, created_at`

func scanToken(sc scanner) (*core.EnrollmentToken, error) {
	var t core.EnrollmentToken
	return &t, sc.Scan(&t.ID, &t.Name, &t.Secret, &t.GroupID, &t.DeviceID, &t.MaxUses, &t.Uses, &t.Revoked, &t.ExpiresAt, &t.CreatedBy, &t.CreatedAt)
}

func (s *Store) EnrollmentTokens(ctx context.Context) ([]*core.EnrollmentToken, error) {
	rows, err := s.Query(ctx, `SELECT `+tokenCols+` FROM enrollment_tokens ORDER BY created_at DESC`)
	return collect(rows, err, scanToken)
}

func (s *Store) EnrollmentToken(ctx context.Context, id string) (*core.EnrollmentToken, error) {
	t, err := scanToken(s.QueryRow(ctx, `SELECT `+tokenCols+` FROM enrollment_tokens WHERE id = ?`, id))
	return t, notFound(err)
}

func (s *Store) EnrollmentTokenBySecret(ctx context.Context, secret string) (*core.EnrollmentToken, error) {
	t, err := scanToken(s.QueryRow(ctx, `SELECT `+tokenCols+` FROM enrollment_tokens WHERE secret = ?`, secret))
	return t, notFound(err)
}

func (s *Store) InsertEnrollmentToken(ctx context.Context, t *core.EnrollmentToken) error {
	_, err := s.Exec(ctx, `INSERT INTO enrollment_tokens (`+tokenCols+`) VALUES (`+placeholders(11)+`)`,
		t.ID, t.Name, t.Secret, t.GroupID, t.DeviceID, t.MaxUses, t.Uses, t.Revoked, t.ExpiresAt, t.CreatedBy, t.CreatedAt)
	return err
}

func (s *Store) RevokeEnrollmentToken(ctx context.Context, id string) error {
	_, err := s.Exec(ctx, `UPDATE enrollment_tokens SET revoked = TRUE WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteEnrollmentToken(ctx context.Context, id string) error {
	_, err := s.Exec(ctx, `DELETE FROM enrollment_tokens WHERE id = ?`, id)
	return err
}

// UseEnrollmentToken counts one use, failing if the token ran out meanwhile.
func (s *Store) UseEnrollmentToken(ctx context.Context, q Q, id string) (bool, error) {
	n, err := q.Exec(ctx, `UPDATE enrollment_tokens SET uses = uses + 1 WHERE id = ? AND revoked = FALSE AND (max_uses = 0 OR uses < max_uses)`, id)
	return n == 1, err
}

// ---- users, sessions, API tokens ----

const userCols = `id, email, name, role, disabled, password_hash, created_at, last_login_at`

func scanUser(sc scanner) (*core.User, error) {
	var u core.User
	return &u, sc.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Disabled, &u.PasswordHash, &u.CreatedAt, &u.LastLoginAt)
}

func (s *Store) Users(ctx context.Context) ([]*core.User, error) {
	rows, err := s.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY LOWER(email)`)
	return collect(rows, err, scanUser)
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	return n, s.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
}

func (s *Store) User(ctx context.Context, id string) (*core.User, error) {
	u, err := scanUser(s.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
	return u, notFound(err)
}

func (s *Store) UserByEmail(ctx context.Context, email string) (*core.User, error) {
	u, err := scanUser(s.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE LOWER(email) = ?`, strings.ToLower(email)))
	return u, notFound(err)
}

func (s *Store) InsertUser(ctx context.Context, u *core.User) error {
	_, err := s.Exec(ctx, `INSERT INTO users (`+userCols+`) VALUES (`+placeholders(8)+`)`,
		u.ID, u.Email, u.Name, u.Role, u.Disabled, u.PasswordHash, u.CreatedAt, u.LastLoginAt)
	return err
}

// ErrLastAdmin is returned when a change would leave no enabled administrator.
var ErrLastAdmin = errors.New("store: last administrator")

// keepAnAdmin runs change inside a transaction that serializes administrator
// changes and rolls back if no enabled administrator would be left.
func (s *Store) keepAnAdmin(ctx context.Context, change func(tx *Tx) error) error {
	return s.Tx(ctx, func(tx *Tx) error {
		// A no-op write locks the administrator rows, so two people demoting
		// each other at the same moment cannot both succeed.
		if _, err := tx.Exec(ctx, `UPDATE users SET role = role WHERE role = ?`, "admin"); err != nil {
			return err
		}
		if err := change(tx); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE role = ? AND disabled = ?`, "admin", false).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrLastAdmin
		}
		return nil
	})
}

// UpdateUser saves a user's email, name, role and disabled flag. Passwords
// change only through SetPassword and ChangePassword, so a stale copy of the
// row can never write an old password back.
func (s *Store) UpdateUser(ctx context.Context, u *core.User) error {
	return s.keepAnAdmin(ctx, func(tx *Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET email = ?, name = ?, role = ?, disabled = ? WHERE id = ?`,
			u.Email, u.Name, u.Role, u.Disabled, u.ID)
		return err
	})
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	return s.keepAnAdmin(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM kv WHERE bucket=? AND key=?`, "auth.factors", id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM users WHERE id = ?`, id)
		return err
	})
}

const insertSession = `INSERT INTO sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`

// InsertSession stores a session without checking anything about the user.
func (s *Store) InsertSession(ctx context.Context, tokenHash, userID string, expires core.Time) error {
	_, err := s.Exec(ctx, insertSession, tokenHash, userID, nowMillis(), expires)
	return err
}

// StartSession records a sign-in and stores its session, but only while the
// user is enabled and still has the password hash that was just verified.
// The write to the user row and the insert share a transaction, so a password
// change at the same moment either removes this session or prevents it.
func (s *Store) StartSession(ctx context.Context, tokenHash, userID, passwordHash string, expires core.Time) (bool, error) {
	ok := false
	err := s.Tx(ctx, func(tx *Tx) error {
		n, err := tx.Exec(ctx, `UPDATE users SET last_login_at = ? WHERE id = ? AND password_hash = ? AND disabled = ?`,
			nowMillis(), userID, passwordHash, false)
		if err != nil || n == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, insertSession, tokenHash, userID, nowMillis(), expires); err != nil {
			return err
		}
		ok = true
		return nil
	})
	return ok && err == nil, err
}

// ChangePassword replaces oldHash with newHash, ends every session of the
// user and, when tokenHash is not empty, starts one new session, all in one
// transaction. It reports false when oldHash is no longer the stored hash.
func (s *Store) ChangePassword(ctx context.Context, userID, oldHash, newHash, tokenHash string, expires core.Time) (bool, error) {
	ok := false
	err := s.Tx(ctx, func(tx *Tx) error {
		n, err := tx.Exec(ctx, `UPDATE users SET password_hash = ? WHERE id = ? AND password_hash = ?`, newHash, userID, oldHash)
		if err != nil || n == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
			return err
		}
		if tokenHash != "" {
			if _, err := tx.Exec(ctx, insertSession, tokenHash, userID, nowMillis(), expires); err != nil {
				return err
			}
		}
		ok = true
		return nil
	})
	return ok && err == nil, err
}

// SetPassword sets a new password hash and ends every session of the user.
func (s *Store) SetPassword(ctx context.Context, userID, newHash string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, newHash, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
		return err
	})
}

// SessionUser returns the user owning a live session.
func (s *Store) SessionUser(ctx context.Context, tokenHash string) (*core.User, error) {
	var userID string
	err := s.QueryRow(ctx, `SELECT user_id FROM sessions WHERE token_hash = ? AND expires_at > ?`, tokenHash, nowMillis()).Scan(&userID)
	if err != nil {
		return nil, notFound(err)
	}
	return s.User(ctx, userID)
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.Exec(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (s *Store) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := s.Exec(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

const apiTokenCols = `id, name, role, prefix, created_by, created_at, last_used_at, expires_at, scopes`

func scanAPIToken(sc scanner) (*core.APIToken, error) {
	var t core.APIToken
	var scopes string
	err := sc.Scan(&t.ID, &t.Name, &t.Role, &t.Prefix, &t.CreatedBy, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt, &scopes)
	if scopes != "" {
		t.Scopes = strings.Split(scopes, ",")
	}
	return &t, err
}

func (s *Store) APITokens(ctx context.Context) ([]*core.APIToken, error) {
	rows, err := s.Query(ctx, `SELECT `+apiTokenCols+` FROM api_tokens ORDER BY created_at DESC`)
	return collect(rows, err, scanAPIToken)
}

func (s *Store) InsertAPIToken(ctx context.Context, t *core.APIToken, tokenHash string) error {
	_, err := s.Exec(ctx, `INSERT INTO api_tokens (id, name, role, prefix, token_hash, created_by, created_at, last_used_at, expires_at, scopes) VALUES (`+placeholders(10)+`)`,
		t.ID, t.Name, t.Role, t.Prefix, tokenHash, t.CreatedBy, t.CreatedAt, t.LastUsedAt, t.ExpiresAt, strings.Join(t.Scopes, ","))
	return err
}

// APITokenByHash returns a live token and notes that it was used.
func (s *Store) APITokenByHash(ctx context.Context, tokenHash string) (*core.APIToken, error) {
	t, err := scanAPIToken(s.QueryRow(ctx, `SELECT `+apiTokenCols+` FROM api_tokens WHERE token_hash = ? AND (expires_at IS NULL OR expires_at > ?)`, tokenHash, nowMillis()))
	if err != nil {
		return nil, notFound(err)
	}
	_, _ = s.Exec(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, nowMillis(), t.ID)
	return t, nil
}

func (s *Store) DeleteAPIToken(ctx context.Context, id string) error {
	_, err := s.Exec(ctx, `DELETE FROM api_tokens WHERE id = ?`, id)
	return err
}

// ---- settings ----

// Setting returns the raw stored value and whether it is marked secret.
func (s *Store) Setting(ctx context.Context, key string) (value string, secret bool, err error) {
	err = s.QueryRow(ctx, `SELECT value, secret FROM settings WHERE key = ?`, key).Scan(&value, &secret)
	return value, secret, notFound(err)
}

func (s *Store) SetSetting(ctx context.Context, key, value string, secret bool) error {
	_, err := s.Exec(ctx, `INSERT INTO settings (key, value, secret, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, secret = excluded.secret, updated_at = excluded.updated_at`,
		key, value, secret, nowMillis())
	return err
}

func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.Exec(ctx, `DELETE FROM settings WHERE key = ?`, key)
	return err
}

// ---- audit ----

func (s *Store) InsertAudit(ctx context.Context, e *core.AuditEntry) error {
	_, err := s.Exec(ctx, `INSERT INTO audit_log (id, at, actor_type, actor_id, actor_name, action, target_type, target_id, detail, ip) VALUES (`+placeholders(10)+`)`,
		e.ID, e.At, e.ActorType, e.ActorID, e.ActorName, e.Action, e.TargetType, e.TargetID, string(e.Detail), e.IP)
	return err
}

// AuditFilter narrows an audit listing.
type AuditFilter struct {
	Action   string // prefix match, e.g. "devices."
	ActorID  string
	TargetID string
	Limit    int
	Offset   int
}

func (s *Store) Audit(ctx context.Context, f AuditFilter) ([]*core.AuditEntry, int, error) {
	var conds []string
	var args []any
	if f.Action != "" {
		conds, args = append(conds, `action LIKE ? ESCAPE '\'`), append(args, strings.TrimSuffix(strings.TrimPrefix(like(f.Action), "%"), "%")+"%")
	}
	if f.ActorID != "" {
		conds, args = append(conds, `actor_id = ?`), append(args, f.ActorID)
	}
	if f.TargetID != "" {
		conds, args = append(conds, `target_id = ?`), append(args, f.TargetID)
	}
	where := ""
	if len(conds) > 0 {
		where = ` WHERE ` + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.QueryRow(ctx, `SELECT COUNT(*) FROM audit_log`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.Query(ctx, `SELECT id, at, actor_type, actor_id, actor_name, action, target_type, target_id, detail, ip FROM audit_log`+where+
		` ORDER BY at DESC, id DESC LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	out, err := collect(rows, err, func(sc scanner) (*core.AuditEntry, error) {
		var e core.AuditEntry
		var detail string
		if err := sc.Scan(&e.ID, &e.At, &e.ActorType, &e.ActorID, &e.ActorName, &e.Action, &e.TargetType, &e.TargetID, &detail, &e.IP); err != nil {
			return nil, err
		}
		if detail != "" {
			e.Detail = json.RawMessage(detail)
		}
		return &e, nil
	})
	return out, total, err
}

// ---- scripts ----

const scriptCols = `id, name, description, platforms, interpreter, content, created_at, updated_at`

func scanScript(sc scanner) (*core.Script, error) {
	var x core.Script
	var platforms string
	if err := sc.Scan(&x.ID, &x.Name, &x.Description, &platforms, &x.Interpreter, &x.Content, &x.CreatedAt, &x.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(platforms), &x.Platforms)
	return &x, nil
}

func (s *Store) Scripts(ctx context.Context) ([]*core.Script, error) {
	rows, err := s.Query(ctx, `SELECT `+scriptCols+` FROM scripts ORDER BY LOWER(name)`)
	return collect(rows, err, scanScript)
}

func (s *Store) Script(ctx context.Context, id string) (*core.Script, error) {
	x, err := scanScript(s.QueryRow(ctx, `SELECT `+scriptCols+` FROM scripts WHERE id = ?`, id))
	return x, notFound(err)
}

func (s *Store) SaveScript(ctx context.Context, x *core.Script) error {
	platforms, _ := json.Marshal(x.Platforms)
	_, err := s.Exec(ctx, `INSERT INTO scripts (`+scriptCols+`) VALUES (`+placeholders(8)+`)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, description = excluded.description, platforms = excluded.platforms,
		interpreter = excluded.interpreter, content = excluded.content, updated_at = excluded.updated_at`,
		x.ID, x.Name, x.Description, string(platforms), x.Interpreter, x.Content, x.CreatedAt, x.UpdatedAt)
	return err
}

func (s *Store) DeleteScript(ctx context.Context, id string) error {
	_, err := s.Exec(ctx, `DELETE FROM scripts WHERE id = ?`, id)
	return err
}
