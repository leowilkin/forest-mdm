package store

import (
	"context"
	"fmt"
	"strings"

	"forestmdm/internal/core"
)

// PersonNone in DeviceFilter.PersonID selects devices assigned to nobody.
const PersonNone = "none"

// IsUniqueViolation reports whether err is a unique constraint failing, on
// either database. Callers check first for a friendly message; this catches
// the race where two requests insert the same value at once.
func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "SQLSTATE 23505")
}

func scanIDs(sc scanner) (string, error) {
	var id string
	return id, sc.Scan(&id)
}

// ---- people ----

const personSelect = `SELECT p.id, p.name, p.email, p.external_id, p.created_at, p.updated_at,
	(SELECT COUNT(*) FROM devices d WHERE d.person_id = p.id)
	FROM people p`

func scanPerson(sc scanner) (*core.Person, error) {
	var p core.Person
	if err := sc.Scan(&p.ID, &p.Name, &p.Email, &p.ExternalID, &p.CreatedAt, &p.UpdatedAt, &p.DeviceCount); err != nil {
		return nil, err
	}
	p.TeamIDs = []string{}
	return &p, nil
}

func (s *Store) attachPersonTeams(ctx context.Context, ps []*core.Person) error {
	if len(ps) == 0 {
		return nil
	}
	byID := map[string]*core.Person{}
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		byID[p.ID] = p
		ids = append(ids, p.ID)
	}
	rows, err := s.Query(ctx, `SELECT person_id, team_id FROM team_members WHERE person_id IN (`+placeholders(len(ids))+`) ORDER BY team_id`, anySlice(ids)...)
	pairs, err := collect(rows, err, func(sc scanner) ([2]string, error) {
		var p [2]string
		return p, sc.Scan(&p[0], &p[1])
	})
	if err != nil {
		return err
	}
	for _, pr := range pairs {
		if p := byID[pr[0]]; p != nil {
			p.TeamIDs = append(p.TeamIDs, pr[1])
		}
	}
	return nil
}

// PeopleFilter narrows a listing of people. Zero fields do not filter.
type PeopleFilter struct {
	Search string // name, email or external id
	TeamID string
	Limit  int
	Offset int
}

// People lists people by name.
func (s *Store) People(ctx context.Context, f PeopleFilter) ([]*core.Person, int, error) {
	var conds []string
	var args []any
	if f.Search != "" {
		l := like(f.Search)
		conds = append(conds, `(LOWER(p.name) LIKE ? ESCAPE '\' OR p.email LIKE ? ESCAPE '\' OR LOWER(p.external_id) LIKE ? ESCAPE '\')`)
		args = append(args, l, l, l)
	}
	if f.TeamID != "" {
		conds = append(conds, `p.id IN (SELECT person_id FROM team_members WHERE team_id = ?)`)
		args = append(args, f.TeamID)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.QueryRow(ctx, `SELECT COUNT(*) FROM people p`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := personSelect + where + ` ORDER BY LOWER(p.name), p.email, p.id`
	if f.Limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, f.Limit, f.Offset)
	}
	rows, err := s.Query(ctx, q, args...)
	ps, err := collect(rows, err, scanPerson)
	if err != nil {
		return nil, 0, err
	}
	return ps, total, s.attachPersonTeams(ctx, ps)
}

func (s *Store) Person(ctx context.Context, id string) (*core.Person, error) {
	p, err := scanPerson(s.QueryRow(ctx, personSelect+` WHERE p.id = ?`, id))
	if err != nil {
		return nil, notFound(err)
	}
	return p, s.attachPersonTeams(ctx, []*core.Person{p})
}

// PersonByEmail finds a person by email, ignoring case.
func (s *Store) PersonByEmail(ctx context.Context, email string) (*core.Person, error) {
	p, err := scanPerson(s.QueryRow(ctx, personSelect+` WHERE p.email = ?`, strings.ToLower(strings.TrimSpace(email))))
	if err != nil {
		return nil, notFound(err)
	}
	return p, s.attachPersonTeams(ctx, []*core.Person{p})
}

// PersonByExternalID finds a person by their id in another directory.
func (s *Store) PersonByExternalID(ctx context.Context, externalID string) (*core.Person, error) {
	p, err := scanPerson(s.QueryRow(ctx, personSelect+` WHERE p.external_id = ?`, externalID))
	return p, notFound(err)
}

// InsertPerson stores a new person. TeamIDs and DeviceCount are ignored.
func (s *Store) InsertPerson(ctx context.Context, p *core.Person) error {
	_, err := s.Exec(ctx, `INSERT INTO people (id, name, email, external_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, strings.ToLower(p.Email), p.ExternalID, p.CreatedAt, p.UpdatedAt)
	return err
}

// UpdatePerson saves a person's name, email and external id.
func (s *Store) UpdatePerson(ctx context.Context, p *core.Person) error {
	p.UpdatedAt = core.Now()
	n, err := s.Exec(ctx, `UPDATE people SET name = ?, email = ?, external_id = ?, updated_at = ? WHERE id = ?`,
		p.Name, strings.ToLower(p.Email), p.ExternalID, p.UpdatedAt, p.ID)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// DeletePerson removes a person. Their devices become unassigned.
func (s *Store) DeletePerson(ctx context.Context, id string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		// Explicit, so it does not depend on SQLite's foreign key pragma.
		if _, err := tx.Exec(ctx, `UPDATE devices SET person_id = NULL WHERE person_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM team_members WHERE person_id = ?`, id); err != nil {
			return err
		}
		n, err := tx.Exec(ctx, `DELETE FROM people WHERE id = ?`, id)
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// SetPersonTeams replaces the teams a person is on.
func (s *Store) SetPersonTeams(ctx context.Context, personID string, teamIDs []string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM team_members WHERE person_id = ?`, personID); err != nil {
			return err
		}
		for _, id := range teamIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO team_members (team_id, person_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, id, personID); err != nil {
				return err
			}
		}
		return nil
	})
}

// PeopleDeviceIDs returns the devices assigned to any of these people.
func (s *Store) PeopleDeviceIDs(ctx context.Context, personIDs []string) ([]string, error) {
	if len(personIDs) == 0 {
		return []string{}, nil
	}
	rows, err := s.Query(ctx, `SELECT id FROM devices WHERE person_id IN (`+placeholders(len(personIDs))+`) ORDER BY id`, anySlice(personIDs)...)
	return collect(rows, err, scanIDs)
}

// ---- teams ----

const teamSelect = `SELECT t.id, t.name, t.description, t.created_at,
	(SELECT COUNT(*) FROM team_members m WHERE m.team_id = t.id),
	(SELECT COUNT(*) FROM devices d WHERE d.team_id = t.id OR d.person_id IN (SELECT m.person_id FROM team_members m WHERE m.team_id = t.id))
	FROM teams t`

func scanTeam(sc scanner) (*core.Team, error) {
	var t core.Team
	return &t, sc.Scan(&t.ID, &t.Name, &t.Description, &t.CreatedAt, &t.PersonCount, &t.DeviceCount)
}

func (s *Store) Teams(ctx context.Context) ([]*core.Team, error) {
	rows, err := s.Query(ctx, teamSelect+` ORDER BY LOWER(t.name), t.id`)
	return collect(rows, err, scanTeam)
}

func (s *Store) Team(ctx context.Context, id string) (*core.Team, error) {
	t, err := scanTeam(s.QueryRow(ctx, teamSelect+` WHERE t.id = ?`, id))
	return t, notFound(err)
}

func (s *Store) InsertTeam(ctx context.Context, t *core.Team) error {
	_, err := s.Exec(ctx, `INSERT INTO teams (id, name, description, created_at) VALUES (?, ?, ?, ?)`,
		t.ID, t.Name, t.Description, t.CreatedAt)
	return err
}

func (s *Store) UpdateTeam(ctx context.Context, t *core.Team) error {
	n, err := s.Exec(ctx, `UPDATE teams SET name = ?, description = ? WHERE id = ?`, t.Name, t.Description, t.ID)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) DeleteTeam(ctx context.Context, id string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM team_members WHERE team_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE devices SET team_id = NULL WHERE team_id = ?`, id); err != nil {
			return err
		}
		n, err := tx.Exec(ctx, `DELETE FROM teams WHERE id = ?`, id)
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

func (s *Store) AddTeamMembers(ctx context.Context, teamID string, personIDs []string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		for _, id := range personIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO team_members (team_id, person_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, teamID, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) RemoveTeamMembers(ctx context.Context, teamID string, personIDs []string) error {
	return s.Tx(ctx, func(tx *Tx) error {
		for _, id := range personIDs {
			if _, err := tx.Exec(ctx, `DELETE FROM team_members WHERE team_id = ? AND person_id = ?`, teamID, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// TeamDeviceIDs returns the devices that belong to a team directly.
func (s *Store) TeamDeviceIDs(ctx context.Context, teamID string) ([]string, error) {
	rows, err := s.Query(ctx, `SELECT id FROM devices WHERE team_id = ? ORDER BY id`, teamID)
	return collect(rows, err, scanIDs)
}

// TeamPersonIDs returns the people on a team.
func (s *Store) TeamPersonIDs(ctx context.Context, teamID string) ([]string, error) {
	rows, err := s.Query(ctx, `SELECT person_id FROM team_members WHERE team_id = ? ORDER BY person_id`, teamID)
	return collect(rows, err, scanIDs)
}

// ---- devices and their people ----

// attachPeople fills Person, Team and TeamIDs. TeamIDs is the device's own
// team plus the teams of its person, without repeats.
func (s *Store) attachPeople(ctx context.Context, devs []*core.Device) error {
	var personIDs, teamIDs []string
	seenP, seenT := map[string]bool{}, map[string]bool{}
	for _, d := range devs {
		if d.PersonID != "" && !seenP[d.PersonID] {
			seenP[d.PersonID] = true
			personIDs = append(personIDs, d.PersonID)
		}
		if d.TeamID != "" && !seenT[d.TeamID] {
			seenT[d.TeamID] = true
			teamIDs = append(teamIDs, d.TeamID)
		}
	}
	people := map[string]core.PersonRef{}
	memberOf := map[string][]string{}
	if len(personIDs) > 0 {
		rows, err := s.Query(ctx, `SELECT id, name, email FROM people WHERE id IN (`+placeholders(len(personIDs))+`)`, anySlice(personIDs)...)
		refs, err := collect(rows, err, func(sc scanner) (core.PersonRef, error) {
			var r core.PersonRef
			return r, sc.Scan(&r.ID, &r.Name, &r.Email)
		})
		if err != nil {
			return err
		}
		for _, r := range refs {
			people[r.ID] = r
		}
		rows, err = s.Query(ctx, `SELECT person_id, team_id FROM team_members WHERE person_id IN (`+placeholders(len(personIDs))+`) ORDER BY team_id`, anySlice(personIDs)...)
		pairs, err := collect(rows, err, func(sc scanner) ([2]string, error) {
			var p [2]string
			return p, sc.Scan(&p[0], &p[1])
		})
		if err != nil {
			return err
		}
		for _, pr := range pairs {
			memberOf[pr[0]] = append(memberOf[pr[0]], pr[1])
		}
	}
	teams := map[string]core.TeamRef{}
	if len(teamIDs) > 0 {
		rows, err := s.Query(ctx, `SELECT id, name FROM teams WHERE id IN (`+placeholders(len(teamIDs))+`)`, anySlice(teamIDs)...)
		refs, err := collect(rows, err, func(sc scanner) (core.TeamRef, error) {
			var r core.TeamRef
			return r, sc.Scan(&r.ID, &r.Name)
		})
		if err != nil {
			return err
		}
		for _, r := range refs {
			teams[r.ID] = r
		}
	}
	for _, d := range devs {
		ids := []string{}
		if r, ok := teams[d.TeamID]; ok {
			r := r
			d.Team = &r
			ids = append(ids, r.ID)
		}
		if r, ok := people[d.PersonID]; ok {
			r := r
			d.Person = &r
			for _, t := range memberOf[d.PersonID] {
				if t != d.TeamID {
					ids = append(ids, t)
				}
			}
		}
		d.TeamIDs = ids
	}
	return nil
}

// OwnerLabel is an older free-text owner label still set on devices that
// have no person.
type OwnerLabel struct {
	Label       string `json:"label"`
	DeviceCount int    `json:"device_count"`
}

// UnmatchedLabels lists the owner labels on devices that have neither a
// person nor a team yet.
func (s *Store) UnmatchedLabels(ctx context.Context) ([]OwnerLabel, error) {
	rows, err := s.Query(ctx, `SELECT assigned_user, COUNT(*) FROM devices
		WHERE person_id IS NULL AND team_id IS NULL AND assigned_user <> '' GROUP BY assigned_user ORDER BY LOWER(assigned_user), assigned_user`)
	return collect(rows, err, func(sc scanner) (OwnerLabel, error) {
		var l OwnerLabel
		return l, sc.Scan(&l.Label, &l.DeviceCount)
	})
}

// AssignLabel assigns every device that has neither a person nor a team and
// carries exactly this owner label, to a person (column "person_id") or a team
// (column "team_id"), and clears the label. It returns the devices it changed.
func (s *Store) AssignLabel(ctx context.Context, label, column, id string) ([]string, error) {
	if column != "person_id" && column != "team_id" {
		return nil, fmt.Errorf("store: cannot assign a label through %q", column)
	}
	const unowned = ` WHERE person_id IS NULL AND team_id IS NULL AND assigned_user = ?`
	var ids []string
	err := s.Tx(ctx, func(tx *Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM devices`+unowned+` ORDER BY id`, label)
		if ids, err = collect(rows, err, scanIDs); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE devices SET `+column+` = ?, assigned_user = '', updated_at = ?`+unowned, id, nowMillis(), label)
		return err
	})
	if ids == nil {
		ids = []string{}
	}
	return ids, err
}
