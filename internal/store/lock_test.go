package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

func TestKVLock(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "shared.db")
	var replicas []*Store
	for range 2 {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		replicas = append(replicas, s)
	}
	s := replicas[0]
	if err := s.KVSet(ctx, "test", "value", []byte{0}); err != nil {
		t.Fatal(err)
	}
	increment := func(s *Store, fail bool) error {
		return s.WithKVLock(ctx, "test", "counter", func(ctx context.Context) error {
			b, err := s.KVGet(ctx, "test", "value")
			if err != nil {
				return err
			}
			b[0]++
			if err = s.Tx(ctx, func(tx *Tx) error {
				_, err := tx.Exec(ctx, "UPDATE kv SET value = ? WHERE bucket = ? AND key = ?", b, "test", "value")
				return err
			}); err != nil {
				return err
			}
			if fail {
				return errors.New("abort")
			}
			return nil
		})
	}
	if increment(s, true) == nil {
		t.Fatal("expected rollback")
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			if err := increment(replicas[i%2], false); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if b, err := s.KVGet(ctx, "test", "value"); err != nil || len(b) != 1 || b[0] != 16 {
		t.Fatalf("counter %v, error %v", b, err)
	}
}
