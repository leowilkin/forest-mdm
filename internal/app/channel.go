package app

import (
	"context"
	"net/http"
	"sort"

	"forestmdm/internal/core"
	"forestmdm/internal/op"
)

// Channel is one way of managing devices: Apple MDM, Windows MDM, Android
// Management or the Forest agent. A channel owns its device protocol end to
// end and plugs into the core through this interface and the App methods in
// devices.go (Enroll, UpdateFacts, ClaimCommands, FinishCommand,
// DesiredPolicies, ReportPolicy).
//
// Channel IDs are also the prefix for the channel's operation IDs, settings
// keys and kv buckets, e.g. "apple.push_cert.upload", "apple.push_topic".
type Channel interface {
	Info() ChannelInfo

	// Start is called once at boot, before serving. Load keys and start
	// background workers here; stop them when ctx ends.
	Start(ctx context.Context, a *App) error

	// Operations registers the channel's own API operations (which also
	// become MCP tools). Called once, before Start.
	Operations(r *op.Registry)

	// Routes registers device-facing HTTP endpoints on the root mux. Use
	// method-qualified patterns, e.g. "POST /mdm/apple/checkin".
	Routes(mux *http.ServeMux)

	// Guide returns the channel's setup guide with live state. The console
	// renders it as a visual wizard; API and MCP clients read the same data.
	Guide(ctx context.Context) (*Guide, error)

	// Ready reports whether setup is complete enough to enroll devices.
	Ready(ctx context.Context) bool

	// Enrollment describes how devices join through this channel with the
	// given token. Return nil when the channel is not ready.
	Enrollment(ctx context.Context, tok *core.EnrollmentToken) ([]EnrollmentMethod, error)

	// Notify says the device has queued commands or changed policies. Wake it
	// if the protocol allows (push); otherwise do nothing and let it check in.
	// Channels with no check-in (cloud APIs) do the work right here.
	Notify(ctx context.Context, d *core.Device, link *core.DeviceChannel) error
}

// ChannelInfo is the static description of a channel.
type ChannelInfo struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Platforms   []core.Platform `json:"platforms"`
	// Commands lists the command types the channel can carry out, per platform.
	Commands map[core.Platform][]string `json:"commands"`
	// Settings lists the policy setting keys (core.PolicySettings) the channel can enforce, per platform.
	Settings map[core.Platform][]string `json:"settings"`
	// Notes are honest limits worth showing next to the channel, e.g. "Lost Mode needs a supervised device".
	Notes []string `json:"notes,omitempty"`
}

// EnrollmentMethod is one way for a device to join, shown on the enrollment page.
type EnrollmentMethod struct {
	ID        string          `json:"id"`
	Channel   string          `json:"channel"`
	Platforms []core.Platform `json:"platforms"`
	Title     string          `json:"title"`
	Summary   string          `json:"summary,omitempty"`
	Blocks    []Block         `json:"blocks"`
}

// AddChannel registers a channel. Call before the server starts.
func (a *App) AddChannel(c Channel) { a.channels = append(a.channels, c) }

func (a *App) Channels() []Channel { return a.channels }

func (a *App) Channel(id string) Channel {
	for _, c := range a.channels {
		if c.Info().ID == id {
			return c
		}
	}
	return nil
}

func contains[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// channelFor picks the channel that should carry a command of the given type
// to a device: native management first, the agent as fallback.
func (a *App) channelFor(d *core.Device, cmdType, want string) (Channel, *core.DeviceChannel, error) {
	links := append([]core.DeviceChannel(nil), d.Channels...)
	sort.SliceStable(links, func(i, j int) bool { return links[i].Channel != "agent" && links[j].Channel == "agent" })
	if cmdType == core.CmdRunScript { // scripts are what the agent is for
		sort.SliceStable(links, func(i, j int) bool { return links[i].Channel == "agent" && links[j].Channel != "agent" })
	}
	for i := range links {
		l := &links[i]
		if want != "" && l.Channel != want {
			continue
		}
		c := a.Channel(l.Channel)
		if c != nil && contains(c.Info().Commands[d.Platform], cmdType) {
			return c, l, nil
		}
	}
	if want != "" {
		return nil, nil, op.BadRequest("this device cannot run %q through the %s channel", cmdType, want)
	}
	return nil, nil, op.BadRequest("none of this device's channels supports the %q command", cmdType)
}

// SupportedCommands returns the command types available for a device across its channels.
func (a *App) SupportedCommands(d *core.Device) []string {
	var out []string
	for _, t := range core.CommandTypes {
		for _, l := range d.Channels {
			if c := a.Channel(l.Channel); c != nil && contains(c.Info().Commands[d.Platform], t) {
				out = append(out, t)
				break
			}
		}
	}
	return out
}
