//go:build windows

package agentd

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	wtsapi32             = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSDisconnect    = wtsapi32.NewProc("WTSDisconnectSession")
	procWTSSendMessageW  = wtsapi32.NewProc("WTSSendMessageW")
	currentServer        = windows.Handle(0) // WTS_CURRENT_SERVER_HANDLE
	mbOK                 = uintptr(0x00000000)
	mbIconInformation    = uintptr(0x00000040)
	mbSetForeground      = uintptr(0x00010000)
	mbTopmost            = uintptr(0x00040000)
	messageTimeoutSecond = uintptr(3600)
)

// activeSessions lists the sessions somebody is signed in to and using.
func activeSessions() ([]uint32, error) {
	var info *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(currentServer, 0, 1, &info, &count); err != nil {
		return nil, fmt.Errorf("could not list the signed-in sessions: %w", err)
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))
	var ids []uint32
	for _, s := range unsafe.Slice(info, count) {
		if s.State == windows.WTSActive && s.SessionID != 0 {
			ids = append(ids, s.SessionID)
		}
	}
	return ids, nil
}

// lockSessions disconnects every active session. A disconnected session
// stays signed in with its programs running, and the screen shows the lock
// screen. This works from the service on every edition of Windows.
func lockSessions() (int, error) {
	ids, err := activeSessions()
	if err != nil {
		return 0, err
	}
	done := 0
	var last error
	for _, id := range ids {
		if r, _, e := procWTSDisconnect.Call(uintptr(currentServer), uintptr(id), 0); r == 0 {
			last = fmt.Errorf("could not lock session %d: %w", id, e)
		} else {
			done++
		}
	}
	if done == 0 && last != nil {
		return 0, last
	}
	return done, nil
}

// messageSessions shows a message box in every active session.
func messageSessions(title, text string) (int, error) {
	ids, err := activeSessions()
	if err != nil {
		return 0, err
	}
	t, err := windows.UTF16FromString(title)
	if err != nil {
		return 0, err
	}
	m, err := windows.UTF16FromString(text)
	if err != nil {
		return 0, fmt.Errorf("the message contains characters Windows cannot show")
	}
	done := 0
	var last error
	for _, id := range ids {
		var response uint32
		r, _, e := procWTSSendMessageW.Call(uintptr(currentServer), uintptr(id),
			uintptr(unsafe.Pointer(&t[0])), uintptr((len(t)-1)*2),
			uintptr(unsafe.Pointer(&m[0])), uintptr((len(m)-1)*2),
			mbOK|mbIconInformation|mbSetForeground|mbTopmost, messageTimeoutSecond,
			uintptr(unsafe.Pointer(&response)), 0)
		if r == 0 {
			last = fmt.Errorf("could not show the message in session %d: %w", id, e)
		} else {
			done++
		}
	}
	if done == 0 && last != nil {
		return 0, last
	}
	return done, nil
}
