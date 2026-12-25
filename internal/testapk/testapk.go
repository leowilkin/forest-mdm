// Package testapk builds small Android app files for tests: a binary
// AndroidManifest.xml, optionally a resources.arsc for the label, and a
// signing certificate in an APK Signing Block (v2) or a JAR signature (v1).
// The files are not real apps and carry no valid signature; they hold just
// what Forest reads.
package testapk

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"math/big"
	"time"
	"unicode/utf16"

	"github.com/smallstep/pkcs7"
)

// Signer is a signing key and its self-signed certificate.
type Signer struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
}

// NewSigner makes a signer whose certificate has the common name cn.
func NewSigner(cn string) *Signer {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn, Organization: []string{"Example Test Org"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &Signer{Cert: cert, Key: key}
}

// Spec describes the app to build.
type Spec struct {
	Package     string
	VersionCode int
	VersionName string
	MinSDK      int
	Label       string // a literal label
	LabelRes    string // a label through @string, resolved from resources.arsc
	TestOnly    bool
	Split       string
	Signer      *Signer // nil: unsigned
	V1          bool    // sign with a JAR signature instead of the signing block
	Bundle      bool    // look like an app bundle
}

// Android attribute resource ids.
const (
	attrLabel       = 0x01010001
	attrMinSDK      = 0x0101020c
	attrVersionCode = 0x0101021b
	attrVersionName = 0x0101021c
	attrTestOnly    = 0x01010272
	labelRef        = 0x7f010000
)

// Build returns the .apk bytes.
func Build(s Spec) []byte {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		w, err := z.Create(name)
		if err != nil {
			panic(err)
		}
		_, _ = w.Write(data)
	}
	add("AndroidManifest.xml", manifest(s))
	if s.LabelRes != "" {
		add("resources.arsc", arsc(s.LabelRes))
	}
	add("classes.dex", bytes.Repeat([]byte{0xde}, 32<<10))
	if s.Bundle {
		add("BundleConfig.pb", []byte{0})
	}
	if s.Signer != nil && s.V1 {
		sd, err := pkcs7.NewSignedData([]byte("Signature-Version: 1.0\r\n"))
		if err != nil {
			panic(err)
		}
		if err := sd.AddSigner(s.Signer.Cert, s.Signer.Key, pkcs7.SignerInfoConfig{}); err != nil {
			panic(err)
		}
		raw, err := sd.Finish()
		if err != nil {
			panic(err)
		}
		add("META-INF/CERT.EC", raw)
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	out := buf.Bytes()
	if s.Signer != nil && !s.V1 {
		out = withSigningBlock(out, s.Signer.Cert.Raw)
	}
	return out
}

// ---- binary XML ----

type pool struct {
	strs  []string
	index map[string]uint32
}

func (p *pool) add(s string) uint32 {
	if i, ok := p.index[s]; ok {
		return i
	}
	p.index[s] = uint32(len(p.strs))
	p.strs = append(p.strs, s)
	return p.index[s]
}

func (p *pool) chunk() []byte {
	var body bytes.Buffer
	offsets := make([]uint32, len(p.strs))
	for i, s := range p.strs {
		offsets[i] = uint32(body.Len())
		u := utf16.Encode([]rune(s))
		_ = binary.Write(&body, binary.LittleEndian, uint16(len(u)))
		_ = binary.Write(&body, binary.LittleEndian, u)
		_ = binary.Write(&body, binary.LittleEndian, uint16(0))
	}
	for body.Len()%4 != 0 {
		body.WriteByte(0)
	}
	hdr := 28
	start := hdr + 4*len(p.strs)
	var c bytes.Buffer
	w := func(v any) { _ = binary.Write(&c, binary.LittleEndian, v) }
	w(uint16(0x0001))
	w(uint16(hdr))
	w(uint32(start + body.Len()))
	w(uint32(len(p.strs)))
	w(uint32(0)) // styles
	w(uint32(0)) // flags: UTF-16
	w(uint32(start))
	w(uint32(0))
	w(offsets)
	c.Write(body.Bytes())
	return c.Bytes()
}

type attr struct {
	ns, name uint32
	raw      uint32
	typ      uint8
	data     uint32
}

func element(name uint32, attrs []attr) []byte {
	var c bytes.Buffer
	w := func(v any) { _ = binary.Write(&c, binary.LittleEndian, v) }
	w(uint16(0x0102))
	w(uint16(16))
	w(uint32(16 + 20 + 20*len(attrs)))
	w(uint32(1))          // line
	w(uint32(0xffffffff)) // comment
	w(uint32(0xffffffff)) // ns
	w(name)
	w(uint16(20))
	w(uint16(20))
	w(uint16(len(attrs)))
	w(uint16(0))
	w(uint16(0))
	w(uint16(0))
	for _, a := range attrs {
		w(a.ns)
		w(a.name)
		w(a.raw)
		w(uint16(8))
		w(uint8(0))
		w(a.typ)
		w(a.data)
	}
	return c.Bytes()
}

func manifest(s Spec) []byte {
	p := &pool{index: map[string]uint32{}}
	// Attribute names with resource ids come first, in the order of the map.
	ids := []uint32{attrLabel, attrMinSDK, attrVersionCode, attrVersionName, attrTestOnly}
	for _, n := range []string{"label", "minSdkVersion", "versionCode", "versionName", "testOnly"} {
		p.add(n)
	}
	ns := p.add("http://schemas.android.com/apk/res/android")
	str := func(v string) attr { i := p.add(v); return attr{raw: i, typ: 0x03, data: i} }
	intv := func(v int) attr { return attr{raw: 0xffffffff, typ: 0x10, data: uint32(v)} }
	named := func(a attr, name uint32, android bool) attr {
		a.name, a.ns = name, 0xffffffff
		if android {
			a.ns = ns
		}
		return a
	}
	man := []attr{named(str(s.Package), p.add("package"), false), named(intv(s.VersionCode), 2, true)}
	if s.VersionName != "" {
		man = append(man, named(str(s.VersionName), 3, true))
	}
	if s.Split != "" {
		man = append(man, named(str(s.Split), p.add("split"), false))
	}
	var appAttrs []attr
	switch {
	case s.LabelRes != "":
		appAttrs = append(appAttrs, named(attr{raw: 0xffffffff, typ: 0x01, data: labelRef}, 0, true))
	case s.Label != "":
		appAttrs = append(appAttrs, named(str(s.Label), 0, true))
	}
	if s.TestOnly {
		appAttrs = append(appAttrs, named(attr{raw: 0xffffffff, typ: 0x12, data: 0xffffffff}, 4, true))
	}
	var chunks bytes.Buffer
	chunks.Write(element(p.add("manifest"), man))
	if s.MinSDK > 0 {
		chunks.Write(element(p.add("uses-sdk"), []attr{named(intv(s.MinSDK), 1, true)}))
	}
	chunks.Write(element(p.add("application"), appAttrs))

	var resMap bytes.Buffer
	_ = binary.Write(&resMap, binary.LittleEndian, uint16(0x0180))
	_ = binary.Write(&resMap, binary.LittleEndian, uint16(8))
	_ = binary.Write(&resMap, binary.LittleEndian, uint32(8+4*len(ids)))
	_ = binary.Write(&resMap, binary.LittleEndian, ids)

	sp := p.chunk()
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, uint16(0x0003))
	_ = binary.Write(&out, binary.LittleEndian, uint16(8))
	_ = binary.Write(&out, binary.LittleEndian, uint32(8+len(sp)+resMap.Len()+chunks.Len()))
	out.Write(sp)
	out.Write(resMap.Bytes())
	out.Write(chunks.Bytes())
	return out.Bytes()
}

// arsc is a resource table with one string, 0x7f010000, in the default
// configuration.
func arsc(label string) []byte {
	global := (&pool{index: map[string]uint32{}})
	global.add(label)
	gp := global.chunk()

	const cfgSize = 64
	typeHdr := 20 + cfgSize
	var typ bytes.Buffer
	w := func(b *bytes.Buffer, v any) { _ = binary.Write(b, binary.LittleEndian, v) }
	w(&typ, uint16(0x0201))
	w(&typ, uint16(typeHdr))
	w(&typ, uint32(typeHdr+4+16))
	w(&typ, uint8(1)) // type id
	w(&typ, uint8(0)) // flags
	w(&typ, uint16(0))
	w(&typ, uint32(1))         // entries
	w(&typ, uint32(typeHdr+4)) // entries start
	w(&typ, uint32(cfgSize))
	typ.Write(make([]byte, cfgSize-4))
	w(&typ, uint32(0)) // offset of entry 0
	w(&typ, uint16(8)) // entry size
	w(&typ, uint16(0)) // flags
	w(&typ, uint32(0)) // key
	w(&typ, uint16(8)) // Res_value
	w(&typ, uint8(0))
	w(&typ, uint8(0x03))
	w(&typ, uint32(0))

	const pkgHdr = 288
	var pkg bytes.Buffer
	w(&pkg, uint16(0x0200))
	w(&pkg, uint16(pkgHdr))
	w(&pkg, uint32(pkgHdr+typ.Len()))
	w(&pkg, uint32(0x7f))
	pkg.Write(make([]byte, pkgHdr-12))
	pkg.Write(typ.Bytes())

	var out bytes.Buffer
	w(&out, uint16(0x0002))
	w(&out, uint16(12))
	w(&out, uint32(12+len(gp)+pkg.Len()))
	w(&out, uint32(1))
	out.Write(gp)
	out.Write(pkg.Bytes())
	return out.Bytes()
}

// ---- APK Signing Block ----

func lp(parts ...[]byte) []byte {
	var b bytes.Buffer
	for _, p := range parts {
		_ = binary.Write(&b, binary.LittleEndian, uint32(len(p)))
		b.Write(p)
	}
	return b.Bytes()
}

// withSigningBlock puts a v2 block holding cert right before the central
// directory and moves the directory offset to match.
func withSigningBlock(apk, cert []byte) []byte {
	signed := append(append(lp(nil), lp(lp(cert))...), lp(nil)...) // digests, certificates, attributes
	signer := lp(signed, nil, nil)                                 // signed data, signatures, public key
	value := lp(lp(signer))                                        // signers
	var pairs bytes.Buffer
	_ = binary.Write(&pairs, binary.LittleEndian, uint64(4+len(value)))
	_ = binary.Write(&pairs, binary.LittleEndian, uint32(0x7109871a))
	pairs.Write(value)
	size := uint64(pairs.Len() + 8 + 16)
	var block bytes.Buffer
	_ = binary.Write(&block, binary.LittleEndian, size)
	block.Write(pairs.Bytes())
	_ = binary.Write(&block, binary.LittleEndian, size)
	block.WriteString("APK Sig Block 42")

	eocd := bytes.LastIndex(apk, []byte{'P', 'K', 5, 6})
	cd := binary.LittleEndian.Uint32(apk[eocd+16:])
	out := make([]byte, 0, len(apk)+block.Len())
	out = append(out, apk[:cd]...)
	out = append(out, block.Bytes()...)
	out = append(out, apk[cd:]...)
	binary.LittleEndian.PutUint32(out[eocd+block.Len()+16:], cd+uint32(block.Len()))
	return out
}
