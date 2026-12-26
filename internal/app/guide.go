package app

import (
	"context"

	"forestmdm/internal/core"
)

// A Guide is a setup walkthrough described as data. The console renders guides
// as a visual wizard without knowing anything channel-specific; API and MCP
// clients get the same structure, so an assistant can walk a person through
// setup too. Channels build their guide fresh on every request so step states
// reflect what is really configured.
type Guide struct {
	ID        string          `json:"id"`
	Title     string          `json:"title"`
	Summary   string          `json:"summary"`
	Platforms []core.Platform `json:"platforms,omitempty" jsonschema:"platforms this guide unlocks"`
	// State is "ready" when every required step is done, "in_progress" when some are, else "not_started".
	State string `json:"state"`
	Steps []Step `json:"steps"`
}

// Step states.
const (
	StepDone    = "done"
	StepCurrent = "current" // the next thing to do
	StepTodo    = "todo"    // waits for an earlier step
)

type Step struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	State    string  `json:"state" jsonschema:"done, current or todo"`
	Optional bool    `json:"optional,omitempty"`
	Blocks   []Block `json:"blocks"`
}

// Block kinds. A block is one visual element of a step.
const (
	BlockText     = "text"     // Text: markdown
	BlockNote     = "note"     // Text: markdown, Tone: info|warning|success
	BlockLink     = "link"     // Label, URL: open an external page in a new tab
	BlockCopy     = "copy"     // Label, Value: something to copy (command, address, code)
	BlockDownload = "download" // Label, URL, Filename: fetch from this server (session-authenticated GET)
	BlockQR       = "qr"       // Value: render as a QR code; Label is the caption
	BlockForm     = "form"     // Form: collect input and call an operation
	BlockStatus   = "status"   // Label, OK, Text: a live check result
	BlockWait     = "wait"     // Label: poll the guide until this step is done
)

type Block struct {
	Kind     string `json:"kind"`
	Label    string `json:"label,omitempty"`
	Text     string `json:"text,omitempty"`
	Tone     string `json:"tone,omitempty"`
	URL      string `json:"url,omitempty"`
	Value    string `json:"value,omitempty"`
	Filename string `json:"filename,omitempty"`
	OK       *bool  `json:"ok,omitempty"`
	Form     *Form  `json:"form,omitempty"`
}

// Form submits its fields as the JSON input of an operation.
type Form struct {
	// Operation is the operation id to call, e.g. "settings.update".
	Operation string `json:"operation"`
	// Method and Path are that operation's REST binding, resolved by the server
	// so clients need no lookup. Path is absolute, e.g. /api/v1/settings.
	Method string  `json:"method"`
	Path   string  `json:"path"`
	Submit string  `json:"submit" jsonschema:"label for the submit button"`
	Fields []Field `json:"fields"`
}

type Field struct {
	Name  string `json:"name" jsonschema:"JSON property name in the operation input"`
	Label string `json:"label"`
	// Type is text, password, email, url, number, textarea, checkbox, select or file.
	// A file field's content is sent as a string: text as-is, or base64 when Encoding is "base64".
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Help        string   `json:"help,omitempty"`
	Default     string   `json:"default,omitempty"`
	Options     []Option `json:"options,omitempty"`
	Accept      string   `json:"accept,omitempty" jsonschema:"file types for a file field, e.g. .pem,.p8"`
	Encoding    string   `json:"encoding,omitempty"`
}

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Small constructors keep guide definitions readable.

func Text(md string) Block           { return Block{Kind: BlockText, Text: md} }
func Note(tone, md string) Block     { return Block{Kind: BlockNote, Tone: tone, Text: md} }
func Link(label, url string) Block   { return Block{Kind: BlockLink, Label: label, URL: url} }
func Copy(label, value string) Block { return Block{Kind: BlockCopy, Label: label, Value: value} }
func QR(label, value string) Block   { return Block{Kind: BlockQR, Label: label, Value: value} }
func Wait(label string) Block        { return Block{Kind: BlockWait, Label: label} }
func Download(label, url, filename string) Block {
	return Block{Kind: BlockDownload, Label: label, URL: url, Filename: filename}
}
func Status(label string, ok bool, detail string) Block {
	return Block{Kind: BlockStatus, Label: label, OK: &ok, Text: detail}
}
func FormBlock(f Form) Block { return Block{Kind: BlockForm, Form: &f} }

// Finish fills in step and guide states from which steps are done: the first
// step that is not done becomes current, later ones todo. Steps whose State is
// already StepDone stay done; everything else is recomputed.
func (g *Guide) Finish() *Guide {
	done, required, current := 0, 0, false
	for i := range g.Steps {
		s := &g.Steps[i]
		if !s.Optional {
			required++
		}
		switch {
		case s.State == StepDone:
			if !s.Optional {
				done++
			}
		case !current && !s.Optional:
			s.State, current = StepCurrent, true
		case s.Optional:
			s.State = StepCurrent // optional steps never block
		default:
			s.State = StepTodo
		}
	}
	switch {
	case done == required:
		g.State = "ready"
	case done > 0:
		g.State = "in_progress"
	default:
		g.State = "not_started"
	}
	return g
}

func doneIf(ok bool) string {
	if ok {
		return StepDone
	}
	return ""
}

// InstanceGuide is the first-run walkthrough for the server itself.
func (a *App) InstanceGuide(ctx context.Context) *Guide {
	publicURL := a.PublicURL(ctx)
	devices, _ := a.Store.DeviceCounts(ctx)
	tokens, _ := a.Store.EnrollmentTokens(ctx)
	anyReady := false
	for _, c := range a.channels {
		if c.Ready(ctx) {
			anyReady = true
		}
	}
	orgSet := a.Setting(ctx, SettingOrgName) != ""

	g := &Guide{ID: "instance", Title: "Set up Forest", Summary: "Name your organization, tell Forest its address, pick the platforms you manage and enroll a first device."}
	g.Steps = []Step{
		{ID: "admin", Title: "Create the first administrator", State: doneIf(a.Initialized(ctx)), Blocks: []Block{
			Text("Enter the setup code from the server log and choose your sign-in. The code is printed when Forest starts (`docker logs forest`) and stops working once the first administrator exists."),
		}},
		{ID: "organization", Title: "Name your organization", State: doneIf(orgSet), Blocks: []Block{
			Text("People see this name when they enroll a device and in management prompts on the device."),
			FormBlock(Form{Operation: "settings.update", Method: "PATCH", Path: "/api/v1/settings", Submit: "Save", Fields: []Field{
				{Name: "org_name", Label: "Organization name", Type: "text", Required: true, Default: a.Setting(ctx, SettingOrgName), Placeholder: "Acme Inc."},
			}}),
		}},
		{ID: "address", Title: "Set the server address", State: doneIf(publicURL != ""), Blocks: []Block{
			Text("Devices reach Forest at this address, from wherever they are. It must be **https** with a certificate devices trust, and it should not change later: enrolled devices keep using it."),
			FormBlock(Form{Operation: "settings.update", Method: "PATCH", Path: "/api/v1/settings", Submit: "Save address", Fields: []Field{
				{Name: "public_url", Label: "Public address", Type: "url", Required: true, Default: publicURL, Placeholder: "https://forest.example.test",
					Help: "Set FOREST_PUBLIC_URL instead to manage this from your deployment."},
			}}),
			Note("info", "Trying Forest on your own computer? `http://localhost:8080` works for the Forest agent. Apple, Windows and Android need a public https address."),
		}},
		{ID: "platforms", Title: "Connect the platforms you manage", State: doneIf(anyReady), Blocks: []Block{
			Text("Each platform has its own short guide below. Set up only the ones you need; you can add the rest any time."),
		}},
		{ID: "token", Title: "Create an enrollment link", State: doneIf(len(tokens) > 0), Blocks: []Block{
			Text("An enrollment link lets devices join. Open it on any device and Forest shows the right steps for that platform."),
			FormBlock(Form{Operation: "enrollment_tokens.create", Method: "POST", Path: "/api/v1/enrollment-tokens", Submit: "Create link", Fields: []Field{
				{Name: "name", Label: "Name", Type: "text", Required: true, Default: "First devices"},
			}}),
		}},
		{ID: "first_device", Title: "Enroll your first device", State: doneIf(devices != nil && devices.Total > 0), Blocks: []Block{
			Text("Open the enrollment link on a device and follow the steps. This page updates as soon as the device appears."),
			Wait("Waiting for the first device"),
		}},
	}
	return g.Finish()
}

// Guides returns the instance guide followed by every channel's guide.
func (a *App) Guides(ctx context.Context) []*Guide {
	out := []*Guide{a.InstanceGuide(ctx)}
	for _, c := range a.channels {
		g, err := c.Guide(ctx)
		if err != nil {
			a.Log.Error("guide", "channel", c.Info().ID, "err", err)
			continue
		}
		if g != nil {
			out = append(out, g)
		}
	}
	return out
}
