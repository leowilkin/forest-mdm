package api

import (
	"context"
	"io"
	"strings"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
)

func registerApps(a *app.App, r *op.Registry) {
	op.Register(r, op.Meta{ID: "apps.list", Method: "GET", Path: "/apps", Tag: "apps", Role: op.Viewer,
		Summary: "List the app library", Description: "Apps uploaded to Forest, each with its newest version. Put an app on devices by listing its id under apps.required (or kiosk.apps) in a policy."},
		func(ctx context.Context, _ op.Empty) (op.Page[*core.App], error) {
			list, err := a.Store.Apps(ctx)
			if list == nil {
				list = []*core.App{}
			}
			return op.Page[*core.App]{Items: list, Total: len(list)}, err
		})

	op.Register(r, op.Meta{ID: "apps.get", Method: "GET", Path: "/apps/{id}", Tag: "apps", Role: op.Viewer,
		Summary: "Get an app with all its versions"},
		func(ctx context.Context, in idIn) (*core.App, error) {
			x, err := a.Store.App(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			x.Versions, err = a.Store.AppVersions(ctx, x.ID)
			return x, err
		})

	type uploadIn struct {
		SourceURL string     `json:"source_url,omitempty" query:"source_url" jsonschema:"an https:// link Forest downloads the file from; use this when you cannot send the file itself (over MCP)"`
		File      *op.Upload `json:"-"`
		// Only for Mac disk images Forest cannot read (the upload answers details_needed).
		Identifier string `json:"identifier,omitempty" query:"identifier" jsonschema:"Mac disk images Forest cannot read only: the bundle identifier of the app or package in the image"`
		Version    string `json:"version,omitempty" query:"version" jsonschema:"Mac disk images Forest cannot read only: the app's version (CFBundleShortVersionString)"`
		Build      string `json:"build,omitempty" query:"build" jsonschema:"Mac disk images Forest cannot read only: the app's build (CFBundleVersion), if it differs from the version"`
		Name       string `json:"name,omitempty" query:"name" jsonschema:"Mac disk images Forest cannot read only: the name to show"`
	}
	type uploadOut struct {
		App     core.App        `json:"app"`
		Version core.AppVersion `json:"version"`
	}
	op.Register(r, op.Meta{ID: "apps.upload", Method: "POST", Path: "/apps/upload", Tag: "apps", Role: op.Admin,
		Summary: "Upload an app or a new version of one",
		Description: "Send the file as the raw request body (filename query parameter for its name), or give source_url. " +
			"Accepted: iPhone and iPad apps (.ipa) signed for Enterprise (in-house) or Ad Hoc distribution; App Store and TestFlight builds cannot be installed by MDM and are refused. " +
			"Android apps (.apk), signed, installed by the Forest agent on Android devices it manages as device owner; app bundles (.aab), split and test-only APKs are refused, and a new version must be signed with the same certificate as the previous one. " +
			"Mac packages (.pkg), flat, built with pkgbuild or productbuild: the Forest agent installs them on Macs it runs on; on Macs managed only by MDM, Forest installs them only when they are signed with a Developer ID Installer certificate and put an app in /Applications. " +
			"Mac disk images (.dmg) holding one app (copied to /Applications) or one package, installed by the Forest agent; MDM cannot install disk images. " +
			"Forest reads images compressed with zlib or bzip2 or not at all; for images compressed with LZFSE or LZMA, or encrypted, the upload answers 422 details_needed and you send the file again with identifier and version. " +
			"Forest reads the bundle identifier or package name and the version from the file. The first upload of an identifier creates the app; later uploads add versions, and every device whose policies list the app moves to the newest version unless a policy pins one."},
		func(ctx context.Context, in uploadIn) (uploadOut, error) {
			var body io.Reader
			name := ""
			switch {
			case in.File != nil && in.SourceURL != "":
				return uploadOut{}, op.Invalid("source_url", "send the file or a source_url, not both")
			case in.File != nil:
				body, name = in.File.Body, in.File.Name
			case strings.TrimSpace(in.SourceURL) != "":
				rc, n, err := a.FetchApp(ctx, strings.TrimSpace(in.SourceURL))
				if err != nil {
					return uploadOut{}, err
				}
				defer rc.Close()
				body, name = rc, n
			default:
				return uploadOut{}, op.Invalid("file", "send the app file as the request body, or give a source_url")
			}
			x, v, err := a.AddAppVersion(ctx, name, body, app.AppDetails{Identifier: in.Identifier, Version: in.Version, Build: in.Build, Name: in.Name})
			if err != nil {
				return uploadOut{}, err
			}
			return uploadOut{App: *x, Version: *v}, nil
		})

	type renameIn struct {
		ID   string `json:"id" path:"id"`
		Name string `json:"name" jsonschema:"the name shown in Forest; uploads keep using the name in the file unless you change it again"`
	}
	op.Register(r, op.Meta{ID: "apps.rename", Method: "POST", Path: "/apps/{id}/rename", Tag: "apps", Role: op.Admin,
		Summary: "Rename an app in the library"},
		func(ctx context.Context, in renameIn) (*core.App, error) {
			x, err := a.Store.App(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Name) == "" {
				return nil, op.Invalid("name", "give the app a name")
			}
			x.Name, x.UpdatedAt = strings.TrimSpace(in.Name), core.Now()
			return x, a.Store.SaveApp(ctx, x)
		})

	op.Register(r, op.Meta{ID: "apps.installs", Method: "GET", Path: "/apps/{id}/installs", Tag: "apps", Role: op.Viewer,
		Summary:     "Which devices have an app, and at which version",
		Description: "One row per device Forest is installing the app on: installing (sent, waiting for the device to report it), installed (the device reports the version it should have) or failed (with the reason; Forest tries again later)."},
		func(ctx context.Context, in idIn) (op.Page[core.AppInstall], error) {
			if _, err := a.Store.App(ctx, in.ID); err != nil {
				return op.Page[core.AppInstall]{}, err
			}
			list, err := a.Store.AppInstalls(ctx, in.ID, "")
			return op.Page[core.AppInstall]{Items: list, Total: len(list)}, err
		})

	// Deleting is refused while a policy still names the app or version: the
	// policy would silently stop doing anything.
	usedBy := func(ctx context.Context, appID, versionID string) (string, error) {
		pols, err := a.Store.Policies(ctx)
		if err != nil {
			return "", err
		}
		for _, p := range pols {
			var refs []core.AppRef
			if p.Spec.Apps != nil {
				refs = append(refs, p.Spec.Apps.Required...)
			}
			if p.Spec.Kiosk != nil {
				refs = append(refs, p.Spec.Kiosk.Apps...)
			}
			for _, ref := range refs {
				if ref.AppID == appID && (versionID == "" || ref.VersionID == versionID) {
					return p.Name, nil
				}
			}
		}
		return "", nil
	}

	op.Register(r, op.Meta{ID: "apps.delete", Method: "DELETE", Path: "/apps/{id}", Tag: "apps", Role: op.Admin, Destructive: true,
		Summary:     "Delete an app and all its versions",
		Description: "Refused while a policy lists the app; take it out of those policies first. Devices keep the app installed: removing the app from devices is done by taking it out of their policies before deleting it here, and Forest does not uninstall iOS apps on its own."},
		func(ctx context.Context, in idIn) (op.Empty, error) {
			x, err := a.Store.App(ctx, in.ID)
			if err != nil {
				return op.Empty{}, err
			}
			if name, err := usedBy(ctx, x.ID, ""); err != nil || name != "" {
				if err == nil {
					err = op.Conflict("the policy %q still lists %s; take the app out of it first", name, x.Name)
				}
				return op.Empty{}, err
			}
			return op.Empty{}, a.Store.DeleteApp(ctx, x.ID)
		})

	type versionIn struct {
		ID        string `json:"id" path:"id"`
		VersionID string `json:"version_id" path:"version_id"`
	}
	op.Register(r, op.Meta{ID: "apps.versions.delete", Method: "DELETE", Path: "/apps/{id}/versions/{version_id}", Tag: "apps", Role: op.Admin, Destructive: true,
		Summary:     "Delete one version of an app",
		Description: "Refused while a policy pins this version, and for the only version (delete the app instead). Deleting the newest version makes the previous one the newest: devices that follow the newest are sent that one, which iOS may refuse as a downgrade."},
		func(ctx context.Context, in versionIn) (op.Empty, error) {
			v, err := a.Store.AppVersion(ctx, in.VersionID)
			if err != nil || v.AppID != in.ID {
				return op.Empty{}, op.NotFound("app version")
			}
			versions, err := a.Store.AppVersions(ctx, in.ID)
			if err != nil {
				return op.Empty{}, err
			}
			if len(versions) == 1 {
				return op.Empty{}, op.Conflict("this is the only version of the app; delete the app instead")
			}
			if name, err := usedBy(ctx, in.ID, v.ID); err != nil || name != "" {
				if err == nil {
					err = op.Conflict("the policy %q pins version %s; pin another version or follow the newest first", name, v.Label)
				}
				return op.Empty{}, err
			}
			if err := a.Store.DeleteAppVersion(ctx, v.ID); err != nil {
				return op.Empty{}, err
			}
			a.AppsChanged(ctx, in.ID)
			return op.Empty{}, nil
		})

	op.Register(r, op.Meta{ID: "devices.apps", Method: "GET", Path: "/devices/{id}/apps", Tag: "devices", Role: op.Viewer,
		Summary: "Library apps on a device", Description: "Where the device stands with each library app its policies give it."},
		func(ctx context.Context, in idIn) (op.Page[core.AppInstall], error) {
			if _, err := a.Store.Device(ctx, in.ID); err != nil {
				return op.Page[core.AppInstall]{}, err
			}
			list, err := a.Store.AppInstalls(ctx, "", in.ID)
			return op.Page[core.AppInstall]{Items: list, Total: len(list)}, err
		})
}
