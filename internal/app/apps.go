package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"syscall"
	"time"

	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

// MaxAppSize is the largest app file Forest accepts.
const MaxAppSize int64 = 4 << 30

// AppDetails is what the administrator says about a Mac disk image Forest
// cannot read (compressed with LZFSE or LZMA, or encrypted). It is ignored
// for every file Forest can read.
type AppDetails struct {
	Identifier, Version, Build, Name string
}

// AddAppVersion stores an uploaded app file, reads what it is, and adds it to
// the library as a new version (creating the app on its first upload).
// Devices that should have the app are woken so they move to it.
func (a *App) AddAppVersion(ctx context.Context, fileName string, r io.Reader, details AppDetails) (*core.App, *core.AppVersion, error) {
	fileName = path.Base(strings.ReplaceAll(strings.TrimSpace(fileName), `\`, "/"))
	if fileName == "." || fileName == "/" || fileName == "" {
		fileName = "app.ipa"
	}
	kind := strings.TrimPrefix(strings.ToLower(path.Ext(fileName)), ".")
	if kind == "mpkg" {
		kind = core.AppKindPKG // a flat .mpkg is a product archive like any other
	}
	switch kind {
	case core.AppKindIPA, core.AppKindAPK, core.AppKindPKG, core.AppKindDMG:
	case "aab":
		return nil, nil, op.Invalid("file", "this is an Android App Bundle, which only Google Play can install. Build an APK instead (Build, Generate Signed App Bundle or APK, APK)")
	case "zip":
		return nil, nil, op.Invalid("file", "Forest does not unpack zip files. Upload the app inside as a disk image (.dmg) or package (.pkg); hdiutil create -srcfolder Example.app Example.dmg makes an image")
	default:
		return nil, nil, op.Invalid("file", "Forest accepts iPhone and iPad apps (.ipa), Android apps (.apk), and Mac packages (.pkg) and disk images (.dmg)")
	}
	blobID := NewID()
	size, sum, err := a.Store.WriteBlob(ctx, blobID, r, MaxAppSize)
	if errors.Is(err, store.ErrTooLarge) {
		return nil, nil, op.Errorf(413, "too_large", "the file is larger than %d GB", MaxAppSize>>30)
	}
	if err != nil {
		return nil, nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = a.Store.DeleteBlob(context.WithoutCancel(ctx), blobID)
		}
	}()
	if size == 0 {
		return nil, nil, op.Invalid("file", "the file is empty")
	}
	blob, err := a.Store.OpenBlob(ctx, blobID)
	if err != nil {
		return nil, nil, err
	}
	u, err := readUpload(kind, blob, size, details)
	if err != nil {
		var oe *op.Error
		if errors.As(err, &oe) {
			return nil, nil, oe
		}
		return nil, nil, op.Invalid("file", "%s", err.Error())
	}
	now := core.Now()
	x, err := a.Store.AppByIdentifier(ctx, kind, u.Identifier)
	switch {
	case errors.Is(err, store.ErrNotFound):
		x = &core.App{ID: NewID(), Kind: kind, Identifier: u.Identifier, Name: u.Identifier, CreatedAt: now}
	case err != nil:
		return nil, nil, err
	default:
		versions, err := a.Store.AppVersions(ctx, x.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, v := range versions {
			if v.Version == u.Version && v.Build == u.Build {
				return nil, nil, op.Conflict("%s %s is already in the library. %s and upload again", x.Name, v.Label, u.raiseBuild)
			}
		}
		if kind == core.AppKindAPK && len(versions) > 0 && versions[0].Signing != nil && u.Signing != nil &&
			versions[0].Signing.CertSHA256 != u.Signing.CertSHA256 {
			return nil, nil, op.Conflict("this APK is signed with a different certificate than %s %s in the library, and Android refuses to update an app to a build with another signature. Sign it with the same key, or delete the app from the library first (devices then need the old app removed)", x.Name, versions[0].Label)
		}
	}
	if u.Name != "" {
		x.Name = u.Name
	}
	x.Platforms, x.UpdatedAt = u.Platforms, now
	v := &core.AppVersion{ID: NewID(), AppID: x.ID, Version: u.Version, Build: u.Build, MinOS: u.MinOS,
		FileName: fileName, Size: size, SHA256: sum, Signing: u.Signing, Mac: u.Mac, CreatedAt: now}
	v.Label = core.AppVersionLabel(v.Version, v.Build)
	if err := a.Store.AddAppVersion(ctx, x, v, blobID); err != nil {
		return nil, nil, err
	}
	keep = true
	x.Latest = v
	a.AppsChanged(ctx, x.ID)
	return x, v, nil
}

// upload is what Forest read out of an app file, whatever its kind.
type upload struct {
	Identifier, Name, Version, Build, MinOS string
	Platforms                               []core.Platform
	Signing                                 *core.AppSigning
	Mac                                     *core.MacContents
	raiseBuild                              string // how to make the next upload a new version
}

func readUpload(kind string, r io.ReaderAt, size int64, details AppDetails) (u *upload, err error) {
	// The parsers read untrusted files; a bug in one must fail the upload,
	// not the server.
	defer func() {
		if p := recover(); p != nil {
			u, err = nil, fmt.Errorf("Forest could not read this file; it may be damaged. Build it again and upload the new file")
		}
	}()
	switch kind {
	case core.AppKindPKG:
		info, err := readPkg(r, size)
		if err != nil {
			return nil, err
		}
		return &upload{Identifier: info.Identifier, Name: info.Name, Version: info.Version, Build: info.Build,
			MinOS: info.MinOS, Platforms: []core.Platform{core.MacOS}, Signing: info.Signing, Mac: info.Contents,
			raiseBuild: "Give the package a new version (pkgbuild or productbuild --version)"}, nil
	case core.AppKindDMG:
		return readDMGUpload(r, size, details)
	}
	if kind == core.AppKindAPK {
		info, err := readAPK(r, size)
		if err != nil {
			return nil, err
		}
		return &upload{Identifier: info.Package, Name: info.Name, Version: info.VersionName, Build: info.VersionCode,
			MinOS: info.MinSDK, Platforms: []core.Platform{core.Android}, Signing: info.Signing,
			raiseBuild: "Raise versionCode in the app's build.gradle"}, nil
	}
	info, err := readIPA(r, size, time.Now())
	if err != nil {
		return nil, err
	}
	return &upload{Identifier: info.Identifier, Name: info.Name, Version: info.Version, Build: info.Build,
		MinOS: info.MinOS, Platforms: info.Platforms, Signing: info.Signing,
		raiseBuild: "Raise the build number (CFBundleVersion) in Xcode"}, nil
}

func readDMGUpload(r io.ReaderAt, size int64, d AppDetails) (*upload, error) {
	const raise = "Raise the app's version (CFBundleShortVersionString or CFBundleVersion)"
	info, err := readDMG(r, size)
	var unread *dmgUnreadable
	switch {
	case errors.As(err, &unread):
		d.Identifier, d.Version = strings.TrimSpace(d.Identifier), strings.TrimSpace(d.Version)
		if d.Identifier == "" || d.Version == "" {
			e := op.Errorf(422, "details_needed", "%s. Give the bundle identifier and version of the app (or package) in the image, and upload it again", unread.reason)
			e.Fields = map[string]string{"identifier": "the bundle identifier, e.g. com.example.app", "version": "the version, e.g. 1.2"}
			return nil, e
		}
		return &upload{Identifier: d.Identifier, Name: strings.TrimSpace(d.Name), Version: d.Version, Build: strings.TrimSpace(d.Build),
			Platforms: []core.Platform{core.MacOS}, Mac: &core.MacContents{Image: &core.MacImage{Read: false}},
			raiseBuild: "Give the new version a different version number"}, nil
	case err != nil:
		return nil, err
	}
	return &upload{Identifier: info.Identifier, Name: info.Name, Version: info.Version, Build: info.Build,
		MinOS: info.MinOS, Platforms: []core.Platform{core.MacOS}, Signing: info.Signing, Mac: info.Contents, raiseBuild: raise}, nil
}

// AppTarget is a library app a device should have, at the version it should have.
type AppTarget struct {
	App     *core.App
	Version *core.AppVersion
	Pinned  bool
	Kiosk   bool // the app is a kiosk app on this device
}

// DesiredApps returns the library apps a channel should install on a device:
// every app a desired policy lists under apps.required or as an enabled kiosk
// app, for the device's platform. When policies disagree on the version, the
// highest-priority policy wins.
func (a *App) DesiredApps(ctx context.Context, deviceID, channel string) ([]AppTarget, error) {
	d, err := a.Store.Device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	desired, err := a.DesiredPolicies(ctx, deviceID, channel)
	if err != nil {
		return nil, err
	}
	seen := map[string]int{}
	var out []AppTarget
	add := func(ref core.AppRef, kiosk bool) error {
		if ref.AppID == "" {
			return nil
		}
		if i, ok := seen[ref.AppID]; ok {
			out[i].Kiosk = out[i].Kiosk || kiosk
			return nil
		}
		x, err := a.Store.App(ctx, ref.AppID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !contains(x.Platforms, d.Platform) {
			return nil
		}
		t := AppTarget{App: x, Version: x.Latest, Kiosk: kiosk}
		if ref.VersionID != "" {
			v, err := a.Store.AppVersion(ctx, ref.VersionID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if err == nil && v.AppID == x.ID {
				t.Version, t.Pinned = v, true
			}
		}
		if t.Version == nil {
			return nil
		}
		seen[ref.AppID] = len(out)
		out = append(out, t)
		return nil
	}
	for _, p := range desired {
		if s := p.Spec.Apps; s != nil {
			for _, ref := range s.Required {
				if err := add(ref, false); err != nil {
					return nil, err
				}
			}
		}
		if k := p.Spec.Kiosk; k != nil && k.Enabled {
			for _, ref := range k.Apps {
				if err := add(ref, true); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// ReportAppInstall records where a device stands with a library app.
func (a *App) ReportAppInstall(ctx context.Context, deviceID, appID, versionID, status, detail string) error {
	return a.Store.SetAppInstall(ctx, core.AppInstall{DeviceID: deviceID, AppID: appID, VersionID: versionID,
		Status: status, Detail: detail, UpdatedAt: core.Now()})
}

// AppsChanged wakes every device whose policies list the app, so its channel
// installs the version it should now have.
func (a *App) AppsChanged(ctx context.Context, appID string) {
	devs, _, err := a.Store.Devices(ctx, store.DeviceFilter{Status: core.DeviceEnrolled})
	if err != nil {
		a.Log.Error("apps changed", "err", err)
		return
	}
	for _, d := range devs {
		pols, err := a.Store.PoliciesForDevice(ctx, d.ID)
		if err != nil {
			a.Log.Error("apps changed", "device", d.ID, "err", err)
			continue
		}
		if !policiesUseApp(pols, appID) {
			continue
		}
		for i := range d.Channels {
			l := &d.Channels[i]
			if ch := a.Channel(l.Channel); ch != nil && contains(ch.Info().Settings[d.Platform], "apps") {
				a.notify(ctx, ch, d, l)
			}
		}
	}
}

func policiesUseApp(pols []*core.Policy, appID string) bool {
	for _, p := range pols {
		var refs []core.AppRef
		if p.Spec.Apps != nil {
			refs = append(refs, p.Spec.Apps.Required...)
		}
		if p.Spec.Kiosk != nil && p.Spec.Kiosk.Enabled {
			refs = append(refs, p.Spec.Kiosk.Apps...)
		}
		for _, r := range refs {
			if r.AppID == appID {
				return true
			}
		}
	}
	return false
}

// ResolveAppRefs checks the library apps a policy names and fills in what
// channels need from them (platform, identifier, name).
func (a *App) ResolveAppRefs(ctx context.Context, spec *core.PolicySpec) error {
	resolve := func(field string, refs []core.AppRef) error {
		for i := range refs {
			r := &refs[i]
			if r.AppID == "" {
				if r.VersionID != "" {
					return op.Invalid(field, "version_id needs app_id")
				}
				continue
			}
			x, err := a.Store.App(ctx, r.AppID)
			if errors.Is(err, store.ErrNotFound) {
				return op.Invalid(field, "no app with id %s in the app library", r.AppID)
			}
			if err != nil {
				return err
			}
			if r.VersionID != "" {
				v, err := a.Store.AppVersion(ctx, r.VersionID)
				if errors.Is(err, store.ErrNotFound) || (err == nil && v.AppID != x.ID) {
					return op.Invalid(field, "%s has no version with id %s", x.Name, r.VersionID)
				}
				if err != nil {
					return err
				}
			}
			r.ID, r.Name, r.URL = x.Identifier, x.Name, ""
			if len(x.Platforms) > 0 {
				r.Platform = x.Platforms[0]
			}
		}
		return nil
	}
	if s := spec.Apps; s != nil {
		if err := resolve("spec.apps.required", s.Required); err != nil {
			return err
		}
		for _, r := range s.Blocked {
			if r.AppID != "" {
				return op.Invalid("spec.apps.blocked", "block an app by its identifier, not by a library app_id")
			}
		}
	}
	if k := spec.Kiosk; k != nil {
		if err := resolve("spec.kiosk.apps", k.Apps); err != nil {
			return err
		}
	}
	return nil
}

// ---- downloads ----

// AppDownloadToken is the secret part of a version's download URLs. Devices
// fetch app files without console credentials (the iOS installer presents no
// device identity), so the URL itself is the credential: it can only be made
// with the instance key, and it names one version.
func (a *App) AppDownloadToken(versionID string) string {
	m := hmac.New(sha256.New, a.key[:])
	m.Write([]byte("forest app download\x00" + versionID))
	return hex.EncodeToString(m.Sum(nil))
}

// AppDownloadURL is where a device downloads a version's file.
func (a *App) AppDownloadURL(ctx context.Context, v *core.AppVersion) string {
	return a.PublicURL(ctx) + "/dl/apps/" + v.ID + "/" + a.AppDownloadToken(v.ID) + "/" + url.PathEscape(v.FileName)
}

// ServeAppDownload answers GET /dl/apps/{version}/{token}/{file}.
func (a *App) ServeAppDownload(w http.ResponseWriter, r *http.Request) {
	id, tok := r.PathValue("version"), r.PathValue("token")
	if !hmac.Equal([]byte(tok), []byte(a.AppDownloadToken(id))) {
		http.Error(w, "This download link is not valid.", http.StatusNotFound)
		return
	}
	ctx := r.Context()
	v, err := a.Store.AppVersion(ctx, id)
	if err != nil {
		http.Error(w, "This app version is no longer in the library.", http.StatusNotFound)
		return
	}
	blobID, err := a.Store.AppVersionBlob(ctx, id)
	var blob *store.Blob
	if err == nil {
		blob, err = a.Store.OpenBlob(ctx, blobID)
	}
	if err != nil {
		http.Error(w, "This app version is no longer in the library.", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, v.FileName, v.CreatedAt.Time, blob)
}

// ---- fetching from a URL ----

// FetchApp downloads an app file for apps.upload over MCP, where a file
// cannot be streamed. Only HTTPS to public addresses is allowed: the server
// must not become a way to reach its own network.
func (a *App) FetchApp(ctx context.Context, raw string) (io.ReadCloser, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, "", op.Invalid("source_url", "give an https:// link to the file")
	}
	client := a.AppFetchClient
	if client == nil {
		client = publicHTTPClient()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", op.Invalid("source_url", "give an https:// link to the file")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", op.Invalid("source_url", "could not download the file: %v", errors.Unwrap(err))
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, "", op.Invalid("source_url", "the server answered %s; the link must download the file directly, without signing in", resp.Status)
	}
	name := path.Base(resp.Request.URL.Path)
	return resp.Body, name, nil
}

func publicHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || !publicIP(ip) {
			return fmt.Errorf("%s is not a public address", host)
		}
		return nil
	}}
	tr := &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, Proxy: nil}
	return &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" {
			return errors.New("the link redirects away from https")
		}
		return nil
	}}
}

func publicIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	v4 := ip.To4()
	if v4 == nil {
		// Only global unicast IPv6. 6to4 (2002::/16) and Teredo (2001::/32)
		// carry an IPv4 address that could be private; NAT64 (64:ff9b::/96)
		// and the rest fall outside 2000::/3.
		v6 := ip.To16()
		if v6 == nil || v6[0]&0xe0 != 0x20 {
			return false
		}
		if v6[0] == 0x20 && v6[1] == 0x02 {
			return false
		}
		if v6[0] == 0x20 && v6[1] == 0x01 && ((v6[2] == 0 && v6[3] == 0) || (v6[2] == 0x0d && v6[3] == 0xb8)) { // Teredo, 2001:db8::/32
			return false
		}
		return true
	}
	switch {
	case v4[0] == 100 && v4[1]&0xc0 == 64: // carrier-grade NAT
		return false
	case v4[0] == 192 && v4[1] == 0 && v4[2] == 0: // IETF protocol assignments
		return false
	case v4[0] == 198 && v4[1]&0xfe == 18: // benchmarking
		return false
	case v4[0] == 0 || v4[0] >= 240:
		return false
	}
	return true
}
