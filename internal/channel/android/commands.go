package android

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"google.golang.org/api/androidmanagement/v1"

	"forestmdm/internal/core"
	"forestmdm/internal/store"
)

// Command payloads. Every field is optional.
//
//	lock            none
//	restart         none (fully managed devices)
//	clear_passcode  {"new_passcode": "..."}; without it the passcode is removed
//	lost_mode_on    {"message", "phone", "footnote", "email", "address"}
//	lost_mode_off   none
//	wipe            {"reason", "preserve_reset_protection", "wipe_external_storage", "wipe_esims"}
//	unenroll        {"erase": true, "reason"}; erase is required unless Google reports a personally owned device with a work profile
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
// device (wipe, unenroll) finishes as soon as Google accepts it. The caller
// holds the lease.
func (c *Channel) runCommands(ctx context.Context, cl *client, l *lease, deviceID, ext string) {
	cmds, err := c.a.ClaimCommands(ctx, deviceID, ID, 20)
	if err != nil {
		c.a.Log.Error("android: claim commands", "device", deviceID, "err", err)
		return
	}
	for _, cmd := range cmds {
		// Claimed is not the same as still wanted: an administrator may have
		// canceled the command, or it may have expired, since it was claimed.
		// Only a command Forest can read as "sent" right now goes to Google.
		if cur, err := c.a.Store.Command(ctx, cmd.ID); err != nil {
			c.a.Log.Warn("android: a command was not issued because its status could not be read", "command", cmd.ID, "err", err)
			continue
		} else if cur.Status != core.CmdSent {
			continue
		}
		if err := c.runCommand(ctx, cl, l, deviceID, ext, cmd); err != nil {
			if ferr := c.a.FinishCommand(ctx, cmd.ID, core.CmdFailed, nil, explain(err, cl.project).Message); ferr != nil {
				c.a.Log.Error("android: finish command", "err", ferr)
			}
		}
	}
}

func (c *Channel) runCommand(ctx context.Context, cl *client, l *lease, deviceID, ext string, cmd *core.Command) error {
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
		// wipe is the administrator asking for exactly this.
		return c.removeDevice(ctx, cl, l, deviceID, ext, cmd, flags, p.Reason,
			"Google accepted the wipe. A fully managed device erases itself the next time it is online; on a personally owned device only the work profile is removed.")
	case core.CmdUnenroll:
		mode, ownership := c.deviceKind(ctx, cl, ext)
		if needsErase(mode, ownership) && !p.Erase {
			return fmt.Errorf("%s", eraseRequired(mode, ownership, `send unenroll again with the payload {"erase": true}, or send wipe`))
		}
		return c.removeDevice(ctx, cl, l, deviceID, ext, cmd, nil, firstNonEmpty(p.Reason, org+" no longer manages this device."),
			"Google accepted the removal. On a personally owned device the work profile and its apps are deleted the next time the device is online; a fully managed device is factory reset.")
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
	if err := c.a.Store.SetCommandPayload(ctx, cmd.ID, raw); err != nil {
		c.a.Log.Warn("android: could not remove the passcode from a stored command", "command", cmd.ID, "err", err)
	}
}

// deviceKind returns the device's management mode and ownership as Google
// reported them: from the last sync if both are on record, otherwise from
// Google now. Either can come back empty, which callers must read as "not
// known", never as "personal".
func (c *Channel) deviceKind(ctx context.Context, cl *client, ext string) (mode, ownership string) {
	if st, err := c.loadState(ctx, ext); err == nil {
		mode, ownership = st.Mode, st.Ownership
	}
	if mode != "" && ownership != "" {
		return mode, ownership
	}
	if g, err := cl.svc.Enterprises.Devices.Get(cl.deviceName(ext)).Context(ctx).Do(); err == nil {
		mode = firstNonEmpty(g.ManagementMode, mode)
		if g.Ownership != "" && g.Ownership != "OWNERSHIP_UNSPECIFIED" {
			ownership = g.Ownership
		}
	}
	return mode, ownership
}

// eraseRequired explains why removing this device needs an explicit erase.
// Only a personally owned device with a work profile is known to lose just
// the work profile; management mode alone does not say that, because
// company-owned devices can have a work profile too.
func eraseRequired(mode, ownership, how string) string {
	var what string
	switch {
	case mode == "DEVICE_OWNER":
		what = "This is a fully managed device: Android only lets it leave management by being factory reset."
	case mode == "PROFILE_OWNER" && ownership == "COMPANY_OWNED":
		what = `This is a company-owned device with a work profile. Forest cannot promise that removing it only deletes the work profile, the way it does on a personally owned phone. To hand the device over to its user and keep their personal data, Google has the RELINQUISH_OWNERSHIP command: send it as a raw command with the payload {"type": "RELINQUISH_OWNERSHIP"}.`
	default:
		said := func(s string) string {
			if s == "" || strings.HasSuffix(s, "_UNSPECIFIED") {
				return "unknown"
			}
			return s
		}
		what = fmt.Sprintf("Forest could not establish from Google that this is a personally owned device with a work profile (management mode %s, ownership %s), so removing it may erase the whole device.",
			said(mode), said(ownership))
	}
	return what + " Nothing was done. To remove it and accept that it may be erased, " + how + "."
}

// removeDevice deletes the device from the enterprise, which is how Android
// wipes: a company-owned device is erased, and on a personally owned device
// the work profile is removed. Only called for a command an administrator
// sent for this device, and only while the lease is certainly held.
func (c *Channel) removeDevice(ctx context.Context, cl *client, l *lease, deviceID, ext string, cmd *core.Command, flags []string, reason, result string) error {
	if err := l.holding(ctx); err != nil {
		return err
	}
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
	c.forget(ctx, cl, deviceID, ext)
	return nil
}

// pollOperations asks Google how issued commands ended and records the result.
// It runs at the start of every sync. A tracking record is only dropped when
// its command is certainly over: finished, gone from Forest, or unreadable
// for good. A read that merely failed leaves it for the next sync.
func (c *Channel) pollOperations(ctx context.Context, cl *client) {
	ids, err := c.a.Store.KVKeys(ctx, bucketOps, "")
	if err != nil {
		return
	}
	for _, id := range ids {
		raw, err := c.a.Store.KVGet(ctx, bucketOps, id)
		if err != nil {
			continue // gone already, or not readable right now
		}
		var p pendingOp
		if json.Unmarshal(raw, &p) != nil || p.Operation == "" {
			_ = c.a.Store.KVDelete(ctx, bucketOps, id) // can never be read
			continue
		}
		cmd, err := c.a.Store.Command(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			_ = c.a.Store.KVDelete(ctx, bucketOps, id) // the command was deleted
			continue
		}
		if err != nil {
			c.a.Log.Warn("android: read command", "command", id, "err", err)
			continue
		}
		if cmd.Status != core.CmdSent {
			_ = c.a.Store.KVDelete(ctx, bucketOps, id) // finished or expired meanwhile
			continue
		}
		o, err := cl.svc.Enterprises.Devices.Operations.Get(p.Operation).Context(ctx).Do()
		if isNotFound(err) {
			if ferr := c.a.FinishCommand(ctx, id, core.CmdFailed, nil, "Google no longer knows this command; the device was probably removed before it ran"); ferr != nil {
				c.a.Log.Warn("android: finish command", "command", id, "err", ferr)
				continue
			}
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
	"MANAGEMENT_MODE": "the command is not available in this management mode (for example restart on a work profile, or lost mode on a personally owned device)",
	"INVALID_VALUE":   "the device rejected a value in the command",
	"UNSUPPORTED":     "this device does not support the command",
}

// Results that only some commands have. Google asks for these to be read
// before the general error code and the operation's error: an operation can
// be done, without any error, and still say here that nothing happened.
var commandStatusText = map[string]string{
	"RESET_PASSWORD_RECENTLY":      "the device could not be put into lost mode because its passcode was reset recently",
	"USER_EXIT_LOST_MODE_RECENTLY": "the device could not be put into lost mode because its user left lost mode recently",
	"ALREADY_IN_LOST_MODE":         "the device is already in lost mode; nothing was changed",
	"NOT_IN_LOST_MODE":             "the device is not in lost mode",
	"APP_NOT_FOUND":                "the app is not on the device",
	"APP_PROTECTED":                "the app is protected and its data cannot be cleared",
	"API_LEVEL":                    "this Android version does not support it",
	"PENDING_USER_ACTION":          "the person using the device has not done their part yet",
	"USER_DECLINED":                "the person using the device declined",
	"ERROR_USER_DENIED":            "the person using the device declined",
	"UNSUPPORTED":                  "the device does not support it",
}

func statusText(s string) string {
	return firstNonEmpty(commandStatusText[s], strings.ToLower(strings.ReplaceAll(s, "_", " ")))
}

// specificFailure reads the command-specific result fields. It returns ""
// when they report success or the command has none.
func specificFailure(m *androidmanagement.Command) string {
	bad := func(s string, ok ...string) bool {
		if s == "" || s == "STATUS_UNSPECIFIED" {
			return false
		}
		for _, o := range ok {
			if s == o {
				return false
			}
		}
		return true
	}
	if st := m.StartLostModeStatus; st != nil && bad(st.Status, "SUCCESS") {
		return statusText(st.Status)
	}
	if st := m.StopLostModeStatus; st != nil && bad(st.Status, "SUCCESS") {
		return statusText(st.Status)
	}
	if st := m.ClearAppsDataStatus; st != nil {
		var failed []string
		for pkg, r := range st.Results {
			if r.ClearingResult != "SUCCESS" {
				failed = append(failed, pkg+": "+statusText(firstNonEmpty(r.ClearingResult, "no result")))
			}
		}
		if len(failed) > 0 {
			sort.Strings(failed)
			return "app data was not cleared for " + strings.Join(failed, "; ")
		}
	}
	if st := m.EsimStatus; st != nil && bad(st.Status, "SUCCESS") {
		return "the eSIM change did not finish: " + statusText(st.Status)
	}
	if st := m.RequestDeviceInfoStatus; st != nil && bad(st.Status, "SUCCEEDED") {
		return "the device information was not delivered: " + statusText(st.Status)
	}
	return ""
}

// finishOperation closes a Forest command from a finished Google operation.
func (c *Channel) finishOperation(ctx context.Context, commandID string, o *androidmanagement.Operation) {
	status, errText := core.CmdSucceeded, ""
	var meta androidmanagement.Command
	if len(o.Metadata) > 0 {
		_ = json.Unmarshal(o.Metadata, &meta)
	}
	specific := specificFailure(&meta)
	switch {
	case specific != "":
		status, errText = core.CmdFailed, specific
	case meta.ErrorCode != "" && meta.ErrorCode != "COMMAND_ERROR_CODE_UNSPECIFIED":
		status, errText = core.CmdFailed, firstNonEmpty(commandErrorText[meta.ErrorCode], strings.ToLower(meta.ErrorCode))
	case o.Error != nil && o.Error.Code == 1:
		status, errText = core.CmdFailed, "the command was canceled before the device ran it"
	case o.Error != nil && o.Error.Code == 4:
		status, errText = core.CmdFailed, "the device did not pick the command up before it expired"
	case o.Error != nil:
		status, errText = core.CmdFailed, firstNonEmpty(o.Error.Message, "the command failed")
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
