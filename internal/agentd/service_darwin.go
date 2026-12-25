//go:build darwin

package agentd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	launchdLabel = "forestmdm.agent"
	launchdPlist = "/Library/LaunchDaemons/" + launchdLabel + ".plist"
)

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func launchdPlistText(l Layout) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchdLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + xmlEscape(l.Bin) + `</string>
		<string>run</string>
		<string>--service</string>
		<string>--log-file</string>
		<string>` + xmlEscape(l.LogFile) + `</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>15</integer>
	<key>ProcessType</key>
	<string>Background</string>
</dict>
</plist>
`
}

func launchctl(args ...string) error {
	out, err := exec.Command("/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %s", strings.Join(args, " "), lastLine(string(out), 300))
	}
	return nil
}

func serviceInstall(l Layout) error {
	if err := os.MkdirAll(filepath.Dir(l.LogFile), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(launchdPlist, []byte(launchdPlistText(l)), 0o644); err != nil {
		return err
	}
	_ = launchctl("bootout", "system/"+launchdLabel) // an older copy, if loaded
	var err error
	for range 10 { // bootout finishes in the background; bootstrap fails until it has
		if err = launchctl("bootstrap", "system", launchdPlist); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

func serviceStop() { _ = launchctl("bootout", "system/"+launchdLabel) }

func serviceUninstall(l Layout) error {
	_ = launchctl("bootout", "system/"+launchdLabel)
	if err := os.Remove(launchdPlist); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.RemoveAll(filepath.Dir(l.LogFile))
	return nil
}

// serviceRemoveSelf is called by the running service after an unenroll
// command. bootout ends this process, so it is started last and not waited for.
func serviceRemoveSelf(l Layout) error {
	if err := os.Remove(launchdPlist); err != nil && !os.IsNotExist(err) {
		return err
	}
	cmd := exec.Command("/bin/launchctl", "bootout", "system/"+launchdLabel)
	detach(cmd)
	return cmd.Start()
}

func serviceState() string {
	out, err := exec.Command("/bin/launchctl", "print", "system/"+launchdLabel).CombinedOutput()
	if err != nil {
		if fileExists(launchdPlist) {
			return "installed but not loaded"
		}
		return "not installed"
	}
	if strings.Contains(string(out), "state = running") {
		return "running"
	}
	return "stopped"
}

func runAsService(fn func(ctx context.Context) error) (bool, error) { return false, nil }

func secureStateDir(dir string) error { return securePrivateDir(dir) }

func removeOwnBinary(path string) error { return os.Remove(path) }
