package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"forestmdm/internal/testapk"
)

func TestReadAPK(t *testing.T) {
	signer := testapk.NewSigner("Example Release")
	read := func(s testapk.Spec) (*apkInfo, error) {
		b := testapk.Build(s)
		return readAPK(bytes.NewReader(b), int64(len(b)))
	}
	sum := sha256.Sum256(signer.Cert.Raw)
	want := hex.EncodeToString(sum[:])

	info, err := read(testapk.Spec{Package: "test.example.kiosk", VersionCode: 14, VersionName: "1.4", MinSDK: 26, Label: "Test Kiosk", Signer: signer})
	if err != nil {
		t.Fatal(err)
	}
	if info.Package != "test.example.kiosk" || info.VersionCode != "14" || info.VersionName != "1.4" || info.MinSDK != "26" || info.Name != "Test Kiosk" {
		t.Fatalf("manifest: %+v", info)
	}
	if info.Signing.CertSHA256 != want || info.Signing.Distribution != "release" || info.Signing.Team != "Example Test Org" {
		t.Fatalf("signing: %+v", info.Signing)
	}

	// A label from resources.arsc, a JAR signature, no versionName.
	info, err = read(testapk.Spec{Package: "test.example.res", VersionCode: 3, LabelRes: "Resource Label", Signer: signer, V1: true})
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "Resource Label" || info.VersionName != "3" || info.Signing.CertSHA256 != want {
		t.Fatalf("arsc and v1: %+v %+v", info, info.Signing)
	}

	info, err = read(testapk.Spec{Package: "test.example.debug", VersionCode: 1, Signer: testapk.NewSigner("Android Debug")})
	if err != nil || info.Signing.Distribution != "debug" {
		t.Fatalf("debug: %+v %v", info, err)
	}

	for name, c := range map[string]struct {
		spec testapk.Spec
		msg  string
	}{
		"unsigned":  {testapk.Spec{Package: "test.example.a", VersionCode: 1}, "not signed"},
		"test-only": {testapk.Spec{Package: "test.example.a", VersionCode: 1, TestOnly: true, Signer: signer}, "test-only"},
		"split":     {testapk.Spec{Package: "test.example.a", VersionCode: 1, Split: "config.arm64_v8a", Signer: signer}, "split APK"},
		"bundle":    {testapk.Spec{Package: "test.example.a", VersionCode: 1, Bundle: true, Signer: signer}, "App Bundle"},
	} {
		_, err := read(c.spec)
		if err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := readAPK(bytes.NewReader([]byte("not a zip")), 9); err == nil {
		t.Fatal("a non-zip file was accepted")
	}

	b := testapk.Build(testapk.Spec{Package: "test.example.agent", VersionCode: 1, Signer: signer})
	pkg, checksum, err := APKSignatureChecksum(bytes.NewReader(b), int64(len(b)))
	if err != nil || pkg != "test.example.agent" || checksum != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatalf("checksum: %q %q %v", pkg, checksum, err)
	}
}
