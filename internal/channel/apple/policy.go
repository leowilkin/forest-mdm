package apple

import (
	"context"
	"time"

	"forestmdm/internal/core"
)

// Keep installed state independently of Forest policy_status: the core
// removes that row immediately upon unassignment, before device check-in.
type profileState struct {
	Version   int
	Installed bool
	RetryAt   time.Time
}

func (c *channel) nextPolicy(ctx context.Context, d *core.Device, s *deviceState) (*job, error) {
	desired, err := c.a.DesiredPolicies(ctx, d.ID, ID)
	if err != nil {
		return nil, err
	}
	// Reassignment at the same version (or a device merge) can recreate
	// a pending status after a previous installation was acknowledged.
	statuses, err := c.a.Store.PolicyStatuses(ctx, d.ID, "")
	if err != nil {
		return nil, err
	}
	pending := map[string]bool{}
	for _, status := range statuses {
		if status.Channel == ID && status.Status == core.PolicyPending {
			pending[status.PolicyID] = true
		}
	}
	keep := map[string]bool{}
	for _, p := range desired {
		keep[p.ID] = true
	}
	for id, state := range s.Profiles {
		if keep[id] {
			continue
		}
		if !state.Installed {
			delete(s.Profiles, id)
			continue
		}
		if state.Version == 0 && time.Now().Before(state.RetryAt) {
			continue
		}
		j := &job{PolicyID: id, Remove: true}
		return j, j.encode(dict{"RequestType": "RemoveProfile", "Identifier": policyIdentifier(id)})
	}
	for _, p := range desired {
		state := s.Profiles[p.ID]
		if !pending[p.ID] && state.Version == p.Version && (state.RetryAt.IsZero() || time.Now().Before(state.RetryAt)) {
			continue
		}
		raw, err := compile(p.Policy, d)
		j := &job{PolicyID: p.ID, Version: p.Version}
		if err != nil {
			if err = c.policyResult(ctx, d, s, j, err.Error()); err != nil {
				return nil, err
			}
			continue
		}
		if len(raw) > 0 {
			return j, j.encode(dict{"RequestType": "InstallProfile", "Payload": raw})
		}
		j.Remove = true
		if state.Installed {
			return j, j.encode(dict{"RequestType": "RemoveProfile", "Identifier": policyIdentifier(p.ID)})
		}
		if err = c.policyResult(ctx, d, s, j, ""); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (c *channel) policyResult(ctx context.Context, d *core.Device, s *deviceState, j *job, failure string) error {
	id := j.PolicyID
	state := s.Profiles[id]
	state.Version = j.Version
	status := core.PolicyApplied
	if failure != "" {
		status = core.PolicyFailed
		state.RetryAt = time.Now().Add(6 * time.Hour)
	} else {
		state.Installed = !j.Remove
		state.RetryAt = time.Time{}
	}
	if j.Version == 0 && failure == "" {
		delete(s.Profiles, id)
	} else {
		s.Profiles[id] = state
	}
	// An administrator can unassign, delete or edit a policy while its
	// previous version is in flight. Never recreate an obsolete status.
	desired, err := c.a.DesiredPolicies(ctx, d.ID, ID)
	if err != nil {
		return err
	}
	for _, p := range desired {
		if p.ID == id && p.Version == j.Version {
			return c.a.ReportPolicy(ctx, d.ID, id, ID, j.Version, status, failure)
		}
	}
	return nil
}
