package app

import (
	"bytes"
	"compress/bzip2"
	"compress/zlib"
	"crypto"
	"crypto/md5"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/smallstep/pkcs7"

	"forestmdm/internal/core"
)

// A macOS installer package (.pkg) is a xar archive: a header, a
// zlib-compressed XML table of contents, then a heap holding the files. A
// signed package carries a signature over the table of contents' checksum,
// with the signer's certificate chain in the table of contents.
//
// Forest reads what the package installs from it: a product archive
// (productbuild) has a Distribution file naming its component packages, and
// every component has a PackageInfo listing the app bundles it installs.

// pkgInfo is what Forest reads out of an uploaded .pkg.
type pkgInfo struct {
	Identifier, Name, Version, Build, MinOS string
	Contents                                *core.MacContents
	Signing                                 *core.AppSigning
}

const xarMagic = 0x78617221 // "xar!"

type xarArchive struct {
	r        io.ReaderAt
	size     int64
	heap     int64 // where the heap starts
	toc      xarTOC
	tocBytes []byte // compressed table of contents, as signed
	cksumAlg uint32
	signed   bool // the table of contents is signed, so every file read must carry a checksum
}

// maxComponents caps how many component packages Forest reads in one archive.
const maxComponents = 64

type xarTOC struct {
	Checksum *struct {
		Style  string `xml:"style,attr"`
		Offset int64  `xml:"offset"`
		Size   int64  `xml:"size"`
	} `xml:"toc>checksum"`
	Signature *struct {
		Style  string   `xml:"style,attr"`
		Offset int64    `xml:"offset"`
		Size   int64    `xml:"size"`
		Certs  []string `xml:"KeyInfo>X509Data>X509Certificate"`
	} `xml:"toc>signature"`
	// CMS is the signature some packages (Apple's own among them) carry
	// instead of, or beside, the RSA one: a detached PKCS #7 signature
	// over the same checksum.
	CMS *struct {
		Style  string `xml:"style,attr"`
		Offset int64  `xml:"offset"`
		Size   int64  `xml:"size"`
	} `xml:"toc>x-signature"`
	Files []xarFile `xml:"toc>file"`
}

type xarFile struct {
	Name  string    `xml:"name"`
	Type  string    `xml:"type"`
	Data  *xarData  `xml:"data"`
	Files []xarFile `xml:"file"`
}

type xarData struct {
	Length   int64 `xml:"length"`
	Offset   int64 `xml:"offset"`
	Size     int64 `xml:"size"`
	Encoding struct {
		Style string `xml:"style,attr"`
	} `xml:"encoding"`
	// Archived is the checksum of the stored (compressed) bytes; the table
	// of contents, and so the signature, covers it.
	Archived struct {
		Style string `xml:"style,attr"`
		Sum   string `xml:",chardata"`
	} `xml:"archived-checksum"`
}

func openXar(r io.ReaderAt, size int64) (*xarArchive, error) {
	var hdr [28]byte
	if size < int64(len(hdr)) {
		return nil, errors.New("not a xar archive")
	}
	if _, err := r.ReadAt(hdr[:], 0); err != nil {
		return nil, err
	}
	if binary.BigEndian.Uint32(hdr[0:]) != xarMagic {
		return nil, errors.New("not a xar archive")
	}
	hsize := int64(binary.BigEndian.Uint16(hdr[4:]))
	clen := int64(binary.BigEndian.Uint64(hdr[8:]))
	ulen := int64(binary.BigEndian.Uint64(hdr[16:]))
	if hsize < 28 || clen <= 0 || clen > 64<<20 || ulen > 256<<20 || hsize+clen > size {
		return nil, errors.New("damaged xar header")
	}
	x := &xarArchive{r: r, size: size, heap: hsize + clen, cksumAlg: binary.BigEndian.Uint32(hdr[24:])}
	x.tocBytes = make([]byte, clen)
	if _, err := r.ReadAt(x.tocBytes, hsize); err != nil {
		return nil, err
	}
	zr, err := zlib.NewReader(bytes.NewReader(x.tocBytes))
	if err != nil {
		return nil, errors.New("damaged table of contents")
	}
	raw, err := io.ReadAll(io.LimitReader(zr, ulen+1))
	if err != nil || int64(len(raw)) > ulen {
		return nil, errors.New("damaged table of contents")
	}
	if err := xml.Unmarshal(raw, &x.toc); err != nil {
		return nil, errors.New("damaged table of contents")
	}
	return x, nil
}

// find returns the file at a slash-separated path.
func (x *xarArchive) find(name string) *xarFile {
	parts := strings.Split(name, "/")
	files := x.toc.Files
	for i, p := range parts {
		var next *xarFile
		for j := range files {
			if files[j].Name == p {
				next = &files[j]
				break
			}
		}
		if next == nil {
			return nil
		}
		if i == len(parts)-1 {
			return next
		}
		files = next.Files
	}
	return nil
}

// read returns a file's content, at most limit bytes of it.
func (x *xarArchive) read(f *xarFile, limit int64) ([]byte, error) {
	if f == nil || f.Data == nil {
		return nil, errors.New("missing file")
	}
	d := f.Data
	// Stored bytes may exceed the content slightly when compression does not help.
	if d.Offset < 0 || d.Length < 0 || x.heap+d.Offset+d.Length > x.size || d.Size > limit || d.Length > limit+limit/8+4096 {
		return nil, errors.New("file out of range or too large")
	}
	src := io.NewSectionReader(x.r, x.heap+d.Offset, d.Length)
	if x.signed && d.Archived.Style == "" {
		return nil, errors.New("a file in the signed package has no checksum, so Forest cannot tell whether it was changed after signing")
	}
	if err := checkArchived(src, d); err != nil {
		return nil, err
	}
	var rd io.Reader
	switch d.Encoding.Style {
	case "", "application/octet-stream":
		rd = src
	case "application/x-gzip": // xar's name for zlib
		zr, err := zlib.NewReader(src)
		if err != nil {
			return nil, err
		}
		rd = zr
	case "application/x-bzip2":
		rd = bzip2.NewReader(src)
	default:
		return nil, fmt.Errorf("compressed with %s, which Forest cannot read", d.Encoding.Style)
	}
	return io.ReadAll(io.LimitReader(rd, limit))
}

// checkArchived compares a file's stored bytes with the checksum the table
// of contents gives for them. Files Forest reads are small (Distribution,
// PackageInfo), so reading them twice costs nothing.
func checkArchived(src *io.SectionReader, d *xarData) error {
	var h hash.Hash
	switch d.Archived.Style {
	case "":
		return nil // no checksum recorded
	case "sha1":
		h = sha1.New()
	case "sha256":
		h = sha256.New()
	case "md5":
		h = md5.New()
	default:
		return fmt.Errorf("checksum %s, which Forest cannot check", d.Archived.Style)
	}
	if _, err := io.Copy(h, io.NewSectionReader(src, 0, src.Size())); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(strings.TrimSpace(d.Archived.Sum)) {
		return errors.New("a file in the package does not match its checksum; the package is damaged or was changed")
	}
	return nil
}

// signedBy is a package's verified signature: the signing certificate, the
// rest of the chain the package carries, and whether that chain leads to
// Apple.
type signedBy struct {
	cert    *x509.Certificate
	chain   []*x509.Certificate
	byApple bool
}

var (
	appleRootsOnce sync.Once
	appleRoots     *x509.CertPool
	packageRoots   func() *x509.CertPool = func() *x509.CertPool {
		appleRootsOnce.Do(func() {
			appleRoots = x509.NewCertPool()
			rest := []byte(appleRootsPEM)
			for {
				var b *pem.Block
				if b, rest = pem.Decode(rest); b == nil {
					break
				}
				if c, err := x509.ParseCertificate(b.Bytes); err == nil {
					appleRoots.AddCert(c)
				}
			}
		})
		return appleRoots
	}
)

// SetPackageRootsForTest makes package signatures chain to pool instead of
// Apple's roots. Tests only; it returns the function that undoes it.
func SetPackageRootsForTest(pool *x509.CertPool) (restore func()) {
	saved := packageRoots
	packageRoots = func() *x509.CertPool { return pool }
	return func() { packageRoots = saved }
}

// Apple's certificate extensions are marked critical; Forest reads the ones
// it needs itself.
var appleOID = asn1.ObjectIdentifier{1, 2, 840, 113635}

// oidDeveloperIDInstaller marks a Developer ID Installer certificate.
var oidDeveloperIDInstaller = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 1, 14}

func hasExtension(c *x509.Certificate, oid asn1.ObjectIdentifier) bool {
	for _, e := range c.Extensions {
		if e.Id.Equal(oid) {
			return true
		}
	}
	return false
}

// chainsToApple checks that cert was issued, through the intermediates the
// package carries, by one of Apple's roots. It is checked at the time the
// certificate was issued: a package stays installable after its signing
// certificate expires.
func chainsToApple(cert *x509.Certificate, chain []*x509.Certificate) bool {
	strip := func(c *x509.Certificate) *x509.Certificate {
		cc := *c
		cc.UnhandledCriticalExtensions = nil
		for _, oid := range c.UnhandledCriticalExtensions {
			if len(oid) < len(appleOID) || !oid[:len(appleOID)].Equal(appleOID) {
				cc.UnhandledCriticalExtensions = append(cc.UnhandledCriticalExtensions, oid)
			}
		}
		return &cc
	}
	inter := x509.NewCertPool()
	for _, c := range chain {
		if !c.Equal(cert) {
			inter.AddCert(strip(c))
		}
	}
	_, err := strip(cert).Verify(x509.VerifyOptions{Roots: packageRoots(), Intermediates: inter,
		CurrentTime: cert.NotBefore.Add(time.Minute), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	return err == nil
}

// signer checks the archive's signature and returns who signed it, or nil
// for an unsigned archive.
func (x *xarArchive) signer() (*signedBy, error) {
	s := x.toc.Signature
	if s == nil && x.toc.CMS == nil {
		return nil, nil
	}
	sum, ch, err := x.checksum()
	if err != nil {
		return nil, err
	}
	if s == nil {
		return x.cmsSigner(sum)
	}
	if len(s.Certs) == 0 || len(s.Certs) > 16 {
		return nil, errors.New("the package's signature has no certificate")
	}
	var chain []*x509.Certificate
	for _, enc := range s.Certs {
		der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(enc), ""))
		if err != nil {
			return nil, errors.New("the package's signing certificate cannot be read")
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, errors.New("the package's signing certificate cannot be read")
		}
		chain = append(chain, c)
	}
	cert := chain[0]
	sig, err := x.heapBytes(s.Offset, s.Size)
	if err != nil {
		return nil, errors.New("the package's signature cannot be read")
	}
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || s.Style != "RSA" {
		return nil, errors.New("the package is signed with a kind of key Forest cannot check")
	}
	if rsa.VerifyPKCS1v15(pub, ch, sum, sig) != nil {
		return nil, errors.New("the package's signature does not match; the file was changed after signing")
	}
	return &signedBy{cert: cert, chain: chain, byApple: chainsToApple(cert, chain)}, nil
}

// checksum checks the table of contents against its stored checksum and
// returns it, which is what a signature signs.
func (x *xarArchive) checksum() ([]byte, crypto.Hash, error) {
	c := x.toc.Checksum
	if c == nil {
		return nil, 0, errors.New("the package is signed but has no checksum")
	}
	var h hash.Hash
	var ch crypto.Hash
	switch c.Style {
	case "sha1":
		h, ch = sha1.New(), crypto.SHA1
	case "sha256":
		h, ch = sha256.New(), crypto.SHA256
	default:
		return nil, 0, fmt.Errorf("the package's checksum uses %s, which Forest cannot check", c.Style)
	}
	h.Write(x.tocBytes)
	sum := h.Sum(nil)
	stored, err := x.heapBytes(c.Offset, c.Size)
	if err != nil || !bytes.Equal(stored, sum) {
		return nil, 0, errors.New("the package's table of contents does not match its checksum; the file is damaged or was changed after signing")
	}
	return sum, ch, nil
}

func (x *xarArchive) cmsSigner(sum []byte) (*signedBy, error) {
	c := x.toc.CMS
	if c.Offset < 0 || c.Size <= 0 || c.Size > 1<<20 || x.heap+c.Offset+c.Size > x.size {
		return nil, errors.New("the package's signature cannot be read")
	}
	der := make([]byte, c.Size)
	if _, err := x.r.ReadAt(der, x.heap+c.Offset); err != nil {
		return nil, errors.New("the package's signature cannot be read")
	}
	p7, err := pkcs7.Parse(der)
	if err != nil {
		return nil, errors.New("the package's signature cannot be read")
	}
	if len(p7.Signers) == 0 {
		// Only a bag of certificates, as on Apple's software update
		// packages: nothing here signs the package.
		return nil, nil
	}
	p7.Content = sum
	if err := p7.Verify(); err != nil {
		return nil, errors.New("the package's signature does not match; the file was changed after signing")
	}
	cert := p7.GetOnlySigner()
	if cert == nil {
		return nil, errors.New("the package's signature has no single signer")
	}
	return &signedBy{cert: cert, chain: p7.Certificates, byApple: chainsToApple(cert, p7.Certificates)}, nil
}

func (x *xarArchive) heapBytes(off, n int64) ([]byte, error) {
	if off < 0 || n <= 0 || n > 1<<16 || x.heap+off+n > x.size {
		return nil, errors.New("out of range")
	}
	b := make([]byte, n)
	_, err := x.r.ReadAt(b, x.heap+off)
	return b, err
}

// Distribution and PackageInfo, the parts Forest uses.
type pkgDistribution struct {
	Title   string `xml:"title"`
	Product *struct {
		ID      string `xml:"id,attr"`
		Version string `xml:"version,attr"`
	} `xml:"product"`
	OS []struct {
		Min string `xml:"min,attr"`
	} `xml:"allowed-os-versions>os-version"`
	Refs []struct {
		ID      string `xml:"id,attr"`
		Version string `xml:"version,attr"`
		Target  string `xml:",chardata"`
	} `xml:"pkg-ref"`
}

type pkgPackageInfo struct {
	Identifier string      `xml:"identifier,attr"`
	Version    string      `xml:"version,attr"`
	Location   string      `xml:"install-location,attr"`
	Bundles    []pkgBundle `xml:"bundle"`
}

type pkgBundle struct {
	ID      string      `xml:"id,attr"`
	Path    string      `xml:"path,attr"`
	Short   string      `xml:"CFBundleShortVersionString,attr"`
	Version string      `xml:"CFBundleVersion,attr"`
	Nested  []pkgBundle `xml:"bundle"`
}

// readPkg checks that r is a macOS installer package and reads what it
// installs. The error text is shown to the person who uploaded it.
func readPkg(r io.ReaderAt, size int64) (*pkgInfo, error) {
	x, err := openXar(r, size)
	if err != nil {
		if isBundlePkg(r, size) {
			return nil, errors.New("this is an old bundle-style package (a folder), which cannot be uploaded as one file. Build a flat package with pkgbuild or productbuild")
		}
		return nil, errors.New("this is not a macOS installer package (.pkg). Build one with pkgbuild or productbuild")
	}
	signed, err := x.signer()
	if err != nil {
		return nil, err
	}
	x.signed = signed != nil

	var infos []pkgPackageInfo
	var dist *pkgDistribution
	if f := x.find("Distribution"); f != nil {
		raw, err := x.read(f, 4<<20)
		if err != nil {
			return nil, fmt.Errorf("could not read the package's Distribution file: %v", err)
		}
		dist = &pkgDistribution{}
		if err := xml.Unmarshal(raw, dist); err != nil {
			return nil, errors.New("the package's Distribution file is not valid XML")
		}
		seen := 0
		for _, f := range x.toc.Files {
			if f.Type == "directory" && strings.HasSuffix(f.Name, ".pkg") {
				if seen++; seen > maxComponents {
					return nil, fmt.Errorf("this package holds more than %d component packages, more than Forest reads", maxComponents)
				}
				pi, err := x.packageInfoIn(f.Files)
				if errors.Is(err, errNoPackageInfo) {
					continue
				}
				if err != nil {
					return nil, fmt.Errorf("could not read %s/PackageInfo: %v", f.Name, err)
				}
				infos = append(infos, *pi)
			}
		}
	} else {
		pi, err := x.packageInfoIn(x.toc.Files)
		if errors.Is(err, errNoPackageInfo) {
			return nil, errors.New("this package has neither a Distribution nor a PackageInfo file, so Forest cannot tell what it installs")
		}
		if err != nil {
			return nil, fmt.Errorf("could not read the package's PackageInfo file: %v", err)
		}
		infos = append(infos, *pi)
	}
	if len(infos) == 0 {
		return nil, errors.New("this package holds no component packages, so it installs nothing")
	}
	if dist != nil {
		// The Distribution's order, not the archive's: its first component is the main one.
		rank := map[string]int{}
		for _, r := range dist.Refs {
			if _, ok := rank[r.ID]; !ok {
				rank[r.ID] = len(rank)
			}
		}
		slices.SortStableFunc(infos, func(a, b pkgPackageInfo) int {
			ra, oka := rank[a.Identifier]
			rb, okb := rank[b.Identifier]
			switch {
			case oka && okb:
				return ra - rb
			case oka:
				return -1
			case okb:
				return 1
			}
			return 0
		})
	}

	contents := &core.MacContents{}
	for _, pi := range infos {
		if pi.Identifier != "" {
			contents.Packages = append(contents.Packages, pi.Identifier)
		}
		contents.Apps = append(contents.Apps, installedApps(pi)...)
	}
	info := &pkgInfo{Contents: contents}

	// Identity: one app is the app; otherwise the product or its first component.
	shared := sharedVersion(contents.Apps)
	switch {
	case len(contents.Apps) == 1:
		a := contents.Apps[0]
		info.Identifier, info.Name = a.BundleID, strings.TrimSuffix(path.Base(a.Path), ".app")
		info.Version, info.Build = a.Short, a.Version
	case dist != nil && dist.Product != nil && dist.Product.ID != "":
		info.Identifier, info.Version = dist.Product.ID, dist.Product.Version
	default:
		info.Identifier, info.Version = infos[0].Identifier, infos[0].Version
	}
	if info.Version == "" || info.Version == "0" {
		info.Version = shared
	}
	if info.Version == "" || info.Version == "0" {
		for _, pi := range infos {
			if pi.Version != "" && pi.Version != "0" {
				info.Version = pi.Version
				break
			}
		}
	}
	if info.Version == "" {
		return nil, errors.New("this package states no version (neither its product, its apps nor its components have one), so Forest cannot tell one upload from the next. Give it a version with pkgbuild --version")
	}
	if dist != nil {
		if strings.TrimSpace(dist.Title) != "" && len(contents.Apps) != 1 {
			info.Name = strings.TrimSpace(dist.Title)
		}
		for _, o := range dist.OS {
			if o.Min != "" {
				info.MinOS = o.Min
				break
			}
		}
	}
	if info.Identifier == "" {
		return nil, errors.New("this package has no identifier. Give it one with pkgbuild --identifier")
	}
	if signed != nil {
		info.Signing = pkgSigning(signed)
	}
	return info, nil
}

var errNoPackageInfo = errors.New("no PackageInfo file")

// packageInfoIn reads the PackageInfo file among files (a component's
// directory listing, or the archive root).
func (x *xarArchive) packageInfoIn(files []xarFile) (*pkgPackageInfo, error) {
	var f *xarFile
	for i := range files {
		if files[i].Name == "PackageInfo" {
			f = &files[i]
			break
		}
	}
	if f == nil {
		return nil, errNoPackageInfo
	}
	raw, err := x.read(f, 4<<20)
	if err != nil {
		return nil, err
	}
	var pi pkgPackageInfo
	if err := xml.Unmarshal(raw, &pi); err != nil {
		return nil, errors.New("it is not valid XML")
	}
	return &pi, nil
}

// installedApps lists the app bundles a component puts under /Applications,
// leaving out apps nested inside other bundles.
func installedApps(pi pkgPackageInfo) []core.MacApp {
	var out []core.MacApp
	loc := pi.Location
	if loc == "" {
		loc = "/"
	}
	for _, b := range pi.Bundles {
		p := path.Clean(path.Join(loc, b.Path))
		if b.ID == "" || !strings.HasSuffix(p, ".app") || !strings.HasPrefix(p, "/Applications/") {
			continue
		}
		if strings.Contains(strings.TrimSuffix(strings.TrimPrefix(p, "/Applications/"), ".app"), ".app/") {
			continue
		}
		out = append(out, core.MacApp{BundleID: b.ID, Path: p, Short: b.Short, Version: b.Version,
			Label: core.AppVersionLabel(firstOf(b.Short, b.Version), b.Version)})
	}
	return out
}

// sharedVersion is the version every app shares, if they share one.
func sharedVersion(apps []core.MacApp) string {
	v := ""
	for i, a := range apps {
		s := firstOf(a.Short, a.Version)
		if i > 0 && s != v {
			return ""
		}
		v = s
	}
	return v
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// pkgSigning describes a verified signature. Who signed is shown only for a
// certificate Apple issued: anyone can make a certificate with any name.
func pkgSigning(sb *signedBy) *core.AppSigning {
	cert := sb.cert
	sum := sha256.Sum256(cert.Raw)
	s := &core.AppSigning{Distribution: "untrusted", CertSHA256: hex.EncodeToString(sum[:])}
	if !sb.byApple {
		return s
	}
	s.Distribution = "other"
	s.Team, s.TeamID = firstOf(firstOfList(cert.Subject.Organization), cert.Subject.CommonName), firstOfList(cert.Subject.OrganizationalUnit)
	switch cn := cert.Subject.CommonName; {
	case hasExtension(cert, oidDeveloperIDInstaller):
		s.Distribution = "developer_id"
	case strings.HasPrefix(cn, "3rd Party Mac Developer Installer:"), strings.HasPrefix(cn, "Mac Installer Distribution:"):
		// Mac App Store submission certificates: Macs do not install these packages outside the App Store.
		s.Distribution = "app_store"
	case slices.Contains(cert.Subject.Organization, "Apple Inc.") && strings.HasPrefix(cn, "Software Update"):
		s.Distribution = "apple"
	}
	return s
}

func firstOfList(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}

// isBundlePkg spots a zipped bundle-style package, which some tools produce.
func isBundlePkg(r io.ReaderAt, size int64) bool {
	var b [4]byte
	if size < 4 {
		return false
	}
	_, _ = r.ReadAt(b[:], 0)
	return string(b[:]) == "PK\x03\x04"
}
