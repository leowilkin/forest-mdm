package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

type idIn struct {
	ID string `json:"id" path:"id"`
}

func registerCore(s *Server) {
	a, r := s.App, s.Registry
	registerSetupAndAuth(s)
	registerPassword(s)
	registerDevices(a, r)
	registerGroups(a, r)
	registerPeople(a, r)
	registerPolicies(a, r)
	registerEnrollment(a, r)
	registerScripts(a, r)
	registerApps(a, r)
	registerAdmin(a, r)
}

// ---- setup, auth, settings ----

type setupStatus struct {
	Initialized bool   `json:"initialized" jsonschema:"false until the first administrator exists"`
	OrgName     string `json:"org_name"`
	Version     string `json:"version"`
}

type me struct {
	Type string `json:"type" jsonschema:"user or token"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type settingsOut struct {
	OrgName   string `json:"org_name"`
	PublicURL string `json:"public_url"`
	// PublicURLLocked is true when the address comes from FOREST_PUBLIC_URL and cannot be changed here.
	PublicURLLocked bool `json:"public_url_locked"`
}

func registerSetupAndAuth(s *Server) {
	a, r := s.App, s.Registry

	op.Register(r, op.Meta{ID: "setup.status", Method: "GET", Path: "/setup/status", Tag: "setup", Role: op.Public,
		Summary: "Whether this instance has been set up"},
		func(ctx context.Context, _ op.Empty) (setupStatus, error) {
			return setupStatus{Initialized: a.Initialized(ctx), OrgName: a.OrgName(ctx), Version: app.Version}, nil
		})

	type createAdminIn struct {
		SetupCode string `json:"setup_code" jsonschema:"printed in the server log at start"`
		Email     string `json:"email"`
		Name      string `json:"name,omitempty"`
		Password  string `json:"password"`
	}
	op.Register(r, op.Meta{ID: "setup.create_admin", Method: "POST", Path: "/setup/admin", Tag: "setup", Role: op.Public, NoMCP: true,
		Summary: "Create the first administrator", Description: "Only works while no user exists. Signs the new administrator in."},
		func(ctx context.Context, in createAdminIn) (*core.User, error) {
			u, err := a.CreateFirstAdmin(ctx, in.SetupCode, in.Email, in.Name, in.Password)
			if err != nil {
				return nil, err
			}
			if h := op.HTTPFrom(ctx); h != nil {
				token, err := a.NewSession(ctx, u.ID)
				if err != nil {
					return nil, err
				}
				s.setSession(h.W, h.R, token)
			}
			return u, nil
		})

	op.Register(r, op.Meta{ID: "setup.guides", Method: "GET", Path: "/setup/guides", Tag: "setup", Role: op.Viewer,
		Summary:     "List setup guides with live progress",
		Description: "Returns the instance guide followed by one guide per channel (Apple, Windows, Android, agent). Each guide is a list of steps made of blocks: text, links, things to copy, downloads, QR codes and forms that call other operations. Step states reflect what is configured right now, so this is also the way to check what is left to do."},
		func(ctx context.Context, _ op.Empty) (op.Page[*app.Guide], error) {
			g := a.Guides(ctx)
			return op.Page[*app.Guide]{Items: g, Total: len(g)}, nil
		})

	op.Register(r, op.Meta{ID: "setup.guide", Method: "GET", Path: "/setup/guides/{id}", Tag: "setup", Role: op.Viewer,
		Summary: "Get one setup guide"},
		func(ctx context.Context, in idIn) (*app.Guide, error) {
			for _, g := range a.Guides(ctx) {
				if g.ID == in.ID {
					return g, nil
				}
			}
			return nil, op.NotFound("guide")
		})

	type loginIn struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	op.Register(r, op.Meta{ID: "auth.login", Method: "POST", Path: "/auth/login", Tag: "auth", Role: op.Public, NoMCP: true, NoAudit: true,
		Summary: "Sign in to the console", Description: "Sets the session cookie. API clients should use an API token instead."},
		func(ctx context.Context, in loginIn) (*core.User, error) {
			u, token, err := a.Login(ctx, in.Email, in.Password)
			if err != nil {
				a.Audit(ctx, "auth.password_failed", "user", "", nil)
				return nil, err
			}
			if h := op.HTTPFrom(ctx); h != nil {
				s.setSession(h.W, h.R, token)
			}
			return u, nil
		})

	op.Register(r, op.Meta{ID: "auth.logout", Method: "POST", Path: "/auth/logout", Tag: "auth", Role: op.Public, NoMCP: true, NoAudit: true,
		Summary: "Sign out"},
		func(ctx context.Context, _ op.Empty) (op.Empty, error) {
			if h := op.HTTPFrom(ctx); h != nil {
				if c, err := h.R.Cookie(sessionCookie); err == nil {
					_ = a.Store.DeleteSession(ctx, app.HashSecret(c.Value))
				}
				s.setSession(h.W, h.R, "")
			}
			return op.Empty{}, nil
		})

	op.Register(r, op.Meta{ID: "auth.me", Method: "GET", Path: "/auth/me", Tag: "auth", Role: op.Viewer,
		Summary: "Who the current credentials belong to"},
		func(ctx context.Context, _ op.Empty) (me, error) {
			x := op.ActorFrom(ctx)
			return me{Type: x.Type, ID: x.ID, Name: x.Name, Role: string(x.Role)}, nil
		})

	getSettings := func(ctx context.Context) settingsOut {
		return settingsOut{OrgName: a.OrgName(ctx), PublicURL: a.PublicURL(ctx), PublicURLLocked: a.Config.PublicURL != ""}
	}
	op.Register(r, op.Meta{ID: "settings.get", Method: "GET", Path: "/settings", Tag: "settings", Role: op.Viewer,
		Summary: "Get instance settings"},
		func(ctx context.Context, _ op.Empty) (settingsOut, error) { return getSettings(ctx), nil })

	type settingsIn struct {
		OrgName   *string `json:"org_name,omitempty"`
		PublicURL *string `json:"public_url,omitempty" jsonschema:"address devices use to reach this server, e.g. https://forest.example.test"`
	}
	op.Register(r, op.Meta{ID: "settings.update", Method: "PATCH", Path: "/settings", Tag: "settings", Role: op.Admin,
		Summary: "Change instance settings", Description: "Only the fields you send are changed."},
		func(ctx context.Context, in settingsIn) (settingsOut, error) {
			if in.OrgName != nil {
				name := strings.TrimSpace(*in.OrgName)
				if name == "" || len(name) > 100 {
					return settingsOut{}, op.Invalid("org_name", "enter a name of up to 100 characters")
				}
				if err := a.SetSetting(ctx, app.SettingOrgName, name, false); err != nil {
					return settingsOut{}, err
				}
			}
			if in.PublicURL != nil {
				if a.Config.PublicURL != "" {
					return settingsOut{}, op.Conflict("the address is set by FOREST_PUBLIC_URL; change it in your deployment")
				}
				u, err := url.Parse(strings.TrimRight(strings.TrimSpace(*in.PublicURL), "/"))
				if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
					return settingsOut{}, op.Invalid("public_url", "enter an address like https://forest.example.test")
				}
				host := u.Hostname()
				if u.Scheme == "http" && host != "localhost" && host != "127.0.0.1" && !a.Config.Dev {
					return settingsOut{}, op.Invalid("public_url", "use https; plain http is only accepted for localhost")
				}
				if err := a.SetSetting(ctx, app.SettingPublicURL, u.Scheme+"://"+u.Host, false); err != nil {
					return settingsOut{}, err
				}
			}
			return getSettings(ctx), nil
		})
}

func registerPassword(s *Server) {
	a, r := s.App, s.Registry
	type passwordIn struct {
		Current string `json:"current"`
		New     string `json:"new" jsonschema:"at least 10 characters"`
	}
	op.Register(r, op.Meta{ID: "auth.change_password", Method: "POST", Path: "/auth/password", Tag: "auth", Role: op.Viewer, NoMCP: true,
		Summary: "Change your own password", Description: "Signs you out everywhere else."},
		func(ctx context.Context, in passwordIn) (op.Empty, error) {
			actor := op.ActorFrom(ctx)
			if actor.Type != "user" {
				return op.Empty{}, op.BadRequest("only signed-in people have a password")
			}
			// Every existing session ends, including a thief's; the caller gets a new one.
			token, err := a.ChangePassword(ctx, actor.ID, in.Current, in.New)
			if err != nil {
				return op.Empty{}, err
			}
			if h := op.HTTPFrom(ctx); h != nil {
				s.setSession(h.W, h.R, token)
			}
			return op.Empty{}, nil
		})
}

// ---- devices and commands ----

// commandRole is the role needed to send a command type directly. Commands
// that run arbitrary code or native payloads, erase a device or release it
// from management are for administrators; operators run saved scripts
// (scripts.run), whose content an administrator approved.
func commandRole(cmdType string) op.Role {
	switch cmdType {
	case core.CmdWipe, core.CmdUnenroll, core.CmdRunScript, core.CmdRaw, core.CmdInstallApp:
		return op.Admin
	}
	return op.Operator
}

func checkCommandRole(ctx context.Context, cmdType string) error {
	if need := commandRole(cmdType); !op.ActorFrom(ctx).Role.Allows(need) {
		return op.Forbidden("sending %s needs the %s role", cmdType, need)
	}
	return nil
}

// readCommand returns a copy of a command that is safe to show the caller.
//
//   - Values of secret-looking payload fields (a new passcode) are never
//     returned to anyone; they exist for the device.
//   - A payload is shown only to people who could have sent that command
//     type: scripts and native payloads often embed credentials.
//   - Output of scripts and native commands, including the error text of a
//     failed one, is shown to operators and up.
//   - Secret-looking fields in a result (the PIN a locked Mac asks for) are
//     shown only to people who could have sent that command type.
func readCommand(ctx context.Context, c *core.Command) *core.Command {
	if c == nil {
		return nil
	}
	out := *c
	role := op.ActorFrom(ctx).Role
	if len(out.Payload) > 0 {
		if !role.Allows(commandRole(out.Type)) {
			out.Payload, out.PayloadHidden = nil, true
		} else {
			out.Payload = hideSecretFields(out.Payload)
		}
	}
	// A result can carry a secret the device needs later, such as the PIN
	// that unlocks a Mac after a lock or erase. It is for the people who
	// could have sent the command, not for everyone who can read history.
	if len(out.Result) > 0 && !role.Allows(commandRole(out.Type)) {
		out.Result = hideSecretFields(out.Result)
	}
	// What a script or native command printed, on success or failure, can hold
	// anything; the error text is part of that output.
	if !role.Allows(op.Operator) && (out.Type == core.CmdRunScript || out.Type == core.CmdRaw) && (len(out.Result) > 0 || out.Error != "") {
		out.Result, out.Error, out.ResultHidden = nil, "", true
	}
	return &out
}

func readCommands(ctx context.Context, list []*core.Command) []*core.Command {
	out := make([]*core.Command, len(list))
	for i, c := range list {
		out[i] = readCommand(ctx, c)
	}
	return out
}

// hideSecretFields replaces the values of secret-looking top-level fields.
func hideSecretFields(raw json.RawMessage) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	changed := false
	for k, v := range m {
		if s, ok := v.(string); ok && s != "" && secretField(k) {
			m[k], changed = "(hidden)", true
		}
	}
	if !changed {
		return raw
	}
	out, _ := json.Marshal(m)
	return out
}

// secretField reports whether a payload or result field name holds a secret.
func secretField(name string) bool {
	n := strings.ToLower(name)
	for _, part := range []string{"passcode", "password", "secret"} {
		if strings.Contains(n, part) {
			return true
		}
	}
	return n == "pin" || n == "token" || strings.HasSuffix(n, "_pin") || strings.HasSuffix(n, "_token")
}

type deviceOut struct {
	*core.Device
	Online            bool     `json:"online" jsonschema:"seen in the last 15 minutes"`
	SupportedCommands []string `json:"supported_commands" jsonschema:"command types this device accepts"`
	// SameHardware is filled by devices.get only.
	SameHardware []string `json:"same_hardware,omitempty" jsonschema:"ids of other devices reporting the same serial or hardware UUID: probably this machine enrolled through another channel, which an administrator can combine with devices.merge"`
}

func registerDevices(a *app.App, r *op.Registry) {
	wrap := func(d *core.Device) deviceOut {
		cmds := a.SupportedCommands(d)
		if cmds == nil {
			cmds = []string{}
		}
		return deviceOut{Device: d, Online: d.Online(), SupportedCommands: cmds}
	}

	type listIn struct {
		op.Paging
		Search    string `json:"search,omitempty" query:"search" jsonschema:"matches name, serial, model, the assigned person's name and email, and the older owner label"`
		PersonID  string `json:"person_id,omitempty" query:"person_id" jsonschema:"devices assigned to this person; none for devices assigned to nobody"`
		TeamID    string `json:"team_id,omitempty" query:"team_id" jsonschema:"devices on this team, directly or through their person"`
		Platform  string `json:"platform,omitempty" query:"platform" jsonschema:"macos, ios, ipados, tvos, android, windows or linux"`
		Status    string `json:"status,omitempty" query:"status" jsonschema:"pending, enrolled or unenrolled"`
		GroupID   string `json:"group_id,omitempty" query:"group_id"`
		Channel   string `json:"channel,omitempty" query:"channel"`
		Compliant *bool  `json:"compliant,omitempty" query:"compliant"`
		Sort      string `json:"sort,omitempty" query:"sort" jsonschema:"name, platform, os_version, model, status, user, last_seen, enrolled or created; prefix with - for descending. Default is newest first"`
	}
	op.Register(r, op.Meta{ID: "devices.list", Method: "GET", Path: "/devices", Tag: "devices", Role: op.Viewer,
		Summary: "List devices", Description: "Newest first unless sort is given. Combine filters to narrow the list."},
		func(ctx context.Context, in listIn) (op.Page[deviceOut], error) {
			limit, offset := in.Norm()
			if in.Sort != "" && !slices.Contains(store.DeviceSortKeys, strings.TrimPrefix(in.Sort, "-")) {
				return op.Page[deviceOut]{}, op.Invalid("sort", "must be one of %s, optionally prefixed with -", strings.Join(store.DeviceSortKeys, ", "))
			}
			devs, total, err := a.Store.Devices(ctx, store.DeviceFilter{Search: in.Search, Platform: core.Platform(in.Platform),
				Status: in.Status, GroupID: in.GroupID, PersonID: in.PersonID, TeamID: in.TeamID, Channel: in.Channel, Compliant: in.Compliant, Sort: in.Sort, Limit: limit, Offset: offset})
			if err != nil {
				return op.Page[deviceOut]{}, err
			}
			out := make([]deviceOut, len(devs))
			for i, d := range devs {
				out[i] = wrap(d)
			}
			return op.Page[deviceOut]{Items: out, Total: total}, nil
		})

	op.Register(r, op.Meta{ID: "devices.summary", Method: "GET", Path: "/devices/summary", Tag: "devices", Role: op.Viewer,
		Summary: "Device totals for the dashboard"},
		func(ctx context.Context, _ op.Empty) (*store.DeviceCounts, error) { return a.Store.DeviceCounts(ctx) })

	op.Register(r, op.Meta{ID: "devices.get", Method: "GET", Path: "/devices/{id}", Tag: "devices", Role: op.Viewer,
		Summary: "Get one device with its inventory"},
		func(ctx context.Context, in idIn) (deviceOut, error) {
			d, err := a.Store.Device(ctx, in.ID)
			if err != nil {
				return deviceOut{}, err
			}
			out := wrap(d)
			out.SameHardware, err = a.Store.SameHardware(ctx, d)
			return out, err
		})

	type mergeIn struct {
		ID     string `json:"id" path:"id" jsonschema:"the device to keep"`
		Source string `json:"source_id" jsonschema:"the device to fold into it; its record is removed"`
	}
	op.Register(r, op.Meta{ID: "devices.merge", Method: "POST", Path: "/devices/{id}/merge", Tag: "devices", Role: op.Admin, Destructive: true,
		Summary:     "Combine two records of the same machine",
		Description: "When one machine is enrolled through two channels (for example Apple MDM and the Forest agent) it first appears as two devices, because Forest does not trust a device's own word for its serial number. After checking they really are the same machine, merge them: the source's channels, software and command history move to the kept device and the source record is removed. devices.get lists likely matches in same_hardware. Two connected Android records are refused: an Android device is managed one way at a time, so they cannot both be live connections of one device."},
		func(ctx context.Context, in mergeIn) (deviceOut, error) {
			d, err := a.MergeDevices(ctx, in.Source, in.ID)
			if err != nil {
				return deviceOut{}, err
			}
			return wrap(d), nil
		})

	type updateIn struct {
		ID           string  `json:"id" path:"id"`
		Name         *string `json:"name,omitempty"`
		PersonID     *string `json:"person_id,omitempty" jsonschema:"assign the device to this person; an empty string assigns it to nobody"`
		TeamID       *string `json:"team_id,omitempty" jsonschema:"put the device on this team directly, for shared devices nobody owns; an empty string takes it off"`
		AssignedUser *string `json:"assigned_user,omitempty" jsonschema:"older free-text owner label; prefer person_id"`
		Notes        *string `json:"notes,omitempty"`
	}
	op.Register(r, op.Meta{ID: "devices.update", Method: "PATCH", Path: "/devices/{id}", Tag: "devices", Role: op.Operator,
		Summary:     "Rename a device, assign it to a person or a team, or change its notes",
		Description: "A device can have a person (person_id), a team of its own (team_id, for shared devices nobody owns), or both. It belongs to its own team and to its person's teams, which dynamic groups can match on. Assigning either clears the older free-text owner label."},
		func(ctx context.Context, in updateIn) (deviceOut, error) {
			d, err := a.Store.Device(ctx, in.ID)
			if err != nil {
				return deviceOut{}, err
			}
			if in.Name != nil {
				if strings.TrimSpace(*in.Name) == "" {
					return deviceOut{}, op.Invalid("name", "cannot be empty")
				}
				d.Name = strings.TrimSpace(*in.Name)
			}
			if in.AssignedUser != nil {
				d.AssignedUser = strings.TrimSpace(*in.AssignedUser)
			}
			if in.PersonID != nil {
				if err := a.AssignDevice(ctx, d, strings.TrimSpace(*in.PersonID)); err != nil {
					return deviceOut{}, err
				}
			}
			if in.TeamID != nil {
				if err := a.AssignDeviceTeam(ctx, d, strings.TrimSpace(*in.TeamID)); err != nil {
					return deviceOut{}, err
				}
			}
			if in.Notes != nil {
				d.Notes = *in.Notes
			}
			if err := a.Store.SaveDevice(ctx, a.Store, d); err != nil {
				return deviceOut{}, err
			}
			if err := a.DeviceChanged(ctx, d.ID); err != nil {
				return deviceOut{}, err
			}
			if d, err = a.Store.Device(ctx, d.ID); err != nil { // with the person and teams attached
				return deviceOut{}, err
			}
			return wrap(d), nil
		})

	op.Register(r, op.Meta{ID: "devices.delete", Method: "DELETE", Path: "/devices/{id}", Tag: "devices", Role: op.Admin, Destructive: true,
		Summary:     "Delete a device record",
		Description: "Removes the record and its history from Forest. This does not remove management from the device itself: send the unenroll command first if the device should be released."},
		func(ctx context.Context, in idIn) (op.Empty, error) {
			return op.Empty{}, a.Store.DeleteDevice(ctx, in.ID)
		})

	op.Register(r, op.Meta{ID: "devices.software", Method: "GET", Path: "/devices/{id}/software", Tag: "devices", Role: op.Viewer,
		Summary: "List software installed on a device"},
		func(ctx context.Context, in idIn) (op.Page[core.Software], error) {
			if _, err := a.Store.Device(ctx, in.ID); err != nil {
				return op.Page[core.Software]{}, err
			}
			list, err := a.Store.DeviceSoftware(ctx, in.ID)
			return op.Page[core.Software]{Items: list, Total: len(list)}, err
		})

	type complianceOut struct {
		Compliant *bool                 `json:"compliant" jsonschema:"null when nothing is assigned or results are still pending"`
		Issues    []app.ComplianceIssue `json:"issues"`
		Policies  []core.PolicyStatus   `json:"policies" jsonschema:"status of each assigned policy per channel"`
	}
	op.Register(r, op.Meta{ID: "devices.compliance", Method: "GET", Path: "/devices/{id}/compliance", Tag: "devices", Role: op.Viewer,
		Summary: "Why a device is or is not compliant"},
		func(ctx context.Context, in idIn) (complianceOut, error) {
			d, err := a.Store.Device(ctx, in.ID)
			if err != nil {
				return complianceOut{}, err
			}
			c, issues, err := a.Compliance(ctx, d)
			if err != nil {
				return complianceOut{}, err
			}
			st, err := a.Store.PolicyStatuses(ctx, d.ID, "")
			return complianceOut{Compliant: c, Issues: issues, Policies: st}, err
		})

	type commandIn struct {
		ID      string          `json:"id" path:"id"`
		Type    string          `json:"type" jsonschema:"lock, restart, shutdown, wipe, refresh, run_script, message, unenroll, clear_passcode, lost_mode_on, lost_mode_off, locate, install_app or raw; see the device's supported_commands"`
		Payload json.RawMessage `json:"payload,omitempty" jsonschema:"type-specific options, e.g. {\"script\": \"uptime\"} for run_script or {\"text\": \"...\"} for message"`
		Channel string          `json:"channel,omitempty" jsonschema:"force a channel; leave empty to let Forest choose"`
	}
	op.Register(r, op.Meta{ID: "devices.command", Method: "POST", Path: "/devices/{id}/commands", Tag: "devices", Role: op.Operator, Destructive: true,
		Summary:     "Send a command to a device",
		Description: "Queues the command and wakes the device where the platform allows. Returns immediately; read the command later to see the result. wipe erases the device and cannot be undone. Operators may send lock, restart, shutdown, refresh, message, clear_passcode, lost mode and locate; wipe, unenroll, run_script, install_app and raw need the admin role (operators run saved scripts with scripts.run)."},
		func(ctx context.Context, in commandIn) (*core.Command, error) {
			if err := checkCommandRole(ctx, in.Type); err != nil {
				return nil, err
			}
			c, err := a.QueueCommand(ctx, in.ID, in.Type, in.Payload, in.Channel)
			return readCommand(ctx, c), err
		})

	type bulkIn struct {
		DeviceIDs []string        `json:"device_ids,omitempty"`
		GroupID   string          `json:"group_id,omitempty" jsonschema:"send to every device in this group instead of listing ids"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload,omitempty"`
	}
	type bulkOut struct {
		Queued  []*core.Command   `json:"queued"`
		Skipped map[string]string `json:"skipped" jsonschema:"device id to the reason it was skipped"`
	}
	op.Register(r, op.Meta{ID: "commands.bulk", Method: "POST", Path: "/commands", Tag: "commands", Role: op.Operator, Destructive: true,
		Summary:     "Send a command to many devices",
		Description: "Give device_ids or a group_id. Devices that cannot run the command are skipped and reported. wipe and unenroll are not allowed in bulk."},
		func(ctx context.Context, in bulkIn) (bulkOut, error) {
			out := bulkOut{Queued: []*core.Command{}, Skipped: map[string]string{}}
			if in.Type == core.CmdWipe || in.Type == core.CmdUnenroll {
				return out, op.BadRequest("%s cannot be sent in bulk; send it to one device at a time", in.Type)
			}
			if err := checkCommandRole(ctx, in.Type); err != nil {
				return out, err
			}
			ids := in.DeviceIDs
			if in.GroupID != "" {
				var err error
				if ids, err = a.Store.GroupDeviceIDs(ctx, in.GroupID); err != nil {
					return out, err
				}
			}
			if len(ids) == 0 {
				return out, op.BadRequest("no devices given")
			}
			for _, id := range ids {
				c, err := a.QueueCommand(ctx, id, in.Type, in.Payload, "")
				if err != nil {
					out.Skipped[id] = err.Error()
					continue
				}
				out.Queued = append(out.Queued, readCommand(ctx, c))
			}
			return out, nil
		})

	type cmdListIn struct {
		op.Paging
		DeviceID string `json:"device_id,omitempty" query:"device_id"`
		Status   string `json:"status,omitempty" query:"status"`
		Type     string `json:"type,omitempty" query:"type"`
	}
	op.Register(r, op.Meta{ID: "commands.list", Method: "GET", Path: "/commands", Tag: "commands", Role: op.Viewer,
		Summary: "List commands, newest first"},
		func(ctx context.Context, in cmdListIn) (op.Page[*core.Command], error) {
			limit, offset := in.Norm()
			list, total, err := a.Store.Commands(ctx, store.CommandFilter{DeviceID: in.DeviceID, Status: in.Status, Type: in.Type, Limit: limit, Offset: offset})
			return op.Page[*core.Command]{Items: readCommands(ctx, list), Total: total}, err
		})

	op.Register(r, op.Meta{ID: "commands.get", Method: "GET", Path: "/commands/{id}", Tag: "commands", Role: op.Viewer,
		Summary: "Get a command and its result"},
		func(ctx context.Context, in idIn) (*core.Command, error) {
			c, err := a.Store.Command(ctx, in.ID)
			return readCommand(ctx, c), err
		})

	op.Register(r, op.Meta{ID: "commands.cancel", Method: "POST", Path: "/commands/{id}/cancel", Tag: "commands", Role: op.Operator,
		Summary:     "Cancel a command that has no outcome yet",
		Description: "A queued command is withdrawn and never reaches the device. A command the device has already taken (status sent) is marked canceled too: Forest stops waiting for it and will not send it again, but the device may already have carried it out, and the command says so. A command that succeeded, failed or expired cannot be canceled."},
		func(ctx context.Context, in idIn) (*core.Command, error) {
			if err := a.CancelCommand(ctx, in.ID); err != nil {
				return nil, err
			}
			c, err := a.Store.Command(ctx, in.ID)
			return readCommand(ctx, c), err
		})

	type swIn struct {
		op.Paging
		Search string `json:"search,omitempty" query:"search"`
	}
	op.Register(r, op.Meta{ID: "software.list", Method: "GET", Path: "/software", Tag: "software", Role: op.Viewer,
		Summary: "List software across all devices with install counts"},
		func(ctx context.Context, in swIn) (op.Page[store.SoftwareTitle], error) {
			limit, offset := in.Norm()
			list, total, err := a.Store.SoftwareTitles(ctx, in.Search, limit, offset)
			return op.Page[store.SoftwareTitle]{Items: list, Total: total}, err
		})
}

// ---- groups ----

func registerGroups(a *app.App, r *op.Registry) {
	op.Register(r, op.Meta{ID: "groups.list", Method: "GET", Path: "/groups", Tag: "groups", Role: op.Viewer,
		Summary: "List device groups"},
		func(ctx context.Context, _ op.Empty) (op.Page[*core.Group], error) {
			g, err := a.Store.Groups(ctx)
			return op.Page[*core.Group]{Items: g, Total: len(g)}, err
		})

	op.Register(r, op.Meta{ID: "groups.get", Method: "GET", Path: "/groups/{id}", Tag: "groups", Role: op.Viewer,
		Summary: "Get a device group"},
		func(ctx context.Context, in idIn) (*core.Group, error) { return a.Store.Group(ctx, in.ID) })

	type groupIn struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Rule        *core.GroupRule `json:"rule,omitempty" jsonschema:"set a rule to make the group dynamic: membership then follows the rule"`
	}
	check := func(ctx context.Context, name, selfID string) error {
		if strings.TrimSpace(name) == "" {
			return op.Invalid("name", "give the group a name")
		}
		groups, err := a.Store.Groups(ctx)
		if err != nil {
			return err
		}
		for _, g := range groups {
			if g.ID != selfID && strings.EqualFold(g.Name, strings.TrimSpace(name)) {
				return op.Conflict("a group named %q already exists", g.Name)
			}
		}
		return nil
	}
	op.Register(r, op.Meta{ID: "groups.create", Method: "POST", Path: "/groups", Tag: "groups", Role: op.Admin,
		Summary: "Create a device group", Description: "Without a rule the group is static and you choose its members. With a rule it is dynamic."},
		func(ctx context.Context, in groupIn) (*core.Group, error) {
			if err := check(ctx, in.Name, ""); err != nil {
				return nil, err
			}
			if err := a.CheckRule(ctx, in.Rule); err != nil {
				return nil, err
			}
			g := &core.Group{ID: app.NewID(), Name: strings.TrimSpace(in.Name), Description: in.Description, Dynamic: in.Rule != nil, Rule: in.Rule, CreatedAt: core.Now()}
			if err := a.Store.InsertGroup(ctx, g); err != nil {
				return nil, err
			}
			if err := a.RefreshGroup(ctx, g); err != nil {
				return nil, err
			}
			return a.Store.Group(ctx, g.ID)
		})

	type groupUpdateIn struct {
		ID          string          `json:"id" path:"id"`
		Name        *string         `json:"name,omitempty"`
		Description *string         `json:"description,omitempty"`
		Rule        *core.GroupRule `json:"rule,omitempty"`
	}
	op.Register(r, op.Meta{ID: "groups.update", Method: "PATCH", Path: "/groups/{id}", Tag: "groups", Role: op.Admin,
		Summary: "Change a device group"},
		func(ctx context.Context, in groupUpdateIn) (*core.Group, error) {
			g, err := a.Store.Group(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if g.Builtin {
				return nil, op.Conflict("the built-in group cannot be changed")
			}
			if in.Name != nil {
				if err := check(ctx, *in.Name, g.ID); err != nil {
					return nil, err
				}
				g.Name = strings.TrimSpace(*in.Name)
			}
			if in.Description != nil {
				g.Description = *in.Description
			}
			if in.Rule != nil {
				if !g.Dynamic {
					return nil, op.Conflict("a static group cannot be turned into a dynamic one; create a new group")
				}
				if err := a.CheckRule(ctx, in.Rule); err != nil {
					return nil, err
				}
				g.Rule = in.Rule
			}
			if err := a.Store.UpdateGroup(ctx, g); err != nil {
				return nil, err
			}
			if err := a.RefreshGroup(ctx, g); err != nil {
				return nil, err
			}
			return a.Store.Group(ctx, g.ID)
		})

	op.Register(r, op.Meta{ID: "groups.delete", Method: "DELETE", Path: "/groups/{id}", Tag: "groups", Role: op.Admin, Destructive: true,
		Summary: "Delete a device group", Description: "Devices stay; policies assigned only through this group stop applying to them."},
		func(ctx context.Context, in idIn) (op.Empty, error) {
			g, err := a.Store.Group(ctx, in.ID)
			if err != nil {
				return op.Empty{}, err
			}
			if g.Builtin {
				return op.Empty{}, op.Conflict("the built-in group cannot be deleted")
			}
			if err := a.Store.DeleteGroup(ctx, in.ID); err != nil {
				return op.Empty{}, err
			}
			return op.Empty{}, a.PoliciesChanged(ctx)
		})

	type membersIn struct {
		ID        string   `json:"id" path:"id"`
		DeviceIDs []string `json:"device_ids"`
	}
	members := func(add bool) func(ctx context.Context, in membersIn) (*core.Group, error) {
		return func(ctx context.Context, in membersIn) (*core.Group, error) {
			g, err := a.Store.Group(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if g.Builtin || g.Dynamic {
				return nil, op.Conflict("membership of this group is automatic")
			}
			if add {
				for _, id := range in.DeviceIDs {
					if _, err := a.Store.Device(ctx, id); err != nil {
						return nil, op.Invalid("device_ids", "no device with id %s", id)
					}
				}
				err = a.Store.AddGroupMembers(ctx, g.ID, in.DeviceIDs)
			} else {
				err = a.Store.RemoveGroupMembers(ctx, g.ID, in.DeviceIDs)
			}
			if err != nil {
				return nil, err
			}
			if err := a.PoliciesChanged(ctx); err != nil {
				return nil, err
			}
			return a.Store.Group(ctx, g.ID)
		}
	}
	op.Register(r, op.Meta{ID: "groups.add_devices", Method: "POST", Path: "/groups/{id}/devices", Tag: "groups", Role: op.Operator,
		Summary: "Add devices to a static group"}, members(true))
	op.Register(r, op.Meta{ID: "groups.remove_devices", Method: "POST", Path: "/groups/{id}/devices/remove", Tag: "groups", Role: op.Operator,
		Summary: "Remove devices from a static group"}, members(false))
}

// ---- policies ----

func registerPolicies(a *app.App, r *op.Registry) {
	// Policies leave the API through read(): secrets inside specs are withheld.
	read := func(ctx context.Context, p *core.Policy, err error) (*core.Policy, error) {
		if err != nil {
			return nil, err
		}
		p.Spec = p.Spec.ForReading(op.ActorFrom(ctx).Role.Allows(op.Admin))
		return p, nil
	}
	op.Register(r, op.Meta{ID: "policies.list", Method: "GET", Path: "/policies", Tag: "policies", Role: op.Viewer,
		Summary: "List policies"},
		func(ctx context.Context, _ op.Empty) (op.Page[*core.Policy], error) {
			ps, err := a.Store.Policies(ctx)
			for _, p := range ps {
				_, _ = read(ctx, p, nil)
			}
			return op.Page[*core.Policy]{Items: ps, Total: len(ps)}, err
		})

	op.Register(r, op.Meta{ID: "policies.get", Method: "GET", Path: "/policies/{id}", Tag: "policies", Role: op.Viewer,
		Summary: "Get a policy"},
		func(ctx context.Context, in idIn) (*core.Policy, error) {
			p, err := a.Store.Policy(ctx, in.ID)
			return read(ctx, p, err)
		})

	validate := func(ctx context.Context, name, selfID string, groupIDs []string, spec *core.PolicySpec) error {
		if strings.TrimSpace(name) == "" {
			return op.Invalid("name", "give the policy a name")
		}
		all, err := a.Store.Policies(ctx)
		if err != nil {
			return err
		}
		for _, p := range all {
			if p.ID != selfID && strings.EqualFold(p.Name, strings.TrimSpace(name)) {
				return op.Conflict("a policy named %q already exists", p.Name)
			}
		}
		for _, gid := range groupIDs {
			if _, err := a.Store.Group(ctx, gid); err != nil {
				return op.Invalid("group_ids", "no group with id %s", gid)
			}
		}
		for i, w := range spec.WiFi {
			if w.SSID == "" {
				return op.Invalid("spec.wifi", "network %d needs an ssid", i+1)
			}
			switch w.Security {
			case "none", "wpa2", "wpa3", "wpa2_enterprise":
			default:
				return op.Invalid("spec.wifi", "network %q: security must be none, wpa2, wpa3 or wpa2_enterprise", w.SSID)
			}
		}
		if p := spec.Passcode; p != nil && (p.MinLength < 0 || p.MinLength > 64) {
			return op.Invalid("spec.passcode.min_length", "must be between 0 and 64")
		}
		if k := spec.Kiosk; k != nil && k.Enabled && len(k.Apps) == 0 {
			return op.Invalid("spec.kiosk.apps", "kiosk mode needs at least one app")
		}
		return a.ResolveAppRefs(ctx, spec)
	}

	type policyIn struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Enabled     *bool           `json:"enabled,omitempty" jsonschema:"default true"`
		Priority    int             `json:"priority,omitempty"`
		Spec        core.PolicySpec `json:"spec"`
		GroupIDs    []string        `json:"group_ids,omitempty" jsonschema:"groups to assign to; use [\"all\"] for every device"`
	}
	op.Register(r, op.Meta{ID: "policies.create", Method: "POST", Path: "/policies", Tag: "policies", Role: op.Admin,
		Summary:     "Create a policy",
		Description: "A policy is written once in platform-neutral terms and enforced on each platform by whichever channel manages the device. Settings a platform cannot enforce are reported as unsupported for that device rather than failing; policies.capabilities shows the support matrix."},
		func(ctx context.Context, in policyIn) (*core.Policy, error) {
			if err := validate(ctx, in.Name, "", in.GroupIDs, &in.Spec); err != nil {
				return nil, err
			}
			in.Spec.KeepSecrets(nil)
			now := core.Now()
			p := &core.Policy{ID: app.NewID(), Name: strings.TrimSpace(in.Name), Description: in.Description, Enabled: in.Enabled == nil || *in.Enabled,
				Priority: in.Priority, Version: 1, Spec: in.Spec, GroupIDs: in.GroupIDs, CreatedAt: now, UpdatedAt: now}
			if err := a.Store.SavePolicy(ctx, p); err != nil {
				return nil, err
			}
			if err := a.PoliciesChanged(ctx); err != nil {
				return nil, err
			}
			return read(ctx, p, nil)
		})

	type policyUpdateIn struct {
		ID          string           `json:"id" path:"id"`
		Name        *string          `json:"name,omitempty"`
		Description *string          `json:"description,omitempty"`
		Enabled     *bool            `json:"enabled,omitempty"`
		Priority    *int             `json:"priority,omitempty"`
		Spec        *core.PolicySpec `json:"spec,omitempty" jsonschema:"replaces the whole spec"`
		GroupIDs    *[]string        `json:"group_ids,omitempty" jsonschema:"replaces all assignments"`
	}
	op.Register(r, op.Meta{ID: "policies.update", Method: "PATCH", Path: "/policies/{id}", Tag: "policies", Role: op.Admin,
		Summary: "Change a policy", Description: "Only the fields you send are changed. Changing spec bumps the version and re-applies the policy to its devices. Wi-Fi passwords are never returned when reading a policy; send a network without a password to keep the stored one."},
		func(ctx context.Context, in policyUpdateIn) (*core.Policy, error) {
			p, err := a.Store.Policy(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if in.Name != nil {
				p.Name = strings.TrimSpace(*in.Name)
			}
			if in.Description != nil {
				p.Description = *in.Description
			}
			if in.Enabled != nil {
				p.Enabled = *in.Enabled
			}
			if in.Priority != nil {
				p.Priority = *in.Priority
			}
			if in.GroupIDs != nil {
				p.GroupIDs = *in.GroupIDs
			}
			if in.Spec != nil {
				in.Spec.KeepSecrets(&p.Spec)
				old, _ := json.Marshal(p.Spec)
				neu, _ := json.Marshal(in.Spec)
				if string(old) != string(neu) {
					p.Spec = *in.Spec
					p.Version++
				}
			}
			if err := validate(ctx, p.Name, p.ID, p.GroupIDs, &p.Spec); err != nil {
				return nil, err
			}
			p.UpdatedAt = core.Now()
			if err := a.Store.SavePolicy(ctx, p); err != nil {
				return nil, err
			}
			if err := a.PoliciesChanged(ctx); err != nil {
				return nil, err
			}
			return read(ctx, p, nil)
		})

	op.Register(r, op.Meta{ID: "policies.delete", Method: "DELETE", Path: "/policies/{id}", Tag: "policies", Role: op.Admin, Destructive: true,
		Summary: "Delete a policy", Description: "The settings it enforced are removed from devices where the platform allows."},
		func(ctx context.Context, in idIn) (op.Empty, error) {
			if _, err := a.Store.Policy(ctx, in.ID); err != nil {
				return op.Empty{}, err
			}
			// Unassign first so channels see the removal, then drop the row.
			if _, err := a.Store.Exec(ctx, `DELETE FROM policy_groups WHERE policy_id = ?`, in.ID); err != nil {
				return op.Empty{}, err
			}
			if err := a.PoliciesChanged(ctx); err != nil {
				return op.Empty{}, err
			}
			return op.Empty{}, a.Store.DeletePolicy(ctx, in.ID)
		})

	op.Register(r, op.Meta{ID: "policies.status", Method: "GET", Path: "/policies/{id}/status", Tag: "policies", Role: op.Viewer,
		Summary: "Per-device status of a policy"},
		func(ctx context.Context, in idIn) (op.Page[core.PolicyStatus], error) {
			if _, err := a.Store.Policy(ctx, in.ID); err != nil {
				return op.Page[core.PolicyStatus]{}, err
			}
			st, err := a.Store.PolicyStatuses(ctx, "", in.ID)
			return op.Page[core.PolicyStatus]{Items: st, Total: len(st)}, err
		})

	type capsOut struct {
		Settings []string          `json:"settings" jsonschema:"every policy setting key"`
		Commands []string          `json:"commands" jsonschema:"every command type"`
		Channels []app.ChannelInfo `json:"channels" jsonschema:"what each channel supports per platform"`
	}
	op.Register(r, op.Meta{ID: "policies.capabilities", Method: "GET", Path: "/capabilities", Tag: "policies", Role: op.Viewer,
		Summary: "Which settings and commands each platform supports", Description: "The support matrix: for every channel and platform, the policy settings it can enforce and the commands it can run."},
		func(ctx context.Context, _ op.Empty) (capsOut, error) {
			out := capsOut{Settings: core.PolicySettings, Commands: core.CommandTypes, Channels: []app.ChannelInfo{}}
			for _, c := range a.Channels() {
				out.Channels = append(out.Channels, c.Info())
			}
			return out, nil
		})
}

// ---- enrollment ----

type channelOut struct {
	app.ChannelInfo
	Ready bool `json:"ready" jsonschema:"setup is complete enough to enroll devices"`
}

func registerEnrollment(a *app.App, r *op.Registry) {
	op.Register(r, op.Meta{ID: "channels.list", Method: "GET", Path: "/channels", Tag: "channels", Role: op.Viewer,
		Summary: "List management channels and whether they are ready"},
		func(ctx context.Context, _ op.Empty) (op.Page[channelOut], error) {
			out := []channelOut{}
			for _, c := range a.Channels() {
				out = append(out, channelOut{ChannelInfo: c.Info(), Ready: c.Ready(ctx)})
			}
			return op.Page[channelOut]{Items: out, Total: len(out)}, nil
		})

	type tokenOut struct {
		*core.EnrollmentToken
		URL string `json:"url" jsonschema:"the enrollment link to open on a device; empty until the server address is set"`
	}
	wrap := func(ctx context.Context, t *core.EnrollmentToken) tokenOut {
		out := tokenOut{EnrollmentToken: t}
		if base := a.PublicURL(ctx); base != "" {
			out.URL = base + "/enroll/" + t.Secret
		}
		return out
	}
	op.Register(r, op.Meta{ID: "enrollment_tokens.list", Method: "GET", Path: "/enrollment-tokens", Tag: "enrollment", Role: op.Operator,
		Summary: "List enrollment links"},
		func(ctx context.Context, _ op.Empty) (op.Page[tokenOut], error) {
			ts, err := a.Store.EnrollmentTokens(ctx)
			admin := op.ActorFrom(ctx).Role.Allows(op.Admin)
			out := make([]tokenOut, len(ts))
			for i, t := range ts {
				out[i] = wrap(ctx, t)
				if t.DeviceID != "" && !admin {
					// A link for one device lets its holder become that device: administrators only.
					hidden := *t
					hidden.Secret = ""
					out[i] = tokenOut{EnrollmentToken: &hidden}
				}
			}
			return op.Page[tokenOut]{Items: out, Total: len(out)}, err
		})

	type tokenIn struct {
		Name          string `json:"name"`
		GroupID       string `json:"group_id,omitempty" jsonschema:"static group that devices enrolling with this link join"`
		DeviceID      string `json:"device_id,omitempty" jsonschema:"make the link for one existing device: whatever enrolls with it becomes another channel of that device (for example the agent on a Mac that is already in Apple MDM). Refused for an Android device that is connected already, because Android can be managed only one way at a time. Such a link works once and expires after expires_in_days, one day if not given"`
		MaxUses       int    `json:"max_uses,omitempty" jsonschema:"0 means unlimited"`
		ExpiresInDays int    `json:"expires_in_days,omitempty" jsonschema:"0 means never"`
	}
	op.Register(r, op.Meta{ID: "enrollment_tokens.create", Method: "POST", Path: "/enrollment-tokens", Tag: "enrollment", Role: op.Admin,
		Summary: "Create an enrollment link", Description: "One link works for every platform: opened on a device it shows that platform's steps. With device_id the link is for one existing device and adds a channel to it; use it only on that machine, because whatever enrolls with it will be treated as that device. An Android device cannot gain a second channel: Android Enterprise and the Forest agent each take the device during its first setup, so a link for an Android device that is still connected is refused with a conflict. Unenroll or wipe it first."},
		func(ctx context.Context, in tokenIn) (tokenOut, error) {
			if in.DeviceID != "" {
				d, err := a.Store.Device(ctx, in.DeviceID)
				if err != nil {
					return tokenOut{}, op.Invalid("device_id", "no such device")
				}
				if ch := app.OnlyChannel(d); ch != "" {
					return tokenOut{}, op.Conflict("%s is already connected through the %s channel, and an Android device can be managed only one way at a time: Android allows one device owner and sets it during the first setup of an erased device. To change how it is managed, unenroll or wipe it first, then enroll it again", d.Name, ch)
				}
				if strings.TrimSpace(in.Name) == "" {
					in.Name = "Connect " + d.Name
				}
				in.MaxUses = 1
				if in.ExpiresInDays <= 0 {
					in.ExpiresInDays = 1
				}
			}
			if strings.TrimSpace(in.Name) == "" {
				return tokenOut{}, op.Invalid("name", "give the link a name")
			}
			if in.GroupID != "" {
				g, err := a.Store.Group(ctx, in.GroupID)
				if err != nil {
					return tokenOut{}, op.Invalid("group_id", "no such group")
				}
				if g.Dynamic || g.Builtin {
					return tokenOut{}, op.Invalid("group_id", "choose a static group")
				}
			}
			t := &core.EnrollmentToken{ID: app.NewID(), Name: strings.TrimSpace(in.Name), Secret: app.NewSecret(16), GroupID: in.GroupID, DeviceID: in.DeviceID,
				MaxUses: in.MaxUses, CreatedBy: op.ActorFrom(ctx).Name, CreatedAt: core.Now()}
			if in.ExpiresInDays > 0 {
				t.ExpiresAt = core.Now().After(time.Duration(in.ExpiresInDays) * 24 * time.Hour)
			}
			return wrap(ctx, t), a.Store.InsertEnrollmentToken(ctx, t)
		})

	op.Register(r, op.Meta{ID: "enrollment_tokens.revoke", Method: "POST", Path: "/enrollment-tokens/{id}/revoke", Tag: "enrollment", Role: op.Admin,
		Summary: "Stop an enrollment link from working", Description: "Devices already enrolled with it stay enrolled."},
		func(ctx context.Context, in idIn) (tokenOut, error) {
			if err := a.Store.RevokeEnrollmentToken(ctx, in.ID); err != nil {
				return tokenOut{}, err
			}
			t, err := a.Store.EnrollmentToken(ctx, in.ID)
			if err != nil {
				return tokenOut{}, err
			}
			return wrap(ctx, t), nil
		})

	op.Register(r, op.Meta{ID: "enrollment_tokens.delete", Method: "DELETE", Path: "/enrollment-tokens/{id}", Tag: "enrollment", Role: op.Admin, Destructive: true,
		Summary: "Delete an enrollment link"},
		func(ctx context.Context, in idIn) (op.Empty, error) {
			return op.Empty{}, a.Store.DeleteEnrollmentToken(ctx, in.ID)
		})

	type enrollIn struct {
		Secret string `json:"secret" path:"secret" jsonschema:"the token secret from the enrollment link"`
	}
	type enrollOut struct {
		OrgName string                 `json:"org_name"`
		Valid   bool                   `json:"valid" jsonschema:"false if the link is revoked, expired or used up"`
		Methods []app.EnrollmentMethod `json:"methods" jsonschema:"ways to enroll, per platform, as guide blocks"`
	}
	op.Register(r, op.Meta{ID: "enrollment.info", Method: "GET", Path: "/enroll/{secret}", Tag: "enrollment", Role: op.Public,
		Summary:     "What a device needs to enroll with a link",
		Description: "Public: this is what the enrollment page shows. Returns every ready channel's enrollment methods for the token."},
		func(ctx context.Context, in enrollIn) (enrollOut, error) {
			out := enrollOut{OrgName: a.OrgName(ctx), Methods: []app.EnrollmentMethod{}}
			t, err := a.Store.EnrollmentTokenBySecret(ctx, in.Secret)
			if err != nil || !t.Usable() {
				return out, nil
			}
			out.Valid = true
			for _, c := range a.Channels() {
				if !c.Ready(ctx) {
					continue
				}
				ms, err := c.Enrollment(ctx, t)
				if err != nil {
					a.Log.Error("enrollment methods", "channel", c.Info().ID, "err", err)
					continue
				}
				out.Methods = append(out.Methods, ms...)
			}
			return out, nil
		})
}

// ---- scripts ----

func registerScripts(a *app.App, r *op.Registry) {
	op.Register(r, op.Meta{ID: "scripts.list", Method: "GET", Path: "/scripts", Tag: "scripts", Role: op.Operator,
		Summary: "List saved scripts"},
		func(ctx context.Context, _ op.Empty) (op.Page[*core.Script], error) {
			x, err := a.Store.Scripts(ctx)
			return op.Page[*core.Script]{Items: x, Total: len(x)}, err
		})

	op.Register(r, op.Meta{ID: "scripts.get", Method: "GET", Path: "/scripts/{id}", Tag: "scripts", Role: op.Operator,
		Summary: "Get a saved script"},
		func(ctx context.Context, in idIn) (*core.Script, error) { return a.Store.Script(ctx, in.ID) })

	type scriptIn struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Platforms   []core.Platform `json:"platforms,omitempty"`
		Interpreter string          `json:"interpreter,omitempty" jsonschema:"sh, bash, zsh, powershell or python"`
		Content     string          `json:"content"`
	}
	valid := func(name, content string) error {
		if strings.TrimSpace(name) == "" {
			return op.Invalid("name", "give the script a name")
		}
		if strings.TrimSpace(content) == "" {
			return op.Invalid("content", "the script is empty")
		}
		return nil
	}
	op.Register(r, op.Meta{ID: "scripts.create", Method: "POST", Path: "/scripts", Tag: "scripts", Role: op.Admin,
		Summary: "Save a script", Description: "Scripts run with administrator rights on agent-managed computers, so saving them needs the admin role."},
		func(ctx context.Context, in scriptIn) (*core.Script, error) {
			if err := valid(in.Name, in.Content); err != nil {
				return nil, err
			}
			now := core.Now()
			x := &core.Script{ID: app.NewID(), Name: strings.TrimSpace(in.Name), Description: in.Description, Platforms: in.Platforms,
				Interpreter: in.Interpreter, Content: in.Content, CreatedAt: now, UpdatedAt: now}
			return x, a.Store.SaveScript(ctx, x)
		})

	type scriptUpdateIn struct {
		ID string `json:"id" path:"id"`
		scriptIn
	}
	op.Register(r, op.Meta{ID: "scripts.update", Method: "PUT", Path: "/scripts/{id}", Tag: "scripts", Role: op.Admin,
		Summary: "Replace a saved script"},
		func(ctx context.Context, in scriptUpdateIn) (*core.Script, error) {
			x, err := a.Store.Script(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if err := valid(in.Name, in.Content); err != nil {
				return nil, err
			}
			x.Name, x.Description, x.Platforms, x.Interpreter, x.Content = strings.TrimSpace(in.Name), in.Description, in.Platforms, in.Interpreter, in.Content
			x.UpdatedAt = core.Now()
			return x, a.Store.SaveScript(ctx, x)
		})

	op.Register(r, op.Meta{ID: "scripts.delete", Method: "DELETE", Path: "/scripts/{id}", Tag: "scripts", Role: op.Admin, Destructive: true,
		Summary: "Delete a saved script"},
		func(ctx context.Context, in idIn) (op.Empty, error) {
			return op.Empty{}, a.Store.DeleteScript(ctx, in.ID)
		})

	type runIn struct {
		ID             string   `json:"id" path:"id"`
		DeviceIDs      []string `json:"device_ids,omitempty"`
		GroupID        string   `json:"group_id,omitempty"`
		TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
	}
	type runOut struct {
		Queued  []*core.Command   `json:"queued"`
		Skipped map[string]string `json:"skipped"`
	}
	op.Register(r, op.Meta{ID: "scripts.run", Method: "POST", Path: "/scripts/{id}/run", Tag: "scripts", Role: op.Operator, Destructive: true,
		Summary: "Run a saved script on devices", Description: "Give device_ids or a group_id. Needs the Forest agent on the device. Results arrive as command results."},
		func(ctx context.Context, in runIn) (runOut, error) {
			out := runOut{Queued: []*core.Command{}, Skipped: map[string]string{}}
			x, err := a.Store.Script(ctx, in.ID)
			if err != nil {
				return out, err
			}
			ids := in.DeviceIDs
			if in.GroupID != "" {
				if ids, err = a.Store.GroupDeviceIDs(ctx, in.GroupID); err != nil {
					return out, err
				}
			}
			if len(ids) == 0 {
				return out, op.BadRequest("no devices given")
			}
			payload := core.ScriptPayload{Script: x.Content, Interpreter: x.Interpreter, TimeoutSeconds: in.TimeoutSeconds}
			for _, id := range ids {
				c, err := a.QueueCommand(ctx, id, core.CmdRunScript, payload, "")
				if err != nil {
					out.Skipped[id] = err.Error()
					continue
				}
				out.Queued = append(out.Queued, readCommand(ctx, c))
			}
			return out, nil
		})
}

// ---- users, API tokens, audit, server info ----

func registerAdmin(a *app.App, r *op.Registry) {
	op.Register(r, op.Meta{ID: "users.list", Method: "GET", Path: "/users", Tag: "users", Role: op.Admin,
		Summary: "List console users"},
		func(ctx context.Context, _ op.Empty) (op.Page[*core.User], error) {
			u, err := a.Store.Users(ctx)
			return op.Page[*core.User]{Items: u, Total: len(u)}, err
		})

	type userIn struct {
		Email    string `json:"email"`
		Name     string `json:"name,omitempty"`
		Role     string `json:"role" jsonschema:"viewer, operator or admin"`
		Password string `json:"password" jsonschema:"at least 10 characters"`
	}
	op.Register(r, op.Meta{ID: "users.create", Method: "POST", Path: "/users", Tag: "users", Role: op.Admin,
		Summary: "Add a console user"},
		func(ctx context.Context, in userIn) (*core.User, error) {
			return a.CreateUser(ctx, in.Email, in.Name, in.Role, in.Password)
		})

	type userUpdateIn struct {
		ID       string  `json:"id" path:"id"`
		Name     *string `json:"name,omitempty"`
		Role     *string `json:"role,omitempty"`
		Disabled *bool   `json:"disabled,omitempty"`
		Password *string `json:"password,omitempty" jsonschema:"set a new password and sign the user out everywhere"`
	}
	lastAdmin := func(ctx context.Context, exceptID string) (bool, error) {
		users, err := a.Store.Users(ctx)
		if err != nil {
			return false, err
		}
		for _, u := range users {
			if u.ID != exceptID && u.Role == string(op.Admin) && !u.Disabled {
				return false, nil
			}
		}
		return true, nil
	}
	op.Register(r, op.Meta{ID: "users.update", Method: "PATCH", Path: "/users/{id}", Tag: "users", Role: op.Admin,
		Summary: "Change a console user"},
		func(ctx context.Context, in userUpdateIn) (*core.User, error) {
			u, err := a.Store.User(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if in.Name != nil {
				u.Name = strings.TrimSpace(*in.Name)
			}
			demote := (in.Role != nil && *in.Role != string(op.Admin)) || (in.Disabled != nil && *in.Disabled)
			if demote && u.Role == string(op.Admin) {
				if last, err := lastAdmin(ctx, u.ID); err != nil {
					return nil, err
				} else if last {
					return nil, op.Conflict("this is the last administrator")
				}
			}
			if in.Role != nil {
				if !op.ValidRole(*in.Role) {
					return nil, op.Invalid("role", "must be viewer, operator or admin")
				}
				u.Role = *in.Role
			}
			if in.Disabled != nil {
				u.Disabled = *in.Disabled
			}
			if in.Password != nil {
				if len(*in.Password) < 10 {
					return nil, op.Invalid("password", "use at least 10 characters")
				}
			}
			if err := a.Store.UpdateUser(ctx, u); errors.Is(err, store.ErrLastAdmin) {
				return nil, op.Conflict("this is the last administrator")
			} else if err != nil {
				return nil, err
			}
			if in.Password != nil {
				if err := a.Store.SetPassword(ctx, u.ID, app.HashPassword(*in.Password)); err != nil {
					return nil, err
				}
			}
			if u.Disabled {
				if err := a.Store.DeleteUserSessions(ctx, u.ID); err != nil {
					return nil, err
				}
			}
			return u, nil
		})

	op.Register(r, op.Meta{ID: "users.delete", Method: "DELETE", Path: "/users/{id}", Tag: "users", Role: op.Admin, Destructive: true,
		Summary: "Remove a console user"},
		func(ctx context.Context, in idIn) (op.Empty, error) {
			u, err := a.Store.User(ctx, in.ID)
			if err != nil {
				return op.Empty{}, err
			}
			if u.Role == string(op.Admin) {
				if last, err := lastAdmin(ctx, u.ID); err != nil {
					return op.Empty{}, err
				} else if last {
					return op.Empty{}, op.Conflict("this is the last administrator")
				}
			}
			if err := a.Store.DeleteUser(ctx, in.ID); errors.Is(err, store.ErrLastAdmin) {
				return op.Empty{}, op.Conflict("this is the last administrator")
			} else if err != nil {
				return op.Empty{}, err
			}
			return op.Empty{}, nil
		})

	op.Register(r, op.Meta{ID: "api_tokens.list", Method: "GET", Path: "/api-tokens", Tag: "api_tokens", Role: op.Admin,
		Summary: "List API tokens", Description: "Token secrets are shown only once, when created."},
		func(ctx context.Context, _ op.Empty) (op.Page[*core.APIToken], error) {
			t, err := a.Store.APITokens(ctx)
			return op.Page[*core.APIToken]{Items: t, Total: len(t)}, err
		})

	type apiTokenIn struct {
		Scopes        []string `json:"scopes,omitempty" jsonschema:"Exact operation IDs allowed for writes. Empty means read only."`
		Name          string   `json:"name"`
		Role          string   `json:"role" jsonschema:"viewer (read only), operator (act on devices) or admin (everything)"`
		ExpiresInDays int      `json:"expires_in_days,omitempty" jsonschema:"0 means never"`
	}
	type apiTokenOut struct {
		*core.APIToken
		Token string `json:"token" jsonschema:"the secret; shown only now. Send it as Authorization: Bearer <token> to the API and to /mcp"`
	}
	op.Register(r, op.Meta{ID: "api_tokens.create", Method: "POST", Path: "/api-tokens", Tag: "api_tokens", Role: op.Admin,
		Summary: "Create an API token for the REST API and MCP"},
		func(ctx context.Context, in apiTokenIn) (apiTokenOut, error) {
			var exp core.Time
			if in.ExpiresInDays > 0 {
				exp = core.Now().After(time.Duration(in.ExpiresInDays) * 24 * time.Hour)
			}
			for _, scope := range in.Scopes {
				o := r.Get(scope)
				if o == nil || o.Method == "GET" || o.NoMCP || scope == "api_tokens.create" || !op.Role(in.Role).Allows(o.Role) {
					return apiTokenOut{}, op.Invalid("scopes", "choose writable operation IDs allowed for this role")
				}
			}
			t, secret, err := a.CreateAPIToken(ctx, in.Name, in.Role, exp, in.Scopes)
			return apiTokenOut{APIToken: t, Token: secret}, err
		})

	op.Register(r, op.Meta{ID: "api_tokens.delete", Method: "DELETE", Path: "/api-tokens/{id}", Tag: "api_tokens", Role: op.Admin, Destructive: true,
		Summary: "Revoke an API token"},
		func(ctx context.Context, in idIn) (op.Empty, error) {
			return op.Empty{}, a.Store.DeleteAPIToken(ctx, in.ID)
		})

	type auditIn struct {
		op.Paging
		Action   string `json:"action,omitempty" query:"action" jsonschema:"prefix, e.g. devices. or policies.update"`
		ActorID  string `json:"actor_id,omitempty" query:"actor_id"`
		TargetID string `json:"target_id,omitempty" query:"target_id"`
	}
	op.Register(r, op.Meta{ID: "audit.list", Method: "GET", Path: "/audit", Tag: "audit", Role: op.Admin,
		Summary: "Read the audit log, newest first", Description: "Every change made through the console, the API or MCP is recorded with who made it."},
		func(ctx context.Context, in auditIn) (op.Page[*core.AuditEntry], error) {
			limit, offset := in.Norm()
			list, total, err := a.Store.Audit(ctx, store.AuditFilter{Action: in.Action, ActorID: in.ActorID, TargetID: in.TargetID, Limit: limit, Offset: offset})
			return op.Page[*core.AuditEntry]{Items: list, Total: total}, err
		})

	type infoOut struct {
		Version   string `json:"version"`
		Database  string `json:"database" jsonschema:"sqlite or postgres"`
		PublicURL string `json:"public_url"`
		MCPURL    string `json:"mcp_url" jsonschema:"streamable HTTP endpoint for MCP clients"`
		OpenAPI   string `json:"openapi_url"`
	}
	op.Register(r, op.Meta{ID: "server.info", Method: "GET", Path: "/server", Tag: "server", Role: op.Viewer,
		Summary: "Version and endpoints of this server"},
		func(ctx context.Context, _ op.Empty) (infoOut, error) {
			base := a.PublicURL(ctx)
			return infoOut{Version: app.Version, Database: a.Store.Driver(), PublicURL: base, MCPURL: base + "/mcp", OpenAPI: base + "/api/v1/openapi.json"}, nil
		})
}
