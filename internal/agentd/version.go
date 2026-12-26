// Package agentd is the Forest agent: the program installed on Linux, macOS
// and Windows computers. It enrolls with a Forest server, reports inventory,
// runs commands and keeps policy settings in place. See docs/platforms/agent.md.
package agentd

import "runtime"

// Version is set at build time with
// -ldflags "-X forestmdm/internal/agentd.Version=...".
var Version = "dev"

func userAgent() string {
	return "forest-agent/" + Version + " (" + runtime.GOOS + "; " + runtime.GOARCH + ")"
}
