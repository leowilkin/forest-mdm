package store

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"forestmdm/internal/testdb"
)

// Two store connections on one database stand in for two replicas.
func TestKVLease(t *testing.T) {
	ctx := t.Context()
	url := testdb.URL(t)
	a, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	acquire := func(s *Store, holder string, ttl time.Duration) bool {
		t.Helper()
		ok, err := s.KVAcquire(ctx, "lease", "job", holder, ttl)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	renew := func(s *Store, holder string) bool {
		t.Helper()
		ok, err := s.KVRenew(ctx, "lease", "job", holder, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	// Acquisition: one owner at a time, across connections.
	if !acquire(a, "one", time.Minute) {
		t.Fatal("a free lease was refused")
	}
	if acquire(b, "two", time.Minute) {
		t.Fatal("a held lease was given to a second holder")
	}
	if !acquire(a, "one", time.Minute) || !renew(a, "one") {
		t.Fatal("the owner could not extend its own lease")
	}
	if renew(b, "two") {
		t.Fatal("a non-owner renewed the lease")
	}

	// Release by a non-owner does nothing; by the owner it frees the lease.
	if err := b.KVRelease(ctx, "lease", "job", "two"); err != nil {
		t.Fatal(err)
	}
	if acquire(b, "two", time.Minute) {
		t.Fatal("a release by a non-owner freed the lease")
	}
	if err := a.KVRelease(ctx, "lease", "job", "one"); err != nil {
		t.Fatal(err)
	}
	if renew(a, "one") {
		t.Fatal("a released lease was renewed")
	}

	// Expiry and takeover: the old owner can neither renew nor release what
	// it lost, and the new owner keeps it.
	if !acquire(a, "one", 20*time.Millisecond) {
		t.Fatal("a released lease was refused")
	}
	time.Sleep(60 * time.Millisecond)
	if !acquire(b, "two", time.Minute) {
		t.Fatal("an expired lease could not be taken over")
	}
	if renew(a, "one") {
		t.Fatal("the old owner renewed a lease that was taken over")
	}
	if err := a.KVRelease(ctx, "lease", "job", "one"); err != nil {
		t.Fatal(err)
	}
	if acquire(a, "one", time.Minute) || !renew(b, "two") {
		t.Fatal("a stale release took the lease from its new owner")
	}
	if err := b.KVRelease(ctx, "lease", "job", "two"); err != nil {
		t.Fatal(err)
	}

	// An expired lease the owner still holds can be renewed by it.
	if !acquire(a, "one", 10*time.Millisecond) {
		t.Fatal("acquire")
	}
	time.Sleep(30 * time.Millisecond)
	if !renew(a, "one") {
		t.Fatal("the owner could not renew an expired lease nobody had taken")
	}
	if err := a.KVRelease(ctx, "lease", "job", "one"); err != nil {
		t.Fatal(err)
	}

	// A free lease raced for by many holders goes to exactly one.
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			s := a
			if i%2 == 1 {
				s = b
			}
			ok, err := s.KVAcquire(ctx, "lease", "race", string(rune('a'+i)), time.Minute)
			if err != nil {
				t.Error(err)
			}
			if ok {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d holders won one lease", won.Load())
	}
}
