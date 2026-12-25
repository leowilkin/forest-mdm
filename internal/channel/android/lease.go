package android

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"forestmdm/internal/op"
)

// Everything that changes what Forest or Google believes about Android
// devices runs under one lease in the database: the device sync, issuing
// commands and writing policies (Notify), settling held devices, creating
// enrollment tokens, and connecting or disconnecting an enterprise. Each of
// them reads the state it decides on after it has the lease, so two replicas
// can never act on the same device, link or signup from stale views.
//
// A lease is only as good as its holder's clock and health, so it is not
// trusted blindly: it is renewed while the work runs, and every step that
// removes something at Google first confirms, with a write to the database,
// that the lease is still this process's. If it is not, the step is not taken.

const leaseKey = "lease"

var (
	errBusy      = errors.New("android: another operation holds the lease")
	errLeaseLost = errors.New("android: the lease was lost while working; nothing further was changed")
)

// How long the different callers wait for the lease.
const (
	waitInteractive = 30 * time.Second // an administrator's request
	waitNotify      = 10 * time.Second // a command or policy change; the next sync catches up if this gives up
)

func (c *Channel) leaseTTL() time.Duration {
	if c.opt.LeaseTTL > 0 {
		return c.opt.LeaseTTL
	}
	return 2 * time.Minute
}

type lease struct {
	c    *Channel
	lost atomic.Bool
}

// holding confirms that this process still owns the lease, by renewing it.
// Any doubt (the lease went to someone else, the database did not answer, the
// caller was canceled) is an error, and callers treat an error as "do not
// remove anything".
func (l *lease) holding(ctx context.Context) error {
	if l.lost.Load() {
		return errLeaseLost
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ok, err := l.c.a.Store.KVRenew(ctx, bucketState, leaseKey, l.c.holder, l.c.leaseTTL())
	if err != nil {
		return fmt.Errorf("android: could not confirm the lease: %w", err)
	}
	if !ok {
		l.lost.Store(true)
		return errLeaseLost
	}
	return nil
}

// exclusive runs fn while holding the lease, waiting up to wait for it.
// It returns errBusy if the lease could not be had in that time.
func (c *Channel) exclusive(ctx context.Context, wait time.Duration, fn func(ctx context.Context, l *lease) error) error {
	deadline := time.Now().Add(wait)
	pause := func(d time.Duration) error {
		if !time.Now().Before(deadline) {
			return errBusy
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
	// One at a time inside this process first, which keeps the database quiet.
	for !c.busy.TryLock() {
		if err := pause(20 * time.Millisecond); err != nil {
			return err
		}
	}
	defer c.busy.Unlock()
	ttl := c.leaseTTL()
	for {
		ok, err := c.a.Store.KVAcquire(ctx, bucketState, leaseKey, c.holder, ttl)
		if err != nil {
			return err
		}
		if ok {
			break
		}
		if err := pause(100 * time.Millisecond); err != nil {
			return err
		}
	}

	l := &lease{c: c}
	wctx, cancel := context.WithCancel(ctx)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(ttl / 4)
		defer t.Stop()
		last := time.Now()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
			}
			rctx, rc := context.WithTimeout(context.WithoutCancel(ctx), ttl/4)
			ok, err := c.a.Store.KVRenew(rctx, bucketState, leaseKey, c.holder, ttl)
			rc()
			switch {
			case err == nil && ok:
				last = time.Now()
			case err == nil, time.Since(last) > ttl/2:
				// Taken over, or not renewable for so long that it may be.
				l.lost.Store(true)
				cancel()
				return
			}
		}
	}()
	err := fn(wctx, l)
	close(stop)
	<-done
	cancel()
	// Given back even if the caller went away, so the next one need not wait
	// for it to run out. Release only removes a lease this process still owns.
	rctx, rc := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer rc()
	if rerr := c.a.Store.KVRelease(rctx, bucketState, leaseKey, c.holder); rerr != nil {
		c.a.Log.Warn("android: release lease", "err", rerr)
	}
	if err == nil && l.lost.Load() {
		err = errLeaseLost
	}
	return err
}

// busyError turns the lease errors into something an administrator can act on.
func busyError(err error) error {
	switch {
	case errors.Is(err, errBusy):
		return op.Conflict("Forest is busy with another Android operation (usually reading the device list). Try again in a moment")
	case errors.Is(err, errLeaseLost):
		return op.Conflict("Forest lost its turn while working on this, so it stopped before changing anything further. Check the result and try again")
	}
	return err
}
