package app

import (
	"context"
	"errors"
	"net/mail"
	"slices"
	"strings"
	"time"

	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

// PersonInput is what an administrator sets on a person. Nil fields keep
// their current value on update.
type PersonInput struct {
	Name       *string
	Email      *string
	ExternalID *string
	TeamIDs    *[]string
}

// normalEmail returns the address in lowercase, or an error a person can act on.
func normalEmail(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s {
		return "", op.Invalid("email", "write a plain address such as someone@example.test")
	}
	return strings.ToLower(s), nil
}

func (a *App) checkTeams(ctx context.Context, field string, ids []string) error {
	for _, id := range ids {
		if _, err := a.Store.Team(ctx, id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return op.Invalid(field, "no team with id %s; teams_list shows the teams", id)
			}
			return err
		}
	}
	return nil
}

// checkPersonUnique refuses an email or external id another person already has.
func (a *App) checkPersonUnique(ctx context.Context, p *core.Person) error {
	if p.Email != "" {
		if other, err := a.Store.PersonByEmail(ctx, p.Email); err == nil && other.ID != p.ID {
			return op.Conflict("%s already belongs to %s", p.Email, other.Name)
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	if p.ExternalID != "" {
		if other, err := a.Store.PersonByExternalID(ctx, p.ExternalID); err == nil && other.ID != p.ID {
			return op.Conflict("external id %s already belongs to %s", p.ExternalID, other.Name)
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

func (a *App) applyPerson(ctx context.Context, p *core.Person, in PersonInput) error {
	if in.Name != nil {
		p.Name = strings.TrimSpace(*in.Name)
	}
	if p.Name == "" {
		return op.Invalid("name", "give the person a name")
	}
	if in.Email != nil {
		email, err := normalEmail(*in.Email)
		if err != nil {
			return err
		}
		p.Email = email
	}
	if in.ExternalID != nil {
		p.ExternalID = strings.TrimSpace(*in.ExternalID)
	}
	if in.TeamIDs != nil {
		if err := a.checkTeams(ctx, "team_ids", *in.TeamIDs); err != nil {
			return err
		}
	}
	return a.checkPersonUnique(ctx, p)
}

func uniqueConflict(err error) error {
	if store.IsUniqueViolation(err) {
		return op.Conflict("another person has this email or external id")
	}
	return err
}

// CreatePerson adds a person and puts them on the given teams.
func (a *App) CreatePerson(ctx context.Context, in PersonInput) (*core.Person, error) {
	now := core.Now()
	p := &core.Person{ID: NewID(), CreatedAt: now, UpdatedAt: now}
	if err := a.applyPerson(ctx, p, in); err != nil {
		return nil, err
	}
	if err := a.Store.InsertPerson(ctx, p); err != nil {
		return nil, uniqueConflict(err)
	}
	if in.TeamIDs != nil {
		if err := a.Store.SetPersonTeams(ctx, p.ID, *in.TeamIDs); err != nil {
			return nil, err
		}
	}
	return a.Store.Person(ctx, p.ID)
}

// UpdatePerson changes a person. Their devices are re-evaluated, since a
// new team or name can change which groups and policies apply to them.
func (a *App) UpdatePerson(ctx context.Context, id string, in PersonInput) (*core.Person, error) {
	p, err := a.Store.Person(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := a.applyPerson(ctx, p, in); err != nil {
		return nil, err
	}
	if err := a.Store.UpdatePerson(ctx, p); err != nil {
		return nil, uniqueConflict(err)
	}
	if in.TeamIDs != nil {
		if err := a.Store.SetPersonTeams(ctx, p.ID, *in.TeamIDs); err != nil {
			return nil, err
		}
	}
	if err := a.peopleChanged(ctx, []string{p.ID}); err != nil {
		return nil, err
	}
	return a.Store.Person(ctx, p.ID)
}

// groupsUsing names the dynamic groups whose rule refers to this person or team.
func (a *App) groupsUsing(ctx context.Context, personID, teamID string) ([]string, error) {
	groups, err := a.Store.Groups(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, g := range groups {
		if g.Rule == nil {
			continue
		}
		if (personID != "" && slices.Contains(g.Rule.PersonIDs, personID)) || (teamID != "" && slices.Contains(g.Rule.TeamIDs, teamID)) {
			names = append(names, g.Name)
		}
	}
	return names, nil
}

// DeletePerson removes a person; their devices stay and become unassigned.
// It refuses while a group rule names the person, because the rule would
// silently stop matching.
func (a *App) DeletePerson(ctx context.Context, id string) error {
	if _, err := a.Store.Person(ctx, id); err != nil {
		return err
	}
	if names, err := a.groupsUsing(ctx, id, ""); err != nil {
		return err
	} else if len(names) > 0 {
		return op.Conflict("the rule of group %s names this person; change that rule first", strings.Join(names, ", "))
	}
	devs, err := a.Store.PeopleDeviceIDs(ctx, []string{id})
	if err != nil {
		return err
	}
	if err := a.Store.DeletePerson(ctx, id); err != nil {
		return err
	}
	return a.devicesChanged(ctx, devs)
}

// AssignDevice assigns a device to a person, or to nobody when personID is
// empty. Assigning a person clears the device's older free-text owner label.
func (a *App) AssignDevice(ctx context.Context, d *core.Device, personID string) error {
	if personID != "" {
		if _, err := a.Store.Person(ctx, personID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return op.Invalid("person_id", "no person with id %s; people_list shows the people", personID)
			}
			return err
		}
		d.AssignedUser = ""
	}
	d.PersonID = personID
	return nil
}

// AssignDeviceTeam puts a device on a team directly, or on none when teamID
// is empty. This is for shared devices nobody owns; a device with a person is
// also on that person's teams. Assigning a team clears the older owner label.
func (a *App) AssignDeviceTeam(ctx context.Context, d *core.Device, teamID string) error {
	if teamID != "" {
		if err := a.checkTeams(ctx, "team_id", []string{teamID}); err != nil {
			return err
		}
		d.AssignedUser = ""
	}
	d.TeamID = teamID
	return nil
}

// AssignLabel gives every device with this exact older owner label, and
// neither a person nor a team, to a person or to a team (exactly one). It
// returns how many devices changed.
func (a *App) AssignLabel(ctx context.Context, label, personID, teamID string) (int, error) {
	if label == "" {
		return 0, op.Invalid("label", "choose a label from people_unmatched_labels")
	}
	if (personID == "") == (teamID == "") {
		return 0, op.Invalid("person_id", "give either person_id or team_id")
	}
	column, id := "person_id", personID
	if teamID != "" {
		column, id = "team_id", teamID
		if err := a.checkTeams(ctx, "team_id", []string{teamID}); err != nil {
			return 0, err
		}
	} else if _, err := a.Store.Person(ctx, personID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return 0, op.Invalid("person_id", "no person with id %s; people_list shows the people", personID)
		}
		return 0, err
	}
	ids, err := a.Store.AssignLabel(ctx, label, column, id)
	if err != nil {
		return 0, err
	}
	return len(ids), a.devicesChanged(ctx, ids)
}

// ---- teams ----

func (a *App) checkTeamName(ctx context.Context, name, selfID string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", op.Invalid("name", "give the team a name")
	}
	teams, err := a.Store.Teams(ctx)
	if err != nil {
		return "", err
	}
	for _, t := range teams {
		if t.ID != selfID && strings.EqualFold(t.Name, name) {
			return "", op.Conflict("a team named %q already exists", t.Name)
		}
	}
	return name, nil
}

func teamConflict(err error) error {
	if store.IsUniqueViolation(err) {
		return op.Conflict("a team with this name already exists")
	}
	return err
}

func (a *App) CreateTeam(ctx context.Context, name, description string) (*core.Team, error) {
	name, err := a.checkTeamName(ctx, name, "")
	if err != nil {
		return nil, err
	}
	t := &core.Team{ID: NewID(), Name: name, Description: description, CreatedAt: core.Now()}
	if err := a.Store.InsertTeam(ctx, t); err != nil {
		return nil, teamConflict(err)
	}
	return a.Store.Team(ctx, t.ID)
}

func (a *App) UpdateTeam(ctx context.Context, id string, name, description *string) (*core.Team, error) {
	t, err := a.Store.Team(ctx, id)
	if err != nil {
		return nil, err
	}
	if name != nil {
		if t.Name, err = a.checkTeamName(ctx, *name, t.ID); err != nil {
			return nil, err
		}
	}
	if description != nil {
		t.Description = *description
	}
	if err := a.Store.UpdateTeam(ctx, t); err != nil {
		return nil, teamConflict(err)
	}
	return a.Store.Team(ctx, t.ID)
}

// DeleteTeam removes a team; its people stay, and devices that were on it
// directly stay on no team. It refuses while a group rule names the team.
func (a *App) DeleteTeam(ctx context.Context, id string) error {
	if _, err := a.Store.Team(ctx, id); err != nil {
		return err
	}
	if names, err := a.groupsUsing(ctx, "", id); err != nil {
		return err
	} else if len(names) > 0 {
		return op.Conflict("the rule of group %s uses this team; change that rule first", strings.Join(names, ", "))
	}
	people, err := a.Store.TeamPersonIDs(ctx, id)
	if err != nil {
		return err
	}
	direct, err := a.Store.TeamDeviceIDs(ctx, id)
	if err != nil {
		return err
	}
	if err := a.Store.DeleteTeam(ctx, id); err != nil {
		return err
	}
	if err := a.devicesChanged(ctx, direct); err != nil {
		return err
	}
	return a.peopleChanged(ctx, people)
}

// SetTeamMembers adds people to a team or takes them off it.
func (a *App) SetTeamMembers(ctx context.Context, teamID string, personIDs []string, add bool) (*core.Team, error) {
	if _, err := a.Store.Team(ctx, teamID); err != nil {
		return nil, err
	}
	for _, id := range personIDs {
		if _, err := a.Store.Person(ctx, id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, op.Invalid("person_ids", "no person with id %s", id)
			}
			return nil, err
		}
	}
	var err error
	if add {
		err = a.Store.AddTeamMembers(ctx, teamID, personIDs)
	} else {
		err = a.Store.RemoveTeamMembers(ctx, teamID, personIDs)
	}
	if err != nil {
		return nil, err
	}
	if err := a.peopleChanged(ctx, personIDs); err != nil {
		return nil, err
	}
	return a.Store.Team(ctx, teamID)
}

// CheckRule refuses a group rule that names people or teams that do not exist.
func (a *App) CheckRule(ctx context.Context, r *core.GroupRule) error {
	if r == nil {
		return nil
	}
	for _, id := range r.PersonIDs {
		if _, err := a.Store.Person(ctx, id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return op.Invalid("rule", "person_ids: no person with id %s", id)
			}
			return err
		}
	}
	if err := a.checkTeams(ctx, "rule", r.TeamIDs); err != nil {
		return err
	}
	return nil
}

// peopleChanged re-evaluates the devices of these people.
func (a *App) peopleChanged(ctx context.Context, personIDs []string) error {
	ids, err := a.Store.PeopleDeviceIDs(ctx, personIDs)
	if err != nil {
		return err
	}
	return a.devicesChanged(ctx, ids)
}

func (a *App) devicesChanged(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if err := a.DeviceChanged(ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// adoptOwnerLabels runs once per database, on the first start with people.
// Every device whose older owner label is a plain email address is assigned
// to the person with that email, created if needed. Other labels are left on
// their devices for an administrator to assign by hand: Forest does not guess
// who "the front desk iPad" belongs to.
func (a *App) adoptOwnerLabels(ctx context.Context) error {
	const bucket, key = "people", "owner_labels_adopted"
	var adopted []string
	err := a.Store.WithKVLock(ctx, bucket, key, func(ctx context.Context) error {
		if _, err := a.Store.KVGet(ctx, bucket, key); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		labels, err := a.Store.UnmatchedLabels(ctx)
		if err != nil {
			return err
		}
		for _, l := range labels {
			email, err := normalEmail(l.Label)
			if err != nil || email == "" {
				continue
			}
			p, err := a.Store.PersonByEmail(ctx, email)
			if errors.Is(err, store.ErrNotFound) {
				now := core.Now()
				p = &core.Person{ID: NewID(), Name: email, Email: email, CreatedAt: now, UpdatedAt: now}
				err = a.Store.InsertPerson(ctx, p)
			}
			if err != nil {
				return err
			}
			ids, err := a.Store.AssignLabel(ctx, l.Label, "person_id", p.ID)
			if err != nil {
				return err
			}
			adopted = append(adopted, ids...)
		}
		return a.Store.KVSet(ctx, bucket, key, []byte(time.Now().UTC().Format(time.RFC3339)))
	})
	if err != nil {
		return err
	}
	if len(adopted) > 0 {
		a.Log.Info("assigned devices to people by the email in their owner label", "devices", len(adopted))
	}
	// Matching on the label and on the person's email give the same groups,
	// but re-evaluate anyway so nothing depends on that being true.
	return a.devicesChanged(ctx, adopted)
}
