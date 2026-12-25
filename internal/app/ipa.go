package app

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"forestmdm/internal/safeplist"
	"github.com/smallstep/pkcs7"

	"forestmdm/internal/core"
)

// ipaInfo is what Forest reads out of an uploaded .ipa.
type ipaInfo struct {
	Identifier, Name, Version, Build, MinOS string
	Platforms                               []core.Platform
	Signing                                 *core.AppSigning
}

var ipaInfoPlist = regexp.MustCompile(`^Payload/[^/]+\.app/Info\.plist$`)

// readIPA checks that r is an iOS app Forest can install over MDM and reads
// its identity. The error text is shown to the person who uploaded it.
func readIPA(r io.ReaderAt, size int64, now time.Time) (*ipaInfo, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, errors.New("this is not an .ipa file (it is not a zip archive). Export the app from Xcode with Product, Archive, Distribute App")
	}
	var info, profile *zip.File
	for _, f := range z.File {
		if ipaInfoPlist.MatchString(f.Name) {
			if info != nil {
				return nil, errors.New("this .ipa holds more than one app in Payload; upload an archive with a single app")
			}
			info = f
		}
	}
	if info == nil {
		return nil, errors.New("this archive has no Payload/<name>.app/Info.plist, so it is not an iOS app. Export the app from Xcode with Product, Archive, Distribute App")
	}
	appDir := strings.TrimSuffix(info.Name, "Info.plist")
	for _, f := range z.File {
		if f.Name == appDir+"embedded.mobileprovision" {
			profile = f
		}
	}
	raw, err := readZipFile(info, 4<<20)
	if err != nil {
		return nil, fmt.Errorf("could not read the app's Info.plist: %v", err)
	}
	var p struct {
		CFBundleIdentifier         string
		CFBundleDisplayName        string
		CFBundleName               string
		CFBundleShortVersionString string
		CFBundleVersion            string
		MinimumOSVersion           string
		UIDeviceFamily             []int
		CFBundleSupportedPlatforms []string
	}
	if err := safeplist.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("the app's Info.plist cannot be read: %v", err)
	}
	if p.CFBundleIdentifier == "" {
		return nil, errors.New("the app's Info.plist has no CFBundleIdentifier")
	}
	if p.CFBundleShortVersionString == "" && p.CFBundleVersion == "" {
		return nil, errors.New("the app's Info.plist has no version (CFBundleShortVersionString or CFBundleVersion)")
	}
	for _, sp := range p.CFBundleSupportedPlatforms {
		if strings.Contains(sp, "Simulator") {
			return nil, errors.New("this is a Simulator build and cannot run on a device. Archive the app for Any iOS Device")
		}
	}
	out := &ipaInfo{Identifier: p.CFBundleIdentifier, Name: first(p.CFBundleDisplayName, p.CFBundleName, p.CFBundleIdentifier),
		Version: p.CFBundleShortVersionString, Build: p.CFBundleVersion, MinOS: p.MinimumOSVersion}
	if len(p.UIDeviceFamily) == 0 || slices.Contains(p.UIDeviceFamily, 1) {
		out.Platforms = append(out.Platforms, core.IOS)
	}
	if slices.Contains(p.UIDeviceFamily, 2) {
		out.Platforms = append(out.Platforms, core.IPadOS)
	}
	if len(out.Platforms) == 0 {
		return nil, errors.New("this app is not built for iPhone or iPad (UIDeviceFamily)")
	}
	if profile == nil {
		return nil, errors.New("this app has no provisioning profile (embedded.mobileprovision), so no device will install it. Sign it for Enterprise (in-house) or Ad Hoc distribution when you export it from Xcode")
	}
	der, err := readZipFile(profile, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("could not read the provisioning profile: %v", err)
	}
	if out.Signing, err = readProfile(der, now); err != nil {
		return nil, err
	}
	return out, nil
}

func readZipFile(f *zip.File, max int64) ([]byte, error) {
	if f.UncompressedSize64 > uint64(max) {
		return nil, errors.New("the file is unexpectedly large")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, max))
}

// readProfile reads the signed plist of an embedded.mobileprovision and
// refuses kinds of signing that MDM cannot install.
func readProfile(der []byte, now time.Time) (*core.AppSigning, error) {
	sig, err := pkcs7.Parse(der)
	if err != nil {
		return nil, errors.New("the provisioning profile inside the app is damaged. Export the app again from Xcode")
	}
	var p struct {
		Name                 string
		TeamName             string
		TeamIdentifier       []string
		ExpirationDate       time.Time
		ProvisionsAllDevices bool
		ProvisionedDevices   []string
		Entitlements         map[string]any
	}
	if err := safeplist.Unmarshal(sig.Content, &p); err != nil {
		return nil, errors.New("the provisioning profile inside the app cannot be read. Export the app again from Xcode")
	}
	s := &core.AppSigning{Team: p.TeamName, ProfileName: p.Name, ExpiresAt: core.At(p.ExpirationDate)}
	if len(p.TeamIdentifier) > 0 {
		s.TeamID = p.TeamIdentifier[0]
	}
	debug, _ := p.Entitlements["get-task-allow"].(bool)
	switch {
	case p.ProvisionsAllDevices:
		s.Distribution = "enterprise"
	case len(p.ProvisionedDevices) > 0 && debug:
		s.Distribution = "development"
		s.Devices = p.ProvisionedDevices
	case len(p.ProvisionedDevices) > 0:
		s.Distribution = "ad_hoc"
		s.Devices = p.ProvisionedDevices
	default:
		return nil, errors.New("this app is signed for the App Store or TestFlight, and Apple does not let MDM install those builds from a file. Export it again from Xcode with Enterprise (in-house) or Ad Hoc distribution, or distribute it through Apple Business Manager")
	}
	if !p.ExpirationDate.IsZero() && p.ExpirationDate.Before(now) {
		return nil, fmt.Errorf("the provisioning profile %q expired on %s, so devices will not open this app. Renew the profile in the Apple Developer site, re-sign the app and upload it again", p.Name, p.ExpirationDate.Format("2 January 2006"))
	}
	return s, nil
}

func first(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
