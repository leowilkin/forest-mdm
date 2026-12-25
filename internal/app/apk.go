package app

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/smallstep/pkcs7"

	"forestmdm/internal/core"
)

// apkInfo is what Forest reads out of an uploaded .apk.
type apkInfo struct {
	Package, Name, VersionName, VersionCode, MinSDK string
	Signing                                         *core.AppSigning
}

// readAPK checks that r is an Android app the Forest agent can install and
// reads its identity. Forest does not verify the signature: Android does
// that when it installs the app. It reads the signing certificate so it can
// refuse an update that devices would refuse. The error text is shown to the
// person who uploaded it.
func readAPK(r io.ReaderAt, size int64) (*apkInfo, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, errors.New("this is not an .apk file (it is not a zip archive). In Android Studio, use Build, Generate Signed App Bundle or APK, and choose APK")
	}
	var manifest, arsc *zip.File
	for _, f := range z.File {
		switch f.Name {
		case "AndroidManifest.xml":
			manifest = f
		case "resources.arsc":
			arsc = f
		case "BundleConfig.pb", "base/manifest/AndroidManifest.xml":
			return nil, errors.New("this is an Android App Bundle, which only Google Play can install. Build an APK instead (Build, Generate Signed App Bundle or APK, APK), or make a universal APK from the bundle with bundletool")
		}
	}
	if manifest == nil {
		return nil, errors.New("this archive has no AndroidManifest.xml, so it is not an Android app")
	}
	raw, err := readZipFile(manifest, 8<<20)
	if err != nil {
		return nil, fmt.Errorf("could not read the app's AndroidManifest.xml: %v", err)
	}
	m, err := parseManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("the app's AndroidManifest.xml cannot be read: %v", err)
	}
	if m.Package == "" {
		return nil, errors.New("the app's manifest names no package")
	}
	if m.Split != "" {
		return nil, errors.New("this is a split APK (one piece of an app). Upload a single complete APK; make a universal APK with bundletool if the app is built as a bundle")
	}
	if m.TestOnly {
		return nil, errors.New("this APK is marked test-only (android:testOnly), as builds started with Run in Android Studio are, and Android refuses to install it this way. Build it with Build, Generate Signed App Bundle or APK")
	}
	if m.VersionCode == "" {
		return nil, errors.New("the app's manifest has no versionCode")
	}
	info := &apkInfo{Package: m.Package, Name: m.Label, VersionName: m.VersionName, VersionCode: m.VersionCode, MinSDK: m.MinSDK}
	if info.Name == "" && m.LabelRef != 0 && arsc != nil {
		if b, err := readZipFile(arsc, 64<<20); err == nil {
			info.Name = resourceString(b, m.LabelRef)
		}
	}
	if info.VersionName == "" && m.VersionNameRef != 0 && arsc != nil {
		if b, err := readZipFile(arsc, 64<<20); err == nil {
			info.VersionName = resourceString(b, m.VersionNameRef)
		}
	}
	if info.VersionName == "" {
		info.VersionName = info.VersionCode
	}
	cert, err := apkCertificate(r, size, z)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(cert.Raw)
	dist := "release"
	if cert.Subject.CommonName == "Android Debug" {
		dist = "debug"
	}
	team := cert.Subject.CommonName
	if len(cert.Subject.Organization) > 0 {
		team = cert.Subject.Organization[0]
	}
	info.Signing = &core.AppSigning{Distribution: dist, Team: team, CertSHA256: hex.EncodeToString(sum[:])}
	return info, nil
}

// APKSignatureChecksum is the checksum Android's QR provisioning asks for:
// the URL-safe base64 of the SHA-256 of the app's signing certificate.
func APKSignatureChecksum(r io.ReaderAt, size int64) (pkg, checksum string, err error) {
	info, err := readAPK(r, size)
	if err != nil {
		return "", "", err
	}
	raw, _ := hex.DecodeString(info.Signing.CertSHA256)
	return info.Package, base64.RawURLEncoding.EncodeToString(raw), nil
}

// ---- signing certificate ----

const (
	apkSigV2 = 0x7109871a
	apkSigV3 = 0xf05368c0
	// apkSigV31 is the v3.1 block, which newer build tools add next to v3.
	apkSigV31 = 0x1b93ad61
)

// apkCertificate returns the first signer's certificate, from the APK
// Signing Block (v3, then v2) or from the JAR signature (v1).
func apkCertificate(r io.ReaderAt, size int64, z *zip.Reader) (*x509.Certificate, error) {
	if block, err := apkSigningBlock(r, size); err == nil {
		for _, id := range []uint32{apkSigV3, apkSigV31, apkSigV2} {
			if v, ok := block[id]; ok {
				if c, err := firstSignerCert(v); err == nil {
					return c, nil
				}
			}
		}
	}
	for _, f := range z.File {
		name := strings.ToUpper(f.Name)
		if !strings.HasPrefix(name, "META-INF/") || strings.Count(name, "/") != 1 ||
			!(strings.HasSuffix(name, ".RSA") || strings.HasSuffix(name, ".DSA") || strings.HasSuffix(name, ".EC")) {
			continue
		}
		raw, err := readZipFile(f, 1<<20)
		if err != nil {
			continue
		}
		p7, err := pkcs7.Parse(raw)
		if err != nil || len(p7.Certificates) == 0 {
			continue
		}
		return p7.Certificates[0], nil
	}
	return nil, errors.New("this APK is not signed. Android installs only signed apps: build it with Build, Generate Signed App Bundle or APK")
}

// apkSigningBlock reads the ID-value pairs of the APK Signing Block, which
// sits right before the zip central directory.
func apkSigningBlock(r io.ReaderAt, size int64) (map[uint32][]byte, error) {
	// The end of central directory record is at least 22 bytes and ends with
	// a comment of up to 64 KB.
	tail := min(size, 22+65535)
	buf := make([]byte, tail)
	if _, err := r.ReadAt(buf, size-tail); err != nil && err != io.EOF {
		return nil, err
	}
	eocd := bytes.LastIndex(buf, []byte{'P', 'K', 5, 6})
	if eocd < 0 || len(buf)-eocd < 22 {
		return nil, errors.New("no end of central directory")
	}
	cdOffset := int64(binary.LittleEndian.Uint32(buf[eocd+16:]))
	if cdOffset < 32 || cdOffset > size {
		return nil, errors.New("bad central directory offset")
	}
	var foot [24]byte
	if _, err := r.ReadAt(foot[:], cdOffset-24); err != nil {
		return nil, err
	}
	if string(foot[8:]) != "APK Sig Block 42" {
		return nil, errors.New("no signing block")
	}
	blockSize := int64(binary.LittleEndian.Uint64(foot[:8]))
	if blockSize < 24 || blockSize > cdOffset-8 || blockSize > 64<<20 {
		return nil, errors.New("bad signing block size")
	}
	pairs := make([]byte, blockSize-24)
	if _, err := r.ReadAt(pairs, cdOffset-blockSize); err != nil {
		return nil, err
	}
	out := map[uint32][]byte{}
	for len(pairs) >= 12 {
		n := binary.LittleEndian.Uint64(pairs)
		if n < 4 || n > uint64(len(pairs)-8) {
			break
		}
		id := binary.LittleEndian.Uint32(pairs[8:])
		out[id] = pairs[12 : 8+n]
		pairs = pairs[8+n:]
	}
	return out, nil
}

// lpReader reads the length-prefixed values the signature schemes use.
type lpReader struct{ b []byte }

func (l *lpReader) next() ([]byte, error) {
	if len(l.b) < 4 {
		return nil, errors.New("truncated")
	}
	n := binary.LittleEndian.Uint32(l.b)
	if uint64(n) > uint64(len(l.b)-4) {
		return nil, errors.New("truncated")
	}
	v := l.b[4 : 4+n]
	l.b = l.b[4+n:]
	return v, nil
}

// firstSignerCert walks signers → signer → signed data → certificates and
// parses the first certificate. v2 and v3 share this prefix.
func firstSignerCert(v []byte) (*x509.Certificate, error) {
	signers, err := (&lpReader{v}).next()
	if err != nil {
		return nil, err
	}
	signer, err := (&lpReader{signers}).next()
	if err != nil {
		return nil, err
	}
	signed, err := (&lpReader{signer}).next()
	if err != nil {
		return nil, err
	}
	sd := &lpReader{signed}
	if _, err := sd.next(); err != nil { // digests
		return nil, err
	}
	certs, err := sd.next()
	if err != nil {
		return nil, err
	}
	der, err := (&lpReader{certs}).next()
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

// ---- binary XML (AndroidManifest.xml) ----

// Chunk types of Android's binary resource formats.
const (
	resStringPool   = 0x0001
	resTable        = 0x0002
	resXML          = 0x0003
	resXMLStart     = 0x0102
	resXMLResMap    = 0x0180
	resTablePackage = 0x0200
	resTableType    = 0x0201
)

// Attribute resource ids, used when an obfuscated manifest drops the names.
const (
	attrLabel       = 0x01010001
	attrMinSDK      = 0x0101020c
	attrVersionCode = 0x0101021b
	attrVersionName = 0x0101021c
	attrTestOnly    = 0x01010272
)

// Value types of Res_value.
const (
	typeReference = 0x01
	typeString    = 0x03
	typeIntDec    = 0x10
	typeIntHex    = 0x11
	typeBoolean   = 0x12
)

type manifestInfo struct {
	Package, Split, VersionCode, VersionName, MinSDK, Label string
	LabelRef, VersionNameRef                                uint32
	TestOnly                                                bool
}

func parseManifest(b []byte) (*manifestInfo, error) {
	if len(b) < 8 || binary.LittleEndian.Uint16(b) != resXML {
		return nil, errors.New("not a binary XML file")
	}
	m := &manifestInfo{}
	var strs []string
	var resIDs []uint32
	off := int(binary.LittleEndian.Uint16(b[2:]))
	for off+8 <= len(b) {
		typ := binary.LittleEndian.Uint16(b[off:])
		hdr := int(binary.LittleEndian.Uint16(b[off+2:]))
		n := int(binary.LittleEndian.Uint32(b[off+4:]))
		if n < 8 || off+n > len(b) || hdr > n {
			return nil, errors.New("damaged chunk")
		}
		chunk := b[off : off+n]
		switch typ {
		case resStringPool:
			var err error
			if strs, err = stringPool(chunk); err != nil {
				return nil, err
			}
		case resXMLResMap:
			for i := hdr; i+4 <= n; i += 4 {
				resIDs = append(resIDs, binary.LittleEndian.Uint32(chunk[i:]))
			}
		case resXMLStart:
			if hdr < 16 || n < hdr+20 {
				return nil, errors.New("damaged element")
			}
			ext := chunk[hdr:]
			name := str(strs, binary.LittleEndian.Uint32(ext[4:]))
			attrStart := int(binary.LittleEndian.Uint16(ext[8:]))
			attrSize := int(binary.LittleEndian.Uint16(ext[10:]))
			count := int(binary.LittleEndian.Uint16(ext[12:]))
			if attrSize < 20 {
				attrSize = 20
			}
			for i := 0; i < count; i++ {
				a := attrStart + i*attrSize
				if a+20 > len(ext) {
					return nil, errors.New("damaged attribute")
				}
				at := ext[a : a+20]
				nameIdx := binary.LittleEndian.Uint32(at[4:])
				var resID uint32
				if int(nameIdx) < len(resIDs) {
					resID = resIDs[nameIdx]
				}
				attr := str(strs, nameIdx)
				raw := binary.LittleEndian.Uint32(at[8:])
				dataType := at[15]
				data := binary.LittleEndian.Uint32(at[16:])
				val := func() string {
					switch dataType {
					case typeString:
						return str(strs, data)
					case typeIntDec, typeIntHex:
						return strconv.FormatUint(uint64(data), 10)
					}
					if raw != 0xffffffff {
						return str(strs, raw)
					}
					return ""
				}
				is := func(id uint32, n string) bool { return resID == id || (resID == 0 && attr == n) }
				switch name {
				case "manifest":
					switch {
					case attr == "package":
						m.Package = val()
					case attr == "split":
						m.Split = val()
					case is(attrVersionCode, "versionCode"):
						m.VersionCode = val()
					case is(attrVersionName, "versionName"):
						if dataType == typeReference {
							m.VersionNameRef = data
						} else {
							m.VersionName = val()
						}
					}
				case "uses-sdk":
					if is(attrMinSDK, "minSdkVersion") {
						m.MinSDK = val()
					}
				case "application":
					switch {
					case is(attrLabel, "label"):
						if dataType == typeReference {
							m.LabelRef = data
						} else {
							m.Label = val()
						}
					case is(attrTestOnly, "testOnly"):
						m.TestOnly = dataType == typeBoolean && data != 0
					}
				}
			}
		}
		off += n
	}
	return m, nil
}

func str(strs []string, i uint32) string {
	if int64(i) < int64(len(strs)) {
		return strs[i]
	}
	return ""
}

// stringPool decodes a ResStringPool chunk, UTF-8 or UTF-16.
func stringPool(c []byte) ([]string, error) {
	if len(c) < 28 {
		return nil, errors.New("damaged string pool")
	}
	hdr := int(binary.LittleEndian.Uint16(c[2:]))
	count := int(binary.LittleEndian.Uint32(c[8:]))
	utf8 := binary.LittleEndian.Uint32(c[16:])&0x100 != 0
	start := int(binary.LittleEndian.Uint32(c[20:]))
	if count > 1<<20 || hdr+4*count > len(c) || start > len(c) {
		return nil, errors.New("damaged string pool")
	}
	// Entries may share bytes, so a small pool could otherwise decode to far
	// more memory than the file holds. Real pools decode to at most 1.5x
	// their size (UTF-16 to UTF-8); allow 2x and refuse anything beyond.
	budget := 2 * len(c)
	out := make([]string, count)
	for i := range out {
		o := start + int(binary.LittleEndian.Uint32(c[hdr+4*i:]))
		if o >= len(c) {
			continue
		}
		s := c[o:]
		if utf8 {
			_, s = lenUTF8(s) // characters
			n, s := lenUTF8(s)
			if n <= len(s) {
				if budget -= n; budget < 0 {
					return nil, errors.New("damaged string pool")
				}
				out[i] = string(s[:n])
			}
			continue
		}
		if len(s) < 2 {
			continue
		}
		n := int(binary.LittleEndian.Uint16(s))
		s = s[2:]
		if n&0x8000 != 0 && len(s) >= 2 {
			n = (n&0x7fff)<<16 | int(binary.LittleEndian.Uint16(s))
			s = s[2:]
		}
		if 2*n > len(s) {
			continue
		}
		if budget -= 3 * n; budget < 0 {
			return nil, errors.New("damaged string pool")
		}
		u := make([]uint16, n)
		for j := range u {
			u[j] = binary.LittleEndian.Uint16(s[2*j:])
		}
		out[i] = string(utf16.Decode(u))
	}
	return out, nil
}

func lenUTF8(s []byte) (int, []byte) {
	if len(s) == 0 {
		return 0, s
	}
	n := int(s[0])
	if n&0x80 != 0 && len(s) >= 2 {
		return (n&0x7f)<<8 | int(s[1]), s[2:]
	}
	return n, s[1:]
}

// ---- resources.arsc, for a label like @string/app_name ----

// resourceString resolves a string resource id (0xPPTTEEEE) in a compiled
// resource table. It prefers the default configuration and falls back to
// the first value it finds. It returns "" when anything does not add up.
func resourceString(b []byte, id uint32) string {
	if len(b) < 12 || binary.LittleEndian.Uint16(b) != resTable {
		return ""
	}
	pkgID, typeID, entry := id>>24, (id>>16)&0xff, id&0xffff
	var global []string
	found := ""
	off := int(binary.LittleEndian.Uint16(b[2:]))
	for off+8 <= len(b) {
		typ := binary.LittleEndian.Uint16(b[off:])
		n := int(binary.LittleEndian.Uint32(b[off+4:]))
		if n < 8 || off+n > len(b) {
			return found
		}
		c := b[off : off+n]
		switch typ {
		case resStringPool:
			global, _ = stringPool(c)
		case resTablePackage:
			if len(c) < 12 || binary.LittleEndian.Uint32(c[8:]) != pkgID {
				break
			}
			if s, def := packageString(c, typeID, entry, global); s != "" {
				if def {
					return s
				}
				if found == "" {
					found = s
				}
			}
		}
		off += n
	}
	return found
}

// packageString looks for an entry in one package chunk. def reports that
// the value came from the default configuration.
func packageString(p []byte, typeID, entry uint32, global []string) (s string, def bool) {
	hdr := int(binary.LittleEndian.Uint16(p[2:]))
	off := hdr
	for off+8 <= len(p) {
		typ := binary.LittleEndian.Uint16(p[off:])
		th := int(binary.LittleEndian.Uint16(p[off+2:]))
		n := int(binary.LittleEndian.Uint32(p[off+4:]))
		if n < 8 || off+n > len(p) {
			return s, def
		}
		c := p[off : off+n]
		off += n
		if typ != resTableType || len(c) < 20 || uint32(c[8]) != typeID {
			continue
		}
		flags := c[9]
		count := binary.LittleEndian.Uint32(c[12:])
		entriesStart := int(binary.LittleEndian.Uint32(c[16:]))
		if len(c) < 24 {
			continue
		}
		cfgSize := int(binary.LittleEndian.Uint32(c[20:]))
		isDefault := cfgSize >= 4 && 20+cfgSize <= len(c) && allZero(c[24:20+cfgSize])
		var eoff int
		switch {
		case flags&0x01 != 0: // sparse: (index u16, offset/4 u16) pairs
			eoff = -1
			for i := 0; i < int(count); i++ {
				o := th + 4*i
				if o+4 > len(c) {
					break
				}
				if uint32(binary.LittleEndian.Uint16(c[o:])) == entry {
					eoff = 4 * int(binary.LittleEndian.Uint16(c[o+2:]))
					break
				}
			}
		case flags&0x02 != 0: // 16-bit offsets, offset/4
			o := th + 2*int(entry)
			if entry >= count || o+2 > len(c) {
				continue
			}
			v := binary.LittleEndian.Uint16(c[o:])
			if v == 0xffff {
				continue
			}
			eoff = 4 * int(v)
		default:
			o := th + 4*int(entry)
			if entry >= count || o+4 > len(c) {
				continue
			}
			v := binary.LittleEndian.Uint32(c[o:])
			if v == 0xffffffff {
				continue
			}
			eoff = int(v)
		}
		if eoff < 0 {
			continue
		}
		e := entriesStart + eoff
		if e+16 > len(c) {
			continue
		}
		esize := int(binary.LittleEndian.Uint16(c[e:]))
		eflags := binary.LittleEndian.Uint16(c[e+2:])
		if eflags&0x0001 != 0 || e+esize+8 > len(c) { // complex (a bag), not a plain value
			continue
		}
		v := c[e+esize:]
		if v[3] != typeString {
			continue
		}
		val := str(global, binary.LittleEndian.Uint32(v[4:]))
		if val == "" {
			continue
		}
		if isDefault {
			return val, true
		}
		if s == "" {
			s = val
		}
	}
	return s, def
}

func allZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}
