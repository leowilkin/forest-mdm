package agentd

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// parsePlist reads an Apple property list in XML or binary form into plain Go
// values: map[string]any, []any, string, int64, float64, bool, []byte and
// time.Time. It exists so the agent can read Info.plist and preference files
// directly instead of starting a tool for each one.
func parsePlist(data []byte) (v any, err error) {
	// Property lists come from applications anyone may have installed. A
	// file that trips the parser costs that one entry, never the agent.
	defer func() {
		if r := recover(); r != nil {
			v, err = nil, fmt.Errorf("plist: malformed (%v)", r)
		}
	}()
	if bytes.HasPrefix(data, []byte("bplist0")) {
		return parseBinaryPlist(data)
	}
	return parseXMLPlist(data)
}

// plistDict parses data and returns its top-level dictionary, or nil.
func plistDict(data []byte) map[string]any {
	v, err := parsePlist(data)
	if err != nil {
		return nil
	}
	m, _ := v.(map[string]any)
	return m
}

func plistString(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// plistBool returns a boolean value, accepting the integer form preference files sometimes use.
func plistBool(m map[string]any, key string) (value, ok bool) {
	switch v := m[key].(type) {
	case bool:
		return v, true
	case int64:
		return v != 0, true
	}
	return false, false
}

// ---- XML ----

func parseXMLPlist(data []byte) (any, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, errors.New("plist: no value found")
		}
		if se, ok := tok.(xml.StartElement); ok {
			if se.Name.Local == "plist" {
				continue
			}
			return xmlPlistValue(d, se, 0)
		}
	}
}

func xmlPlistText(d *xml.Decoder) (string, error) {
	var sb strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			sb.Write(t)
		case xml.EndElement:
			return sb.String(), nil
		case xml.StartElement:
			if err := d.Skip(); err != nil {
				return "", err
			}
		}
	}
}

func xmlPlistValue(d *xml.Decoder, se xml.StartElement, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("plist: nested too deeply")
	}
	switch se.Name.Local {
	case "dict":
		m := map[string]any{}
		key := ""
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return m, nil
			case xml.StartElement:
				if t.Name.Local == "key" {
					if key, err = xmlPlistText(d); err != nil {
						return nil, err
					}
					continue
				}
				v, err := xmlPlistValue(d, t, depth+1)
				if err != nil {
					return nil, err
				}
				m[key] = v
			}
		}
	case "array":
		arr := []any{}
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return arr, nil
			case xml.StartElement:
				v, err := xmlPlistValue(d, t, depth+1)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
		}
	case "true", "false":
		if err := d.Skip(); err != nil {
			return nil, err
		}
		return se.Name.Local == "true", nil
	}
	text, err := xmlPlistText(d)
	if err != nil {
		return nil, err
	}
	switch se.Name.Local {
	case "string":
		return text, nil
	case "integer":
		n, err := strconv.ParseInt(strings.TrimSpace(text), 0, 64)
		if err != nil {
			return nil, fmt.Errorf("plist: bad integer %q", text)
		}
		return n, nil
	case "real":
		f, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil {
			return nil, fmt.Errorf("plist: bad real %q", text)
		}
		return f, nil
	case "date":
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(text))
		if err != nil {
			return nil, fmt.Errorf("plist: bad date %q", text)
		}
		return t, nil
	case "data":
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
		if err != nil {
			return nil, errors.New("plist: bad data")
		}
		return b, nil
	}
	return nil, fmt.Errorf("plist: unknown element <%s>", se.Name.Local)
}

// ---- binary (bplist00) ----

type bplist struct {
	data      []byte
	offsets   []uint64
	refSize   int
	remaining int    // object budget, so a hostile file cannot make the parser loop
	budget    uint64 // bytes the decoded values may take; see spend
}

// plistBudget bounds what one property list may decode to. Objects in a
// binary list are shared by reference, so without it a small file that names
// one long string a million times would decode to gigabytes.
const plistBudget = 16 << 20

func (p *bplist) spend(n uint64) error {
	if n > p.budget {
		return errors.New("bplist: decodes to more than the agent reads")
	}
	p.budget -= n
	return nil
}

func beUint(b []byte) uint64 {
	var n uint64
	for _, c := range b {
		n = n<<8 | uint64(c)
	}
	return n
}

func parseBinaryPlist(data []byte) (any, error) {
	if len(data) < 40 {
		return nil, errors.New("bplist: too short")
	}
	tr := data[len(data)-32:]
	offSize, refSize := int(tr[6]), int(tr[7])
	numObjects := binary.BigEndian.Uint64(tr[8:16])
	top := binary.BigEndian.Uint64(tr[16:24])
	tableOff := binary.BigEndian.Uint64(tr[24:32])
	if offSize < 1 || offSize > 8 || refSize < 1 || refSize > 8 || numObjects > uint64(len(data)) ||
		tableOff > uint64(len(data)) || tableOff+numObjects*uint64(offSize) > uint64(len(data)-32) || top >= numObjects {
		return nil, errors.New("bplist: bad trailer")
	}
	p := &bplist{data: data, refSize: refSize, offsets: make([]uint64, numObjects), remaining: 1 << 20, budget: plistBudget}
	for i := range p.offsets {
		start := tableOff + uint64(i*offSize)
		p.offsets[i] = beUint(data[start : start+uint64(offSize)])
	}
	return p.object(top, 0)
}

// sized reads a length that follows a marker: the low nibble, or an integer object when the nibble is 0xF.
func (p *bplist) sized(off uint64, low byte) (n, next uint64, err error) {
	if low != 0x0F {
		return uint64(low), off + 1, nil
	}
	if off+2 > uint64(len(p.data)) {
		return 0, 0, io.ErrUnexpectedEOF
	}
	m := p.data[off+1]
	if m>>4 != 0x1 {
		return 0, 0, errors.New("bplist: bad length")
	}
	w := uint64(1) << (m & 0x0F)
	if w > 8 || off+2+w > uint64(len(p.data)) {
		return 0, 0, io.ErrUnexpectedEOF
	}
	n = beUint(p.data[off+2 : off+2+w])
	if n > uint64(len(p.data)) {
		// Nothing in a file can have more elements than the file has bytes.
		// Refusing here keeps every later "n * size" from overflowing.
		return 0, 0, errors.New("bplist: bad length")
	}
	return n, off + 2 + w, nil
}

func (p *bplist) slice(off, n uint64) ([]byte, error) {
	if off > uint64(len(p.data)) || n > uint64(len(p.data))-off {
		return nil, io.ErrUnexpectedEOF
	}
	return p.data[off : off+n], nil
}

func (p *bplist) refs(off, n uint64) ([]uint64, error) {
	raw, err := p.slice(off, n*uint64(p.refSize))
	if err != nil {
		return nil, err
	}
	out := make([]uint64, n)
	for i := range out {
		out[i] = beUint(raw[i*p.refSize : (i+1)*p.refSize])
	}
	return out, nil
}

func (p *bplist) object(index uint64, depth int) (any, error) {
	if p.remaining--; p.remaining < 0 || depth > 64 {
		return nil, errors.New("bplist: too large or nested too deeply")
	}
	if index >= uint64(len(p.offsets)) {
		return nil, errors.New("bplist: bad reference")
	}
	off := p.offsets[index]
	if off >= uint64(len(p.data)) {
		return nil, io.ErrUnexpectedEOF
	}
	marker := p.data[off]
	high, low := marker>>4, marker&0x0F
	switch high {
	case 0x0:
		switch marker {
		case 0x08:
			return false, nil
		case 0x09:
			return true, nil
		}
		return nil, nil
	case 0x1: // integer
		b, err := p.slice(off+1, 1<<low)
		if err != nil || len(b) > 16 {
			return nil, errors.New("bplist: bad integer")
		}
		if len(b) == 16 {
			b = b[8:]
		}
		return int64(beUint(b)), nil
	case 0x2: // real
		b, err := p.slice(off+1, 1<<low)
		if err != nil {
			return nil, err
		}
		switch len(b) {
		case 4:
			return float64(math.Float32frombits(binary.BigEndian.Uint32(b))), nil
		case 8:
			return math.Float64frombits(binary.BigEndian.Uint64(b)), nil
		}
		return nil, errors.New("bplist: bad real")
	case 0x3: // date: seconds since 2001-01-01
		b, err := p.slice(off+1, 8)
		if err != nil {
			return nil, err
		}
		secs := math.Float64frombits(binary.BigEndian.Uint64(b))
		if math.IsNaN(secs) || math.Abs(secs) > 1e11 {
			return time.Time{}, nil
		}
		return time.Unix(978307200, 0).Add(time.Duration(secs * float64(time.Second))).UTC(), nil
	case 0x4, 0x5, 0x6: // data, ASCII string, UTF-16 string
		n, next, err := p.sized(off, low)
		if err != nil {
			return nil, err
		}
		if err := p.spend(n * 2); err != nil {
			return nil, err
		}
		if high == 0x6 {
			b, err := p.slice(next, n*2)
			if err != nil {
				return nil, err
			}
			u := make([]uint16, n)
			for i := range u {
				u[i] = binary.BigEndian.Uint16(b[2*i:])
			}
			return string(utf16.Decode(u)), nil
		}
		b, err := p.slice(next, n)
		if err != nil {
			return nil, err
		}
		if high == 0x4 {
			return append([]byte(nil), b...), nil
		}
		return string(b), nil
	case 0x8: // UID
		b, err := p.slice(off+1, uint64(low)+1)
		if err != nil {
			return nil, err
		}
		return int64(beUint(b)), nil
	case 0xA, 0xC: // array, set
		n, next, err := p.sized(off, low)
		if err != nil {
			return nil, err
		}
		if err := p.spend(n * 24); err != nil {
			return nil, err
		}
		refs, err := p.refs(next, n)
		if err != nil {
			return nil, err
		}
		arr := make([]any, 0, len(refs))
		for _, r := range refs {
			v, err := p.object(r, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	case 0xD: // dictionary
		n, next, err := p.sized(off, low)
		if err != nil {
			return nil, err
		}
		if err := p.spend(n * 64); err != nil {
			return nil, err
		}
		refs, err := p.refs(next, n*2)
		if err != nil {
			return nil, err
		}
		m := make(map[string]any, n)
		for i := uint64(0); i < n; i++ {
			k, err := p.object(refs[i], depth+1)
			if err != nil {
				return nil, err
			}
			v, err := p.object(refs[n+i], depth+1)
			if err != nil {
				return nil, err
			}
			if ks, ok := k.(string); ok {
				m[ks] = v
			}
		}
		return m, nil
	}
	return nil, fmt.Errorf("bplist: unknown object type 0x%x", marker)
}
