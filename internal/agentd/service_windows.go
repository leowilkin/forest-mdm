//go:build windows

package agentd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	winServiceName    = "ForestAgent"
	winServiceDisplay = "Forest Agent"
)

type winService struct {
	fn func(ctx context.Context) error
}

// Execute is the service's main function as the service control manager sees it.
func (s *winService) Execute(args []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.fn(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			status <- svc.Status{State: svc.StopPending}
			if err != nil {
				return true, 1
			}
			return false, 0
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 20000}
				cancel()
				select {
				case <-done:
				case <-time.After(20 * time.Second):
				}
				return false, 0
			}
		}
	}
}

// runAsService runs fn under the service control manager when this process
// was started as a Windows service. It returns false when it was not.
func runAsService(fn func(ctx context.Context) error) (bool, error) {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false, nil
	}
	return true, svc.Run(winServiceName, &winService{fn: fn})
}

func serviceInstall(l Layout) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("cannot reach the service control manager: %w", err)
	}
	defer m.Disconnect()
	args := []string{"run", "--service", "--log-file", l.LogFile}
	cfg := mgr.Config{StartType: mgr.StartAutomatic, DisplayName: winServiceDisplay, DelayedAutoStart: true,
		Description: "Reports inventory to the Forest server, runs commands from it and keeps policy settings in place."}
	// Upgrade in place: replace the service definition; the enrollment is
	// not touched. Nothing to do when there is no service yet.
	if err := deleteAndWait(m); err != nil {
		return err
	}
	s, err := m.CreateService(winServiceName, l.Bin, cfg, args...)
	if errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return errors.New(stillBeingRemoved)
	}
	if err != nil {
		return fmt.Errorf("cannot create the service: %w", err)
	}
	defer s.Close()
	_ = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
		{Type: mgr.ServiceRestart, Delay: time.Minute},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Minute},
	}, 24*60*60)
	if err := s.Start(); err != nil {
		return fmt.Errorf("the service was created but did not start: %w", err)
	}
	return nil
}

func stopAndWait(s *mgr.Service) {
	st, err := s.Control(svc.Stop)
	for i := 0; err == nil && st.State != svc.Stopped && i < 60; i++ {
		time.Sleep(500 * time.Millisecond)
		st, err = s.Query()
	}
}

const stillBeingRemoved = "Windows is still removing the old Forest Agent service. Close the Services window and any program that shows services, then run the command again; if that does not help, restart the computer."

// deleteAndWait removes the service and waits until the name is free again.
// Only "there is no such service" counts as gone; any other answer from
// Windows is an error, so a service that could not be opened is never
// mistaken for one that was removed.
func deleteAndWait(m *mgr.Mgr) error {
	s, err := m.OpenService(winServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot open the Forest Agent service: %w", err)
	}
	stopAndWait(s)
	err = s.Delete()
	s.Close()
	if err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return fmt.Errorf("cannot remove the old service: %w", err)
	}
	// A deleted service stays, marked for deletion, until every handle to it
	// is closed; until then it can still be opened.
	for range 40 {
		s, err := m.OpenService(winServiceName)
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot tell whether the old service is gone: %w", err)
		}
		s.Close()
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New(stillBeingRemoved)
}

func serviceStop() {
	m, err := mgr.Connect()
	if err != nil {
		return
	}
	defer m.Disconnect()
	if s, err := m.OpenService(winServiceName); err == nil {
		stopAndWait(s)
		s.Close()
	}
}

func serviceUninstall(l Layout) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("cannot reach the service control manager: %w", err)
	}
	defer m.Disconnect()
	return deleteAndWait(m)
}

// serviceRemoveSelf marks the running service for deletion. Windows removes
// it as soon as this process, which is the service, has stopped.
func serviceRemoveSelf(l Layout) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(winServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return err
	}
	return nil
}

func serviceState() string {
	m, err := mgr.Connect()
	if err != nil {
		return "unknown (run as administrator)"
	}
	defer m.Disconnect()
	s, err := m.OpenService(winServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return "not installed"
	}
	if err != nil {
		return "unknown"
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return "unknown"
	}
	switch st.State {
	case svc.Running:
		return "running"
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "starting"
	case svc.StopPending:
		return "stopping"
	}
	return "unknown"
}

// privateSDDL is the security descriptor of the agent's directories: owned
// by Administrators, a protected access list (nothing inherited from
// %ProgramData%, where every user may create folders) and full control for
// SYSTEM and Administrators only.
const privateSDDL = "O:BAG:SYD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

var sddlACE = regexp.MustCompile(`\(([^)]*)\)`)

// privateDirOK reports whether an existing directory is one only SYSTEM and
// Administrators have ever been able to write to: a real directory, owned by
// one of them, whose access list is protected and names nobody else.
func privateDirOK(path string) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return false
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !(owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)) {
		return false
	}
	if ctl, _, err := sd.Control(); err != nil || ctl&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	sddl := sd.String()
	i := strings.Index(sddl, "D:")
	if i < 0 {
		return false
	}
	aces := sddlACE.FindAllStringSubmatch(sddl[i:], -1)
	if len(aces) == 0 {
		return false
	}
	for _, ace := range aces {
		f := strings.Split(ace[1], ";")
		if len(f) < 6 || f[0] != "A" || (f[5] != "SY" && f[5] != "BA") {
			return false
		}
	}
	return true
}

// makePrivateDir creates path with privateSDDL in one step, so there is no
// moment at which another user could put a file into it. A directory that is
// already there is kept only when privateDirOK vouches for it. Anything else
// is left exactly as it is and the installer stops: the agent did not create
// it, so it is not the agent's to remove, whatever it holds.
func makePrivateDir(path string) error {
	if privateDirOK(path) {
		return nil
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s already exists and is not restricted to SYSTEM and Administrators, so the agent will not keep its secret there and will not remove it either. "+
			"Look at what is in it; if nothing there is needed, delete or rename it as an administrator and run the installer again", path)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("cannot look at %s: %w", path, err)
	}
	sd, err := windows.SecurityDescriptorFromString(privateSDDL)
	if err != nil {
		return err
	}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	if err := windows.CreateDirectory(p16, sa); err != nil {
		return fmt.Errorf("cannot create %s: %w", path, err)
	}
	if !privateDirOK(path) {
		return fmt.Errorf("%s could not be restricted to SYSTEM and Administrators", path)
	}
	return nil
}

// secureStateDir prepares the directory that holds the agent's secret, and
// the Forest directory above it, so that only SYSTEM and Administrators can
// read or write them. It runs before anything is read from or written there.
func secureStateDir(dir string) error {
	if err := makePrivateDir(filepath.Dir(dir)); err != nil {
		return err
	}
	return makePrivateDir(dir)
}

// requireTrustedDir has nothing to check on Windows: the program lives
// under %ProgramFiles%, which only administrators can write to.
func requireTrustedDir(dir string) error { return nil }

// removeOwnBinary deletes the program file. A running program cannot delete
// itself on Windows, so when path is this process a short-lived PowerShell
// helper does it once this process has ended. The script is passed encoded,
// so a path with spaces or quotes needs no quoting.
func removeOwnBinary(path string) error {
	if err := os.Remove(path); err == nil || os.IsNotExist(err) {
		return nil
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", psEncoded(winRemoveScript(path)))
	detach(cmd)
	return cmd.Start()
}
