// Package windows is the Windows PCs channel.
package windows

import (
	"forestmdm/internal/app"
	"forestmdm/internal/channel/stub"
	"forestmdm/internal/core"
)

const ID = "windows"

// New returns the channel. Placeholder until the real implementation lands.
func New() app.Channel {
	return &stub.Channel{ChannelInfo: app.ChannelInfo{ID: ID, Name: "Windows PCs", Description: "Windows 10 and 11 through the management client built into Windows.",
		Platforms: []core.Platform{core.Windows}, Commands: map[core.Platform][]string{}, Settings: map[core.Platform][]string{}}}
}
