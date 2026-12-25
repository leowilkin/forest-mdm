package agentd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forestmdm/internal/agentd/wire"
	"forestmdm/internal/channel/agent"
	"forestmdm/internal/core"
	"forestmdm/internal/testpkg"
)

// fakeMac is the real macOS code on a fake host, with quiet inventory.
type fakeMac struct{ *darwinOS }

func (m fakeMac) Identity(context.Context) Identity {
	return Identity{Serial: "SER-0001", Model: "Mac", Manufacturer: "Apple"}
}
func (m fakeMac) Facts(context.Context) core.Facts {
	return core.Facts{Hostname: "forest-test-mac", OSVersion: "15.4"}
}
func (m fakeMac) Software(context.Context) ([]core.Software, error) { return []core.Software{}, nil }

func infoPlist(id, short, build string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` +
		`<key>CFBundleIdentifier</key><string>` + id + `</string>` +
		`<key>CFBundleShortVersionString</key><string>` + short + `</string>` +
		`<key>CFBundleVersion</key><string>` + build + `</string></dict></plist>`
}

func (s *server) upload(name string, data []byte) (appID, versionID string) {
	s.t.Helper()
	req, _ := http.NewRequest("POST", s.srv.URL+"/api/v1/apps/upload?filename="+url.QueryEscape(name), bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		s.t.Fatalf("upload %s: %d %s", name, resp.StatusCode, raw)
	}
	var out struct {
		App     core.App
		Version core.AppVersion
	}
	_ = json.Unmarshal(raw, &out)
	return out.App.ID, out.Version.ID
}

// TestMacLibraryApps drives a Mac package and a Mac disk image from upload
// to installed: the server sends them with the policies, the agent downloads
// them from the server's download link, checks them, installs them with the
// real macOS installer code (on a fake host), and reports back. A new version
// is installed over the old one, and an app someone deleted comes back.
func TestMacLibraryApps(t *testing.T) {
	s := newServer(t)
	dir := filepath.Join(t.TempDir(), "state")
	h := newFakeHost()
	pc := fakeMac{&darwinOS{h: h}}

	notesPkg := func(version, build string) []byte {
		return testpkg.Build(testpkg.Spec{Components: []testpkg.Component{{ID: "test.example.notes.pkg", Version: version, Location: "/Applications",
			Apps: []testpkg.App{{ID: "test.example.notes", Path: "Notes Example.app", Short: version, Version: build}}}}, PayloadBytes: 128})
	}
	dmg, err := os.ReadFile("../app/testdata/notes-hfs-zlib.dmg") // Example Notes.app, test.example.notes 2.5 (250)
	if err != nil {
		t.Fatal(err)
	}
	pkgApp, pkgV1 := s.upload("notes.pkg", notesPkg("4.1", "410"))
	dmgApp, _ := s.upload("notes.dmg", dmg)

	// What the fake Mac does when the installers run.
	installs := map[string]int{}
	h.onRun = func(h *fakeHost, line string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch {
		case strings.HasPrefix(line, "/usr/sbin/installer -pkg "):
			installs["pkg"]++
			// The test hands out the version that was uploaded last.
			v := map[int]string{1: "4.1", 2: "4.2", 3: "4.2"}[installs["pkg"]]
			b := map[string]string{"4.1": "410", "4.2": "420"}[v]
			h.files["/Applications/Notes Example.app/Contents/Info.plist"] = infoPlist("test.example.notes", v, b)
			h.cmds[line] = fakeOut{out: "installer: The install was successful."}
		case strings.HasPrefix(line, "/usr/bin/hdiutil attach "):
			h.cmds[line] = fakeOut{out: `<?xml version="1.0"?><plist version="1.0"><dict><key>system-entities</key><array>` +
				`<dict><key>content-hint</key><string>GUID_partition_scheme</string></dict>` +
				`<dict><key>mount-point</key><string>/Volumes/Example Notes</string></dict></array></dict></plist>`}
		case strings.HasPrefix(line, "/usr/bin/hdiutil detach "), strings.HasPrefix(line, "/bin/rm -rf "),
			strings.HasPrefix(line, "/usr/sbin/chown "), strings.HasPrefix(line, "/usr/bin/ditto "):
			h.cmds[line] = fakeOut{}
		case strings.HasPrefix(line, "/bin/mv ") && strings.HasSuffix(line, "/stage/Example Notes.app /Applications/Example Notes.app"):
			installs["dmg"]++
			h.files["/Applications/Example Notes.app/Contents/Info.plist"] = infoPlist("test.example.notes", "2.5", "250")
			h.cmds[line] = fakeOut{}
		}
	}

	var pol struct{ ID string }
	s.must("POST", "/api/v1/policies", map[string]any{"name": "Mac apps", "group_ids": []string{"all"},
		"spec": map[string]any{"apps": map[string]any{"required": []map[string]any{{"app_id": pkgApp}, {"app_id": dmgApp}}}}}, &pol)

	res, err := Enroll(context.Background(), EnrollOptions{ServerURL: s.srv.URL, Token: s.enrollmentToken(), StateDir: dir, plat: pc})
	if err != nil {
		t.Fatal(err)
	}
	deviceID := res.State.DeviceID
	startAgent(t, dir, pc, nil)

	install := func(appID string) core.AppInstall {
		var page struct{ Items []core.AppInstall }
		s.must("GET", "/api/v1/apps/"+appID+"/installs", nil, &page)
		for _, i := range page.Items {
			if i.DeviceID == deviceID {
				return i
			}
		}
		return core.AppInstall{}
	}
	eventually(t, "both apps installed", func() bool {
		return install(pkgApp).Status == core.AppInstalled && install(dmgApp).Status == core.AppInstalled
	})
	if got := install(pkgApp); got.VersionID != pkgV1 || !strings.Contains(got.Detail, "Notes Example.app 4.1 (410)") {
		t.Fatalf("package install: %+v", got)
	}
	if got := install(dmgApp); !strings.Contains(got.Detail, "Example Notes.app 2.5 (250)") {
		t.Fatalf("disk image install: %+v", got)
	}
	eventually(t, "the policy reports the apps", func() bool {
		var page struct{ Items []core.PolicyStatus }
		s.must("GET", "/api/v1/policies/"+pol.ID+"/status", nil, &page)
		for _, p := range page.Items {
			if p.DeviceID == deviceID && p.Channel == agent.ID {
				return p.Status == core.PolicyApplied && strings.Contains(p.Detail, "installed")
			}
		}
		return false
	})

	// A new version goes out by itself.
	_, pkgV2 := s.upload("notes.pkg", notesPkg("4.2", "420"))
	eventually(t, "the new version installed", func() bool {
		i := install(pkgApp)
		return i.VersionID == pkgV2 && i.Status == core.AppInstalled
	})

	// Someone deletes the app: the next check puts it back.
	h.mu.Lock()
	delete(h.files, "/Applications/Notes Example.app/Contents/Info.plist")
	h.mu.Unlock()
	eventually(t, "the deleted app put back", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		_, back := h.files["/Applications/Notes Example.app/Contents/Info.plist"]
		return installs["pkg"] == 3 && back
	})
	if n := len(h.ran("/usr/bin/hdiutil detach /Volumes/Example Notes -force")); n != installs["dmg"] {
		t.Fatalf("the image was attached %d times and detached %d times", installs["dmg"], n)
	}
}

// A download that does not match what the server announced over the
// check-in is never handed to the installer.
func TestAppDownloadIsChecked(t *testing.T) {
	body := []byte("the real package")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a different file")) }))
	defer srv.Close()
	a := &Agent{st: &State{ServerURL: srv.URL}, cl: newClient(srv.URL, "", "")}
	sum := sha256.Sum256(body)
	file := filepath.Join(t.TempDir(), "download.pkg")
	app := wire.App{URL: srv.URL + "/dl/x", Size: int64(len("a different file")), SHA256: hex.EncodeToString(sum[:])}
	if err := a.download(context.Background(), app, file); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("a file with another checksum: %v", err)
	}
	app.Size = 3
	if err := a.download(context.Background(), app, file+"2"); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("a file of another size: %v", err)
	}
	a.st.ServerURL = "https://forest.example.test"
	if err := a.download(context.Background(), app, file+"3"); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("a plain http link from an https server: %v", err)
	}
}
