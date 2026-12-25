package agentd

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/core"
)

// Library apps on a Mac: a package goes through installer(8); a disk image
// is attached read-only, its app copied to /Applications (replacing the old
// copy) or its package installed, and detached again.
//
// What is checked afterwards: the Info.plist of every app the version puts
// under /Applications (bundle identifier and version). A package without
// such an app is checked by its receipts (pkgutil) and by the agent's record
// that the installer finished for this version.

var _ appInstaller = (*darwinOS)(nil)

func (d *darwinOS) AppInstalled(ctx context.Context, app wire.App, rec *appRecord) (bool, string) {
	m := app.Mac
	if m == nil {
		return false, "the server sent no details of what this version installs"
	}
	type check struct {
		core.MacApp
		loose bool // given by the administrator: compare the version only
	}
	var checks []check
	for _, a := range m.Apps {
		checks = append(checks, check{MacApp: a})
	}
	if len(checks) == 0 && rec.Path != "" {
		checks = append(checks, check{MacApp: core.MacApp{BundleID: app.Package, Path: rec.Path, Label: app.Label}, loose: true})
	}
	if len(checks) > 0 {
		var found []string
		for _, c := range checks {
			raw, err := d.h.ReadFile(path.Join(c.Path, "Contents", "Info.plist"))
			if err != nil {
				return false, c.Path + " is not there"
			}
			p := plistDict(raw)
			id := plistString(p, "CFBundleIdentifier")
			short, ver := plistString(p, "CFBundleShortVersionString"), plistString(p, "CFBundleVersion")
			label := core.AppVersionLabel(firstNonEmpty(short, ver), ver)
			if id != c.BundleID {
				return false, fmt.Sprintf("%s is another app (%s)", c.Path, firstNonEmpty(id, "no bundle identifier"))
			}
			if label != c.Label && !(c.loose && firstNonEmpty(short, ver) == app.Version) {
				return false, fmt.Sprintf("%s is at version %s, not %s", c.Path, label, c.Label)
			}
			found = append(found, path.Base(c.Path)+" "+label)
		}
		return true, "installed: " + strings.Join(found, ", ")
	}
	if !rec.Installed {
		return false, "not installed yet"
	}
	for _, id := range m.Packages {
		if _, err := d.h.Run(ctx, "pkgutil", "--pkg-info", id); err != nil {
			return false, "the receipt of package " + id + " is missing"
		}
	}
	if len(m.Packages) == 0 {
		return true, "installed (the package in the image cannot be checked further)"
	}
	return true, "installed (package receipts present)"
}

func (d *darwinOS) InstallApp(ctx context.Context, app wire.App, file string, rec *appRecord) error {
	switch app.Kind {
	case "pkg":
		return d.installPkg(ctx, file)
	case "dmg":
		return d.installFromImage(ctx, app, file, rec)
	}
	return fmt.Errorf("cannot install a %q file", app.Kind)
}

func (d *darwinOS) installPkg(ctx context.Context, file string) error {
	out, err := d.h.RunAll(ctx, "/usr/sbin/installer", "-pkg", file, "-target", "/")
	if err != nil {
		if l := lastLine(out, 300); l != "" {
			return fmt.Errorf("installer failed: %s", l)
		}
		return fmt.Errorf("installer failed: %v", err)
	}
	return nil
}

func (d *darwinOS) installFromImage(ctx context.Context, app wire.App, file string, rec *appRecord) error {
	out, err := d.h.Run(ctx, "/usr/bin/hdiutil", "attach", "-plist", "-nobrowse", "-readonly", "-noautoopen",
		"-mountrandom", filepath.Dir(file), file)
	if err != nil {
		return fmt.Errorf("could not open the disk image (one that shows a license agreement cannot be opened unattended): %v", err)
	}
	mount := attachedMount(out)
	if mount == "" {
		return errors.New("the disk image opened, but it has no volume to install from")
	}
	defer func() { _, _ = d.h.Run(context.WithoutCancel(ctx), "/usr/bin/hdiutil", "detach", mount, "-force") }()

	kind, name := "", ""
	if img := app.Mac; img != nil && img.Image != nil && img.Image.Read {
		kind, name = img.Image.Kind, img.Image.Path
	} else {
		// Forest could not read this image at upload: look now.
		var apps, pkgs []string
		for _, e := range d.h.ReadDir(mount) {
			switch ext := strings.ToLower(path.Ext(e)); {
			case strings.HasPrefix(e, "."):
			case ext == ".app":
				apps = append(apps, e)
			case ext == ".pkg" || ext == ".mpkg":
				pkgs = append(pkgs, e)
			}
		}
		sort.Strings(apps)
		switch {
		case len(apps) == 1:
			kind, name = "app", apps[0]
		case len(apps) > 1:
			return fmt.Errorf("the disk image holds several apps (%s); put each in its own image", strings.Join(apps, ", "))
		case len(pkgs) == 1:
			kind, name = "pkg", pkgs[0]
		default:
			return errors.New("the disk image has no app or package at its top level")
		}
	}
	// The name comes from the image; it must stay one entry at its top level.
	if name == "" || name != path.Base(name) || name == ".." || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("the disk image names an unusable entry %q", name)
	}
	src := path.Join(mount, name)
	if kind == "pkg" {
		return d.installPkg(ctx, src)
	}
	if !strings.HasSuffix(strings.ToLower(name), ".app") {
		return fmt.Errorf("%s in the disk image is not an app", name)
	}
	dst := path.Join("/Applications", name)
	// The copy is made and its owner set in the agent's own temporary
	// folder, which only root can enter: /Applications is writable by every
	// administrator, and root must not copy into or chown a path there that
	// someone else could have prepared. Only the finished app is moved in.
	staging := path.Join(filepath.Dir(file), "stage", name)
	if out, err := d.h.RunAll(ctx, "/usr/bin/ditto", src, staging); err != nil {
		return fmt.Errorf("could not copy %s out of the disk image: %s", name, firstNonEmpty(lastLine(out, 300), err.Error()))
	}
	// Owned by root and the admin group, as installers leave apps, so a
	// normal user cannot change the app Forest manages.
	if _, err := d.h.Run(ctx, "/usr/sbin/chown", "-R", "root:admin", staging); err != nil {
		return fmt.Errorf("could not set the owner of %s: %v", name, err)
	}
	if _, err := d.h.Run(ctx, "/bin/rm", "-rf", dst); err != nil {
		return fmt.Errorf("could not remove the old %s: %v", name, err)
	}
	if _, err := d.h.Run(ctx, "/bin/mv", staging, dst); err != nil {
		return fmt.Errorf("could not move %s into place: %v", name, err)
	}
	if app.Mac == nil || len(app.Mac.Apps) == 0 {
		rec.Path = dst
	}
	return nil
}

// attachedMount finds the mount point in `hdiutil attach -plist` output.
func attachedMount(out string) string {
	v, err := parsePlist([]byte(out))
	if err != nil {
		return ""
	}
	top, _ := v.(map[string]any)
	ents, _ := top["system-entities"].([]any)
	for _, e := range ents {
		if m, ok := e.(map[string]any); ok {
			if p := plistString(m, "mount-point"); p != "" {
				return p
			}
		}
	}
	return ""
}
