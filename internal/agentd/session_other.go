//go:build !windows

package agentd

import "errors"

// These are implemented for Windows only; see session_windows.go.

func lockSessions() (int, error) { return 0, errors.New("not available on this operating system") }

func messageSessions(title, text string) (int, error) {
	return 0, errors.New("not available on this operating system")
}
