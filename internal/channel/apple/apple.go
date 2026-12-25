// Package apple is the Apple devices channel.
package apple

import (
	"forestmdm/internal/app"
	"forestmdm/internal/channel/stub"
	"forestmdm/internal/core"
)

const ID = "apple"

// New returns the channel. Placeholder until the real implementation lands.
func New() app.Channel {
	return &stub.Channel{ChannelInfo: app.ChannelInfo{ID: ID, Name: "Apple devices", Description: "Macs, iPhones, iPads and Apple TVs through Apple's built-in MDM.",
		Platforms: []core.Platform{core.MacOS, core.IOS, core.IPadOS, core.TVOS}, Commands: map[core.Platform][]string{}, Settings: map[core.Platform][]string{}}}
}
