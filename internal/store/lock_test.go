package store

import (
	"context"
	"errors"
	"sync"
	"testing"

	"forestmdm/internal/testdb"
)

func TestKVLock(t *testing.T) {
	ctx := t.Context()
	path := testdb.URL(t)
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

// A nested transaction that fails undoes only its own work; the surrounding
// one carries on and commits. PostgreSQL needs a savepoint for that.
func TestNestedTxFailureKeepsOuterUsable(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.KVSet(ctx, "nested", "taken", []byte("x")); err != nil {
		t.Fatal(err)
	}
	err = s.WithKVLock(ctx, "nested", "lock", func(ctx context.Context) error {
		if err := s.KVSet(ctx, "nested", "before", []byte("1")); err != nil {
			return err
		}
		failed := s.Tx(ctx, func(tx *Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO kv (bucket, key, value) VALUES (?, ?, ?)`, "nested", "partial", []byte("p")); err != nil {
				t.Errorf("the first insert should work: %v", err)
				return err
			}
			// The primary key refuses this one.
			_, err := tx.Exec(ctx, `INSERT INTO kv (bucket, key, value) VALUES (?, ?, ?)`, "nested", "taken", []byte("y"))
			return err
		})
		if failed == nil {
			return errors.New("the duplicate insert should have failed")
		}
		// The surrounding transaction must still read and write.
		if _, err := s.KVGet(ctx, "nested", "taken"); err != nil {
			return err
		}
		return s.KVSet(ctx, "nested", "after", []byte("2"))
	})
	if err != nil {
		t.Fatalf("outer transaction: %v", err)
	}
	for _, key := range []string{"before", "after"} {
		if _, err := s.KVGet(ctx, "nested", key); err != nil {
			t.Fatalf("%s was not committed: %v", key, err)
		}
	}
	if _, err := s.KVGet(ctx, "nested", "partial"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the failed nested transaction left its insert behind: %v", err)
	}
}

// The container image has no temporary directory, so SQLite must keep the
// temporary data of large sorts in memory on every connection.
func TestSQLiteKeepsTemporaryDataInMemory(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Driver() != "sqlite" {
		t.Skip("SQLite only")
	}
	for range 12 { // more than the pool holds, so new connections are checked too
		var mode int
		if err := s.QueryRow(ctx, `PRAGMA temp_store`).Scan(&mode); err != nil {
			t.Fatal(err)
		}
		if mode != 2 {
			t.Fatalf("temp_store is %d, want 2 (memory)", mode)
		}
	}
}
