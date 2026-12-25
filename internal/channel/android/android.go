// Package android is the Android devices channel.
package android

import (
	"forestmdm/internal/app"
	"forestmdm/internal/channel/stub"
	"forestmdm/internal/core"
)

const ID = "android"

// New returns the channel. Placeholder until the real implementation lands.
func New() app.Channel {
	return &stub.Channel{ChannelInfo: app.ChannelInfo{ID: ID, Name: "Android devices", Description: "Android phones and tablets through Android Enterprise.",
		Platforms: []core.Platform{core.Android}, Commands: map[core.Platform][]string{}, Settings: map[core.Platform][]string{}}}
}
