package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"
	"time"

	"forestmdm/internal/core"
	"forestmdm/internal/testdb"
)

// A file spread over several chunks reads back exactly, from any offset,
// and a file over the limit leaves nothing behind.
func TestBlobChunks(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := make([]byte, 2*BlobChunk+12345)
	for i := range data {
		data[i] = byte(i * 7)
	}
	size, sum, err := s.WriteBlob(ctx, "blob-1", bytes.NewReader(data), int64(len(data)))
	want := sha256.Sum256(data)
	if err != nil || size != int64(len(data)) || sum != hex.EncodeToString(want[:]) {
		t.Fatal(size, sum, err)
	}
	b, err := s.OpenBlob(ctx, "blob-1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(b)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("read back differs", err)
	}
	// A read that spans the boundary between the first and second chunk.
	part := make([]byte, 100)
	if n, err := b.ReadAt(part, BlobChunk-50); n != 100 || err != nil || !bytes.Equal(part, data[BlobChunk-50:BlobChunk+50]) {
		t.Fatal(n, err)
	}
	if n, err := b.ReadAt(part, int64(len(data))-10); n != 10 || err != io.EOF {
		t.Fatal(n, err)
	}

	if _, _, err := s.WriteBlob(ctx, "blob-2", bytes.NewReader(data), BlobChunk); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err := s.OpenBlob(ctx, "blob-2"); !errors.Is(err, ErrNotFound) {
		t.Fatal("an oversized upload was kept", err)
	}
	// Nothing refers to blob-1, so cleaning removes it once it is old enough.
	if n, err := s.CleanBlobs(ctx, core.Now().After(-time.Hour)); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := s.CleanBlobs(ctx, core.Now().After(time.Second)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var chunks int
	if err := s.QueryRow(ctx, `SELECT COUNT(*) FROM blob_chunks`).Scan(&chunks); err != nil || chunks != 0 {
		t.Fatal(chunks, err)
	}
}
