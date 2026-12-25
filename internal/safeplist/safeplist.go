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
	"errors"
	"fmt"

	"github.com/micromdm/plist"
)

const (
	maxDepth = 64
	maxNodes = 1 << 18 // objects the library builds, counting each shared reference again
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

// Check refuses a binary property list the plist library cannot decode
// safely. XML property lists pass; encoding/xml limits their nesting.
func Check(data []byte) error {
	if !bytes.HasPrefix(data, []byte("bplist")) {
		return nil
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
	offsets := make([]uint64, num)
	for i := range offsets {
		o := uintN(data[table+uint64(i*offSize):], offSize)
		if o < 8 || o >= table {
			return errDamaged
		}
		offsets[i] = o
	}
	c := &checker{data: data[:table], offsets: offsets, refSize: refSize, state: make([]byte, num), nodes: make([]uint64, num)}
	n, err := c.walk(top, 0)
	if err != nil {
		return err
	}
	if n > maxNodes {
		return errors.New("binary property list is too large")
	}
	return nil
}

type checker struct {
	data    []byte
	offsets []uint64
	refSize int
	state   []byte   // 0 not seen, 1 on the current path, 2 done
	nodes   []uint64 // for done objects: size of the tree under them
}

// walk returns how many objects the library builds for object i.
func (c *checker) walk(i uint64, depth int) (uint64, error) {
	switch c.state[i] {
	case 1:
		return 0, errors.New("binary property list refers to itself")
	case 2:
		return c.nodes[i], nil
	}
	if depth > maxDepth {
		return 0, errors.New("binary property list is nested too deeply")
	}
	c.state[i] = 1
	refs, err := c.object(c.offsets[i])
	if err != nil {
		return 0, err
	}
	total := uint64(1)
	for _, r := range refs {
		if r >= uint64(len(c.offsets)) {
			return 0, errDamaged
		}
		n, err := c.walk(r, depth+1)
		if err != nil {
			return 0, err
		}
		if total += n; total > maxNodes {
			return 0, errors.New("binary property list is too large")
		}
	}
	c.state[i], c.nodes[i] = 2, total
	return total, nil
}

// object checks the object at off fits in the file and returns the objects
// it refers to.
func (c *checker) object(off uint64) ([]uint64, error) {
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
		return nil, nil
	case 0x1, 0x2, 0x3: // int, real, date
		if 1<<low > len(d)-1 {
			return nil, errDamaged
		}
		return nil, nil
	case 0x4, 0x5: // data, ASCII string
		_, _, err := size(1)
		return nil, err
	case 0x6: // UTF-16 string
		_, _, err := size(2)
		return nil, err
	case 0x8: // UID
		if low+1 > len(d)-1 {
			return nil, errDamaged
		}
		return nil, nil
	case 0xa, 0xc, 0xd: // array, set, dict
		per := uint64(c.refSize)
		if kind == 0xd {
			per *= 2
		}
		n, rest, err := size(per)
		if err != nil {
			return nil, err
		}
		if kind == 0xd {
			n *= 2
		}
		refs := make([]uint64, n)
		for i := range refs {
			refs[i] = uintN(rest[i*c.refSize:], c.refSize)
		}
		return refs, nil
	}
	return nil, errDamaged
}

func uintN(b []byte, n int) uint64 {
	var v uint64
	for _, x := range b[:n] {
		v = v<<8 | uint64(x)
	}
	return v
}
