// Package testpkg builds small macOS installer packages (xar archives) for
// tests: component packages and product archives, unsigned or signed with a
// throwaway RSA key the way productsign signs them.
package testpkg

import (
	"bytes"
	"compress/zlib"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// Signer is a certificate and key that sign packages. Root issued Cert;
// a test that trusts Root (app.SetPackageRootsForTest) sees the package as
// signed by Apple. Root is nil for a self-signed certificate.
type Signer struct {
	Cert *x509.Certificate
	Key  *rsa.PrivateKey
	Root *x509.Certificate
}

// Roots is a pool holding the signer's root.
func (s *Signer) Roots() *x509.CertPool {
	p := x509.NewCertPool()
	if s.Root != nil {
		p.AddCert(s.Root)
	}
	return p
}

// oidDeveloperIDInstaller is the extension Apple puts in Developer ID
// Installer certificates, marked critical as Apple does.
var oidDeveloperIDInstaller = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 1, 14}

func newKey() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
}

func mustCert(tmpl, parent *x509.Certificate, pub *rsa.PublicKey, signer *rsa.PrivateKey) *x509.Certificate {
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
	if err != nil {
		panic(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c
}

// NewSigner makes a test root and an installer certificate it issues, with
// the subject and extension of an Apple installer certificate:
// "Developer ID Installer: <team> (<id>)".
func NewSigner(cn, team, teamID string) *Signer {
	rootKey, key := newKey(), newKey()
	now := time.Now()
	rootTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Forest Test Root CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	root := mustCert(rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	leaf := mustCert(&x509.Certificate{SerialNumber: big.NewInt(2),
		Subject:   pkix.Name{CommonName: cn, Organization: []string{team}, OrganizationalUnit: []string{teamID}},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(300 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtraExtensions: []pkix.Extension{{Id: oidDeveloperIDInstaller, Critical: true, Value: []byte{0x05, 0x00}}}},
		root, &key.PublicKey, rootKey)
	return &Signer{Cert: leaf, Key: key, Root: root}
}

// NewSelfSigned makes a certificate that only claims to be an installer
// certificate: same subject, but nobody issued it.
func NewSelfSigned(cn, team, teamID string) *Signer {
	key := newKey()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(3),
		Subject:   pkix.Name{CommonName: cn, Organization: []string{team}, OrganizationalUnit: []string{teamID}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour)}
	return &Signer{Cert: mustCert(tmpl, tmpl, &key.PublicKey, key), Key: key}
}

// App is an app bundle a component installs.
type App struct {
	ID, Path, Short, Version string
}

// Component is one component package.
type Component struct {
	ID, Version, Location string // Location: install-location, e.g. /Applications
	Apps                  []App
}

// Spec describes the package to build.
type Spec struct {
	// Product makes a product archive (Distribution plus components);
	// otherwise the package is the first component on its own.
	Product      bool
	Title        string
	ProductID    string
	ProductVer   string
	MinOS        string
	Components   []Component
	Signer       *Signer
	TamperedTOC  bool // change the table of contents after signing
	TamperedFile bool // change the files' contents after their checksums were recorded
	NoChecksums  bool // leave out the files' checksums, as old xar tools did
	PayloadBytes int  // size of each component's fake Payload
}

type file struct {
	name string
	data []byte
	kids []*file
}

// Build returns the package.
func Build(s Spec) []byte {
	var root []*file
	if s.Product {
		root = append(root, &file{name: "Distribution", data: []byte(distribution(s))})
		for _, c := range s.Components {
			root = append(root, &file{name: c.ID + ".pkg", kids: []*file{
				{name: "PackageInfo", data: []byte(packageInfo(c))},
				{name: "Payload", data: bytes.Repeat([]byte{0x1f}, s.PayloadBytes)},
			}})
		}
	} else {
		c := s.Components[0]
		root = append(root, &file{name: "PackageInfo", data: []byte(packageInfo(c))},
			&file{name: "Payload", data: bytes.Repeat([]byte{0x1f}, s.PayloadBytes)})
	}

	// Heap: checksum, signature, then the files.
	sigSize := 0
	if s.Signer != nil {
		sigSize = s.Signer.Key.Size()
	}
	var heap bytes.Buffer
	heap.Write(make([]byte, 20+sigSize))
	var toc strings.Builder
	toc.WriteString(`<?xml version="1.0" encoding="UTF-8"?><xar><toc><checksum style="sha1"><offset>0</offset><size>20</size></checksum>`)
	if s.Signer != nil {
		certs := "<X509Certificate>" + base64.StdEncoding.EncodeToString(s.Signer.Cert.Raw) + "</X509Certificate>"
		if s.Signer.Root != nil {
			certs += "<X509Certificate>" + base64.StdEncoding.EncodeToString(s.Signer.Root.Raw) + "</X509Certificate>"
		}
		fmt.Fprintf(&toc, `<signature style="RSA"><offset>20</offset><size>%d</size><KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#"><X509Data>%s</X509Data></KeyInfo></signature>`,
			sigSize, certs)
	}
	id := 0
	var write func(fs []*file)
	write = func(fs []*file) {
		for _, f := range fs {
			id++
			if f.kids != nil {
				fmt.Fprintf(&toc, `<file id="%d"><name>%s</name><type>directory</type>`, id, f.name)
				write(f.kids)
				toc.WriteString(`</file>`)
				continue
			}
			var z bytes.Buffer
			zw := zlib.NewWriter(&z)
			_, _ = zw.Write(f.data)
			_ = zw.Close()
			sum := sha1.Sum(z.Bytes())
			if s.TamperedFile {
				sum[0] ^= 0xff
			}
			cksum := fmt.Sprintf(`<archived-checksum style="sha1">%x</archived-checksum>`, sum)
			if s.NoChecksums {
				cksum = ""
			}
			fmt.Fprintf(&toc, `<file id="%d"><name>%s</name><type>file</type><data><length>%d</length><offset>%d</offset><size>%d</size><encoding style="application/x-gzip"/>%s</data></file>`,
				id, f.name, z.Len(), heap.Len(), len(f.data), cksum)
			heap.Write(z.Bytes())
		}
	}
	write(root)
	toc.WriteString(`</toc></xar>`)

	var ztoc bytes.Buffer
	zw := zlib.NewWriter(&ztoc)
	_, _ = zw.Write([]byte(toc.String()))
	_ = zw.Close()
	sum := sha1.Sum(ztoc.Bytes())
	h := heap.Bytes()
	copy(h, sum[:])
	if s.Signer != nil {
		sig, err := rsa.SignPKCS1v15(rand.Reader, s.Signer.Key, crypto.SHA1, sum[:])
		if err != nil {
			panic(err)
		}
		copy(h[20:], sig)
	}
	tocBytes := ztoc.Bytes()
	if s.TamperedTOC {
		// Same length, different content: the stored checksum no longer matches.
		var z2 bytes.Buffer
		zw := zlib.NewWriter(&z2)
		_, _ = zw.Write([]byte(strings.Replace(toc.String(), "<toc>", "<toc> ", 1)))
		_ = zw.Close()
		tocBytes = z2.Bytes()
	}

	var out bytes.Buffer
	hdr := make([]byte, 28)
	binary.BigEndian.PutUint32(hdr[0:], 0x78617221)
	binary.BigEndian.PutUint16(hdr[4:], 28)
	binary.BigEndian.PutUint16(hdr[6:], 1)
	binary.BigEndian.PutUint64(hdr[8:], uint64(len(tocBytes)))
	binary.BigEndian.PutUint64(hdr[16:], uint64(len(toc.String())+1))
	binary.BigEndian.PutUint32(hdr[24:], 1)
	out.Write(hdr)
	out.Write(tocBytes)
	out.Write(h)
	return out.Bytes()
}

func distribution(s Spec) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?><installer-gui-script minSpecVersion="1">`)
	if s.Title != "" {
		fmt.Fprintf(&b, `<title>%s</title>`, s.Title)
	}
	if s.ProductID != "" {
		fmt.Fprintf(&b, `<product id="%s" version="%s"/>`, s.ProductID, s.ProductVer)
	}
	if s.MinOS != "" {
		fmt.Fprintf(&b, `<allowed-os-versions><os-version min="%s"/></allowed-os-versions>`, s.MinOS)
	}
	b.WriteString(`<choices-outline><line choice="default">`)
	for _, c := range s.Components {
		fmt.Fprintf(&b, `<pkg-ref id="%s"/>`, c.ID)
	}
	b.WriteString(`</line></choices-outline>`)
	for _, c := range s.Components {
		fmt.Fprintf(&b, `<pkg-ref id="%s" version="%s" onConclusion="none">#%s.pkg</pkg-ref>`, c.ID, c.Version, c.ID)
	}
	b.WriteString(`</installer-gui-script>`)
	return b.String()
}

func packageInfo(c Component) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="utf-8"?><pkg-info format-version="2" identifier="%s" version="%s" install-location="%s" auth="root"><payload numberOfFiles="1" installKBytes="1"/>`,
		c.ID, c.Version, c.Location)
	for _, a := range c.Apps {
		fmt.Fprintf(&b, `<bundle path="%s" id="%s" CFBundleShortVersionString="%s" CFBundleVersion="%s"/>`, a.Path, a.ID, a.Short, a.Version)
	}
	b.WriteString(`</pkg-info>`)
	return b.String()
}
