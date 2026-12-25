//go:build linux

package agentd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const (
	systemdUnit     = "forest-agent.service"
	systemdUnitPath = "/etc/systemd/system/" + systemdUnit
	openrcName      = "forest-agent"
	openrcPath      = "/etc/init.d/" + openrcName
	openrcLog       = "/var/log/forest-agent.log"
)

// initSystem names the service manager this computer booted with.
func initSystem() string {
	if st, err := os.Stat("/run/systemd/system"); err == nil && st.IsDir() {
		return "systemd"
	}
	if _, err := os.Stat("/run/openrc"); err == nil {
		return "openrc"
	}
	if _, err := lookPath("openrc-run"); err == nil {
		return "openrc"
	}
	return ""
}

func systemdUnitText(l Layout) string {
	return `[Unit]
Description=Forest agent
Documentation=file:///usr/local/bin/forest-agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart="` + l.Bin + `" run --service
Restart=on-failure
RestartSec=15
TimeoutStopSec=30

[Install]
WantedBy=multi-user.target
`
}

func openrcScriptText(l Layout) string {
	return `#!/sbin/openrc-run
# Written by "forest-agent install".
name="Forest agent"
description="Forest device management agent"
supervisor=supervise-daemon
command="` + l.Bin + `"
command_args="run --service --log-file ` + openrcLog + `"
respawn_delay=15
respawn_max=0

depend() {
	need net
	after firewall
}
`
}

func sh(name string, args ...string) error {
	path, err := lookPath(name)
	if err != nil {
		return err
	}
	out, err := exec.Command(path, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), lastLine(string(out), 300))
	}
	return nil
}

func serviceInstall(l Layout) error {
	switch initSystem() {
	case "systemd":
		if err := os.WriteFile(systemdUnitPath, []byte(systemdUnitText(l)), 0o644); err != nil {
			return err
		}
		if err := sh("systemctl", "daemon-reload"); err != nil {
			return err
		}
		if err := sh("systemctl", "enable", systemdUnit); err != nil {
			return err
		}
		return sh("systemctl", "restart", systemdUnit)
	case "openrc":
		if err := os.WriteFile(openrcPath, []byte(openrcScriptText(l)), 0o755); err != nil {
			return err
		}
		if err := sh("rc-update", "add", openrcName, "default"); err != nil {
			return err
		}
		return sh("rc-service", openrcName, "restart")
	}
	return errNoServiceManager
}

func serviceStop() {
	switch {
	case fileExists(systemdUnitPath):
		_ = sh("systemctl", "stop", systemdUnit)
	case fileExists(openrcPath):
		_ = sh("rc-service", openrcName, "stop")
	}
}

func serviceUninstall(l Layout) error {
	if fileExists(systemdUnitPath) {
		_ = sh("systemctl", "disable", "--now", systemdUnit)
		if err := os.Remove(systemdUnitPath); err != nil {
			return err
		}
		_ = sh("systemctl", "daemon-reload")
	}
	if fileExists(openrcPath) {
		_ = sh("rc-service", openrcName, "stop")
		_ = sh("rc-update", "del", openrcName, "default")
		if err := os.Remove(openrcPath); err != nil {
			return err
		}
		_ = os.Remove(openrcLog)
		_ = os.Remove(openrcLog + ".1")
	}
	return nil
}

// serviceRemoveSelf is called by the running service after an unenroll
// command. The process exits by itself right after, so nothing here may wait
// for the service to stop.
func serviceRemoveSelf(l Layout) error {
	if fileExists(systemdUnitPath) {
		_ = sh("systemctl", "disable", systemdUnit)
		if err := os.Remove(systemdUnitPath); err != nil {
			return err
		}
		return sh("systemctl", "daemon-reload")
	}
	if fileExists(openrcPath) {
		_ = sh("rc-update", "del", openrcName, "default")
		// The supervisor would start the agent again when it exits: stop it from outside.
		cmd := exec.Command("/bin/sh", "-c", "sleep 1; rc-service "+openrcName+" stop; rm -f "+openrcPath)
		detach(cmd)
		return cmd.Start()
	}
	return nil
}

func serviceState() string {
	switch {
	case fileExists(systemdUnitPath):
		path, err := lookPath("systemctl")
		if err != nil {
			return "installed (systemd)"
		}
		out, _ := exec.Command(path, "is-active", systemdUnit).CombinedOutput()
		switch s := strings.TrimSpace(string(out)); s {
		case "active":
			return "running"
		case "inactive":
			return "stopped"
		default:
			return s
		}
	case fileExists(openrcPath):
		if err := sh("rc-service", openrcName, "status"); err == nil {
			return "running"
		}
		return "stopped"
	}
	return "not installed"
}

func runAsService(fn func(ctx context.Context) error) (bool, error) { return false, nil }

func secureStateDir(dir string) error { return os.Chmod(dir, 0o700) }

func removeOwnBinary(path string) error { return os.Remove(path) }
