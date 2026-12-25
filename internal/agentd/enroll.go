package agentd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"forestmdm/internal/agentd/wire"
)

// EnrollOptions is what enrolling a computer needs.
type EnrollOptions struct {
	ServerURL string
	Token     string // enrollment token; not needed when the computer is still enrolled
	StateDir  string
	// Say receives the lines a person running the installer should read.
	Say func(format string, args ...any)

	plat platform
}

// EnrollResult says what Enroll did.
type EnrollResult struct {
	State *State
	// Kept is true when the computer was already enrolled with this server
	// and nothing was changed (an upgrade in place).
	Kept bool
	// NewRecord is true when the server refused the stored install id and
	// the computer was enrolled as a new device.
	NewRecord bool
}

// Enroll makes sure this computer is enrolled with the server and the state
// directory holds its credentials.
//
// A computer that is already enrolled stays exactly as it is: the install id
// and the secret are kept, so running the installer again upgrades the agent
// without creating a second device. When the server no longer accepts the
// stored credentials, the agent enrolls again under the same install id and
// proves that the id is its own with the secret it still holds.
func Enroll(ctx context.Context, o EnrollOptions) (*EnrollResult, error) {
	say := o.Say
	if say == nil {
		say = func(string, ...any) {}
	}
	server, err := normalizeServerURL(o.ServerURL)
	if err != nil {
		return nil, err
	}
	st, err := loadState(o.StateDir)
	switch {
	case errors.Is(err, errNoState):
		st = nil
	case errors.Is(err, os.ErrPermission):
		return nil, fmt.Errorf("cannot read the enrollment in %s; run this command as %s", o.StateDir, adminName)
	case err != nil:
		// Damaged beyond reading: the secret is lost, so this is a new install.
		say("%v. Enrolling this computer again as a new device.", err)
		st = nil
	}
	if st != nil && (st.InstallID == "" || st.Secret == "") {
		st = nil
	}
	if st != nil && st.ServerURL != server {
		return nil, fmt.Errorf("this computer is enrolled with %s. Run `forest-agent uninstall` first if it should move to %s", st.ServerURL, server)
	}

	if st != nil && !st.Unenrolled {
		err := newClient(server, st.InstallID, st.Secret).status(ctx)
		switch {
		case err == nil:
			say("This computer is already enrolled; its enrollment was kept.")
			return &EnrollResult{State: st, Kept: true}, nil
		case isUnenrolled(err):
			// fall through and enroll again
		default:
			// Not an answer about the enrollment (network down, server
			// restarting): what is stored stays.
			say("The server could not be asked about the existing enrollment (%v); it was kept.", err)
			return &EnrollResult{State: st, Kept: true}, nil
		}
	}

	if o.Token == "" {
		return nil, errors.New("an enrollment token is needed. Create one in the Forest console under Enrollment, then pass it with --token")
	}
	plat := o.plat
	if plat == nil {
		plat = newPlatform(&osHost{tmpDir: filepath.Join(o.StateDir, "tmp")})
	}
	ictx, cancel := context.WithTimeout(ctx, 40*time.Second)
	id := safely(nil, "identity", Identity{}, func() Identity { return plat.Identity(ictx) })
	cancel()
	hostname, _ := os.Hostname()
	req := wire.EnrollRequest{Token: o.Token, InstallID: newInstallID(), Platform: plat.OS(), Hostname: hostname,
		Serial: id.Serial, HardwareUUID: id.HardwareUUID, Model: id.Model, Manufacturer: id.Manufacturer, AgentVersion: Version}
	if st != nil {
		req.InstallID, req.PreviousSecret = st.InstallID, st.Secret
	}
	res := &EnrollResult{}
	cl := newClient(server, "", "")
	resp, err := cl.enroll(ctx, req)
	if isAlreadyEnrolled(err) && st != nil {
		// The server knows this install id but not the secret stored here.
		// Start over once under a new id; never retry beyond that.
		say("The server did not accept this computer's stored identity, so it was enrolled as a new device. " +
			"The old record stays in Forest until an administrator removes or merges it.")
		req.InstallID, req.PreviousSecret = newInstallID(), ""
		res.NewRecord = true
		resp, err = cl.enroll(ctx, req)
	}
	if err != nil {
		var se *serverError
		if errors.As(err, &se) && se.Message != "" {
			return nil, errors.New(se.Message)
		}
		return nil, err
	}
	res.State = &State{ServerURL: server, InstallID: req.InstallID, DeviceID: resp.DeviceID, Secret: resp.Secret, EnrolledAt: time.Now().UTC()}
	if err := saveState(o.StateDir, res.State); err != nil {
		return nil, fmt.Errorf("the server enrolled this computer but the enrollment could not be saved in %s: %w", o.StateDir, err)
	}
	if res.NewRecord {
		_ = os.Remove(filepath.Join(o.StateDir, policyFile)) // a new device starts with no policy history
		_ = os.Remove(filepath.Join(o.StateDir, appsFile))
	}
	return res, nil
}
