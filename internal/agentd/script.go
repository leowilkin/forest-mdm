package agentd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Script limits.
const (
	defaultScriptTimeout = 5 * time.Minute
	maxScriptTimeout     = 6 * time.Hour
	maxScriptOutput      = 256 << 10 // bytes of combined output reported back
)

type scriptSpec struct {
	Source      string
	Interpreter string // "", sh, bash, zsh, python, powershell, cmd
	TmpDir      string
	Timeout     time.Duration
	SplitStderr bool // keep stderr out of Output (for tools whose output is parsed)
}

type scriptResult struct {
	Output   string
	Stderr   string
	ExitCode int
	Err      string // set when the script could not be run to completion
}

// interpreterCommand returns the program and arguments that run the script
// stored at file, and the extension the file must have.
func interpreterCommand(goos, interpreter, source string) (name string, args []string, ext string, err error) {
	in := strings.ToLower(strings.TrimSpace(interpreter))
	if in == "" {
		switch {
		case goos == "windows":
			in = "powershell"
		case strings.HasPrefix(source, "#!"):
			return "", nil, "", nil // run the file itself
		default:
			in = "sh"
		}
	}
	switch in {
	case "sh", "bash", "zsh":
		if goos == "windows" {
			return "", nil, "", fmt.Errorf("%s scripts cannot run on Windows; use powershell or cmd", in)
		}
		return in, nil, ".sh", nil
	case "python", "python3":
		return "python3", nil, ".py", nil
	case "powershell", "pwsh":
		args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File"}
		if goos == "windows" {
			return "powershell.exe", args, ".ps1", nil
		}
		return "pwsh", args, ".ps1", nil
	case "cmd", "bat", "batch":
		if goos != "windows" {
			return "", nil, "", fmt.Errorf("cmd scripts only run on Windows")
		}
		return "cmd.exe", []string{"/d", "/c"}, ".cmd", nil
	}
	return "", nil, "", fmt.Errorf("unknown interpreter %q; use sh, bash, zsh, python, powershell or cmd", interpreter)
}

func clampTimeout(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return min(d, maxScriptTimeout)
}

// runScript writes the script to a private file, runs it and removes it.
// scriptEnv is set for every script the agent runs. The installer looks for
// it: started from such a script it is about to restart the very service
// that is running it. See leaveScriptGroup.
const scriptEnv = "FOREST_AGENT_SCRIPT"

func runScript(ctx context.Context, s scriptSpec) scriptResult {
	name, args, ext, err := interpreterCommand(runtime.GOOS, s.Interpreter, s.Source)
	if err != nil {
		return scriptResult{ExitCode: -1, Err: err.Error()}
	}
	dir := s.TmpDir
	if dir == "" {
		dir = os.TempDir()
	}
	// The script runs with this directory as its working directory, so the
	// path handed to the interpreter has to be absolute.
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return scriptResult{ExitCode: -1, Err: "cannot create a directory for the script: " + err.Error()}
	}
	rnd := make([]byte, 8)
	_, _ = rand.Read(rnd)
	file := filepath.Join(dir, "script-"+hex.EncodeToString(rnd)+ext)
	src := s.Source
	if ext == ".ps1" {
		// Windows PowerShell reads a script without a byte order mark in the
		// system code page; the mark makes it UTF-8.
		src = "\ufeff" + src
	}
	if err := os.WriteFile(file, []byte(src), 0o700); err != nil {
		return scriptResult{ExitCode: -1, Err: "cannot write the script: " + err.Error()}
	}
	defer os.Remove(file)

	path := file
	if name != "" {
		if path, err = lookPath(name); err != nil {
			if name == "python3" {
				path, err = lookPath("python")
			}
			if err != nil {
				return scriptResult{ExitCode: -1, Err: strings.TrimSuffix(name, ".exe") + " is not installed on this computer"}
			}
		}
		args = append(args, file)
	}
	env := append(os.Environ(), scriptEnv+"=1")
	if runtime.GOOS != "windows" {
		env = append(env, "PATH="+fullPath(os.Getenv("PATH")))
	}
	timeout := clampTimeout(s.Timeout, defaultScriptTimeout)
	res, err := execute(ctx, execSpec{Path: path, Args: args, Env: env, Dir: dir, Timeout: timeout, MaxOut: maxScriptOutput, Combined: !s.SplitStderr})
	out := scriptResult{Output: res.Out, Stderr: res.Stderr, ExitCode: res.ExitCode}
	switch {
	case err != nil && ctx.Err() != nil:
		out.ExitCode, out.Err = -1, "the agent was stopped while the script was running, so the script was stopped too"
	case err != nil:
		out.ExitCode, out.Err = -1, "could not run the script: "+err.Error()
	case res.TimedOut:
		out.Err = fmt.Sprintf("the script was stopped after %s without finishing", timeout.Round(time.Second))
	}
	return out
}
