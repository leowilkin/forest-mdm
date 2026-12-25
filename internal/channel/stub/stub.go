// Package stub is a placeholder channel used until a real one is implemented.
// It registers nothing and is never ready.
package stub

import (
	"context"
	"net/http"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
)

type Channel struct{ ChannelInfo app.ChannelInfo }

func (c *Channel) Info() app.ChannelInfo                       { return c.ChannelInfo }
func (c *Channel) Start(ctx context.Context, a *app.App) error { return nil }
func (c *Channel) Operations(r *op.Registry)                   {}
func (c *Channel) Routes(mux *http.ServeMux)                   {}
func (c *Channel) Ready(ctx context.Context) bool              { return false }
func (c *Channel) Notify(ctx context.Context, d *core.Device, l *core.DeviceChannel) error {
	return nil
}
func (c *Channel) Enrollment(ctx context.Context, t *core.EnrollmentToken) ([]app.EnrollmentMethod, error) {
	return nil, nil
}
func (c *Channel) Guide(ctx context.Context) (*app.Guide, error) {
	g := &app.Guide{ID: c.ChannelInfo.ID, Title: c.ChannelInfo.Name, Summary: c.ChannelInfo.Description, Platforms: c.ChannelInfo.Platforms}
	g.Steps = []app.Step{{ID: "soon", Title: "Not available in this build", Blocks: []app.Block{
		app.Note("info", "This channel is not part of this build yet."),
	}}}
	return g.Finish(), nil
}
