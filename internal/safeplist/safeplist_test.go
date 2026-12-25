package safeplist

import (
	"encoding/binary"
	"strings"
	"testing"
)

// build makes a binary plist from raw objects (1-byte refs and offsets).
func build(top int, objects ...[]byte) []byte {
	b := []byte("bplist00")
	var offsets []byte
	for _, o := range objects {
		offsets = append(offsets, byte(len(b)))
		b = append(b, o...)
	}
	table := len(b)
	b = append(b, offsets...)
	t := make([]byte, 32)
	t[6], t[7] = 1, 1
	binary.BigEndian.PutUint64(t[8:], uint64(len(objects)))
	binary.BigEndian.PutUint64(t[16:], uint64(top))
	binary.BigEndian.PutUint64(t[24:], uint64(table))
	return append(b, t...)
}

func TestUnmarshal(t *testing.T) {
	// {"CFBundleIdentifier": "test.example.notes"}
	good := build(0, []byte{0xd1, 1, 2}, append([]byte{0x5f, 0x10, 18}, "CFBundleIdentifier"...), append([]byte{0x5f, 0x10, 18}, "test.example.notes"...))
	var p struct {
		ID string `plist:"CFBundleIdentifier"`
	}
	if err := Unmarshal(good, &p); err != nil || p.ID != "test.example.notes" {
		t.Fatalf("good: %v %+v", err, p)
	}

	// Each case would make the library recurse forever or allocate without bound.
	cyclic := build(0, []byte{0xa1, 1}, []byte{0xa1, 0})
	selfRef := build(0, []byte{0xa1, 0})
	hugeData := build(0, []byte{0x4f, 0x13, 0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	hugeArray := build(0, []byte{0xaf, 0x13, 0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	badRef := build(0, []byte{0xa1, 9})
	// 30 levels of arrays that each hold the next one twice: 2^30 objects.
	var fan [][]byte
	for i := 0; i < 30; i++ {
		fan = append(fan, []byte{0xa2, byte(i + 1), byte(i + 1)})
	}
	fan = append(fan, []byte{0x08})
	blowup := build(0, fan...)
	// An array of 200 references to one 1 MB data object: 200 MB built.
	big := append([]byte{0x4f, 0x12, 0x00, 0x10, 0x00, 0x00}, make([]byte, 1<<20)...)
	arr := []byte{0xaf, 0x10, 200}
	for range 200 {
		arr = append(arr, 1)
	}
	shared := buildWide(0, arr, big)
	deepXML := []byte(`<?xml version="1.0"?><plist version="1.0">` + strings.Repeat("<array>", 10000) + strings.Repeat("</array>", 10000) + `</plist>`)
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"cycle":          {cyclic, "refers to itself"},
		"self reference": {selfRef, "refers to itself"},
		"huge data":      {hugeData, "damaged"},
		"huge array":     {hugeArray, "damaged"},
		"bad reference":  {badRef, "damaged"},
		"shared fan-out": {blowup, "too large"},
		"truncated":      {[]byte("bplist00"), "damaged"},
		"shared data":    {shared, "too large"},
		"deep XML":       {deepXML, "nested too deeply"},
		"wide XML":       {[]byte(`<plist><array>` + strings.Repeat("<true/>", maxNodes+1) + `</array></plist>`), "too large"},
	} {
		var v any
		if err := Unmarshal(c.data, &v); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// buildWide is build with 4-byte offsets, for objects past 255 bytes.
func buildWide(top int, objects ...[]byte) []byte {
	b := []byte("bplist00")
	var offsets []byte
	for _, o := range objects {
		offsets = binary.BigEndian.AppendUint32(offsets, uint32(len(b)))
		b = append(b, o...)
	}
	table := len(b)
	b = append(b, offsets...)
	t := make([]byte, 32)
	t[6], t[7] = 4, 1
	binary.BigEndian.PutUint64(t[8:], uint64(len(objects)))
	binary.BigEndian.PutUint64(t[16:], uint64(top))
	binary.BigEndian.PutUint64(t[24:], uint64(table))
	return append(b, t...)
}
