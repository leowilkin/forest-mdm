// Package safeplist decodes property lists that come from outside Forest:
// uploaded apps, disk images and what devices send.
//
// The plist library trusts a binary plist's counts and object references,
// so a crafted file can make it allocate without bound or recurse forever
// through a reference cycle. Neither can be recovered from. Unmarshal walks a
// binary plist's object table first and refuses it unless every count fits
// in the file, every reference points at an object, there are no cycles and
// the tree the library will build stays small.
package safeplist

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"

	"github.com/micromdm/plist"
)

const (
	maxDepth = 64
	maxNodes = 1 << 18  // objects the library builds, counting each shared reference again
	maxBytes = 32 << 20 // bytes of data and strings it builds, counted the same way
)

var errDamaged = errors.New("damaged binary property list")

// Unmarshal checks data and decodes it into v.
func Unmarshal(data []byte, v any) (err error) {
	if err := Check(data); err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("property list cannot be read: %v", p)
		}
	}()
	return plist.Unmarshal(data, v)
}

// Check refuses a property list the plist library cannot decode safely.
func Check(data []byte) error {
	if !bytes.HasPrefix(data, []byte("bplist")) {
		return checkXML(data)
	}
	if len(data) < 8+32 {
		return errDamaged
	}
	t := data[len(data)-32:]
	offSize, refSize := int(t[6]), int(t[7])
	num, top, table := binary.BigEndian.Uint64(t[8:]), binary.BigEndian.Uint64(t[16:]), binary.BigEndian.Uint64(t[24:])
	body := uint64(len(data) - 32)
	if offSize < 1 || offSize > 8 || refSize < 1 || refSize > 8 || num == 0 || num > body || top >= num ||
		table < 8 || table > body || (body-table)/uint64(offSize) < num {
		return errDamaged
	}
	if num > maxNodes {
		return errTooLarge
	}
	offsets := make([]uint64, num)
	for i := range offsets {
		o := uintN(data[table+uint64(i*offSize):], offSize)
		if o < 8 || o >= table {
			return errDamaged
		}
		offsets[i] = o
	}
	c := &checker{data: data[:table], offsets: offsets, refSize: refSize, state: make([]byte, num), sizes: make([]cost, num)}
	_, err := c.walk(top, 0)
	return err
}

// checkXML refuses an XML property list nested deeper than maxDepth: the
// library's XML parser recurses once per level.
func checkXML(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, elements := 0, 0
	for {
		tok, err := d.RawToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return nil // the library reports malformed XML itself
		}
		switch tok.(type) {
		case xml.StartElement:
			if depth++; depth > maxDepth+2 { // plist and the top element
				return errors.New("property list is nested too deeply")
			}
			if elements++; elements > maxNodes {
				return errors.New("property list is too large")
			}
		case xml.EndElement:
			depth--
		}
	}
}

// cost is what the library builds for an object and everything under it.
type cost struct{ nodes, bytes uint64 }

var errTooLarge = errors.New("binary property list is too large")

type checker struct {
	data    []byte
	offsets []uint64
	refSize int
	state   []byte // 0 not seen, 1 on the current path, 2 done
	sizes   []cost // for done objects
}

// walk returns what the library builds for object i.
func (c *checker) walk(i uint64, depth int) (cost, error) {
	switch c.state[i] {
	case 1:
		return cost{}, errors.New("binary property list refers to itself")
	case 2:
		return c.sizes[i], nil
	}
	if depth > maxDepth {
		return cost{}, errors.New("binary property list is nested too deeply")
	}
	c.state[i] = 1
	payload, refs, n, err := c.object(c.offsets[i])
	if err != nil {
		return cost{}, err
	}
	total := cost{nodes: 1, bytes: payload}
	for k := uint64(0); k < n; k++ {
		r := uintN(refs[k*uint64(c.refSize):], c.refSize)
		if r >= uint64(len(c.offsets)) {
			return cost{}, errDamaged
		}
		sub, err := c.walk(r, depth+1)
		if err != nil {
			return cost{}, err
		}
		total.nodes += sub.nodes
		total.bytes += sub.bytes
		if total.nodes > maxNodes || total.bytes > maxBytes {
			return cost{}, errTooLarge
		}
	}
	if total.bytes > maxBytes {
		return cost{}, errTooLarge
	}
	c.state[i], c.sizes[i] = 2, total
	return total, nil
}

// object checks the object at off fits in the file. It returns the bytes the
// library builds for it and, for collections, its n references.
func (c *checker) object(off uint64) (payload uint64, refs []byte, n uint64, err error) {
	d := c.data[off:]
	marker := d[0]
	kind, low := marker>>4, int(marker&0x0f)
	size := func(unit uint64) (uint64, []byte, error) {
		n, rest := uint64(low), d[1:]
		if low == 0x0f {
			if len(rest) < 1 || rest[0]>>4 != 1 {
				return 0, nil, errDamaged
			}
			w := 1 << (rest[0] & 0x0f)
			if w > 8 || len(rest) < 1+w {
				return 0, nil, errDamaged
			}
			n, rest = uintN(rest[1:], w), rest[1+w:]
		}
		if unit != 0 && n > uint64(len(rest))/unit {
			return 0, nil, errDamaged
		}
		return n, rest, nil
	}
	switch kind {
	case 0x0: // null, bool, fill
		return 0, nil, 0, nil
	case 0x1, 0x2, 0x3: // int, real, date
		if 1<<low > len(d)-1 {
			return 0, nil, 0, errDamaged
		}
		return 0, nil, 0, nil
	case 0x4, 0x5: // data, ASCII string
		n, _, err := size(1)
		return n, nil, 0, err
	case 0x6: // UTF-16 string: the library holds it as UTF-16, then as UTF-8
		n, _, err := size(2)
		return 5 * n, nil, 0, err
	case 0x8: // UID
		if low+1 > len(d)-1 {
			return 0, nil, 0, errDamaged
		}
		return 0, nil, 0, nil
	case 0xa, 0xc, 0xd: // array, set, dict
		per := uint64(c.refSize)
		if kind == 0xd {
			per *= 2
		}
		n, rest, err := size(per)
		if err != nil {
			return 0, nil, 0, err
		}
		if kind == 0xd {
			n *= 2
		}
		if n > maxNodes {
			return 0, nil, 0, errTooLarge
		}
		// The library allocates a slot per reference.
		return 8 * n, rest, n, nil
	}
	return 0, nil, 0, errDamaged
}

func uintN(b []byte, n int) uint64 {
	var v uint64
	for _, x := range b[:n] {
		v = v<<8 | uint64(x)
	}
	return v
}
