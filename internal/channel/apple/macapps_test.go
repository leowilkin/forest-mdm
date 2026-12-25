package apple

import (
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/micromdm/plist"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/testpkg"
)

// enrolledMac returns a Mac through its first inventory.
func (h *harness) enrolledMac(udid string) (*simulator, string) {
	d := h.device(udid)
	d.auth(200)
	d.update(200)
	info := d.next(wire{}, nil, deviceInfo)
	sec := d.next(info, dict{"QueryResponses": dict{"DeviceName": "Test Mac", "SerialNumber": "SER-0004", "ProductName": "Mac17,1", "OSVersion": "26.0"}}, securityInfo)
	list := d.next(sec, dict{"SecurityInfo": dict{"FDE_Enabled": true}}, appList)
	d.next(list, dict{"InstalledApplicationList": []dict{}}, "")
	var devices struct{ Items []core.Device }
	h.api("GET", "/devices", nil, &devices)
	for _, dev := range devices.Items {
		for _, l := range dev.Channels {
			if l.ExternalID == udid {
				return d, dev.ID
			}
		}
	}
	h.t.Fatal("Mac not enrolled")
	return nil, ""
}

// TestMacPackagesOverMDM: on a Mac without the Forest agent, a signed package
// that puts an app in /Applications is installed with
// InstallEnterpriseApplication and checked by the app's version; what MDM
// cannot install is refused with the reason.
func TestMacPackagesOverMDM(t *testing.T) {
	saved := appChecks
	appChecks = []time.Duration{0, 0}
	t.Cleanup(func() { appChecks = saved })
	h := boot(t)

	signer := testpkg.NewSigner("Developer ID Installer: Example Org (EXAMPLE123)", "Example Org", "EXAMPLE123")
	t.Cleanup(app.SetPackageRootsForTest(signer.Roots()))
	notes := testpkg.Component{ID: "test.example.notes.pkg", Version: "4.1", Location: "/Applications",
		Apps: []testpkg.App{{ID: "test.example.notes", Path: "Notes Example.app", Short: "4.1", Version: "410"}}}
	tools := testpkg.Component{ID: "test.example.tools.pkg", Version: "1.0", Location: "/usr/local"}
	signed := h.upload("Notes.pkg", testpkg.Build(testpkg.Spec{Components: []testpkg.Component{notes}, Signer: signer}), 200)
	unsigned := h.upload("Tools.pkg", testpkg.Build(testpkg.Spec{Components: []testpkg.Component{tools}}), 200)
	// A self-signed certificate that copies a Developer ID subject.
	fake := testpkg.NewSelfSigned("Developer ID Installer: Example Org (EXAMPLE123)", "Example Org", "EXAMPLE123")
	other := testpkg.Component{ID: "test.example.other.pkg", Version: "1.0", Location: "/Applications",
		Apps: []testpkg.App{{ID: "test.example.other", Path: "Other Example.app", Short: "1.0", Version: "100"}}}
	untrusted := h.upload("Other.pkg", testpkg.Build(testpkg.Spec{Components: []testpkg.Component{other}, Signer: fake}), 200)
	img, err := os.ReadFile("../../app/testdata/notes-hfs-zlib.dmg")
	check(t, err)
	image := h.upload("Notes.dmg", img, 200)
	if signed.Version.Signing == nil || signed.Version.Signing.Distribution != "developer_id" || signed.App.Platforms[0] != core.MacOS {
		t.Fatalf("%+v", signed)
	}

	d, deviceID := h.enrolledMac("MAC-APPS")
	h.api("POST", "/policies", dict{"name": "Mac apps", "group_ids": []string{"all"}, "spec": dict{"apps": dict{"required": []dict{
		{"app_id": unsigned.App.ID}, {"app_id": untrusted.App.ID}, {"app_id": image.App.ID}, {"app_id": signed.App.ID}}}}}, nil)

	install := d.next(wire{}, nil, "InstallEnterpriseApplication")
	manifestURL, _ := install.Command["ManifestURL"].(string)
	if !strings.Contains(manifestURL, signed.Version.ID) {
		t.Fatal(manifestURL)
	}
	u, _ := url.Parse(manifestURL)
	var manifest struct {
		Items []struct {
			Assets []struct {
				Kind   string `plist:"kind"`
				URL    string `plist:"url"`
				SHA256 string `plist:"sha256"`
			} `plist:"assets"`
			Metadata map[string]string `plist:"metadata"`
		} `plist:"items"`
	}
	check(t, plist.Unmarshal(h.request("GET", u.Path, nil, "", 200), &manifest))
	it := manifest.Items[0]
	if it.Metadata["bundle-identifier"] != "test.example.notes" || it.Metadata["bundle-version"] != "4.1" || it.Assets[0].SHA256 != signed.Version.SHA256 {
		t.Fatalf("%+v", manifest)
	}

	checkCmd := d.next(install, nil, appList)
	if ids, _ := checkCmd.Command["Identifiers"].([]any); len(ids) != 1 || ids[0] != "test.example.notes" {
		t.Fatal(checkCmd.Command)
	}
	d.next(checkCmd, dict{"InstalledApplicationList": []dict{{"Identifier": "test.example.notes", "Name": "Notes Example", "ShortVersion": "4.1", "Version": "410"}}}, "")

	var installs struct{ Items []core.AppInstall }
	h.api("GET", "/devices/"+deviceID+"/apps", nil, &installs)
	got := map[string]core.AppInstall{}
	for _, i := range installs.Items {
		got[i.AppID] = i
	}
	if i := got[signed.App.ID]; i.Status != core.AppInstalled {
		t.Fatalf("signed package: %+v", i)
	}
	if i := got[unsigned.App.ID]; i.Status != core.AppFailed || !strings.Contains(i.Detail, "not signed") {
		t.Fatalf("unsigned package: %+v", i)
	}
	if i := got[untrusted.App.ID]; i.Status != core.AppFailed || !strings.Contains(i.Detail, "Apple did not issue") {
		t.Fatalf("self-signed package: %+v", i)
	}
	if i := got[image.App.ID]; i.Status != core.AppFailed || !strings.Contains(i.Detail, "disk images") {
		t.Fatalf("disk image: %+v", i)
	}
}
