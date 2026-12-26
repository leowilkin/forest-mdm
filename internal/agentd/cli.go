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
	plat     platform // nil: the real one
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
	url = fs.String("url", os.Getenv("FOREST_URL"), "address of the Forest server, e.g. https://forest.example.test")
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
	if os.Getenv(scriptEnv) != "" {
		// An update the agent was asked to run as a script: the installer
		// restarts the service, and a stopping service stops its scripts.
		if err := leaveScriptGroup(); err != nil {
			return err
		}
	}
	l := c.layout
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Enroll first: a wrong token or address then changes nothing on this
	// computer. The state directory is made private before anything in it is
	// trusted or written.
	if runtime.GOOS != "windows" {
		if err := ensurePrivateDir(l.StateDir); err != nil {
			return err
		}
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
	name := l.Bin
	if linkBinary(l) {
		name = filepath.Base(l.Link)
	} else if runtime.GOOS == "windows" {
		name = `& "` + l.Bin + `"`
	}
	if err := serviceInstall(l); err != nil {
		if errors.Is(err, errNoServiceManager) {
			c.say("The agent is installed at %s and enrolled, but %v, so it was not set up to start by itself.", l.Bin, err)
			c.say("Start it from your init system with:  %s run --service", l.Bin)
			return nil
		}
		return fmt.Errorf("the agent is enrolled but its service could not be installed: %w", err)
	}
	c.say("The Forest agent %s is installed and running. Check it any time with: %s status", Version, name)
	return nil
}

// installBinary puts the running program at dst, replacing an older copy.
// dst must be in a directory only root or administrators can write to: the
// service runs this file with full rights.
func installBinary(dst string) error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	if a, err := filepath.EvalSymlinks(src); err == nil {
		src = a
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := requireTrustedDir(dir); err != nil {
		return err
	}
	if s1, err := os.Stat(src); err == nil {
		if s2, err := os.Lstat(dst); err == nil && os.SameFile(s1, s2) {
			return nil // already running from the installed place
		}
	}
	if runtime.GOOS == "windows" {
		// Windows cannot replace a running program. Everywhere else the new
		// file is moved over the old one while the service keeps running: an
		// installer started by the agent itself (an update sent as a script)
		// would be stopped together with the service.
		serviceStop()
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(dir, ".forest-agent-*") // new file, random name, 0600
	if err != nil {
		return err
	}
	tmp := out.Name()
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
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
	return nil
}

// linkBinary makes l.Link point at the installed program so `forest-agent`
// works at a prompt. It reports whether the link is in place. The link is
// only made in a directory that root alone can write to, and never replaces
// a real file someone else put there.
func linkBinary(l Layout) bool {
	if l.Link == "" {
		return false
	}
	dir := filepath.Dir(l.Link)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() || requireTrustedDir(dir) != nil {
		return false
	}
	if st, err := os.Lstat(l.Link); err == nil {
		if st.Mode()&os.ModeSymlink == 0 {
			return false
		}
		if target, _ := os.Readlink(l.Link); target == l.Bin {
			return true
		}
		if os.Remove(l.Link) != nil {
			return false
		}
	}
	return os.Symlink(l.Bin, l.Link) == nil
}

// unlinkBinary removes the link linkBinary made, and nothing else.
func unlinkBinary(l Layout) {
	if l.Link == "" {
		return
	}
	if st, err := os.Lstat(l.Link); err == nil && st.Mode()&os.ModeSymlink != 0 {
		if target, _ := os.Readlink(l.Link); target == l.Bin {
			_ = os.Remove(l.Link)
		}
	}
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
		o := Options{StateDir: *dir, Log: log}
		if *service {
			o.OnUnenroll = func() error { return serviceRemoveSelf(c.layout) }
		}
		return runLoop(ctx, o, *service)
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
// has been enrolled again by the installer.
var dormantCheck = 30 * time.Second

// An agent the server turned away asks the server again now and then: first
// after an hour, then less often, at most once a day. If the answer was a
// mistake (a restored database, a server pointed at the wrong one), the fleet
// comes back by itself instead of needing a visit to every computer.
var (
	dormantAskFirst = time.Hour
	dormantAskMax   = 24 * time.Hour
)

// askAgain asks the server whether a computer it turned away is enrolled
// after all, and retries undoing settings that could not be put back. It
// reports whether the agent should start working again.
func askAgain(ctx context.Context, o Options) bool {
	st, err := loadState(o.StateDir)
	if err != nil || !st.Unenrolled || st.InstallID == "" || st.Secret == "" {
		return false
	}
	retryUndo(ctx, o)
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := newClient(st.ServerURL, st.InstallID, st.Secret).status(sctx); err != nil {
		return false // still turned away, or no answer: stay idle
	}
	// The installer may have enrolled the computer in the meantime.
	now, err := loadState(o.StateDir)
	if err != nil || !now.Unenrolled || now.Secret != st.Secret {
		return err == nil && now.Enrolled()
	}
	now.Unenrolled = false
	if err := saveState(o.StateDir, now); err != nil {
		o.Log.Error("the server knows this computer again, but the enrollment could not be saved", "err", err)
		return false
	}
	o.Log.Info("the server knows this computer again; the agent goes back to work")
	return true
}

// retryUndo tries again to put back settings an earlier attempt could not.
func retryUndo(ctx context.Context, o Options) (left []string) {
	ps := loadPolicyStore(filepath.Join(o.StateDir, policyFile))
	if len(ps.Memory) == 0 {
		return nil
	}
	plat := o.plat
	if plat == nil {
		plat = newPlatform(&osHost{tmpDir: filepath.Join(o.StateDir, "tmp")})
	}
	left = undoSettings(ctx, &Agent{log: o.Log, plat: plat}, ps)
	if len(left) == 0 {
		_ = os.Remove(filepath.Join(o.StateDir, policyFile))
	}
	return left
}

// runLoop runs the agent until ctx ends. As a service it never exits just
// because the computer is not enrolled: it waits until `forest-agent install`
// enrolls it again, or until the server, asked now and then, knows it again.
// A service that exited would be restarted by some service managers, again
// and again.
func runLoop(ctx context.Context, o Options, service bool) error {
	dir, log := o.StateDir, o.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
		o.Log = log
	}
	dormant := false
	var nextAsk time.Time
	askEvery := dormantAskFirst
	for {
		st, err := loadState(dir)
		if err == nil && st.Enrolled() {
			dormant = false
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
			askEvery = dormantAskFirst
			nextAsk = time.Now().Add(jitter(askEvery))
			if err != nil && !errors.Is(err, errNoState) {
				log.Error("cannot read the enrollment; waiting", "err", err)
			} else {
				log.Warn("this computer is not enrolled; the agent is idle until `forest-agent install` enrolls it again")
			}
		}
		if err == nil && st.Unenrolled && !time.Now().Before(nextAsk) {
			if askAgain(ctx, o) {
				continue
			}
			askEvery = min(askEvery*2, dormantAskMax)
			nextAsk = time.Now().Add(jitter(askEvery))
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
	// Settings are put back whether or not the computer is still enrolled:
	// an earlier unenrollment may have left some it could not undo.
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	if left := retryUndo(ctx, Options{StateDir: *dir, Log: quiet, plat: c.plat}); len(left) > 0 {
		// The agent's memory of these goes with the state directory, so the
		// person removing it is told exactly what is left to do.
		c.say("These settings could not be put back to what they were before the agent changed them:")
		for _, l := range left {
			c.say("  %s", l)
		}
		c.say("Put them back by hand if you want the previous values; the agent is removed all the same.")
	}
	if st, err := loadState(*dir); err == nil && st.Enrolled() {
		if err := newClient(st.ServerURL, st.InstallID, st.Secret).leave(ctx); err != nil && !isUnenrolled(err) {
			c.say("The server could not be told (%v). Remove this computer in the Forest console.", err)
		} else {
			c.say("The server was told; this computer is marked as unenrolled there.")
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
		unlinkBinary(c.layout)
		if err := removeOwnBinary(c.layout.Bin); err != nil && !os.IsNotExist(err) {
			return err
		}
		if runtime.GOOS != "darwin" {
			// %ProgramFiles%\Forest or /opt/forest-agent, when empty. On macOS
			// the program sits in a directory that belongs to the system.
			_ = os.Remove(filepath.Dir(c.layout.Bin))
		}
	}
	c.say("The Forest agent was removed from this computer.")
	return nil
}
