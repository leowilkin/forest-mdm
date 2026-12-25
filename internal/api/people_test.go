package api_test

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"forestmdm/internal/app"
	"forestmdm/internal/channel/agent"
	"forestmdm/internal/core"
)

type personOut struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Email       string   `json:"email"`
	TeamIDs     []string `json:"team_ids"`
	DeviceCount int      `json:"device_count"`
}

type deviceOwner struct {
	PersonID     string          `json:"person_id"`
	Person       *core.PersonRef `json:"person"`
	TeamIDs      []string        `json:"team_ids"`
	AssignedUser string          `json:"assigned_user"`
}

func enrollAgents(h *harness, hosts ...string) []*agentClient {
	h.t.Helper()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "laptops"}, &tok)
	var out []*agentClient
	for _, host := range hosts {
		ag := &agentClient{h: h, installID: "install-" + host}
		if code := ag.enroll(tok.Secret, core.Linux, host); code != 200 {
			h.t.Fatalf("enroll %s: %d", host, code)
		}
		out = append(out, ag)
	}
	return out
}

func (h *harness) groupCount(id string) int {
	h.t.Helper()
	var g core.Group
	h.must("GET", "/api/v1/groups/"+id, nil, &g)
	return g.DeviceCount
}

// Policies reach a device through its person's team: joining and leaving the
// team moves the device in and out of a dynamic group and its policy.
func TestTeamsDrivePolicies(t *testing.T) {
	h := newHarness(t)
	h.setup()
	ags := enrollAgents(h, "alpha", "beta")
	one, two := ags[0], ags[1]

	var design core.Team
	h.must("POST", "/api/v1/teams", map[string]any{"name": "Design"}, &design)
	if code := h.do("POST", "/api/v1/teams", map[string]any{"name": "design"}, h.token, nil); code != 409 {
		t.Fatalf("team name differing only in case: want 409, got %d", code)
	}

	var ada, bo personOut
	h.must("POST", "/api/v1/people", map[string]any{"name": "Ada Example", "email": "Ada@Example.test", "team_ids": []string{design.ID}}, &ada)
	if ada.Email != "ada@example.test" || len(ada.TeamIDs) != 1 {
		t.Fatalf("created person: %+v", ada)
	}
	h.must("POST", "/api/v1/people", map[string]any{"name": "Bo Example"}, &bo)
	if code := h.do("POST", "/api/v1/people", map[string]any{"name": "Copy", "email": "ADA@example.test"}, h.token, nil); code != 409 {
		t.Fatalf("duplicate email: want 409, got %d", code)
	}
	if code := h.do("POST", "/api/v1/people", map[string]any{"name": "Bad", "email": "Bad <bad@example.test>"}, h.token, nil); code != 422 {
		t.Fatalf("email with a display name: want 422, got %d", code)
	}
	if code := h.do("POST", "/api/v1/people", map[string]any{"name": "Lost", "team_ids": []string{"nope"}}, h.token, nil); code != 422 {
		t.Fatalf("unknown team: want 422, got %d", code)
	}

	if code := h.do("POST", "/api/v1/groups", map[string]any{"name": "Ghost", "rule": map[string]any{"team_ids": []string{"nope"}}}, h.token, nil); code != 422 {
		t.Fatalf("rule naming an unknown team: want 422, got %d", code)
	}
	var group core.Group
	h.must("POST", "/api/v1/groups", map[string]any{"name": "Design devices", "rule": map[string]any{"team_ids": []string{design.ID}}}, &group)
	var pol core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Design baseline", "group_ids": []string{group.ID},
		"spec": map[string]any{"firewall": map[string]any{"enabled": true}}}, &pol)
	if n := h.groupCount(group.ID); n != 0 {
		t.Fatalf("group before any assignment: %d", n)
	}

	// Assign each device to a person.
	if code := h.do("PATCH", "/api/v1/devices/"+one.deviceID, map[string]any{"person_id": "nope"}, h.token, nil); code != 422 {
		t.Fatalf("unknown person: want 422, got %d", code)
	}
	var dev deviceOwner
	h.must("PATCH", "/api/v1/devices/"+one.deviceID, map[string]any{"assigned_user": "old label"}, nil)
	h.must("PATCH", "/api/v1/devices/"+one.deviceID, map[string]any{"person_id": ada.ID}, &dev)
	if dev.PersonID != ada.ID || dev.Person == nil || dev.Person.Email != "ada@example.test" || len(dev.TeamIDs) != 1 || dev.AssignedUser != "" {
		t.Fatalf("device after assignment: %+v", dev)
	}
	h.must("PATCH", "/api/v1/devices/"+two.deviceID, map[string]any{"person_id": bo.ID}, nil)
	if n := h.groupCount(group.ID); n != 1 {
		t.Fatalf("group after assigning a team member's device: %d", n)
	}
	resp, _ := one.checkin(agent.CheckinRequest{})
	if resp.Policies == nil || len(*resp.Policies) != 1 || (*resp.Policies)[0].ID != pol.ID {
		t.Fatalf("team member's device should get the policy: %+v", resp.Policies)
	}
	resp2, _ := two.checkin(agent.CheckinRequest{})
	if resp2.Policies != nil && len(*resp2.Policies) != 0 {
		t.Fatalf("non-member's device should get nothing: %+v", resp2.Policies)
	}

	// Bo joins: their device follows. Ada leaves: hers drops the policy.
	h.must("POST", "/api/v1/teams/"+design.ID+"/people", map[string]any{"person_ids": []string{bo.ID}}, nil)
	if n := h.groupCount(group.ID); n != 2 {
		t.Fatalf("group after Bo joined: %d", n)
	}
	h.must("POST", "/api/v1/teams/"+design.ID+"/people/remove", map[string]any{"person_ids": []string{ada.ID}}, nil)
	if n := h.groupCount(group.ID); n != 1 {
		t.Fatalf("group after Ada left: %d", n)
	}
	resp, _ = one.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash})
	if resp.Policies == nil || len(*resp.Policies) != 0 {
		t.Fatalf("Ada's device should lose the policy: %+v", resp.Policies)
	}

	var page struct {
		Total int
		Items []deviceOwner
	}
	h.must("GET", "/api/v1/devices?team_id="+design.ID, nil, &page)
	if page.Total != 1 || page.Items[0].PersonID != bo.ID {
		t.Fatalf("devices of the team: %+v", page)
	}
	h.must("GET", "/api/v1/devices?search=ada%40example", nil, &page)
	if page.Total != 1 || page.Items[0].PersonID != ada.ID {
		t.Fatalf("search by the person's email: %+v", page)
	}
	var team core.Team
	h.must("GET", "/api/v1/teams/"+design.ID, nil, &team)
	if team.PersonCount != 1 || team.DeviceCount != 1 {
		t.Fatalf("team counts: %+v", team)
	}

	// A team or person a rule depends on cannot be deleted out from under it.
	if code := h.do("DELETE", "/api/v1/teams/"+design.ID, nil, h.token, nil); code != 409 {
		t.Fatalf("delete a team a rule uses: want 409, got %d", code)
	}

	// Deleting a person keeps the device, assigned to nobody, and out of the group.
	h.must("DELETE", "/api/v1/people/"+bo.ID, nil, nil)
	dev = deviceOwner{}
	h.must("GET", "/api/v1/devices/"+two.deviceID, nil, &dev)
	if dev.PersonID != "" || dev.Person != nil || len(dev.TeamIDs) != 0 {
		t.Fatalf("device of a deleted person: %+v", dev)
	}
	if n := h.groupCount(group.ID); n != 0 {
		t.Fatalf("group after deleting its only member: %d", n)
	}
	h.must("GET", "/api/v1/devices?person_id=none", nil, &page)
	if page.Total != 1 {
		t.Fatalf("unassigned devices: %+v", page)
	}

	// Viewers can read people but not change them.
	var viewer struct{ Token string }
	h.must("POST", "/api/v1/api-tokens", map[string]any{"name": "ro", "role": "viewer"}, &viewer)
	if code := h.do("GET", "/api/v1/people", nil, viewer.Token, nil); code != 200 {
		t.Fatalf("viewer lists people: %d", code)
	}
	if code := h.do("POST", "/api/v1/people", map[string]any{"name": "X"}, viewer.Token, nil); code != 403 {
		t.Fatalf("viewer creates a person: want 403, got %d", code)
	}
}

// Devices labelled before people existed: email labels become people on the
// next start, everything else waits for an administrator.
func TestOwnerLabelsMoveToPeople(t *testing.T) {
	h := newHarness(t)
	h.setup()
	ags := enrollAgents(h, "one", "two", "three")
	labels := []string{"Someone@Example.test", "someone@example.test", "front desk"}
	for i, ag := range ags {
		h.must("PATCH", "/api/v1/devices/"+ag.deviceID, map[string]any{"assigned_user": labels[i]}, nil)
	}
	var group core.Group
	h.must("POST", "/api/v1/groups", map[string]any{"name": "Someone", "rule": map[string]any{"assigned_user_contains": "someone@"}}, &group)
	if n := h.groupCount(group.ID); n != 2 {
		t.Fatalf("label group before: %d", n)
	}

	// Simulate the upgrade: the first start with people has not happened yet.
	ctx := context.Background()
	if err := h.app.Store.KVDelete(ctx, "people", "owner_labels_adopted"); err != nil {
		t.Fatal(err)
	}
	restarted, err := app.New(ctx, h.app.Config, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	restarted.Close()

	var people struct {
		Total int
		Items []personOut
	}
	h.must("GET", "/api/v1/people", nil, &people)
	if people.Total != 1 || people.Items[0].Email != "someone@example.test" || people.Items[0].DeviceCount != 2 {
		t.Fatalf("people after the upgrade: %+v", people)
	}
	var dev deviceOwner
	dev = deviceOwner{}
	h.must("GET", "/api/v1/devices/"+ags[0].deviceID, nil, &dev)
	if dev.PersonID != people.Items[0].ID || dev.AssignedUser != "" {
		t.Fatalf("adopted device: %+v", dev)
	}
	if n := h.groupCount(group.ID); n != 2 {
		t.Fatalf("a rule on the label should still match through the person's email: %d", n)
	}

	var unmatched struct {
		Items []struct {
			Label       string `json:"label"`
			DeviceCount int    `json:"device_count"`
		}
	}
	h.must("GET", "/api/v1/people/unmatched-labels", nil, &unmatched)
	if len(unmatched.Items) != 1 || unmatched.Items[0].Label != "front desk" || unmatched.Items[0].DeviceCount != 1 {
		t.Fatalf("unmatched labels: %+v", unmatched)
	}
	var desk personOut
	h.must("POST", "/api/v1/people", map[string]any{"name": "Front desk"}, &desk)
	var res struct{ Devices int }
	h.must("POST", "/api/v1/people/assign-label", map[string]any{"label": "front desk", "person_id": desk.ID}, &res)
	if res.Devices != 1 {
		t.Fatalf("assign label: %+v", res)
	}
	h.must("GET", "/api/v1/people/unmatched-labels", nil, &unmatched)
	if len(unmatched.Items) != 0 {
		t.Fatalf("labels left: %+v", unmatched)
	}

	// The adoption runs once: a label set afterwards stays a label.
	h.must("PATCH", "/api/v1/devices/"+ags[2].deviceID, map[string]any{"person_id": "", "assigned_user": "later@example.test"}, nil)
	again, err := app.New(ctx, h.app.Config, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	dev = deviceOwner{}
	h.must("GET", "/api/v1/devices/"+ags[2].deviceID, nil, &dev)
	if dev.PersonID != "" || dev.AssignedUser != "later@example.test" {
		t.Fatalf("second start should leave labels alone: %+v", dev)
	}
}

type deviceTeam struct {
	TeamID       string        `json:"team_id"`
	Team         *core.TeamRef `json:"team"`
	TeamIDs      []string      `json:"team_ids"`
	PersonID     string        `json:"person_id"`
	AssignedUser string        `json:"assigned_user"`
}

// A shared device nobody owns goes on a team directly and gets the team's
// policy like any team member's device.
func TestSharedDeviceOnTeam(t *testing.T) {
	h := newHarness(t)
	h.setup()
	ags := enrollAgents(h, "kiosk", "laptop", "spare")
	kiosk, laptop, spare := ags[0], ags[1], ags[2]

	var lab, design core.Team
	h.must("POST", "/api/v1/teams", map[string]any{"name": "Lab"}, &lab)
	h.must("POST", "/api/v1/teams", map[string]any{"name": "Design"}, &design)
	var group core.Group
	h.must("POST", "/api/v1/groups", map[string]any{"name": "Lab devices", "rule": map[string]any{"team_ids": []string{lab.ID}}}, &group)
	var pol core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Lab baseline", "group_ids": []string{group.ID},
		"spec": map[string]any{"firewall": map[string]any{"enabled": true}}}, &pol)

	if code := h.do("PATCH", "/api/v1/devices/"+kiosk.deviceID, map[string]any{"team_id": "nope"}, h.token, nil); code != 422 {
		t.Fatalf("unknown team: want 422, got %d", code)
	}
	h.must("PATCH", "/api/v1/devices/"+kiosk.deviceID, map[string]any{"assigned_user": "front desk"}, nil)
	var dev deviceTeam
	h.must("PATCH", "/api/v1/devices/"+kiosk.deviceID, map[string]any{"team_id": lab.ID}, &dev)
	if dev.TeamID != lab.ID || dev.Team == nil || dev.Team.Name != "Lab" || len(dev.TeamIDs) != 1 || dev.PersonID != "" || dev.AssignedUser != "" {
		t.Fatalf("shared device on a team: %+v", dev)
	}
	if n := h.groupCount(group.ID); n != 1 {
		t.Fatalf("group after putting the kiosk on Lab: %d", n)
	}
	resp, _ := kiosk.checkin(agent.CheckinRequest{})
	if resp.Policies == nil || len(*resp.Policies) != 1 || (*resp.Policies)[0].ID != pol.ID {
		t.Fatalf("the kiosk should get the team's policy: %+v", resp.Policies)
	}

	// A device with a person on Design that is also on Lab belongs to both.
	var ada personOut
	h.must("POST", "/api/v1/people", map[string]any{"name": "Ada Example", "team_ids": []string{design.ID}}, &ada)
	dev = deviceTeam{}
	h.must("PATCH", "/api/v1/devices/"+laptop.deviceID, map[string]any{"person_id": ada.ID, "team_id": lab.ID}, &dev)
	if len(dev.TeamIDs) != 2 || dev.TeamIDs[0] != lab.ID || dev.TeamIDs[1] != design.ID {
		t.Fatalf("own team first, then the person's: %+v", dev)
	}
	var page struct{ Total int }
	h.must("GET", "/api/v1/devices?team_id="+lab.ID, nil, &page)
	if page.Total != 2 {
		t.Fatalf("devices on Lab: %d", page.Total)
	}
	var team core.Team
	h.must("GET", "/api/v1/teams/"+lab.ID, nil, &team)
	if team.DeviceCount != 2 || team.PersonCount != 0 {
		t.Fatalf("Lab counts: %+v", team)
	}

	// Taking the kiosk off the team takes it out of the group and its policy.
	h.must("PATCH", "/api/v1/devices/"+kiosk.deviceID, map[string]any{"team_id": ""}, nil)
	if n := h.groupCount(group.ID); n != 1 {
		t.Fatalf("group after taking the kiosk off: %d", n)
	}
	resp, _ = kiosk.checkin(agent.CheckinRequest{PolicyHash: resp.PolicyHash})
	if resp.Policies == nil || len(*resp.Policies) != 0 {
		t.Fatalf("the kiosk should lose the policy: %+v", resp.Policies)
	}

	// An old label can go to a team instead of a person.
	h.must("PATCH", "/api/v1/devices/"+spare.deviceID, map[string]any{"assigned_user": "spare shelf"}, nil)
	if code := h.do("POST", "/api/v1/people/assign-label", map[string]any{"label": "spare shelf", "person_id": ada.ID, "team_id": lab.ID}, h.token, nil); code != 422 {
		t.Fatalf("both a person and a team: want 422, got %d", code)
	}
	var res struct{ Devices int }
	h.must("POST", "/api/v1/people/assign-label", map[string]any{"label": "spare shelf", "team_id": lab.ID}, &res)
	dev = deviceTeam{}
	h.must("GET", "/api/v1/devices/"+spare.deviceID, nil, &dev)
	if res.Devices != 1 || dev.TeamID != lab.ID || dev.AssignedUser != "" {
		t.Fatalf("label to team: %d %+v", res.Devices, dev)
	}

	// Deleting the team leaves its shared devices on no team.
	h.must("DELETE", "/api/v1/groups/"+group.ID, nil, nil)
	h.must("DELETE", "/api/v1/teams/"+lab.ID, nil, nil)
	dev = deviceTeam{}
	h.must("GET", "/api/v1/devices/"+spare.deviceID, nil, &dev)
	if dev.TeamID != "" || dev.Team != nil || len(dev.TeamIDs) != 0 {
		t.Fatalf("device of a deleted team: %+v", dev)
	}
	dev = deviceTeam{}
	h.must("GET", "/api/v1/devices/"+laptop.deviceID, nil, &dev)
	if dev.TeamID != "" || len(dev.TeamIDs) != 1 || dev.TeamIDs[0] != design.ID {
		t.Fatalf("person's device after its own team went: %+v", dev)
	}
}
