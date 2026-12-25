package app

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"forestmdm/internal/testpkg"
)

func readSpec(t *testing.T, s testpkg.Spec) (*pkgInfo, error) {
	t.Helper()
	b := testpkg.Build(s)
	return readPkg(bytes.NewReader(b), int64(len(b)))
}

func TestReadPkg(t *testing.T) {
	signer := testpkg.NewSigner("Developer ID Installer: Example Org (EXAMPLE123)", "Example Org", "EXAMPLE123")
	t.Cleanup(SetPackageRootsForTest(signer.Roots()))
	notes := testpkg.Component{ID: "test.example.notes.pkg", Version: "4.1", Location: "/Applications",
		Apps: []testpkg.App{{ID: "test.example.notes", Path: "Notes Example.app", Short: "4.1", Version: "410"},
			// An app nested inside the main one is not a separate app.
			{ID: "test.example.notes.helper", Path: "Notes Example.app/Contents/Helpers/Helper.app", Short: "4.1", Version: "410"}}}

	t.Run("component with one app", func(t *testing.T) {
		info, err := readSpec(t, testpkg.Spec{Components: []testpkg.Component{notes}, PayloadBytes: 64})
		if err != nil {
			t.Fatal(err)
		}
		if info.Identifier != "test.example.notes" || info.Name != "Notes Example" || info.Version != "4.1" || info.Build != "410" {
			t.Fatalf("identity = %+v", info)
		}
		if info.Signing != nil {
			t.Fatalf("an unsigned package reads as signed: %+v", info.Signing)
		}
		c := info.Contents
		if len(c.Apps) != 1 || c.Apps[0].Path != "/Applications/Notes Example.app" || len(c.Packages) != 1 {
			t.Fatalf("contents = %+v", c)
		}
	})

	t.Run("signed product archive", func(t *testing.T) {
		tools := testpkg.Component{ID: "test.example.tools.pkg", Version: "2.0", Location: "/usr/local"}
		info, err := readSpec(t, testpkg.Spec{Product: true, Title: "Example Suite", ProductID: "test.example.suite", ProductVer: "7.2",
			MinOS: "13.0", Components: []testpkg.Component{notes, tools}, Signer: signer})
		if err != nil {
			t.Fatal(err)
		}
		// One app under /Applications: that app is what the package is.
		if info.Identifier != "test.example.notes" || info.Version != "4.1" || info.MinOS != "13.0" {
			t.Fatalf("identity = %+v", info)
		}
		if got := info.Contents.Packages; len(got) != 2 || got[0] != "test.example.notes.pkg" {
			t.Fatalf("packages = %v", got)
		}
		s := info.Signing
		if s == nil || s.Distribution != "developer_id" || s.Team != "Example Org" || s.TeamID != "EXAMPLE123" || s.CertSHA256 == "" {
			t.Fatalf("signing = %+v", s)
		}
	})

	t.Run("product with no app uses the product", func(t *testing.T) {
		tools := testpkg.Component{ID: "test.example.tools.pkg", Version: "0", Location: "/usr/local"}
		info, err := readSpec(t, testpkg.Spec{Product: true, Title: "Example Tools", ProductID: "test.example.tools", ProductVer: "3.3",
			Components: []testpkg.Component{tools}})
		if err != nil {
			t.Fatal(err)
		}
		if info.Identifier != "test.example.tools" || info.Version != "3.3" || info.Name != "Example Tools" || len(info.Contents.Apps) != 0 {
			t.Fatalf("info = %+v", info)
		}
	})

	t.Run("self-signed certificate is not trusted", func(t *testing.T) {
		fake := testpkg.NewSelfSigned("Developer ID Installer: Example Org (EXAMPLE123)", "Example Org", "EXAMPLE123")
		info, err := readSpec(t, testpkg.Spec{Components: []testpkg.Component{notes}, Signer: fake})
		if err != nil {
			t.Fatal(err)
		}
		if s := info.Signing; s == nil || s.Distribution != "untrusted" || s.Team != "" || s.TeamID != "" {
			t.Fatalf("signing = %+v", s)
		}
	})

	t.Run("file changed after its checksum was recorded", func(t *testing.T) {
		_, err := readSpec(t, testpkg.Spec{Components: []testpkg.Component{notes}, TamperedFile: true})
		if err == nil || !strings.Contains(err.Error(), "does not match its checksum") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("signed package with files that carry no checksum", func(t *testing.T) {
		_, err := readSpec(t, testpkg.Spec{Components: []testpkg.Component{notes}, Signer: signer, NoChecksums: true})
		if err == nil || !strings.Contains(err.Error(), "has no checksum") {
			t.Fatalf("err = %v", err)
		}
		// Unsigned, there is nothing to protect: the package still reads.
		if _, err := readSpec(t, testpkg.Spec{Components: []testpkg.Component{notes}, NoChecksums: true}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("too many components", func(t *testing.T) {
		var many []testpkg.Component
		for i := range maxComponents + 1 {
			many = append(many, testpkg.Component{ID: fmt.Sprintf("test.example.part%d.pkg", i), Version: "1.0", Location: "/usr/local"})
		}
		_, err := readSpec(t, testpkg.Spec{Product: true, Title: "Example Parts", ProductID: "test.example.parts", ProductVer: "1.0", Components: many})
		if err == nil || !strings.Contains(err.Error(), "more than 64 component packages") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("tampered after signing", func(t *testing.T) {
		_, err := readSpec(t, testpkg.Spec{Components: []testpkg.Component{notes}, Signer: signer, TamperedTOC: true})
		if err == nil || !strings.Contains(err.Error(), "changed after signing") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("no version anywhere", func(t *testing.T) {
		bare := testpkg.Component{ID: "test.example.bare.pkg", Version: "0", Location: "/usr/local"}
		_, err := readSpec(t, testpkg.Spec{Components: []testpkg.Component{bare}})
		if err == nil || !strings.Contains(err.Error(), "no version") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("not a package", func(t *testing.T) {
		b := []byte("PK\x03\x04 a zip, not a xar archive")
		if _, err := readPkg(bytes.NewReader(b), int64(len(b))); err == nil || !strings.Contains(err.Error(), "bundle-style") {
			t.Fatalf("err = %v", err)
		}
	})
}
