package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCountShareCacheIsFullScan characterises the cost behind the status
// endpoint's totals: CountShareCache is three COUNT(*) subqueries, and each
// one walks every row the user has cached. The query plans prove the count is
// an index range scan over the user's rows rather than a maintained counter,
// so a 2-second status poll pays O(cache size) every tick.
//
// This is a control test for cache v2 PR-1. When the counts move to maintained
// aggregates (PR-3), this test must be replaced by one asserting the aggregate
// is read instead.
func TestCountShareCacheIsFullScan(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	const (
		uidA = 1000
		uidB = 1001
		dirs = 20
		rows = 1000
	)
	for _, uid := range []int{uidA, uidB} {
		for d := 0; d < dirs; d++ {
			folderID := fmt.Sprintf("d-%02d", d)
			entries := make([]ShareCacheEntry, 0, rows)
			for i := 0; i < rows; i++ {
				entries = append(entries, ShareCacheEntry{
					ID:       fmt.Sprintf("f-%02d-%04d", d, i),
					ParentID: folderID,
					Name:     fmt.Sprintf("name-%04d.bin", i),
					Kind:     "drive#file",
					Size:     1,
				})
			}
			if _, err := s.ReplaceShareCacheDir(ctx, uid, "S1", folderID, time.Now(), true, entries); err != nil {
				t.Fatalf("seed uid %d dir %s: %v", uid, folderID, err)
			}
		}
	}

	shares, gotDirs, gotEntries, err := s.CountShareCache(ctx, uidA)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if shares != 0 || gotDirs != dirs || gotEntries != dirs*rows {
		t.Fatalf("count = shares %d dirs %d entries %d, want 0/%d/%d",
			shares, gotDirs, gotEntries, dirs, dirs*rows)
	}

	// The three COUNT statements CountShareCache runs, in order.
	counts := []struct {
		table string
		sql   string
	}{
		{
			table: "share_cache_state",
			sql:   `SELECT COUNT(*) FROM share_cache_state WHERE uid = ? AND indexed_at <> ''`,
		},
		{
			table: "share_cache_dirs",
			sql:   `SELECT COUNT(*) FROM share_cache_dirs WHERE uid = ?`,
		},
		{
			table: "share_cache_entries",
			sql:   `SELECT COUNT(*) FROM share_cache_entries WHERE uid = ?`,
		},
	}
	for _, c := range counts {
		// The strings below are copies of CountShareCache's subqueries, so
		// guard against drift: if the production SQL moves, this control test
		// must move with it instead of asserting a plan for dead SQL.
		src, err := os.ReadFile("share_cache.go")
		if err != nil {
			t.Fatalf("read share_cache.go: %v", err)
		}
		compact := func(s string) string { return strings.Join(strings.Fields(s), " ") }
		if !strings.Contains(compact(string(src)), compact(c.sql)) {
			t.Fatalf("CountShareCache no longer contains %q; update this control test", c.sql)
		}
		rows, err := s.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+c.sql, uidA)
		if err != nil {
			t.Fatalf("%s query plan: %v", c.table, err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				rows.Close()
				t.Fatalf("%s plan scan: %v", c.table, err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("%s plan close: %v", c.table, err)
		}
		joined := strings.Join(plan, "\n")
		if !strings.Contains(joined, c.table) {
			t.Fatalf("%s plan does not name the table:\n%s", c.table, joined)
		}
		// The count must walk the user's rows through an index range scan. A
		// covering index is the common case; share_cache_state additionally reads
		// indexed_at, so its plan is a plain index scan. Either way this is O(rows),
		// which is the cost the status poll pays.
		if !strings.Contains(joined, "USING COVERING INDEX") && !strings.Contains(joined, "USING INDEX") {
			t.Fatalf("%s count is not an index range scan:\n%s", c.table, joined)
		}
		if strings.Contains(joined, "USING INTEGER PRIMARY KEY") {
			t.Fatalf("%s count is a point lookup, not a scan:\n%s", c.table, joined)
		}
	}
}

// newBenchStore is newStore for benchmarks (newStore takes *testing.T).
func newBenchStore(b *testing.B) *Store {
	b.Helper()
	dir := b.TempDir()
	s, err := Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		b.Fatalf("open: %v", err)
	}
	b.Cleanup(func() { _ = s.Close() })
	return s
}

// BenchmarkCountShareCache records what one status poll's three-table COUNT
// costs at 20k cached rows. The 500k version lives in `make cache-bench`.
func BenchmarkCountShareCache(b *testing.B) {
	s := newBenchStore(b)
	ctx := context.Background()
	const (
		uid  = 1000
		dirs = 20
		rows = 1000
	)
	for d := 0; d < dirs; d++ {
		folderID := fmt.Sprintf("d-%02d", d)
		entries := make([]ShareCacheEntry, 0, rows)
		for i := 0; i < rows; i++ {
			entries = append(entries, ShareCacheEntry{
				ID:       fmt.Sprintf("f-%02d-%04d", d, i),
				ParentID: folderID,
				Name:     fmt.Sprintf("name-%04d.bin", i),
				Kind:     "drive#file",
			})
		}
		if _, err := s.ReplaceShareCacheDir(ctx, uid, "S1", folderID, time.Now(), true, entries); err != nil {
			b.Fatalf("seed: %v", err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, err := s.CountShareCache(ctx, uid); err != nil {
			b.Fatal(err)
		}
	}
}
