//go:build !windows

package agentd

import "errors"

// These are implemented for Windows only; see session_windows.go.

func lockSessions() (done, total int, err error) {
	return 0, 0, errors.New("not available on this operating system")
}

func messageSessions(title, text string) (done, total int, err error) {
	return 0, 0, errors.New("not available on this operating system")
}
