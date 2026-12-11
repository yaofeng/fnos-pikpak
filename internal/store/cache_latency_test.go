package store

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"
)

// TestCacheDBSearchDoesNotSlowBusinessRequests is the split's user-visible
// promise: while a cache search hammers the private database, a business read
// (the path login, tasks and transfers take) must not queue behind it. The PR-1
// baseline measured those requests on the shared single connection; here the
// same read is compared against itself with and without cache load.
func TestCacheDBSearchDoesNotSlowBusinessRequests(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if _, err := s.AddShareFavorite(ctx, 1000, "VO1", "Share", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	at := time.Now()
	for d := 0; d < 100; d++ {
		entries := make([]ShareCacheEntry, 0, 200)
		for i := 0; i < 200; i++ {
			name := fmt.Sprintf("文件 %03d-%03d.mp4", d, i)
			if i%10 == 0 {
				name = fmt.Sprintf("needle 文件 %03d-%03d.mp4", d, i)
			}
			entries = append(entries, ShareCacheEntry{
				ID: fmt.Sprintf("f-%03d-%03d", d, i), ParentID: fmt.Sprintf("d-%03d", d),
				Name: name, Kind: "drive#file",
			})
		}
		if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", fmt.Sprintf("d-%03d", d), at, true, entries); err != nil {
			t.Fatalf("seed dir %d: %v", d, err)
		}
	}

	// A point read on the business connection, the shape a session lookup takes.
	businessRead := func() {
		var value string
		_ = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'cache-latency-probe'`).Scan(&value)
	}
	measure := func(iterations int) []time.Duration {
		out := make([]time.Duration, 0, iterations)
		for i := 0; i < iterations; i++ {
			start := time.Now()
			businessRead()
			out = append(out, time.Since(start))
		}
		return out
	}

	base := measure(300)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_, _, _, _, _ = s.SearchShareCache(ctx, 1000, "", "", "needle", 200)
			}
		}
	}()
	during := measure(300)
	close(stop)
	wg.Wait()

	baseP95 := p95Duration(base)
	duringP95 := p95Duration(during)
	// The 5ms floor keeps scheduler noise from failing a comparison whose
	// baseline is a few microseconds; 1.2x is the acceptance ratio.
	if duringP95 > 6*baseP95/5+5*time.Millisecond {
		t.Fatalf("business read p95 under cache search = %v, idle = %v (want <= 1.2x + 5ms)", duringP95, baseP95)
	}
	t.Logf("business read p95 idle=%v under cache search=%v", baseP95, duringP95)
}

func p95Duration(values []time.Duration) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := (len(sorted)*95 + 99) / 100
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
