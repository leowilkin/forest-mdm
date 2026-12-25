// Command forest-agent is the program Forest installs on Linux, macOS and
// Windows computers. See docs/agent.md.
package main

import (
	"os"

	"forestmdm/internal/agentd"
)

func main() {
	os.Exit(agentd.Main(os.Args[1:], os.Stdout, os.Stderr))
}
