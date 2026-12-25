package api

import (
	"context"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

// registerPeople serves people (who devices belong to) and teams (sets of people).
func registerPeople(a *app.App, r *op.Registry) {
	type listIn struct {
		op.Paging
		Search string `json:"search,omitempty" query:"search" jsonschema:"matches name, email and external id"`
		TeamID string `json:"team_id,omitempty" query:"team_id" jsonschema:"only people on this team"`
	}
	op.Register(r, op.Meta{ID: "people.list", Method: "GET", Path: "/people", Tag: "people", Role: op.Viewer,
		Summary:     "List people",
		Description: "People are who devices are assigned to. They do not sign in to Forest; console accounts are separate. Sorted by name."},
		func(ctx context.Context, in listIn) (op.Page[*core.Person], error) {
			limit, offset := in.Norm()
			ps, total, err := a.Store.People(ctx, store.PeopleFilter{Search: in.Search, TeamID: in.TeamID, Limit: limit, Offset: offset})
			if ps == nil {
				ps = []*core.Person{}
			}
			return op.Page[*core.Person]{Items: ps, Total: total}, err
		})

	op.Register(r, op.Meta{ID: "people.get", Method: "GET", Path: "/people/{id}", Tag: "people", Role: op.Viewer,
		Summary: "Get a person", Description: "devices_list with person_id lists their devices."},
		func(ctx context.Context, in idIn) (*core.Person, error) { return a.Store.Person(ctx, in.ID) })

	type personIn struct {
		Name       string   `json:"name"`
		Email      string   `json:"email,omitempty" jsonschema:"a plain address; unique among people"`
		ExternalID string   `json:"external_id,omitempty" jsonschema:"the person's id in another directory, unique among people"`
		TeamIDs    []string `json:"team_ids,omitempty" jsonschema:"teams to put the person on"`
	}
	op.Register(r, op.Meta{ID: "people.create", Method: "POST", Path: "/people", Tag: "people", Role: op.Operator,
		Summary: "Add a person devices can be assigned to"},
		func(ctx context.Context, in personIn) (*core.Person, error) {
			return a.CreatePerson(ctx, app.PersonInput{Name: &in.Name, Email: &in.Email, ExternalID: &in.ExternalID, TeamIDs: &in.TeamIDs})
		})

	type personUpdateIn struct {
		ID         string    `json:"id" path:"id"`
		Name       *string   `json:"name,omitempty"`
		Email      *string   `json:"email,omitempty" jsonschema:"an empty string removes the email"`
		ExternalID *string   `json:"external_id,omitempty"`
		TeamIDs    *[]string `json:"team_ids,omitempty" jsonschema:"replaces the person's teams; [] takes them off every team"`
	}
	op.Register(r, op.Meta{ID: "people.update", Method: "PATCH", Path: "/people/{id}", Tag: "people", Role: op.Operator,
		Summary:     "Change a person or the teams they are on",
		Description: "Their devices are checked against dynamic groups again, so a team change can change which policies the devices get."},
		func(ctx context.Context, in personUpdateIn) (*core.Person, error) {
			return a.UpdatePerson(ctx, in.ID, app.PersonInput{Name: in.Name, Email: in.Email, ExternalID: in.ExternalID, TeamIDs: in.TeamIDs})
		})

	op.Register(r, op.Meta{ID: "people.delete", Method: "DELETE", Path: "/people/{id}", Tag: "people", Role: op.Admin, Destructive: true,
		Summary:     "Delete a person",
		Description: "Their devices stay in Forest, assigned to nobody, and leave groups that matched them through the person. Refused while a group rule names the person."},
		func(ctx context.Context, in idIn) (op.Empty, error) { return op.Empty{}, a.DeletePerson(ctx, in.ID) })

	op.Register(r, op.Meta{ID: "people.unmatched_labels", Method: "GET", Path: "/people/unmatched-labels", Tag: "people", Role: op.Viewer,
		Summary: "Owner labels not yet linked to a person",
		Description: "Before people existed, a device's owner was a free-text label. Labels that were plain email addresses were assigned to people automatically. " +
			"These are the rest, on devices with neither a person nor a team, with how many devices carry each. Assign each to a person or a team with people_assign_label."},
		func(ctx context.Context, _ op.Empty) (op.Page[store.OwnerLabel], error) {
			ls, err := a.Store.UnmatchedLabels(ctx)
			if ls == nil {
				ls = []store.OwnerLabel{}
			}
			return op.Page[store.OwnerLabel]{Items: ls, Total: len(ls)}, err
		})

	type assignLabelIn struct {
		Label    string `json:"label" jsonschema:"exactly as people_unmatched_labels lists it"`
		PersonID string `json:"person_id,omitempty" jsonschema:"give the devices to this person"`
		TeamID   string `json:"team_id,omitempty" jsonschema:"or put them on this team directly, for shared devices nobody owns"`
	}
	type assignLabelOut struct {
		Devices int `json:"devices" jsonschema:"how many devices were assigned"`
	}
	op.Register(r, op.Meta{ID: "people.assign_label", Method: "POST", Path: "/people/assign-label", Tag: "people", Role: op.Operator,
		Summary:     "Assign every device with an owner label to a person or a team",
		Description: "Give exactly one of person_id and team_id. Only devices with neither a person nor a team are changed. Their label is cleared."},
		func(ctx context.Context, in assignLabelIn) (assignLabelOut, error) {
			n, err := a.AssignLabel(ctx, in.Label, in.PersonID, in.TeamID)
			return assignLabelOut{Devices: n}, err
		})

	// ---- teams ----

	op.Register(r, op.Meta{ID: "teams.list", Method: "GET", Path: "/teams", Tag: "teams", Role: op.Viewer,
		Summary:     "List teams",
		Description: "A team is a set of people. A device belongs to the teams of the person it is assigned to, and a shared device nobody owns can be put on a team directly (devices_update with team_id). To give a team's devices a policy, make a dynamic group whose rule has team_ids and assign the policy to that group."},
		func(ctx context.Context, _ op.Empty) (op.Page[*core.Team], error) {
			ts, err := a.Store.Teams(ctx)
			if ts == nil {
				ts = []*core.Team{}
			}
			return op.Page[*core.Team]{Items: ts, Total: len(ts)}, err
		})

	op.Register(r, op.Meta{ID: "teams.get", Method: "GET", Path: "/teams/{id}", Tag: "teams", Role: op.Viewer,
		Summary: "Get a team", Description: "people_list and devices_list with team_id list its people and devices."},
		func(ctx context.Context, in idIn) (*core.Team, error) { return a.Store.Team(ctx, in.ID) })

	type teamIn struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
	}
	op.Register(r, op.Meta{ID: "teams.create", Method: "POST", Path: "/teams", Tag: "teams", Role: op.Admin,
		Summary: "Create a team"},
		func(ctx context.Context, in teamIn) (*core.Team, error) {
			return a.CreateTeam(ctx, in.Name, in.Description)
		})

	type teamUpdateIn struct {
		ID          string  `json:"id" path:"id"`
		Name        *string `json:"name,omitempty"`
		Description *string `json:"description,omitempty"`
	}
	op.Register(r, op.Meta{ID: "teams.update", Method: "PATCH", Path: "/teams/{id}", Tag: "teams", Role: op.Admin,
		Summary: "Rename a team or change its description"},
		func(ctx context.Context, in teamUpdateIn) (*core.Team, error) {
			return a.UpdateTeam(ctx, in.ID, in.Name, in.Description)
		})

	op.Register(r, op.Meta{ID: "teams.delete", Method: "DELETE", Path: "/teams/{id}", Tag: "teams", Role: op.Admin, Destructive: true,
		Summary:     "Delete a team",
		Description: "Its people and their devices stay; devices that were on the team directly are on no team afterwards. Refused while a group rule uses the team: change the rule first."},
		func(ctx context.Context, in idIn) (op.Empty, error) { return op.Empty{}, a.DeleteTeam(ctx, in.ID) })

	type membersIn struct {
		ID        string   `json:"id" path:"id"`
		PersonIDs []string `json:"person_ids"`
	}
	op.Register(r, op.Meta{ID: "teams.add_people", Method: "POST", Path: "/teams/{id}/people", Tag: "teams", Role: op.Operator,
		Summary: "Put people on a team", Description: "Their devices join dynamic groups that match the team."},
		func(ctx context.Context, in membersIn) (*core.Team, error) {
			return a.SetTeamMembers(ctx, in.ID, in.PersonIDs, true)
		})
	op.Register(r, op.Meta{ID: "teams.remove_people", Method: "POST", Path: "/teams/{id}/people/remove", Tag: "teams", Role: op.Operator,
		Summary: "Take people off a team", Description: "Their devices leave dynamic groups that matched them only through the team."},
		func(ctx context.Context, in membersIn) (*core.Team, error) {
			return a.SetTeamMembers(ctx, in.ID, in.PersonIDs, false)
		})
}
