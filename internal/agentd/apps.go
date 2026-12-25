package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/core"
)

// Library apps. The server sends the full set of apps a computer should have
// with its policies; the agent downloads each version, checks it against the
// SHA-256 the server sent, installs it and checks the result. An app is
// checked again on every verify pass and put back if someone removed it or
// changed its version. An app that leaves the set stays installed.

const (
	appsFile        = "apps.json"
	appMaxAttempts  = 3
	appInstallLimit = 45 * time.Minute // download and install of one version
)

var appRetryAfter = time.Hour

// appInstaller is a platform that can install library apps (macOS).
type appInstaller interface {
	// AppInstalled reports whether the computer has the version, and what it found.
	AppInstalled(ctx context.Context, app wire.App, rec *appRecord) (bool, string)
	// InstallApp installs the downloaded file. It may note in rec where an
	// app from an image Forest could not read ended up.
	InstallApp(ctx context.Context, app wire.App, file string, rec *appRecord) error
}

// appRecord is where the computer stands with one app.
type appRecord struct {
	VersionID string    `json:"version_id"`
	Status    string    `json:"status"` // core.AppInstalling, core.AppInstalled, core.AppFailed, or "" before the first look
	Detail    string    `json:"detail,omitempty"`
	Attempts  int       `json:"attempts,omitempty"` // failed installs of this version in a row
	TriedAt   time.Time `json:"tried_at,omitzero"`
	// Installed is set when the installer finished for this version, which
	// is how a package that puts no app in /Applications is checked.
	Installed bool `json:"installed,omitempty"`
	// Path is where the app from an image Forest could not read was copied.
	Path string `json:"path,omitempty"`
}

type appStore struct {
	Apps  []wire.App                `json:"apps"`
	State map[string]*appRecord     `json:"state,omitempty"`
	Sent  map[string]wire.AppReport `json:"sent,omitempty"`

	path       string
	verifiedAt time.Time
}

func loadAppStore(path string) *appStore {
	s := &appStore{path: path}
	_ = readJSONFile(path, s) // missing or damaged: the server sends the set again with the policies
	s.path = path
	if s.State == nil {
		s.State = map[string]*appRecord{}
	}
	if s.Sent == nil {
		s.Sent = map[string]wire.AppReport{}
	}
	return s
}

func (s *appStore) save() error { return writeJSONFile(s.path, s) }

func appDue(rec *appRecord, now time.Time) bool {
	switch rec.Status {
	case "", core.AppInstalling, core.AppInstalled:
		// Never tried, cut short, or installed once and gone since.
		return true
	}
	return rec.Attempts < appMaxAttempts && now.Sub(rec.TriedAt) >= appRetryAfter
}

// applyApps brings the library apps in line with the set the server sent
// (newSet), or checks them again (newSet nil).
func (a *Agent) applyApps(ctx context.Context, newSet *[]wire.App) {
	a.work.Lock()
	defer a.work.Unlock()
	s := a.apps
	now := time.Now()
	if newSet != nil {
		s.Apps = *newSet
	} else if !s.verifiedAt.IsZero() && now.Sub(s.verifiedAt) < a.o.t.verifyEvery {
		return
	}
	if len(s.Apps) == 0 && len(s.State) == 0 {
		s.verifiedAt = now
		return
	}
	inst, _ := a.plat.(appInstaller)
	live := map[string]bool{}
	for _, app := range s.Apps {
		if ctx.Err() != nil {
			break
		}
		live[app.ID] = true
		rec := s.State[app.ID]
		if rec == nil || rec.VersionID != app.VersionID {
			rec = &appRecord{VersionID: app.VersionID}
			s.State[app.ID] = rec
		}
		if inst == nil || (app.Kind != "pkg" && app.Kind != "dmg") {
			rec.Status, rec.Detail = core.AppFailed, "this agent cannot install this kind of app on this computer"
			continue
		}
		have, detail := a.appInstalled(ctx, inst, app, rec)
		if have {
			rec.Status, rec.Detail, rec.Attempts = core.AppInstalled, detail, 0
			continue
		}
		if !appDue(rec, now) {
			continue
		}
		rec.Status, rec.Detail = core.AppInstalling, "downloading and installing"
		s.Sent[app.ID] = appReport(app, rec)
		a.saveApps()
		a.queueAppReports(map[string]wire.AppReport{app.ID: s.Sent[app.ID]})
		a.log.Info("installing app", "app", app.Name, "version", app.Label)
		err := a.installApp(ctx, inst, app, rec)
		if ctx.Err() != nil {
			break // stopping: left as installing, so the next start tries again
		}
		rec.TriedAt = time.Now().UTC()
		if err == nil {
			rec.Installed = true
			if have, detail = a.appInstalled(ctx, inst, app, rec); have {
				rec.Status, rec.Detail, rec.Attempts = core.AppInstalled, detail, 0
				a.log.Info("app installed", "app", app.Name, "version", app.Label)
				continue
			}
			err = errors.New("the installer finished, but " + detail)
		}
		rec.Status, rec.Attempts, rec.Installed = core.AppFailed, rec.Attempts+1, false
		rec.Detail = err.Error()
		if rec.Attempts >= appMaxAttempts {
			rec.Detail += fmt.Sprintf(" (failed %d times; the agent tries again when a new version is uploaded)", rec.Attempts)
		} else {
			rec.Detail += " (the agent tries again in an hour)"
		}
		a.log.Warn("app install failed", "app", app.Name, "version", app.Label, "err", rec.Detail)
	}
	if ctx.Err() == nil {
		for id := range s.State {
			if !live[id] {
				delete(s.State, id)
				delete(s.Sent, id)
			}
		}
		s.verifiedAt = now
	}
	send := map[string]wire.AppReport{}
	for _, app := range s.Apps {
		rec := s.State[app.ID]
		if rec == nil || rec.Status == "" {
			continue
		}
		r := appReport(app, rec)
		if prev, ok := s.Sent[app.ID]; newSet != nil || !ok || prev != r {
			send[app.ID] = r
			s.Sent[app.ID] = r // queued reports reach the server: the outbox keeps them until it answers
		}
	}
	a.saveApps()
	a.queueAppReports(send)
}

func appReport(app wire.App, rec *appRecord) wire.AppReport {
	return wire.AppReport{ID: app.ID, VersionID: app.VersionID, Status: rec.Status, Detail: rec.Detail}
}

func (a *Agent) saveApps() {
	if err := a.apps.save(); err != nil {
		a.log.Error("cannot save the app state", "err", err)
	}
}

// appInstalled asks the platform and keeps a surprise there from stopping the pass.
func (a *Agent) appInstalled(ctx context.Context, inst appInstaller, app wire.App, rec *appRecord) (have bool, detail string) {
	defer func() {
		if r := recover(); r != nil {
			have, detail = false, fmt.Sprintf("the agent hit an internal error: %v", r)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return inst.AppInstalled(ctx, app, rec)
}

func (a *Agent) installApp(ctx context.Context, inst appInstaller, app wire.App, rec *appRecord) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the agent hit an internal error: %v", r)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, appInstallLimit)
	defer cancel()
	dir, err := os.MkdirTemp(filepath.Join(a.dir, "tmp"), "app-")
	if err != nil {
		if err := os.MkdirAll(filepath.Join(a.dir, "tmp"), 0o700); err != nil {
			return fmt.Errorf("could not make room for the download: %v", err)
		}
		if dir, err = os.MkdirTemp(filepath.Join(a.dir, "tmp"), "app-"); err != nil {
			return fmt.Errorf("could not make room for the download: %v", err)
		}
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "download."+app.Kind)
	if err := a.download(ctx, app, file); err != nil {
		return err
	}
	return inst.InstallApp(ctx, app, file, rec)
}

// download fetches a version and checks it against the size and SHA-256 the
// server sent over the authenticated check-in, so the download link itself
// needs no credentials and no trust.
func (a *Agent) download(ctx context.Context, app wire.App, file string) error {
	u, err := url.Parse(app.URL)
	if err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && strings.HasPrefix(a.st.ServerURL, "http://"))) {
		return errors.New("the server sent a download link that is not https")
	}
	if app.Size <= 0 || len(app.SHA256) != 64 {
		return errors.New("the server sent no size or checksum for the download")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	resp, err := a.cl.http.Do(req)
	if err != nil {
		// Not the URL: its token is the download's credential.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("could not download the app: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("could not download the app: the server answered %s", resp.Status)
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, app.Size+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return fmt.Errorf("could not download the app: %v", err)
	case n != app.Size:
		return fmt.Errorf("the download has %d bytes, not the %d the server announced", n, app.Size)
	case hex.EncodeToString(h.Sum(nil)) != strings.ToLower(app.SHA256):
		return errors.New("the download does not match the checksum the server sent; it was not installed")
	}
	return nil
}

func (a *Agent) queueAppReports(reports map[string]wire.AppReport) {
	if len(reports) == 0 {
		return
	}
	a.mu.Lock()
	if a.out.apps == nil {
		a.out.apps = map[string]wire.AppReport{}
	}
	for id, r := range reports {
		a.out.apps[id] = r
	}
	a.mu.Unlock()
	a.signal(a.flush)
}

// appsPolicyReport is what a policy's apps section comes to on this computer.
// The caller holds a.work.
func (a *Agent) appsPolicyReport(spec *core.PolicySpec) (string, bool) {
	ok := true
	var parts []string
	if s := spec.Apps; s != nil {
		byID := map[string]wire.App{}
		for _, app := range a.apps.Apps {
			byID[app.ID] = app
		}
		for _, ref := range s.Required {
			if ref.AppID == "" {
				ok = false
				parts = append(parts, firstNonEmpty(ref.Name, ref.ID)+": the agent installs only apps from the Forest app library")
				continue
			}
			app, known := byID[ref.AppID]
			rec := a.apps.State[ref.AppID]
			switch {
			case !known:
				ok = false
				parts = append(parts, firstNonEmpty(ref.Name, ref.ID)+": not sent to this computer (not a Mac package or disk image)")
			case rec == nil || rec.Status == "":
				ok = false
				parts = append(parts, app.Name+": waiting to install")
			case rec.Status == core.AppInstalled:
				parts = append(parts, app.Name+" "+app.Label+" installed")
			default:
				ok = false
				parts = append(parts, app.Name+": "+rec.Detail)
			}
		}
		if len(s.Blocked) > 0 {
			ok = false
			parts = append(parts, "blocking apps: the agent cannot block apps on a Mac")
		}
	}
	if len(parts) == 0 {
		return "nothing to install", true
	}
	return strings.Join(parts, ", "), ok
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
