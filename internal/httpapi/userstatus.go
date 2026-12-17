package httpapi

import (
	"context"
	"errors"
	"sync"
	"time"

	"fnos-pikpak/internal/fnos"
)

// UserStatusChecker answers whether a fnOS user is still active. The CS
// middleware calls it on every desktop request and fails closed on error.
type UserStatusChecker interface {
	Active(ctx context.Context, uid int) (bool, error)
}

type statusEntry struct {
	active bool
	err    error
	at     time.Time
}

type cachedUserStatus struct {
	mu      sync.Mutex
	entries map[int]statusEntry
	ttl     time.Duration
	now     func() time.Time
	fetch   func(context.Context, int) (bool, error)
}

// NewCachedUserStatus caches successes and gateway failures for ttl, so a
// fnOS outage rejects requests without hammering the gateway. Probes that end
// because the caller canceled or timed out are not cached, so the next request
// retries immediately instead of inheriting the canceled request's error. An
// error is returned alongside ok=false; callers must deny access in either
// case.
func NewCachedUserStatus(fetch func(context.Context, int) (bool, error), ttl time.Duration, now func() time.Time) UserStatusChecker {
	if now == nil {
		now = time.Now
	}
	return &cachedUserStatus{
		entries: make(map[int]statusEntry),
		ttl:     ttl,
		now:     now,
		fetch:   fetch,
	}
}

func (c *cachedUserStatus) Active(ctx context.Context, uid int) (bool, error) {
	c.mu.Lock()
	entry, ok := c.entries[uid]
	if ok && c.now().Sub(entry.at) < c.ttl {
		c.mu.Unlock()
		return entry.active, entry.err
	}
	c.mu.Unlock()

	active, err := c.fetch(ctx, uid)

	// A request canceled or timed out while the probe was in flight must not
	// poison the cache: return the error without caching it and let the next
	// request retry the gateway immediately.
	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil) {
		return false, err
	}

	c.mu.Lock()
	c.entries[uid] = statusEntry{active: active, err: err, at: c.now()}
	c.mu.Unlock()
	return active, err
}

// FnOSUserStatus adapts a fnOS client to UserStatusChecker. A nil client means
// development mode with no gateway, where every user is considered active.
func FnOSUserStatus(c *fnos.Client) func(context.Context, int) (bool, error) {
	if c == nil {
		return func(context.Context, int) (bool, error) { return true, nil }
	}
	return func(ctx context.Context, uid int) (bool, error) {
		st, err := c.GetUserState(ctx, uid)
		if err != nil {
			return false, err
		}
		return st.Exists && !st.Disabled, nil
	}
}
