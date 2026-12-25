// Package windows implements on-premises MS-MDE2 enrollment and MS-MDM.
package windows

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

const (
	ID             = "windows"
	discoveryPath  = "/EnrollmentServer/Discovery.svc"
	policyPath     = "/EnrollmentServer/Policy.svc"
	enrollmentPath = "/EnrollmentServer/Enrollment.svc"
	managementPath = "/ManagementServer/MDM.svc"
	provider       = "Forest"
)

type channel struct {
	a            *app.App
	challengeKey []byte
}

func New() app.Channel                                                           { return &channel{} }
func (*channel) Notify(context.Context, *core.Device, *core.DeviceChannel) error { return nil }
func (*channel) Info() app.ChannelInfo {
	return app.ChannelInfo{ID: ID, Name: "Windows PCs", Description: "Use the built-in management client on Windows 10 and 11 Pro, Enterprise or Education.", Platforms: []core.Platform{core.Windows},
		Commands: map[core.Platform][]string{core.Windows: {core.CmdRefresh, core.CmdRestart, core.CmdWipe, core.CmdUnenroll, core.CmdRaw}},
		Settings: map[core.Platform][]string{core.Windows: settingKeys},
		Notes: []string{
			"PCs poll on a schedule. There is no WNS push or reliable desktop remote lock. A successful wipe or restart means Windows accepted the request.",
			"Forest issues a one-year device certificate without automatic renewal. Forest checks a separate device secret at sync and does not check certificate expiry. Windows may still require re-enrollment.",
			"Use the Forest agent for installed software and scripts. Some PCs omit storage totals, battery or security information.",
			"DeviceLock follows Windows password complexity rules. Failed sign-ins can trigger BitLocker recovery. Forest does not escrow recovery keys or configure a lock grace period.",
			"Wi-Fi supports open, WPA2 Personal and WPA3 Personal. Use a custom WLAN profile for enterprise authentication.",
			"Cloud backup controls Windows Backup on supported builds. Sideloading restrictions cover trusted packaged apps. Store blocking requires Enterprise or Education. Account restrictions cover adding email and Microsoft accounts. USB storage also covers SD cards. Voice assistant control applies to Cortana only.",
			"Removing a policy deletes settings where supported. Firewall profile switches are replace-only. Removing an encryption requirement leaves disks encrypted.",
			"For raw commands supply a syncml field containing one XML command, for example <Get><Item><Target><LocURI>./DevInfo/Mod</LocURI></Target></Item></Get>. Forest assigns the command ID.",
		}}
}

func (c *channel) Routes(m *http.ServeMux) {
	m.HandleFunc("GET "+discoveryPath, func(w http.ResponseWriter, r *http.Request) {
		if !c.Ready(r.Context()) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	for _, path := range []string{discoveryPath, policyPath, enrollmentPath} {
		m.HandleFunc("POST "+path, c.soap)
	}
	m.HandleFunc("POST "+managementPath, c.management)
}

type settings struct {
	Enabled     bool   `json:"enabled" jsonschema:"allow new Windows enrollments"`
	Domain      string `json:"domain" jsonschema:"domain used for enrollment addresses, for example example.test"`
	PollMinutes int    `json:"poll_minutes" jsonschema:"minutes between scheduled check-ins, from 1 to 1440"`
}
type status struct {
	settings
	PublicURL string `json:"public_url"`
	Ready     bool   `json:"ready"`
}

var label = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

func domainOK(domain string) bool {
	if !strings.Contains(domain, ".") || len(domain) > 253 || net.ParseIP(domain) != nil {
		return false
	}
	for _, part := range strings.Split(domain, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}
func https(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}
func (c *channel) status(ctx context.Context) status {
	s := status{PublicURL: c.a.PublicURL(ctx)}
	s.PollMinutes = 60
	if raw := c.a.Setting(ctx, "windows.settings"); raw != "" {
		if json.Unmarshal([]byte(raw), &s.settings) != nil {
			s.Enabled = false
		}
	}
	s.Ready = s.Enabled && domainOK(s.Domain) && https(s.PublicURL) && s.PollMinutes >= 1 && s.PollMinutes <= 1440
	return s
}
func (c *channel) Ready(ctx context.Context) bool { return c.status(ctx).Ready }
func (c *channel) Operations(r *op.Registry) {
	op.Register(r, op.Meta{ID: "windows.status", Method: "GET", Path: "/windows/status", Tag: ID, Role: op.Viewer, Summary: "Check Windows enrollment settings", Description: "Shows the public address, enrollment domain and polling interval. Ready means Forest can accept enrollment requests. Check DNS and the HTTPS certificate separately."}, func(ctx context.Context, _ op.Empty) (status, error) { return c.status(ctx), nil })
	op.Register(r, op.Meta{ID: "windows.settings", Method: "POST", Path: "/windows/settings", Tag: ID, Role: op.Admin, Summary: "Configure Windows enrollment and polling", Description: "Choose the address suffix users type and how often PCs contact Forest. Existing PCs pick up a new interval at their next sync. Turning enrollment off keeps existing PCs managed."}, func(ctx context.Context, s settings) (status, error) {
		s.Domain = strings.ToLower(strings.TrimSpace(s.Domain))
		if !domainOK(s.Domain) {
			return status{}, op.Invalid("domain", "enter a domain such as example.test without an address or protocol")
		}
		if s.PollMinutes < 1 || s.PollMinutes > 1440 {
			return status{}, op.Invalid("poll_minutes", "choose 1 to 1440 minutes")
		}
		b, _ := json.Marshal(s)
		if err := c.a.SetSetting(ctx, "windows.settings", string(b), false); err != nil {
			return status{}, err
		}
		return c.status(ctx), nil
	})
}

func done(ok bool) string {
	if ok {
		return app.StepDone
	}
	return ""
}

const clicks = "On Windows 11 or Windows 10, open **Settings > Accounts > Access work or school > Enroll only in device management**. Use an administrator account. If the PC is already managed, disconnect the previous management account first with its administrator’s approval."

func (c *channel) Guide(ctx context.Context) (*app.Guide, error) {
	s := c.status(ctx)
	host := "enterpriseenrollment." + s.Domain
	dnsOK, detail := false, "Save your domain first."
	if s.Domain != "" {
		dnsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupHost(dnsCtx, host+".")
		dnsOK = err == nil && len(ips) > 0
		detail = "No address found. Enter the server address manually."
		if dnsOK {
			detail = strings.Join(ips, ", ") + ". Check that this points to your proxy."
		}
	} else {
		host = "enterpriseenrollment.<domain>"
	}
	_, count, err := c.a.Store.Devices(ctx, store.DeviceFilter{Channel: ID, Limit: 1})
	if err != nil {
		return nil, err
	}
	g := &app.Guide{ID: ID, Title: "Windows PCs", Summary: "Enroll Windows 10 and 11 Pro, Enterprise or Education without a Microsoft tenant or extra software.", Platforms: []core.Platform{core.Windows}}
	g.Steps = []app.Step{
		{ID: "address", Title: "Use a trusted HTTPS address", State: done(https(s.PublicURL)), Blocks: []app.Block{
			app.Status("HTTPS server address", https(s.PublicURL), s.PublicURL),
			app.Text("Set the public address in Forest setup, for example https://mdm.example.test with no path. Use a certificate the PC trusts. Forward /EnrollmentServer/ and /ManagementServer/ over HTTPS to Forest without a sign-in page or client certificate requirement. Preserve Content-Length on responses. Keep request bodies out of proxy logs."),
		}},
		{ID: "settings", Title: "Enable Windows enrollment", State: done(s.Enabled && domainOK(s.Domain)), Blocks: []app.Block{
			app.Text("Use a domain you control. The address identifies your server. The enrollment password proves permission to join. PCs poll after enrollment, at sign-in and on the schedule below."),
			app.FormBlock(app.Form{Operation: "windows.settings", Method: "POST", Path: "/api/v1/windows/settings", Submit: "Save Windows settings", Fields: []app.Field{
				{Name: "domain", Type: "text", Label: "Enrollment domain", Required: true, Default: s.Domain, Placeholder: "example.test"},
				{Name: "poll_minutes", Type: "number", Label: "Minutes between check-ins (1 to 1440)", Required: true, Default: strconv.Itoa(s.PollMinutes)},
				{Name: "enabled", Type: "checkbox", Label: "Allow new Windows enrollments", Default: strconv.FormatBool(s.Enabled)},
			}}),
		}},
		{ID: "dns", Title: "Find Forest automatically", Optional: true, State: done(dnsOK), Blocks: []app.Block{
			app.Text("Create a CNAME pointing the name below to your Forest hostname. Configure the proxy to answer for both names with a trusted certificate covering each. Without this record, enter the public server address when prompted."),
			app.Copy("Discovery name", host), app.Status("DNS lookup", dnsOK, detail),
		}},
		{ID: "enroll", Title: "Enroll a PC", Optional: true, State: done(count > 0), Blocks: []app.Block{
			app.Text("Under **Enrollment**, create a link and open it on the PC. Choose Windows PCs and copy the password. Use the link to launch Windows enrollment in Edge or follow these steps."),
			app.Text(clicks), app.Text("Enter any address at your configured domain, then the server address if asked. Paste the enrollment token as the password. Select **Next** and finish setup. To check in manually, select the management account under **Access work or school > Info > Sync**."),
			app.Status("Windows enrollments", count > 0, strconv.Itoa(count)), app.Wait("Waiting for the first Windows enrollment"),
		}},
	}
	return g.Finish(), nil
}
func (c *channel) Enrollment(ctx context.Context, tok *core.EnrollmentToken) ([]app.EnrollmentMethod, error) {
	s := c.status(ctx)
	if !s.Ready {
		return nil, nil
	}
	email := "pc@" + s.Domain
	link := "ms-device-enrollment:?mode=mdm&username=" + url.QueryEscape(email) + "&servername=" + url.QueryEscape(s.PublicURL)
	return []app.EnrollmentMethod{{ID: ID, Channel: ID, Title: "Windows PCs", Platforms: []core.Platform{core.Windows}, Summary: "Use built-in management on Windows 10 or 11 Pro, Enterprise or Education.", Blocks: []app.Block{
		app.Text("Copy the password, then open enrollment in Edge or use Settings."), app.Copy("Enrollment password", tok.Secret), app.Link("Open Windows enrollment", link),
		app.Text(clicks), app.Copy("Email address", email), app.Copy("Server address if asked", s.PublicURL),
		app.Text("Use the address above or any address at the same domain. Check the server address, paste the enrollment password and select **Next**. Never enter your Windows password."),
	}}}, nil
}
