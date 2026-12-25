package app

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

// The images in testdata were made with hdiutil create from a small
// fictional app (test.example.notes 2.5, build 250), with an
// /Applications link beside it as real images have.
func readFixture(t *testing.T, name string) (*dmgInfo, error) {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return readDMG(bytes.NewReader(b), int64(len(b)))
}

func TestReadDMG(t *testing.T) {
	for _, name := range []string{"notes-hfs-zlib.dmg", "notes-hfs-bzip2.dmg", "notes-apfs-zlib.dmg", "notes-apfs-bzip2.dmg"} {
		t.Run(name, func(t *testing.T) {
			info, err := readFixture(t, name)
			if err != nil {
				t.Fatal(err)
			}
			if info.Identifier != "test.example.notes" || info.Name != "Example Notes" || info.Version != "2.5" || info.Build != "250" || info.MinOS != "13.0" {
				t.Fatalf("info = %+v", info)
			}
			c := info.Contents
			if c.Image == nil || c.Image.Kind != "app" || c.Image.Path != "Example Notes.app" || !c.Image.Read {
				t.Fatalf("image = %+v", c.Image)
			}
			if len(c.Apps) != 1 || c.Apps[0].Path != "/Applications/Example Notes.app" || c.Apps[0].Label != "2.5 (250)" {
				t.Fatalf("apps = %+v", c.Apps)
			}
		})
	}

	t.Run("package inside", func(t *testing.T) {
		info, err := readFixture(t, "installer-hfs-zlib.dmg")
		if err != nil {
			t.Fatal(err)
		}
		c := info.Contents
		if info.Identifier != "test.example.notes" || info.Version != "2.5" || c.Image.Kind != "pkg" || c.Image.Path != "ExampleNotes.pkg" ||
			len(c.Packages) != 1 || c.Packages[0] != "test.example.notes.pkg" {
			t.Fatalf("info = %+v, contents = %+v", info, c)
		}
	})

	t.Run("lzfse asks for details", func(t *testing.T) {
		_, err := readFixture(t, "notes-apfs-lzfse.dmg")
		var u *dmgUnreadable
		if !errors.As(err, &u) || !strings.Contains(err.Error(), "LZFSE") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("not an image", func(t *testing.T) {
		b := bytes.Repeat([]byte{1}, 4096)
		_, err := readDMG(bytes.NewReader(b), int64(len(b)))
		var u *dmgUnreadable
		if err == nil || errors.As(err, &u) {
			t.Fatalf("err = %v", err)
		}
	})
}
