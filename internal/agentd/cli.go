package agentd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

const usage = `forest-agent keeps this computer in touch with a Forest server.

  forest-agent install --url <server> --token <token>   enroll, install the service and start it
  forest-agent status                                   show whether the agent is enrolled and running
  forest-agent uninstall                                remove the agent and its settings from this computer
  forest-agent version

For testing, without installing anything:

  forest-agent enroll --url <server> --token <token> --state-dir <dir>
  forest-agent run --state-dir <dir>

The token can also be given in the FOREST_TOKEN environment variable, which
keeps it out of the process list.
`

// Main is the forest-agent command. It returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	c := &cli{out: stdout, err: stderr, layout: DefaultLayout(runtime.GOOS)}
	var err error
	switch args[0] {
	case "install":
		err = c.install(args[1:])
	case "enroll":
		err = c.enroll(args[1:])
	case "run":
		err = c.run(args[1:])
	case "status":
		err = c.status(args[1:])
	case "uninstall":
		err = c.uninstall(args[1:])
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "forest-agent", Version)
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
	default:
		fmt.Fprintf(stderr, "forest-agent: there is no %q command.\n\n%s", args[0], usage)
		return 2
	}
	if errors.Is(err, flag.ErrHelp) {
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "forest-agent:", err)
		return 1
	}
	return 0
}

// errNoServiceManager is returned by serviceInstall on a Linux system the
// agent does not know how to start a service on.
var errNoServiceManager = errors.New("this system has neither systemd nor OpenRC")

type cli struct {
	out, err io.Writer
	layout   Layout
}

func (c *cli) say(format string, args ...any) { fmt.Fprintf(c.out, format+"\n", args...) }

func (c *cli) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("forest-agent "+name, flag.ContinueOnError)
	fs.SetOutput(c.err)
	return fs
}

func needAdmin(what string) error {
	if isAdmin() {
		return nil
	}
	if runtime.GOOS == "windows" {
		return fmt.Errorf("%s needs an elevated prompt. Open PowerShell with \"Run as administrator\" and run the command again", what)
	}
	return fmt.Errorf("%s needs root. Run the command again with sudo", what)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func enrollFlags(fs *flag.FlagSet) (url, token *string) {
	url = fs.String("url", os.Getenv("FOREST_URL"), "address of the Forest server, e.g. https://mdm.example.org")
	token = fs.String("token", os.Getenv("FOREST_TOKEN"), "enrollment token from the Forest console")
	return
}

func (c *cli) install(args []string) error {
	fs := c.flags("install")
	url, token := enrollFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *url == "" {
		return errors.New("the server address is missing. Use --url https://your-forest-server")
	}
	if err := needAdmin("Installing the agent"); err != nil {
		return err
	}
	l := c.layout
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Enroll first: a wrong token or address then changes nothing on this computer.
	if err := ensurePrivateDir(l.StateDir); err != nil {
		return err
	}
	if err := secureStateDir(l.StateDir); err != nil {
		return err
	}
	res, err := Enroll(ctx, EnrollOptions{ServerURL: *url, Token: *token, StateDir: l.StateDir, Say: c.say})
	if err != nil {
		return err
	}
	if !res.Kept {
		c.say("Enrolled with %s as device %s.", res.State.ServerURL, res.State.DeviceID)
	}
	if err := installBinary(l.Bin); err != nil {
		return err
	}
	if err := serviceInstall(l); err != nil {
		if errors.Is(err, errNoServiceManager) {
			c.say("The agent is installed at %s and enrolled, but %v, so it was not set up to start by itself.", l.Bin, err)
			c.say("Start it from your init system with:  %s run", l.Bin)
			return nil
		}
		return fmt.Errorf("the agent is enrolled but its service could not be installed: %w", err)
	}
	c.say("The Forest agent %s is installed and running. Check it any time with: forest-agent status", Version)
	return nil
}

// installBinary puts the running program at dst, replacing an older copy.
func installBinary(dst string) error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	if a, err := filepath.EvalSymlinks(src); err == nil {
		src = a
	}
	if b, err := filepath.EvalSymlinks(dst); err == nil && b == src {
		return nil // already running from the installed place
	}
	if s1, err := os.Stat(src); err == nil {
		if s2, err := os.Stat(dst); err == nil && os.SameFile(s1, s2) {
			return nil
		}
	}
	serviceStop() // Windows cannot replace a running program
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(dst)
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("cannot replace %s: %w", dst, err)
	}
	return os.Chmod(dst, 0o755)
}

func (c *cli) enroll(args []string) error {
	fs := c.flags("enroll")
	url, token := enrollFlags(fs)
	dir := fs.String("state-dir", c.layout.StateDir, "directory that holds the enrollment")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *url == "" {
		return errors.New("the server address is missing. Use --url https://your-forest-server")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := Enroll(ctx, EnrollOptions{ServerURL: *url, Token: *token, StateDir: *dir, Say: c.say})
	if err != nil {
		return err
	}
	if !res.Kept {
		c.say("Enrolled with %s as device %s.", res.State.ServerURL, res.State.DeviceID)
	}
	return nil
}

func (c *cli) run(args []string) error {
	fs := c.flags("run")
	dir := fs.String("state-dir", c.layout.StateDir, "directory that holds the enrollment")
	logPath := fs.String("log-file", "", "write the log to this file (kept under 10 MB) instead of standard error")
	service := fs.Bool("service", false, "started by the service manager: stay idle instead of exiting when not enrolled")
	debug := fs.Bool("debug", false, "log more")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var w io.Writer = c.err
	if *logPath != "" {
		lf, err := openLogFile(*logPath, defaultLogSize)
		if err != nil {
			return fmt.Errorf("cannot open the log file: %w", err)
		}
		defer lf.Close()
		w = lf
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))

	loop := func(ctx context.Context) error {
		return runLoop(ctx, *dir, log, *service, func() error { return serviceRemoveSelf(c.layout) })
	}
	if *service {
		if ran, err := runAsService(loop); ran {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return loop(ctx)
}

// dormantCheck is how often an agent that is not enrolled looks whether it
// has been enrolled again.
var dormantCheck = 30 * time.Second

// runLoop runs the agent until ctx ends. As a service it never exits just
// because the computer is not enrolled: it waits, without talking to the
// server, until `forest-agent install` enrolls it again. A service that
// exited would be restarted by some service managers, again and again.
func runLoop(ctx context.Context, dir string, log *slog.Logger, service bool, removeService func() error) error {
	dormant := false
	for {
		st, err := loadState(dir)
		if err == nil && st.Enrolled() {
			dormant = false
			o := Options{StateDir: dir, Log: log}
			if service {
				o.OnUnenroll = removeService
			}
			a, err := New(o)
			if err != nil {
				return err
			}
			err = a.Run(ctx)
			if err == nil || ctx.Err() != nil {
				return nil
			}
			if !errors.Is(err, ErrUnenrolled) {
				return err
			}
			if _, lerr := loadState(dir); errors.Is(lerr, errNoState) {
				return nil // an unenroll command was carried out: the agent is done
			}
			continue
		}
		if !service {
			if err != nil && !errors.Is(err, errNoState) {
				return err
			}
			return errors.New("this computer is not enrolled. Enroll it with: forest-agent install --url <server> --token <token>")
		}
		if !dormant {
			dormant = true
			if err != nil && !errors.Is(err, errNoState) {
				log.Error("cannot read the enrollment; waiting", "err", err)
			} else {
				log.Warn("this computer is not enrolled; the agent is idle until `forest-agent install` enrolls it again")
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(dormantCheck):
		}
	}
}

func (c *cli) status(args []string) error {
	fs := c.flags("status")
	dir := fs.String("state-dir", c.layout.StateDir, "directory that holds the enrollment")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c.say("Version:      %s", Version)
	if *dir == c.layout.StateDir {
		c.say("Service:      %s", serviceState())
	}
	st, err := loadState(*dir)
	switch {
	case errors.Is(err, errNoState):
		c.say("Enrollment:   not enrolled")
		return nil
	case errors.Is(err, os.ErrPermission):
		c.say("Enrollment:   only %s can read it; run this command as %s", adminName, adminName)
		return nil
	case err != nil:
		return err
	}
	if st.Unenrolled {
		c.say("Enrollment:   the server removed this computer; run the install command again to enroll it")
	} else {
		c.say("Enrollment:   enrolled")
	}
	c.say("Server:       %s", st.ServerURL)
	c.say("Device:       %s", st.DeviceID)
	var s Status
	if readJSONFile(filepath.Join(*dir, statusFile), &s) == nil {
		if !s.LastCheckin.IsZero() {
			c.say("Last contact: %s (%s ago)", s.LastCheckin.Local().Format("2006-01-02 15:04:05"), time.Since(s.LastCheckin).Round(time.Second))
		} else {
			c.say("Last contact: none yet")
		}
		if s.LastError != "" && s.LastErrorAt.After(s.LastCheckin) {
			c.say("Last problem: %s (%s)", s.LastError, s.LastErrorAt.Local().Format("2006-01-02 15:04:05"))
		}
	}
	if !st.Unenrolled {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		switch err := newClient(st.ServerURL, st.InstallID, st.Secret).status(ctx); {
		case err == nil:
			c.say("Server says:  enrolled")
		case isUnenrolled(err):
			c.say("Server says:  not enrolled any more")
		default:
			c.say("Server says:  no answer (%v)", err)
		}
	}
	return nil
}

func (c *cli) uninstall(args []string) error {
	fs := c.flags("uninstall")
	dir := fs.String("state-dir", c.layout.StateDir, "directory that holds the enrollment")
	if err := fs.Parse(args); err != nil {
		return err
	}
	system := *dir == c.layout.StateDir
	if system {
		if err := needAdmin("Removing the agent"); err != nil {
			return err
		}
		serviceStop()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if a, err := New(Options{StateDir: *dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}); err == nil {
		a.removePolicies(ctx)
		if a.st.Enrolled() {
			if err := a.cl.leave(ctx); err != nil && !isUnenrolled(err) {
				c.say("The server could not be told (%v). Remove this computer in the Forest console.", err)
			} else {
				c.say("The server was told; this computer is marked as unenrolled there.")
			}
		}
	}
	if system {
		if err := serviceUninstall(c.layout); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(*dir); err != nil {
		return err
	}
	if system {
		if runtime.GOOS == "windows" {
			_ = os.Remove(filepath.Dir(*dir)) // %ProgramData%\Forest, when empty
		}
		if err := removeOwnBinary(c.layout.Bin); err != nil && !os.IsNotExist(err) {
			return err
		}
		if runtime.GOOS == "windows" {
			_ = os.Remove(filepath.Dir(c.layout.Bin))
		}
	}
	c.say("The Forest agent was removed from this computer.")
	return nil
}
