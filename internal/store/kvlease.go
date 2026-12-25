package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// KVAcquire takes or renews a lease stored under bucket/key, so that a
// background job runs on one replica at a time. It returns true when holder
// owns the lease until now+ttl. A lease nobody renewed is free once it expires.
// It is a compare-and-swap on the kv row, so it is safe on both databases.
func (s *Store) KVAcquire(ctx context.Context, bucket, key, holder string, ttl time.Duration) (bool, error) {
	now := nowMillis()
	next := []byte(holder + "|" + strconv.FormatInt(now+ttl.Milliseconds(), 10))
	cur, err := s.KVGet(ctx, bucket, key)
	if errors.Is(err, ErrNotFound) {
		n, err := s.Exec(ctx, `INSERT INTO kv (bucket, key, value) VALUES (?, ?, ?) ON CONFLICT (bucket, key) DO NOTHING`, bucket, key, next)
		return n == 1, err
	}
	if err != nil {
		return false, err
	}
	owner, exp, _ := strings.Cut(string(cur), "|")
	until, _ := strconv.ParseInt(exp, 10, 64)
	if owner != holder && until > now {
		return false, nil
	}
	n, err := s.Exec(ctx, `UPDATE kv SET value = ? WHERE bucket = ? AND key = ? AND value = ?`, next, bucket, key, cur)
	return n == 1, err
}

// KVRelease gives a lease back early so another replica can take it at once.
// It does nothing if holder no longer owns it.
func (s *Store) KVRelease(ctx context.Context, bucket, key, holder string) error {
	cur, err := s.KVGet(ctx, bucket, key)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if owner, _, _ := strings.Cut(string(cur), "|"); owner != holder {
		return nil
	}
	_, err = s.Exec(ctx, `DELETE FROM kv WHERE bucket = ? AND key = ? AND value = ?`, bucket, key, cur)
	return err
}

// KVRenew extends a lease only if holder still owns it. Unlike KVAcquire it
// never takes a lease over: false means the lease expired and went to someone
// else (or was released), so the caller must stop acting as its owner.
func (s *Store) KVRenew(ctx context.Context, bucket, key, holder string, ttl time.Duration) (bool, error) {
	cur, err := s.KVGet(ctx, bucket, key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if owner, _, _ := strings.Cut(string(cur), "|"); owner != holder {
		return false, nil
	}
	next := []byte(holder + "|" + strconv.FormatInt(nowMillis()+ttl.Milliseconds(), 10))
	n, err := s.Exec(ctx, `UPDATE kv SET value = ? WHERE bucket = ? AND key = ? AND value = ?`, next, bucket, key, cur)
	return n == 1, err
}
