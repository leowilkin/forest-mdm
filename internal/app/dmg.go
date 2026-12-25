package app

import (
	"bytes"
	"compress/bzip2"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"unicode/utf16"

	"forestmdm/internal/safeplist"

	"forestmdm/internal/core"
)

// A macOS disk image (.dmg) is a UDIF file: the disk's sectors in chunks,
// each stored raw, as zeros or compressed, with a table of the chunks (the
// "blkx" resource) in an XML property list near the end and a 512-byte
// "koly" trailer pointing at it. On the disk is an HFS+ or APFS volume.
//
// Forest reads the volume far enough to find the app (or package) at its top
// level and that app's Info.plist. Images compressed with LZFSE or LZMA, or
// encrypted, or holding something unexpected, cannot be read here; the
// upload then asks the administrator for the identifier and version.

// dmgUnreadable means Forest could not see inside the image. The upload then
// needs the identifier and version from the administrator.
type dmgUnreadable struct{ reason string }

func (e *dmgUnreadable) Error() string { return e.reason }

func unreadable(format string, args ...any) error {
	return &dmgUnreadable{reason: fmt.Sprintf(format, args...)}
}

// dmgInfo is what Forest reads out of a disk image.
type dmgInfo struct {
	Identifier, Name, Version, Build, MinOS string
	Contents                                *core.MacContents
	Signing                                 *core.AppSigning
}

const (
	udifSector     = 512
	udifMaxChunk   = 16 << 20 // largest chunk Forest decompresses
	udifCacheSize  = 4
	dmgMaxNodeRead = 200000 // B-tree nodes read for one upload, against loops in damaged images
)

type udifChunk struct {
	typ                        uint32
	sector, count, off, length int64
}

type udifPart struct {
	name    string
	sectors int64
	base    int64 // where the partition's compressed offsets count from
	chunks  []udifChunk
}

// readUDIF reads the trailer and the chunk table.
func readUDIF(r io.ReaderAt, size int64) ([]udifPart, error) {
	if size < udifSector {
		return nil, errors.New("not a disk image")
	}
	var t [udifSector]byte
	if _, err := r.ReadAt(t[:], size-udifSector); err != nil {
		return nil, err
	}
	if string(t[0:4]) != "koly" {
		var head [8]byte
		_, _ = r.ReadAt(head[:], 0)
		if string(head[:]) == "encrcdsa" || string(head[:]) == "cdsaencr" {
			return nil, unreadable("this disk image is encrypted, so Forest cannot read what it holds")
		}
		return nil, errors.New("this is not a macOS disk image (.dmg). Make one with hdiutil create or Disk Utility")
	}
	be := binary.BigEndian
	dataFork := int64(be.Uint64(t[24:]))
	xmlOff, xmlLen := int64(be.Uint64(t[216:])), int64(be.Uint64(t[224:]))
	if xmlLen <= 0 || xmlLen > 16<<20 || xmlOff < 0 || xmlOff+xmlLen > size {
		return nil, unreadable("this disk image has no chunk table Forest can read (it may be an old or unusual format)")
	}
	raw := make([]byte, xmlLen)
	if _, err := r.ReadAt(raw, xmlOff); err != nil {
		return nil, err
	}
	var doc struct {
		Fork struct {
			Blkx []struct {
				Name string `plist:"Name"`
				Data []byte `plist:"Data"`
			} `plist:"blkx"`
		} `plist:"resource-fork"`
	}
	if err := safeplist.Unmarshal(raw, &doc); err != nil {
		return nil, unreadable("this disk image's chunk table cannot be read")
	}
	var parts []udifPart
	for _, b := range doc.Fork.Blkx {
		d := b.Data
		if len(d) < 204 || string(d[0:4]) != "mish" {
			continue
		}
		p := udifPart{name: b.Name, sectors: int64(be.Uint64(d[16:])), base: dataFork + int64(be.Uint64(d[24:]))}
		// A disk Forest reads is at most 16 TB; past that the numbers are damage.
		if p.sectors < 0 || p.sectors > 1<<35 || dataFork < 0 || dataFork > size || p.base < 0 || p.base > size {
			return nil, unreadable("this disk image's chunk table is damaged")
		}
		n := int(be.Uint32(d[200:]))
		if n < 0 || 204+n*40 > len(d) {
			return nil, unreadable("this disk image's chunk table is damaged")
		}
		for i := range n {
			c := d[204+i*40:]
			ch := udifChunk{typ: be.Uint32(c[0:]), sector: int64(be.Uint64(c[8:])), count: int64(be.Uint64(c[16:])),
				off: int64(be.Uint64(c[24:])), length: int64(be.Uint64(c[32:]))}
			if ch.typ == 0x7ffffffe || ch.typ == 0xffffffff || ch.count == 0 {
				continue // comments and the terminator
			}
			if ch.sector < 0 || ch.count < 0 || ch.sector > p.sectors || ch.count > p.sectors-ch.sector ||
				ch.off < 0 || ch.length < 0 || ch.off > size-p.base || ch.length > size-p.base-ch.off {
				return nil, unreadable("this disk image's chunk table is damaged")
			}
			p.chunks = append(p.chunks, ch)
		}
		sort.Slice(p.chunks, func(i, j int) bool { return p.chunks[i].sector < p.chunks[j].sector })
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return nil, unreadable("this disk image's chunk table is empty")
	}
	return parts, nil
}

// udifReader reads one partition's sectors, decompressing chunks as needed.
type udifReader struct {
	r     io.ReaderAt
	p     udifPart
	cache map[int][]byte
	order []int
}

func newUDIFReader(r io.ReaderAt, p udifPart) *udifReader {
	return &udifReader{r: r, p: p, cache: map[int][]byte{}}
}

func (u *udifReader) Size() int64 { return u.p.sectors * udifSector }

func (u *udifReader) ReadAt(b []byte, off int64) (int, error) {
	n := 0
	for n < len(b) {
		pos := off + int64(n)
		if pos >= u.Size() {
			return n, io.EOF
		}
		sec := pos / udifSector
		i := sort.Search(len(u.p.chunks), func(i int) bool { return u.p.chunks[i].sector+u.p.chunks[i].count > sec })
		if i == len(u.p.chunks) || u.p.chunks[i].sector > sec {
			// Not covered by any chunk: reads as zeros up to the next chunk.
			end := u.Size()
			if i < len(u.p.chunks) {
				end = u.p.chunks[i].sector * udifSector
			}
			k := int(min(int64(len(b)-n), end-pos))
			clear(b[n : n+k])
			n += k
			continue
		}
		c := u.p.chunks[i]
		start := c.sector * udifSector
		within := pos - start
		k := int(min(int64(len(b)-n), c.count*udifSector-within))
		if k <= 0 {
			return n, errors.New("damaged disk image")
		}
		switch c.typ {
		case 0x00000000, 0x00000002: // zeros, free space
			clear(b[n : n+k])
		case 0x00000001: // raw
			m, err := u.r.ReadAt(b[n:n+k], u.p.base+c.off+within)
			if m < k {
				if err == nil {
					err = io.ErrUnexpectedEOF
				}
				return n + m, err
			}
		default:
			data, err := u.chunk(i)
			if err != nil {
				return n, err
			}
			if within+int64(k) > int64(len(data)) {
				return n, errors.New("a chunk of the disk image is shorter than it says")
			}
			copy(b[n:n+k], data[within:])
		}
		n += k
	}
	return n, nil
}

func (u *udifReader) chunk(i int) ([]byte, error) {
	if d, ok := u.cache[i]; ok {
		return d, nil
	}
	c := u.p.chunks[i]
	want := c.count * udifSector
	if want > udifMaxChunk || c.length > udifMaxChunk {
		return nil, unreadable("this disk image uses chunks larger than Forest reads")
	}
	src := io.NewSectionReader(u.r, u.p.base+c.off, c.length)
	var rd io.Reader
	switch c.typ {
	case 0x80000005:
		zr, err := zlib.NewReader(src)
		if err != nil {
			return nil, unreadable("a chunk of the disk image is damaged")
		}
		rd = zr
	case 0x80000006:
		rd = bzip2.NewReader(src)
	case 0x80000007:
		return nil, unreadable("this disk image is compressed with LZFSE, which Forest cannot read")
	case 0x80000008:
		return nil, unreadable("this disk image is compressed with LZMA, which Forest cannot read")
	case 0x80000004:
		return nil, unreadable("this disk image is compressed with ADC, an old format Forest cannot read")
	default:
		return nil, unreadable("this disk image uses a chunk type (%#x) Forest cannot read", c.typ)
	}
	d := make([]byte, want)
	if _, err := io.ReadFull(rd, d); err != nil {
		return nil, unreadable("a chunk of the disk image is damaged")
	}
	if len(u.order) >= udifCacheSize {
		delete(u.cache, u.order[0])
		u.order = u.order[1:]
	}
	u.cache[i], u.order = d, append(u.order, i)
	return d, nil
}

// ---- reading the volume ----

type dmgEntry struct {
	name string
	dir  bool
	id   uint64
}

// macVolume is the little Forest needs from a file system.
type macVolume interface {
	children(dirID uint64) ([]dmgEntry, error)
	// open returns a file's content.
	open(id uint64) (io.ReaderAt, int64, error)
	rootID() uint64
}

func readDMG(r io.ReaderAt, size int64) (*dmgInfo, error) {
	parts, err := readUDIF(r, size)
	if err != nil {
		return nil, err
	}
	budget := dmgMaxNodeRead
	var vol macVolume
	var volErr error
	for _, p := range parts {
		ur := newUDIFReader(r, p)
		var magic [64]byte
		if _, err := ur.ReadAt(magic[:], 0); err != nil && !errors.Is(err, io.EOF) {
			if volErr == nil {
				volErr = err
			}
			continue
		}
		var hfs [2]byte
		_, _ = ur.ReadAt(hfs[:], 1024)
		switch {
		case string(hfs[:]) == "H+" || string(hfs[:]) == "HX":
			vol, err = openHFS(ur, &budget)
		case string(magic[32:36]) == "NXSB":
			vol, err = openAPFS(ur, &budget)
		default:
			continue
		}
		if err == nil {
			break
		}
		vol, volErr = nil, err
	}
	if vol == nil {
		var u *dmgUnreadable
		if errors.As(volErr, &u) {
			return nil, volErr
		}
		if volErr != nil {
			return nil, unreadable("Forest could not read the disk image's volume (%v)", volErr)
		}
		return nil, unreadable("this disk image holds no HFS+ or APFS volume Forest can read")
	}
	top, err := vol.children(vol.rootID())
	if err != nil {
		return nil, wrapUnreadable(err)
	}
	var apps, pkgs []dmgEntry
	for _, e := range top {
		switch ext := strings.ToLower(path.Ext(e.name)); {
		case strings.HasPrefix(e.name, "."):
		case ext == ".app" && e.dir:
			apps = append(apps, e)
		case (ext == ".pkg" || ext == ".mpkg") && !e.dir:
			pkgs = append(pkgs, e)
		}
	}
	switch {
	case len(apps) == 1:
		return dmgApp(vol, apps[0])
	case len(apps) > 1:
		names := make([]string, len(apps))
		for i, a := range apps {
			names[i] = a.name
		}
		return nil, fmt.Errorf("this disk image holds several apps (%s); Forest installs one app per image. Put each app in its own image", strings.Join(names, ", "))
	case len(pkgs) == 1:
		return dmgPkg(vol, pkgs[0])
	case len(pkgs) > 1:
		return nil, errors.New("this disk image holds several packages; Forest installs one package per image. Upload the package itself instead")
	}
	return nil, errors.New("this disk image has no app (.app) or package (.pkg) at its top level, so Forest cannot tell what to install")
}

func wrapUnreadable(err error) error {
	var u *dmgUnreadable
	if errors.As(err, &u) {
		return err
	}
	return unreadable("Forest could not read the disk image's volume (%v)", err)
}

func child(vol macVolume, dir uint64, name string) (dmgEntry, bool, error) {
	list, err := vol.children(dir)
	if err != nil {
		return dmgEntry{}, false, err
	}
	for _, e := range list {
		if e.name == name {
			return e, true, nil
		}
	}
	for _, e := range list {
		if strings.EqualFold(e.name, name) {
			return e, true, nil
		}
	}
	return dmgEntry{}, false, nil
}

func dmgApp(vol macVolume, app dmgEntry) (*dmgInfo, error) {
	contents, ok, err := child(vol, app.id, "Contents")
	if err == nil && ok {
		var plistEntry dmgEntry
		plistEntry, ok, err = child(vol, contents.id, "Info.plist")
		if err == nil && ok {
			var ra io.ReaderAt
			var n int64
			ra, n, err = vol.open(plistEntry.id)
			if err == nil {
				return dmgAppInfo(app.name, ra, n)
			}
		}
	}
	if err != nil {
		return nil, wrapUnreadable(err)
	}
	return nil, fmt.Errorf("%s in the disk image has no Contents/Info.plist, so it is not a complete Mac app", app.name)
}

func dmgAppInfo(name string, ra io.ReaderAt, n int64) (*dmgInfo, error) {
	if n < 0 || n > 4<<20 {
		return nil, fmt.Errorf("%s's Info.plist is too large", name)
	}
	raw := make([]byte, n)
	if _, err := ra.ReadAt(raw, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, wrapUnreadable(err)
	}
	var p struct {
		ID      string `plist:"CFBundleIdentifier"`
		Name    string `plist:"CFBundleName"`
		Display string `plist:"CFBundleDisplayName"`
		Short   string `plist:"CFBundleShortVersionString"`
		Version string `plist:"CFBundleVersion"`
		MinOS   string `plist:"LSMinimumSystemVersion"`
	}
	if err := safeplist.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("%s's Info.plist cannot be read", name)
	}
	if p.ID == "" {
		return nil, fmt.Errorf("%s has no bundle identifier (CFBundleIdentifier) in its Info.plist", name)
	}
	if p.Short == "" && p.Version == "" {
		return nil, fmt.Errorf("%s states no version (CFBundleShortVersionString or CFBundleVersion) in its Info.plist", name)
	}
	dest := "/Applications/" + name
	short := firstOf(p.Short, p.Version)
	info := &dmgInfo{Identifier: p.ID, Name: firstOf(p.Display, p.Name, strings.TrimSuffix(name, path.Ext(name))),
		Version: short, Build: p.Version, MinOS: p.MinOS}
	info.Contents = &core.MacContents{
		Apps:  []core.MacApp{{BundleID: p.ID, Path: dest, Short: p.Short, Version: p.Version, Label: core.AppVersionLabel(short, p.Version)}},
		Image: &core.MacImage{Kind: "app", Path: name, Read: true},
	}
	return info, nil
}

func dmgPkg(vol macVolume, e dmgEntry) (*dmgInfo, error) {
	ra, n, err := vol.open(e.id)
	if err != nil {
		return nil, wrapUnreadable(err)
	}
	pi, err := readPkg(ra, n)
	if err != nil {
		return nil, fmt.Errorf("%s in the disk image: %v", e.name, err)
	}
	c := pi.Contents
	c.Image = &core.MacImage{Kind: "pkg", Path: e.name, Read: true}
	return &dmgInfo{Identifier: pi.Identifier, Name: pi.Name, Version: pi.Version, Build: pi.Build, MinOS: pi.MinOS,
		Contents: c, Signing: pi.Signing}, nil
}

// extentReader reads a file stored in extents of a volume.
type extent struct{ logical, physical, length int64 } // physical < 0: a hole

type extentReader struct {
	r       io.ReaderAt
	extents []extent // sorted by logical
	size    int64
}

func (e *extentReader) ReadAt(b []byte, off int64) (int, error) {
	n := 0
	for n < len(b) {
		pos := off + int64(n)
		if pos >= e.size {
			return n, io.EOF
		}
		i := sort.Search(len(e.extents), func(i int) bool { return e.extents[i].logical+e.extents[i].length > pos })
		if i == len(e.extents) || e.extents[i].logical > pos {
			return n, errors.New("a file in the disk image has a gap Forest cannot read")
		}
		x := e.extents[i]
		k := int(min(int64(len(b)-n), x.logical+x.length-pos, e.size-pos))
		if x.physical < 0 {
			clear(b[n : n+k])
		} else if m, err := e.r.ReadAt(b[n:n+k], x.physical+pos-x.logical); m < k {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return n + m, err
		}
		n += k
	}
	return n, nil
}

// decmpfs: files the file system keeps compressed, with a header in the
// com.apple.decmpfs extended attribute and the data inline or in the
// resource fork.
func decmpfs(attr []byte, rsrc func() ([]byte, error)) ([]byte, error) {
	if len(attr) < 16 || string(attr[0:4]) != "fpmc" {
		return nil, unreadable("a file in the disk image is compressed in a way Forest cannot read")
	}
	le := binary.LittleEndian
	typ, size := le.Uint32(attr[4:]), le.Uint64(attr[8:])
	if size < 0 || size > 64<<20 {
		return nil, unreadable("a compressed file in the disk image is too large for Forest to read")
	}
	inflate := func(b []byte) ([]byte, error) {
		if len(b) > 0 && b[0] == 0xff {
			return b[1:], nil
		}
		zr, err := zlib.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(io.LimitReader(zr, int64(size)+1))
	}
	var out []byte
	switch typ {
	case 1:
		out = attr[16:]
	case 3:
		d, err := inflate(attr[16:])
		if err != nil {
			return nil, unreadable("a compressed file in the disk image is damaged")
		}
		out = d
	case 4:
		rf, err := rsrc()
		if err != nil {
			return nil, err
		}
		if len(rf) < 0x108 {
			return nil, unreadable("a compressed file in the disk image is damaged")
		}
		table := rf[0x104:]
		nb := int(le.Uint32(table))
		if nb < 0 || 4+nb*8 > len(table) {
			return nil, unreadable("a compressed file in the disk image is damaged")
		}
		for i := range nb {
			o, l := int(le.Uint32(table[4+i*8:])), int(le.Uint32(table[8+i*8:]))
			if o < 0 || l < 0 || o+l > len(table) {
				return nil, unreadable("a compressed file in the disk image is damaged")
			}
			d, err := inflate(table[o : o+l])
			if err != nil {
				return nil, unreadable("a compressed file in the disk image is damaged")
			}
			out = append(out, d...)
			if len(out) > int(size) {
				break
			}
		}
	default:
		return nil, unreadable("a file in the disk image is compressed with LZVN or LZFSE (type %d), which Forest cannot read", typ)
	}
	if uint64(len(out)) < size {
		return nil, unreadable("a compressed file in the disk image is damaged")
	}
	return out[:size], nil
}

// ---- HFS+ ----

type hfsVol struct {
	r         io.ReaderAt
	blockSize int64
	catalog   *hfsTree
	attrs     *hfsTree // may be nil
	budget    *int
}

type hfsTree struct {
	v        *hfsVol
	file     *extentReader
	nodeSize int64
	root     uint32
}

func openHFS(r io.ReaderAt, budget *int) (*hfsVol, error) {
	var h [512]byte
	if _, err := r.ReadAt(h[:], 1024); err != nil {
		return nil, err
	}
	be := binary.BigEndian
	v := &hfsVol{r: r, blockSize: int64(be.Uint32(h[40:])), budget: budget}
	if v.blockSize < 512 || v.blockSize > 1<<20 || v.blockSize&(v.blockSize-1) != 0 {
		return nil, errors.New("damaged HFS+ volume header")
	}
	var err error
	if v.catalog, err = v.tree(h[272:352]); err != nil {
		return nil, err
	}
	if be.Uint64(h[352:]) > 0 {
		v.attrs, _ = v.tree(h[352:432])
	}
	return v, nil
}

// fork turns an HFS+ fork record into a reader. Files with more than eight
// extents continue in the extents overflow file, which Forest does not read.
func (v *hfsVol) fork(f []byte) (*extentReader, error) {
	be := binary.BigEndian
	size := int64(be.Uint64(f[0:]))
	if size < 0 {
		return nil, errors.New("damaged HFS+ file record")
	}
	total := int64(be.Uint32(f[12:]))
	e := &extentReader{r: v.r, size: size}
	var logical, blocks int64
	for i := range 8 {
		start, count := int64(be.Uint32(f[16+i*8:])), int64(be.Uint32(f[20+i*8:]))
		if count == 0 {
			break
		}
		e.extents = append(e.extents, extent{logical: logical, physical: start * v.blockSize, length: count * v.blockSize})
		logical += count * v.blockSize
		blocks += count
	}
	if blocks < total || logical < size {
		return nil, unreadable("a file in the disk image is fragmented in a way Forest does not read")
	}
	return e, nil
}

func (v *hfsVol) tree(fork []byte) (*hfsTree, error) {
	f, err := v.fork(fork)
	if err != nil {
		return nil, err
	}
	var hdr [32 + 14]byte
	if _, err := f.ReadAt(hdr[:], 0); err != nil {
		return nil, err
	}
	be := binary.BigEndian
	t := &hfsTree{v: v, file: f, root: be.Uint32(hdr[16:]), nodeSize: int64(be.Uint16(hdr[32:]))}
	if t.nodeSize < 512 || t.nodeSize > 64<<10 {
		return nil, errors.New("damaged HFS+ B-tree")
	}
	return t, nil
}

func (t *hfsTree) node(n uint32) ([]byte, error) {
	if *t.v.budget--; *t.v.budget < 0 {
		return nil, errors.New("the volume's directory is too large or damaged")
	}
	b := make([]byte, t.nodeSize)
	if _, err := t.file.ReadAt(b, int64(n)*t.nodeSize); err != nil {
		return nil, err
	}
	return b, nil
}

// records returns a node's records.
func hfsRecords(b []byte) ([][]byte, int8, error) {
	be := binary.BigEndian
	kind := int8(b[8])
	n := int(be.Uint16(b[10:]))
	if 2*(n+1) > len(b) {
		return nil, 0, errors.New("damaged HFS+ node")
	}
	out := make([][]byte, n)
	for i := range n {
		start := int(be.Uint16(b[len(b)-2*(i+1):]))
		end := int(be.Uint16(b[len(b)-2*(i+2):]))
		if start < 14 || end < start || end > len(b) {
			return nil, 0, errors.New("damaged HFS+ node")
		}
		out[i] = b[start:end]
	}
	return out, kind, nil
}

// scan visits the leaf records whose key cmp says match (0), descending only
// into the parts of the tree that can hold them.
func (t *hfsTree) scan(cmp func(key []byte) int, visit func(key, data []byte)) error {
	var walk func(n uint32, depth int) error
	walk = func(n uint32, depth int) error {
		if depth > 16 {
			return errors.New("damaged HFS+ B-tree")
		}
		b, err := t.node(n)
		if err != nil {
			return err
		}
		recs, kind, err := hfsRecords(b)
		if err != nil {
			return err
		}
		keyOf := func(r []byte) ([]byte, []byte, bool) {
			if len(r) < 2 {
				return nil, nil, false
			}
			kl := int(binary.BigEndian.Uint16(r))
			if 2+kl > len(r) {
				return nil, nil, false
			}
			return r[2 : 2+kl], r[2+kl:], true
		}
		switch kind {
		case -1: // leaf
			for _, r := range recs {
				if k, d, ok := keyOf(r); ok && cmp(k) == 0 {
					visit(k, d)
				}
			}
		case 0: // index
			for i, r := range recs {
				k, d, ok := keyOf(r)
				if !ok || len(d) < 4 || cmp(k) > 0 {
					continue
				}
				if i+1 < len(recs) {
					if nk, _, ok := keyOf(recs[i+1]); ok && cmp(nk) < 0 {
						continue
					}
				}
				if err := walk(binary.BigEndian.Uint32(d), depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(t.root, 0)
}

func (v *hfsVol) rootID() uint64 { return 2 }

func hfsName(k []byte) (uint32, string, bool) {
	if len(k) < 6 {
		return 0, "", false
	}
	be := binary.BigEndian
	n := int(be.Uint16(k[4:]))
	if 6+2*n > len(k) {
		return 0, "", false
	}
	u := make([]uint16, n)
	for i := range u {
		u[i] = be.Uint16(k[6+2*i:])
	}
	return be.Uint32(k), string(utf16.Decode(u)), true
}

func byParent(id uint32) func(k []byte) int {
	return func(k []byte) int {
		if len(k) < 4 {
			return -1
		}
		p := binary.BigEndian.Uint32(k)
		switch {
		case p < id:
			return -1
		case p > id:
			return 1
		}
		return 0
	}
}

func (v *hfsVol) children(dir uint64) ([]dmgEntry, error) {
	var out []dmgEntry
	err := v.catalog.scan(byParent(uint32(dir)), func(k, d []byte) {
		_, name, ok := hfsName(k)
		if !ok || len(d) < 12 {
			return
		}
		switch binary.BigEndian.Uint16(d) {
		case 1: // folder
			out = append(out, dmgEntry{name: name, dir: true, id: uint64(binary.BigEndian.Uint32(d[8:]))})
		case 2: // file
			out = append(out, dmgEntry{name: name, id: uint64(binary.BigEndian.Uint32(d[8:]))})
		}
	})
	return out, err
}

// fileRecord finds a file's catalog record through its thread record.
func (v *hfsVol) fileRecord(id uint64) ([]byte, error) {
	var parent uint32
	var name string
	found := false
	err := v.catalog.scan(func(k []byte) int {
		p, n, ok := hfsName(k)
		if !ok {
			return -1
		}
		switch {
		case p < uint32(id):
			return -1
		case p > uint32(id):
			return 1
		case n != "":
			return 1
		}
		return 0
	}, func(k, d []byte) {
		// A file thread record: type, reserved, then the file's parent and name.
		if len(d) >= 10 && binary.BigEndian.Uint16(d) == 4 {
			parent, name, found = hfsName(d[4:])
		}
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("a file in the disk image has no catalog entry")
	}
	var rec []byte
	err = v.catalog.scan(byParent(parent), func(k, d []byte) {
		if _, n, ok := hfsName(k); ok && n == name && len(d) >= 248 && binary.BigEndian.Uint16(d) == 2 {
			rec = d
		}
	})
	if err == nil && rec == nil {
		err = errors.New("a file in the disk image has no catalog entry")
	}
	return rec, err
}

func (v *hfsVol) open(id uint64) (io.ReaderAt, int64, error) {
	rec, err := v.fileRecord(id)
	if err != nil {
		return nil, 0, err
	}
	if rec[41]&0x20 == 0 { // not UF_COMPRESSED
		f, err := v.fork(rec[88:168])
		if err != nil {
			return nil, 0, err
		}
		return f, f.size, nil
	}
	attr, err := v.attr(uint32(id), "com.apple.decmpfs")
	if err != nil {
		return nil, 0, err
	}
	d, err := decmpfs(attr, func() ([]byte, error) {
		f, err := v.fork(rec[168:248])
		if err != nil {
			return nil, err
		}
		if f.size > 64<<20 {
			return nil, unreadable("a compressed file in the disk image is too large for Forest to read")
		}
		b := make([]byte, f.size)
		_, err = f.ReadAt(b, 0)
		return b, err
	})
	if err != nil {
		return nil, 0, err
	}
	return bytes.NewReader(d), int64(len(d)), nil
}

// attr reads an inline extended attribute.
func (v *hfsVol) attr(id uint32, name string) ([]byte, error) {
	if v.attrs == nil {
		return nil, unreadable("a compressed file in the disk image has no compression header")
	}
	var out []byte
	err := v.attrs.scan(func(k []byte) int {
		if len(k) < 6 {
			return -1
		}
		f := binary.BigEndian.Uint32(k[2:])
		switch {
		case f < id:
			return -1
		case f > id:
			return 1
		}
		return 0
	}, func(k, d []byte) {
		if len(k) < 12 {
			return
		}
		n := int(binary.BigEndian.Uint16(k[10:]))
		if 12+2*n > len(k) {
			return
		}
		u := make([]uint16, n)
		for i := range u {
			u[i] = binary.BigEndian.Uint16(k[12+2*i:])
		}
		if string(utf16.Decode(u)) != name || len(d) < 16 || binary.BigEndian.Uint32(d) != 0x10 {
			return
		}
		size := int(binary.BigEndian.Uint32(d[12:]))
		if 16+size <= len(d) {
			out = d[16 : 16+size]
		}
	})
	if err == nil && out == nil {
		err = unreadable("a compressed file in the disk image has no compression header")
	}
	return out, err
}

// ---- APFS ----

type apfsVol struct {
	r         io.ReaderAt
	blockSize int64
	xid       uint64
	omapTree  int64  // physical address of the volume's object map tree
	rootTree  uint64 // virtual oid of the file system tree
	budget    *int
}

const (
	apfsTypeInode   = 3
	apfsTypeXattr   = 4
	apfsTypeExtent  = 8
	apfsTypeDirRec  = 9
	apfsRootDirID   = 2
	apfsNodeRoot    = 1
	apfsNodeLeaf    = 2
	apfsNodeFixedKV = 4
)

func apfsChecksumOK(b []byte) bool {
	le := binary.LittleEndian
	var s1, s2 uint64
	const m = 0xFFFFFFFF
	for i := 8; i+4 <= len(b); i += 4 {
		s1 = (s1 + uint64(le.Uint32(b[i:]))) % m
		s2 = (s2 + s1) % m
	}
	c1 := m - (s1+s2)%m
	c2 := m - (s1+c1)%m
	return le.Uint64(b) == c2<<32|c1
}

func (v *apfsVol) block(addr int64) ([]byte, error) {
	if *v.budget--; *v.budget < 0 {
		return nil, errors.New("the volume's directory is too large or damaged")
	}
	b := make([]byte, v.blockSize)
	if _, err := v.r.ReadAt(b, addr*v.blockSize); err != nil {
		return nil, err
	}
	if !apfsChecksumOK(b) {
		return nil, errors.New("damaged APFS block")
	}
	return b, nil
}

func openAPFS(r io.ReaderAt, budget *int) (*apfsVol, error) {
	le := binary.LittleEndian
	var head [4096]byte
	if _, err := r.ReadAt(head[:], 0); err != nil {
		return nil, err
	}
	bs := int64(le.Uint32(head[36:]))
	if bs < 4096 || bs > 64<<10 {
		return nil, errors.New("damaged APFS container")
	}
	v := &apfsVol{r: r, blockSize: bs, budget: budget}
	sb, err := v.block(0)
	if err != nil {
		return nil, err
	}
	// The newest valid superblock in the checkpoint area wins over block 0.
	descBlocks, descBase := le.Uint32(sb[104:]), int64(le.Uint64(sb[112:]))
	if descBlocks&0x80000000 == 0 && descBlocks < 1024 {
		for i := range int64(descBlocks) {
			b, err := v.block(descBase + i)
			if err != nil || string(b[32:36]) != "NXSB" || le.Uint32(b[24:])&0xffff != 1 {
				continue
			}
			if le.Uint64(b[16:]) > le.Uint64(sb[16:]) {
				sb = b
			}
		}
	}
	v.xid = le.Uint64(sb[16:])
	containerOmap := int64(le.Uint64(sb[160:]))
	fsOID := le.Uint64(sb[184:])
	if fsOID == 0 {
		return nil, errors.New("the APFS container has no volume")
	}
	cTree, err := v.omapTreeAddr(containerOmap)
	if err != nil {
		return nil, err
	}
	vsbAddr, err := v.omapLookup(cTree, fsOID)
	if err != nil {
		return nil, err
	}
	vsb, err := v.block(vsbAddr)
	if err != nil {
		return nil, err
	}
	if string(vsb[32:36]) != "APSB" {
		return nil, errors.New("damaged APFS volume")
	}
	if le.Uint64(vsb[264:])&1 == 0 {
		return nil, unreadable("the disk image's volume is encrypted, so Forest cannot read what it holds")
	}
	if le.Uint64(vsb[56:])&0x20 != 0 {
		return nil, unreadable("the disk image's volume is sealed, which Forest cannot read")
	}
	if v.omapTree, err = v.omapTreeAddr(int64(le.Uint64(vsb[128:]))); err != nil {
		return nil, err
	}
	v.rootTree = le.Uint64(vsb[136:])
	return v, nil
}

func (v *apfsVol) omapTreeAddr(omap int64) (int64, error) {
	b, err := v.block(omap)
	if err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b[48:])), nil
}

type apfsKV struct{ k, v []byte }

// apfsEntries returns a B-tree node's keys and values.
func (v *apfsVol) entries(b []byte) ([]apfsKV, uint16, error) {
	le := binary.LittleEndian
	flags := le.Uint16(b[32:])
	n := int(le.Uint32(b[36:]))
	tocOff, tocLen := int(le.Uint16(b[40:])), int(le.Uint16(b[42:]))
	keyStart := 56 + tocOff + tocLen
	valEnd := len(b)
	if flags&apfsNodeRoot != 0 {
		valEnd -= 40
	}
	fixed := flags&apfsNodeFixedKV != 0
	if per := map[bool]int{true: 4, false: 8}[fixed]; n < 0 || n > (len(b)-56)/per {
		return nil, 0, errors.New("damaged APFS node")
	}
	out := make([]apfsKV, 0, n)
	for i := range n {
		var ko, kl, vo, vl int
		if fixed {
			e := 56 + tocOff + i*4
			if e+4 > len(b) {
				return nil, 0, errors.New("damaged APFS node")
			}
			ko, vo = int(le.Uint16(b[e:])), int(le.Uint16(b[e+2:]))
			kl, vl = 16, 16
			if flags&apfsNodeLeaf == 0 {
				vl = 8
			}
		} else {
			e := 56 + tocOff + i*8
			if e+8 > len(b) {
				return nil, 0, errors.New("damaged APFS node")
			}
			ko, kl, vo, vl = int(le.Uint16(b[e:])), int(le.Uint16(b[e+2:])), int(le.Uint16(b[e+4:])), int(le.Uint16(b[e+6:]))
		}
		ks, vs := keyStart+ko, valEnd-vo
		if ks < 0 || ks+kl > len(b) || vs < 0 || vs+vl > len(b) || vo == 0xffff {
			return nil, 0, errors.New("damaged APFS node")
		}
		out = append(out, apfsKV{b[ks : ks+kl], b[vs : vs+vl]})
	}
	return out, flags, nil
}

// omapLookup finds the physical block of a virtual object, at the newest
// version not newer than the checkpoint.
func (v *apfsVol) omapLookup(tree int64, oid uint64) (int64, error) {
	le := binary.LittleEndian
	addr := tree
	for depth := 0; depth < 16; depth++ {
		b, err := v.block(addr)
		if err != nil {
			return 0, err
		}
		kvs, flags, err := v.entries(b)
		if err != nil {
			return 0, err
		}
		if flags&apfsNodeLeaf != 0 {
			best, bestXID := int64(-1), uint64(0)
			for _, e := range kvs {
				if len(e.k) < 16 || len(e.v) < 16 {
					return 0, errors.New("damaged APFS object map")
				}
				o, x := le.Uint64(e.k), le.Uint64(e.k[8:])
				if o == oid && x <= v.xid && (best < 0 || x >= bestXID) {
					best, bestXID = int64(le.Uint64(e.v[8:])), x
				}
			}
			if best < 0 {
				return 0, errors.New("an APFS object is missing")
			}
			return best, nil
		}
		next := int64(-1)
		for _, e := range kvs {
			if len(e.k) < 16 || len(e.v) < 8 {
				return 0, errors.New("damaged APFS object map")
			}
			o, x := le.Uint64(e.k), le.Uint64(e.k[8:])
			if o < oid || (o == oid && x <= v.xid) {
				next = int64(le.Uint64(e.v))
			}
		}
		if next < 0 {
			return 0, errors.New("an APFS object is missing")
		}
		addr = next
	}
	return 0, errors.New("damaged APFS object map")
}

func (v *apfsVol) rootID() uint64 { return apfsRootDirID }

// scan visits the file system records of one object and type.
func (v *apfsVol) scan(oid uint64, typ uint8, visit func(k, val []byte)) error {
	le := binary.LittleEndian
	cmp := func(k []byte) int {
		h := le.Uint64(k)
		o, t := h&0x0fffffffffffffff, uint8(h>>60)
		switch {
		case o < oid:
			return -1
		case o > oid:
			return 1
		case t < typ:
			return -1
		case t > typ:
			return 1
		}
		return 0
	}
	var walk func(vid uint64, depth int) error
	walk = func(vid uint64, depth int) error {
		if depth > 16 {
			return errors.New("damaged APFS tree")
		}
		addr, err := v.omapLookup(v.omapTree, vid)
		if err != nil {
			return err
		}
		b, err := v.block(addr)
		if err != nil {
			return err
		}
		kvs, flags, err := v.entries(b)
		if err != nil {
			return err
		}
		for i, e := range kvs {
			if len(e.k) < 8 {
				continue
			}
			if flags&apfsNodeLeaf != 0 {
				if cmp(e.k) == 0 {
					visit(e.k, e.v)
				}
				continue
			}
			if cmp(e.k) > 0 || len(e.v) < 8 {
				continue
			}
			if i+1 < len(kvs) && len(kvs[i+1].k) >= 8 && cmp(kvs[i+1].k) < 0 {
				continue
			}
			if err := walk(le.Uint64(e.v), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(v.rootTree, 0)
}

func (v *apfsVol) children(dir uint64) ([]dmgEntry, error) {
	le := binary.LittleEndian
	var out []dmgEntry
	err := v.scan(dir, apfsTypeDirRec, func(k, val []byte) {
		var name []byte
		if len(k) >= 12 && 12+int(le.Uint32(k[8:])&0x3ff) == len(k) {
			name = k[12:] // hashed key
		} else if len(k) >= 10 && 10+int(le.Uint16(k[8:])) == len(k) {
			name = k[10:]
		} else {
			return
		}
		name = bytes.TrimRight(name, "\x00")
		if len(val) < 18 {
			return
		}
		t := le.Uint16(val[16:]) & 0xf
		if t != 4 && t != 8 { // directories and regular files only
			return
		}
		out = append(out, dmgEntry{name: string(name), dir: t == 4, id: le.Uint64(val)})
	})
	return out, err
}

// extents reads the extents of a data stream.
func (v *apfsVol) extents(streamID uint64, size int64) (*extentReader, error) {
	le := binary.LittleEndian
	e := &extentReader{r: v.r, size: size}
	err := v.scan(streamID, apfsTypeExtent, func(k, val []byte) {
		if len(k) < 16 || len(val) < 24 {
			return
		}
		phys := int64(le.Uint64(val[8:]))
		if le.Uint64(val[16:]) != 0 {
			phys = -2 // encrypted extent; refused below
		}
		x := extent{logical: int64(le.Uint64(k[8:])), length: int64(le.Uint64(val) & 0x00ffffffffffffff), physical: -1}
		if x.logical < 0 {
			return
		}
		if phys > 0 {
			x.physical = phys * v.blockSize
		} else if phys == -2 {
			x.physical = -2
		}
		e.extents = append(e.extents, x)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(e.extents, func(i, j int) bool { return e.extents[i].logical < e.extents[j].logical })
	for _, x := range e.extents {
		if x.physical == -2 {
			return nil, unreadable("the disk image's volume is encrypted, so Forest cannot read what it holds")
		}
	}
	return e, nil
}

func (v *apfsVol) open(id uint64) (io.ReaderAt, int64, error) {
	le := binary.LittleEndian
	var inode []byte
	if err := v.scan(id, apfsTypeInode, func(_, val []byte) { inode = val }); err != nil {
		return nil, 0, err
	}
	if len(inode) < 92 {
		return nil, 0, errors.New("a file in the disk image has no inode")
	}
	private := le.Uint64(inode[8:])
	var size int64 = -1
	// Extended fields: a count, then (type, flags, size) headers, then the data, each padded to 8.
	if xf := inode[92:]; len(xf) >= 4 {
		n := int(le.Uint16(xf))
		data := 4 + n*4
		for i := range n {
			h := 4 + i*4
			if h+4 > len(xf) {
				break
			}
			t, sz := xf[h], int(le.Uint16(xf[h+2:]))
			if t == 8 && data+8 <= len(xf) { // INO_EXT_TYPE_DSTREAM
				size = int64(le.Uint64(xf[data:]))
			}
			data += (sz + 7) &^ 7
		}
	}
	if le.Uint32(inode[68:])&0x20 == 0 { // not UF_COMPRESSED
		if size < 0 {
			size = 0
		}
		e, err := v.extents(private, size)
		if err != nil {
			return nil, 0, err
		}
		return e, size, nil
	}
	attr, err := v.xattr(id, "com.apple.decmpfs")
	if err != nil {
		return nil, 0, err
	}
	d, err := decmpfs(attr, func() ([]byte, error) { return v.xattr(id, "com.apple.ResourceFork") })
	if err != nil {
		return nil, 0, err
	}
	return bytes.NewReader(d), int64(len(d)), nil
}

func (v *apfsVol) xattr(id uint64, name string) ([]byte, error) {
	le := binary.LittleEndian
	var val []byte
	err := v.scan(id, apfsTypeXattr, func(k, x []byte) {
		if len(k) < 10 {
			return
		}
		n := int(le.Uint16(k[8:]))
		if 10+n <= len(k) && string(bytes.TrimRight(k[10:10+n], "\x00")) == name {
			val = x
		}
	})
	if err != nil {
		return nil, err
	}
	if len(val) < 4 {
		return nil, unreadable("a compressed file in the disk image has no compression header")
	}
	flags, n := le.Uint16(val), int(le.Uint16(val[2:]))
	if flags&2 != 0 { // embedded
		if 4+n > len(val) {
			return nil, errors.New("damaged APFS attribute")
		}
		return val[4 : 4+n], nil
	}
	if len(val) < 4+16 {
		return nil, errors.New("damaged APFS attribute")
	}
	streamID, size := le.Uint64(val[4:]), int64(le.Uint64(val[12:]))
	if size > 64<<20 {
		return nil, unreadable("a compressed file in the disk image is too large for Forest to read")
	}
	e, err := v.extents(streamID, size)
	if err != nil {
		return nil, err
	}
	b := make([]byte, size)
	if _, err := e.ReadAt(b, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b, nil
}
