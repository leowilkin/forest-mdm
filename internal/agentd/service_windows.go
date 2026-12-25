//go:build windows

package agentd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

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
	s, err := m.OpenService(winServiceName)
	if err == nil {
		// Upgrade in place: replace the service definition; the enrollment is not touched.
		s.Close()
		if err := deleteAndWait(m); err != nil {
			return err
		}
	}
	s, err = m.CreateService(winServiceName, l.Bin, cfg, args...)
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

// deleteAndWait removes the service and waits until the name is free again.
func deleteAndWait(m *mgr.Mgr) error {
	s, err := m.OpenService(winServiceName)
	if err != nil {
		return nil
	}
	stopAndWait(s)
	err = s.Delete()
	s.Close()
	if err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return fmt.Errorf("cannot remove the old service: %w", err)
	}
	for range 40 {
		s, err := m.OpenService(winServiceName)
		if err != nil {
			return nil
		}
		s.Close()
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("the old service is still being removed; close the Services window and run the command again")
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
	if err != nil {
		return nil
	}
	defer s.Close()
	return s.Delete()
}

func serviceState() string {
	m, err := mgr.Connect()
	if err != nil {
		return "unknown (run as administrator)"
	}
	defer m.Disconnect()
	s, err := m.OpenService(winServiceName)
	if err != nil {
		return "not installed"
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

// secureStateDir lets only SYSTEM and the Administrators group into the
// directory that holds the agent's secret.
func secureStateDir(dir string) error {
	cmd := exec.Command("icacls", dir, "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cannot restrict %s: %s", dir, lastLine(string(out), 300))
	}
	return nil
}

// removeOwnBinary deletes the program file. A running program cannot delete
// itself on Windows, so when path is this process a short-lived helper does
// it right after this process has ended.
func removeOwnBinary(path string) error {
	if err := os.Remove(path); err == nil || os.IsNotExist(err) {
		return nil
	}
	cmd := exec.Command("cmd.exe", "/d", "/c", "ping -n 4 127.0.0.1 >nul & del /f /q \""+path+"\"")
	detach(cmd)
	return cmd.Start()
}
