package httpapi

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCachedUserStatusCachesWithinTTL(t *testing.T) {
	calls := 0
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	checker := NewCachedUserStatus(func(context.Context, int) (bool, error) {
		calls++
		return true, nil
	}, 5*time.Minute, func() time.Time { return now })

	if ok, err := checker.Active(context.Background(), 1000); err != nil || !ok {
		t.Fatalf("active=%v err=%v", ok, err)
	}
	now = now.Add(4*time.Minute + 59*time.Second)
	if ok, _ := checker.Active(context.Background(), 1000); !ok || calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	now = now.Add(time.Second)
	if _, _ = checker.Active(context.Background(), 1000); calls != 2 {
		t.Fatalf("calls after ttl=%d", calls)
	}
}

func TestCachedUserStatusFailClosedAndRecovers(t *testing.T) {
	calls := 0
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	fail := true
	checker := NewCachedUserStatus(func(context.Context, int) (bool, error) {
		calls++
		if fail {
			return false, errors.New("fnos down")
		}
		return true, nil
	}, 5*time.Minute, func() time.Time { return now })

	if ok, err := checker.Active(context.Background(), 1000); ok || err == nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	now = now.Add(time.Minute)
	if ok, _ := checker.Active(context.Background(), 1000); ok || calls != 1 {
		t.Fatalf("error should be cached: ok=%v calls=%d", ok, calls)
	}
	fail = false
	now = now.Add(5 * time.Minute)
	if ok, err := checker.Active(context.Background(), 1000); !ok || err != nil || calls != 2 {
		t.Fatalf("ok=%v err=%v calls=%d", ok, err, calls)
	}
}

func TestFnOSUserStatusNilClientIsActive(t *testing.T) {
	ok, err := FnOSUserStatus(nil)(context.Background(), 1000)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}
func TestCachedUserStatusDoesNotCacheCanceledRequestAndRetriesImmediately(t *testing.T) {
	calls := 0
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	checker := NewCachedUserStatus(func(ctx context.Context, uid int) (bool, error) {
		calls++
		if calls == 1 {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(time.Second):
				return true, nil
			}
		}
		return true, nil
	}, 5*time.Minute, func() time.Time { return now })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, err := checker.Active(ctx, 1000); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled active=%v err=%v", ok, err)
	}
	// The canceled probe must not be cached: the next request retries at once.
	if ok, err := checker.Active(context.Background(), 1000); err != nil || !ok || calls != 2 {
		t.Fatalf("retry active=%v err=%v calls=%d", ok, err, calls)
	}
	// The successful result is cached within the TTL.
	if ok, err := checker.Active(context.Background(), 1000); err != nil || !ok || calls != 2 {
		t.Fatalf("cached active=%v err=%v calls=%d", ok, err, calls)
	}
}

func TestCachedUserStatusDoesNotCacheDeadlineExceeded(t *testing.T) {
	calls := 0
	checker := NewCachedUserStatus(func(ctx context.Context, uid int) (bool, error) {
		calls++
		if calls == 1 {
			<-ctx.Done()
			return false, ctx.Err()
		}
		return true, nil
	}, 5*time.Minute, time.Now)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if ok, err := checker.Active(ctx, 1000); ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout active=%v err=%v", ok, err)
	}
	if ok, err := checker.Active(context.Background(), 1000); err != nil || !ok || calls != 2 {
		t.Fatalf("retry active=%v err=%v calls=%d", ok, err, calls)
	}
}
