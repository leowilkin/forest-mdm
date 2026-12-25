package apple

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"time"

	"forestmdm/internal/safeplist"
	"github.com/micromdm/nanomdm/mdm"
	"github.com/micromdm/plist"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/store"
)

// Persist one exact wire command before delivery. A retry on another replica
// must see the same UUID, profile bytes and (for a Mac lock) PIN.
type job struct {
	UUID, Type, CommandID, PIN string
	PolicyID                   string
	Version                    int
	Remove                     bool
	Query                      string
	// AppIDs are the library apps an install (one) or a version check (any) is about.
	AppIDs       []string
	AppVersionID string
	AppCheck     []string // bundle identifiers asked about in a version check
	Wire         []byte
}

func (j *job) partialResult() json.RawMessage {
	if j.PIN == "" {
		return nil
	}
	raw, _ := json.Marshal(dict{"pin": j.PIN})
	return raw
}

func (j *job) encode(cmd dict) error {
	j.UUID = app.NewID()
	raw, err := plist.Marshal(dict{"CommandUUID": j.UUID, "Command": cmd})
	j.Wire = raw
	return err
}

func supervised(d *core.Device) bool { return d.Facts.Supervised != nil && *d.Facts.Supervised }

func adminJob(cmd *core.Command, d *core.Device, s *deviceState) (*job, error) {
	j := &job{Type: cmd.Type, CommandID: cmd.ID}
	var in struct {
		Message, Phone, Footnote, ID, URL, Plist string
		StoreID                                  int64 `json:"itunes_store_id"`
	}
	if len(cmd.Payload) > 0 && json.Unmarshal(cmd.Payload, &in) != nil {
		return nil, errors.New("supply a JSON object for the Apple command")
	}
	if d.Platform != core.MacOS && !supervised(d) {
		switch cmd.Type {
		case core.CmdLostModeOn, core.CmdLostModeOff, core.CmdLocate, core.CmdRestart, core.CmdShutdown:
			return nil, errors.New("this command requires a supervised device")
		}
	}
	fields := dict{}
	switch cmd.Type {
	case core.CmdLock, core.CmdWipe:
		fields["RequestType"] = "DeviceLock"
		if cmd.Type == core.CmdWipe {
			fields["RequestType"] = "EraseDevice"
		}
		if d.Platform == core.MacOS {
			pin, err := rand.Int(rand.Reader, big.NewInt(1000000))
			if err != nil {
				return nil, err
			}
			j.PIN = fmt.Sprintf("%06d", pin)
			fields["PIN"] = j.PIN
		}
	case core.CmdRestart:
		fields["RequestType"] = "RestartDevice"
	case core.CmdShutdown:
		fields["RequestType"] = "ShutDownDevice"
	case core.CmdUnenroll:
		fields = dict{"RequestType": "RemoveProfile", "Identifier": enrollmentID}
	case core.CmdClearPasscode:
		if len(s.UnlockToken) == 0 {
			return nil, errors.New("the device has not supplied a passcode unlock token")
		}
		fields = dict{"RequestType": "ClearPasscode", "UnlockToken": s.UnlockToken}
	case core.CmdLostModeOn:
		if in.Message == "" && in.Phone == "" {
			return nil, errors.New("include a message or phone number for the lock screen")
		}
		fields["RequestType"] = "EnableLostMode"
		if in.Message != "" {
			fields["Message"] = in.Message
		}
		if in.Phone != "" {
			fields["PhoneNumber"] = in.Phone
		}
		if in.Footnote != "" {
			fields["Footnote"] = in.Footnote
		}
	case core.CmdLostModeOff:
		fields["RequestType"] = "DisableLostMode"
	case core.CmdLocate:
		fields["RequestType"] = "DeviceLocation"
	case core.CmdInstallApp:
		fields["RequestType"] = "InstallApplication"
		switch {
		case in.URL != "":
			if u, err := url.Parse(in.URL); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
				return nil, errors.New("provide an HTTPS app manifest URL")
			}
			fields["ManifestURL"] = in.URL
		case in.StoreID > 0:
			fields["iTunesStoreID"] = in.StoreID
		case in.ID != "":
			fields["Identifier"] = in.ID
		default:
			return nil, errors.New("provide a bundle id, itunes_store_id or manifest url")
		}
	case core.CmdRaw:
		if safeplist.Unmarshal([]byte(in.Plist), &fields) != nil {
			return nil, errors.New("supply the command XML in the plist field")
		}
		if nested, ok := fields["Command"].(dict); ok {
			fields = nested
		}
		if name, _ := fields["RequestType"].(string); name == "" {
			return nil, errors.New("include RequestType in the command plist")
		}
	default:
		return nil, errors.New("unsupported Apple command")
	}
	return j, j.encode(fields)
}

func (c *channel) next(ctx context.Context, d *core.Device, s *deviceState) (*job, error) {
	var refreshID string
	if len(s.Inventory) == 0 {
		for {
			cmds, err := c.a.ClaimCommands(ctx, d.ID, ID, 1)
			if err != nil {
				return nil, err
			}
			if len(cmds) == 0 {
				break
			}
			cmd := cmds[0]
			if cmd.Type == core.CmdRefresh {
				s.refresh()
				refreshID = cmd.ID
				break
			}
			j, err := adminJob(cmd, d, s)
			if err == nil {
				// The Mac may lock or erase before its reply reaches us. Save
				// the recovery PIN while the claim still holds the command row,
				// in the same transaction as the sealed job. Keep it open.
				if j.PIN != "" {
					ok, err := c.a.Store.SetSentCommandResult(ctx, cmd.ID, j.partialResult())
					if err == nil && !ok {
						err = errors.New("the command was withdrawn while it was being prepared")
					}
					if err != nil {
						return nil, err
					}
				}
				return j, nil
			}
			if err = c.a.FinishCommand(ctx, cmd.ID, core.CmdFailed, nil, err.Error()); err != nil {
				return nil, err
			}
		}
	}
	if len(s.Inventory) > 0 {
		j := &job{Query: s.Inventory[0], CommandID: refreshID, Type: core.CmdRefresh}
		return j, j.encode(inventoryCommand(j.Query))
	}
	// Apps before profiles: a kiosk profile names an app that should
	// already be on its way to the device.
	if j, err := c.nextApp(ctx, d, s); j != nil || err != nil {
		return j, err
	}
	return c.nextPolicy(ctx, d, s)
}

func (c *channel) result(ctx context.Context, d *core.Device, s *deviceState, m *mdm.CommandResults) error {
	j := s.Current
	failure := ""
	if m.Status != "Acknowledged" {
		failure = "Device rejected the command. Check platform and supervision requirements."
		if len(m.ErrorChain) > 0 {
			failure = fmt.Sprintf("Apple error %d. Check device restrictions and supervision.", m.ErrorChain[0].ErrorCode)
		}
	}
	s.Current = nil
	if j.Query != "" {
		if failure == "" {
			if err := c.inventory(ctx, d, j.Query, m.Raw); err != nil {
				return err
			}
		}
		s.Inventory = s.Inventory[1:]
		if j.CommandID == "" {
			return nil
		}
		if failure == "" && len(s.Inventory) > 0 {
			j.Query = s.Inventory[0]
			s.Current = j
			return j.encode(inventoryCommand(j.Query))
		}
		s.Inventory = nil
	}
	if j.PolicyID != "" {
		return c.policyResult(ctx, d, s, j, failure)
	}
	if len(j.AppIDs) > 0 {
		return c.appResult(ctx, d, s, j, m.Raw, failure)
	}
	if failure != "" {
		return c.a.FinishCommand(ctx, j.CommandID, core.CmdFailed, j.partialResult(), failure)
	}
	result := dict{"status": m.Status}
	if j.PIN != "" {
		result["pin"] = j.PIN
	}
	if j.Type == core.CmdLocate || j.Type == core.CmdRaw || j.Type == core.CmdInstallApp {
		var response dict
		if err := safeplist.Unmarshal(m.Raw, &response); err != nil {
			return err
		}
		for _, key := range []string{"Latitude", "Longitude", "Altitude", "Timestamp", "HorizontalAccuracy", "VerticalAccuracy", "State", "Identifier"} {
			if v, ok := response[key]; ok {
				result[key] = v
			}
		}
	}
	return c.a.FinishCommand(ctx, j.CommandID, core.CmdSucceeded, result, "")
}

func (c *channel) CommandAndReportResults(r *mdm.Request, m *mdm.CommandResults) (*mdm.Command, error) {
	ctx := r.Context()
	link, s, err := c.active(r, m.UDID)
	if err != nil {
		return nil, err
	}
	c.a.Seen(ctx, link.DeviceID, ID)
	// A connection can drop after commit but before the next command
	// reaches the client. A repeated result must not advance the queue twice.
	duplicate := m.Status != "Idle" && m.CommandUUID != "" && m.CommandUUID == s.LastResult
	if duplicate && s.Current == nil {
		return nil, nil
	}
	if m.Status != "Idle" && !duplicate {
		if s.Current == nil || m.CommandUUID != s.Current.UUID {
			return nil, denied
		}
		switch m.Status {
		case "NotNow":
			s.NextWake = time.Now().Add(5 * time.Minute)
			return nil, c.persist(ctx, m.UDID, s)
		case "Acknowledged", "Error", "CommandFormatError":
		default:
			return nil, denied
		}
		d, err := c.a.Store.Device(ctx, link.DeviceID)
		if err != nil {
			return nil, err
		}
		leaving := s.Current.Type == core.CmdUnenroll && m.Status == "Acknowledged"
		if err = c.result(ctx, d, s, m); err != nil {
			return nil, err
		}
		s.LastResult = m.CommandUUID
		if leaving {
			return nil, c.depart(ctx, link)
		}
	}
	// Check at delivery, after processing any late reply. This covers Idle,
	// a replayed result, a new claim and the next part of a refresh.
	for {
		if s.Current == nil {
			d, err := c.a.Store.Device(ctx, link.DeviceID)
			if err != nil {
				return nil, err
			}
			s.Current, err = c.next(ctx, d, s)
			if err != nil {
				return nil, err
			}
		}
		j := s.Current
		if j == nil || j.CommandID == "" {
			break
		}
		cmd, err := c.a.Store.Command(ctx, j.CommandID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if err == nil && cmd.Status == core.CmdSent && (cmd.ExpiresAt.IsZero() || time.Now().Before(cmd.ExpiresAt.Time)) {
			break
		}
		if j.Query != "" {
			s.Inventory = nil
		}
		s.Current = nil
	}
	if err = c.persist(ctx, m.UDID, s); err != nil {
		return nil, err
	}
	if s.Current == nil {
		return nil, nil
	}
	return mdm.DecodeCommand(s.Current.Wire)
}
