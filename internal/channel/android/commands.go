package android

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"google.golang.org/api/androidmanagement/v1"

	"forestmdm/internal/core"
)

// Command payloads. Every field is optional.
//
//	lock            none
//	restart         none (fully managed devices)
//	clear_passcode  {"new_passcode": "..."}; without it the passcode is removed
//	lost_mode_on    {"message", "phone", "footnote", "email", "address"}
//	lost_mode_off   none
//	wipe            {"reason", "preserve_reset_protection", "wipe_external_storage", "wipe_esims"}
//	unenroll        {"erase": true, "reason"}; erase is required on fully managed devices
//	raw             an Android Management API Command, e.g. {"type": "CLEAR_APP_DATA", "clearAppsDataParams": {"packageNames": ["com.example.app"]}}
type commandPayload struct {
	NewPasscode             string `json:"new_passcode"`
	Message                 string `json:"message"`
	Phone                   string `json:"phone"`
	Footnote                string `json:"footnote"`
	Email                   string `json:"email"`
	Address                 string `json:"address"`
	Reason                  string `json:"reason"`
	PreserveResetProtection bool   `json:"preserve_reset_protection"`
	WipeExternalStorage     bool   `json:"wipe_external_storage"`
	WipeESIMs               bool   `json:"wipe_esims"`
	Erase                   bool   `json:"erase"`
}

// pendingOp is a command Google accepted and the device has not answered yet.
type pendingOp struct {
	Operation string `json:"operation"` // enterprises/x/devices/y/operations/z
	Type      string `json:"type"`
}

func message(s string) *androidmanagement.UserFacingMessage {
	if s == "" {
		return nil
	}
	return &androidmanagement.UserFacingMessage{DefaultMessage: s}
}

// runCommands issues the device's queued commands through the API. Commands
// Google carries to the device (lock, restart ...) stay "sent" until their
// long-running operation finishes; pollOperations closes them. Removing the
// device (wipe, unenroll) finishes as soon as Google accepts it.
func (c *Channel) runCommands(ctx context.Context, cl *client, d *core.Device, ext string) {
	cmds, err := c.a.ClaimCommands(ctx, d.ID, ID, 20)
	if err != nil {
		c.a.Log.Error("android: claim commands", "device", d.ID, "err", err)
		return
	}
	for _, cmd := range cmds {
		if err := c.runCommand(ctx, cl, d, ext, cmd); err != nil {
			if ferr := c.a.FinishCommand(ctx, cmd.ID, core.CmdFailed, nil, explain(err, cl.project).Message); ferr != nil {
				c.a.Log.Error("android: finish command", "err", ferr)
			}
		}
	}
}

func (c *Channel) runCommand(ctx context.Context, cl *client, d *core.Device, ext string, cmd *core.Command) error {
	var p commandPayload
	if len(cmd.Payload) > 0 && cmd.Type != core.CmdRaw {
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return fmt.Errorf("the payload is not a JSON object")
		}
	}
	name := cl.deviceName(ext)
	org := c.a.OrgName(ctx)
	c.scrubPasscode(ctx, cmd)

	var ac *androidmanagement.Command
	switch cmd.Type {
	case core.CmdLock:
		ac = &androidmanagement.Command{Type: "LOCK"}
	case core.CmdRestart:
		ac = &androidmanagement.Command{Type: "REBOOT"}
	case core.CmdClearPasscode:
		ac = &androidmanagement.Command{Type: "RESET_PASSWORD", NewPassword: p.NewPasscode}
	case core.CmdLostModeOn:
		msg := firstNonEmpty(p.Message, "This device is lost. Please return it to "+org+".")
		if p.Footnote != "" {
			msg += "\n" + p.Footnote
		}
		ac = &androidmanagement.Command{Type: "START_LOST_MODE", StartLostModeParams: &androidmanagement.StartLostModeParams{
			LostMessage: message(msg), LostPhoneNumber: message(p.Phone), LostOrganization: message(org),
			LostEmailAddress: p.Email, LostStreetAddress: message(p.Address)}}
	case core.CmdLostModeOff:
		ac = &androidmanagement.Command{Type: "STOP_LOST_MODE", StopLostModeParams: &androidmanagement.StopLostModeParams{}}
	case core.CmdRaw:
		ac = &androidmanagement.Command{}
		if err := json.Unmarshal(cmd.Payload, ac); err != nil || ac.Type == "" {
			return fmt.Errorf(`a raw command needs an Android Management API Command as payload, for example {"type": "LOCK"}`)
		}

	case core.CmdWipe:
		var flags []string
		if p.PreserveResetProtection {
			flags = append(flags, "PRESERVE_RESET_PROTECTION_DATA")
		}
		if p.WipeExternalStorage {
			flags = append(flags, "WIPE_EXTERNAL_STORAGE")
		}
		if p.WipeESIMs {
			flags = append(flags, "WIPE_ESIMS")
		}
		return c.removeDevice(ctx, cl, d, ext, cmd, flags, p.Reason,
			"Google accepted the wipe. A fully managed device erases itself the next time it is online; on a personal device only the work profile is removed.")
	case core.CmdUnenroll:
		mode := c.managementMode(ctx, cl, ext)
		if mode != "PROFILE_OWNER" && !p.Erase {
			return fmt.Errorf(`this is a fully managed device: Android only lets it leave management by being factory reset. Nothing was done. To erase it, send wipe, or send unenroll again with the payload {"erase": true}`)
		}
		return c.removeDevice(ctx, cl, d, ext, cmd, nil, firstNonEmpty(p.Reason, org+" no longer manages this device."),
			"Google accepted the removal. A work profile and its apps are deleted the next time the device is online; a fully managed device is factory reset.")
	default:
		return fmt.Errorf("the Android channel does not support the %s command", cmd.Type)
	}

	// Google drops a command the device has not picked up after ten minutes
	// unless told otherwise; keep it alive as long as Forest keeps the command.
	if ac.Duration == "" {
		if left := time.Until(cmd.ExpiresAt.Time); !cmd.ExpiresAt.IsZero() && left > time.Minute {
			ac.Duration = fmt.Sprintf("%ds", int64(left.Seconds()))
		}
	}
	o, err := cl.svc.Enterprises.Devices.IssueCommand(name, ac).Context(ctx).Do()
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(pendingOp{Operation: o.Name, Type: ac.Type})
	if err := c.a.Store.KVSet(ctx, bucketOps, cmd.ID, raw); err != nil {
		return err
	}
	if o.Done {
		c.finishOperation(ctx, cmd.ID, o)
	}
	return nil
}

// scrubPasscode removes a new passcode from the stored command once the
// channel has it in hand, so it is not kept in the database or shown in the
// command history afterwards. The copy in cmd is left for sending.
func (c *Channel) scrubPasscode(ctx context.Context, cmd *core.Command) {
	if cmd.Type != core.CmdClearPasscode && cmd.Type != core.CmdRaw {
		return
	}
	var m map[string]any
	if json.Unmarshal(cmd.Payload, &m) != nil {
		return
	}
	found := false
	for _, k := range []string{"new_passcode", "newPassword"} {
		if s, ok := m[k].(string); ok && s != "" {
			m[k], found = "(removed after sending)", true
		}
	}
	if !found {
		return
	}
	raw, _ := json.Marshal(m)
	if _, err := c.a.Store.Exec(ctx, `UPDATE commands SET payload = ? WHERE id = ?`, string(raw), cmd.ID); err != nil {
		c.a.Log.Warn("android: could not remove the passcode from a stored command", "command", cmd.ID, "err", err)
	}
}

// managementMode returns DEVICE_OWNER or PROFILE_OWNER for a device, from the
// last sync or from Google. Unknown counts as fully managed, the careful side.
func (c *Channel) managementMode(ctx context.Context, cl *client, ext string) string {
	if st, err := c.loadState(ctx, ext); err == nil && st.Mode != "" {
		return st.Mode
	}
	if g, err := cl.svc.Enterprises.Devices.Get(cl.deviceName(ext)).Context(ctx).Do(); err == nil {
		return g.ManagementMode
	}
	return ""
}

// removeDevice deletes the device from the enterprise, which is how Android
// wipes: a fully managed device factory-resets, a work profile is removed.
func (c *Channel) removeDevice(ctx context.Context, cl *client, d *core.Device, ext string, cmd *core.Command, flags []string, reason, result string) error {
	call := cl.svc.Enterprises.Devices.Delete(cl.deviceName(ext))
	if len(flags) > 0 {
		call = call.WipeDataFlags(flags...)
	}
	if reason != "" {
		if len(reason) > 200 {
			reason = reason[:200]
		}
		call = call.WipeReasonMessage(reason)
	}
	if _, err := call.Context(ctx).Do(); err != nil && !isNotFound(err) {
		return err
	}
	if err := c.a.FinishCommand(ctx, cmd.ID, core.CmdSucceeded, map[string]string{"message": result}, ""); err != nil {
		c.a.Log.Error("android: finish command", "err", err)
	}
	c.forget(ctx, cl, d.ID, ext)
	return nil
}

// pollOperations asks Google how issued commands ended and records the result.
// It runs at the start of every sync.
func (c *Channel) pollOperations(ctx context.Context, cl *client) {
	ids, err := c.a.Store.KVKeys(ctx, bucketOps, "")
	if err != nil {
		return
	}
	for _, id := range ids {
		raw, err := c.a.Store.KVGet(ctx, bucketOps, id)
		var p pendingOp
		if err != nil || json.Unmarshal(raw, &p) != nil {
			_ = c.a.Store.KVDelete(ctx, bucketOps, id)
			continue
		}
		if cmd, err := c.a.Store.Command(ctx, id); err != nil || cmd.Status != core.CmdSent {
			_ = c.a.Store.KVDelete(ctx, bucketOps, id) // finished, expired or deleted meanwhile
			continue
		}
		o, err := cl.svc.Enterprises.Devices.Operations.Get(p.Operation).Context(ctx).Do()
		if isNotFound(err) {
			_ = c.a.FinishCommand(ctx, id, core.CmdFailed, nil, "Google no longer knows this command; the device was probably removed before it ran")
			_ = c.a.Store.KVDelete(ctx, bucketOps, id)
			continue
		}
		if err != nil {
			c.a.Log.Warn("android: read command result", "command", id, "err", err)
			continue
		}
		if o.Done {
			c.finishOperation(ctx, id, o)
		}
	}
}

var commandErrorText = map[string]string{
	"UNKNOWN":         "the device could not carry out the command",
	"API_LEVEL":       "this Android version does not support the command",
	"MANAGEMENT_MODE": "the command is not available in this management mode (for example restart or lost mode on a work profile)",
	"INVALID_VALUE":   "the device rejected a value in the command",
	"UNSUPPORTED":     "this device does not support the command",
}

// finishOperation closes a Forest command from a finished Google operation.
func (c *Channel) finishOperation(ctx context.Context, commandID string, o *androidmanagement.Operation) {
	status, errText := core.CmdSucceeded, ""
	var meta androidmanagement.Command
	if len(o.Metadata) > 0 {
		_ = json.Unmarshal(o.Metadata, &meta)
	}
	switch {
	case o.Error != nil && o.Error.Code == 1:
		status, errText = core.CmdFailed, "the command was canceled before the device ran it"
	case o.Error != nil && o.Error.Code == 4:
		status, errText = core.CmdFailed, "the device did not pick the command up before it expired"
	case o.Error != nil:
		status, errText = core.CmdFailed, firstNonEmpty(o.Error.Message, "the command failed")
	case meta.ErrorCode != "" && meta.ErrorCode != "COMMAND_ERROR_CODE_UNSPECIFIED":
		status, errText = core.CmdFailed, firstNonEmpty(commandErrorText[meta.ErrorCode], strings.ToLower(meta.ErrorCode))
	}
	var result any
	if len(o.Metadata) > 0 {
		// A password reset echoes the new passcode back; keep it out of the record.
		var m map[string]any
		if json.Unmarshal(o.Metadata, &m) == nil {
			delete(m, "newPassword")
			result = m
		}
	}
	if err := c.a.FinishCommand(ctx, commandID, status, result, errText); err != nil {
		c.a.Log.Error("android: finish command", "err", err)
		return
	}
	_ = c.a.Store.KVDelete(ctx, bucketOps, commandID)
}
