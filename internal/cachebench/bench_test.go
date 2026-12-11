package cachebench

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"os"
	"testing"
	"time"
)

// sharedBenchFixture builds the 500k fixture once per `go test -bench` run.
// Building it per benchmark would spend minutes seeding the same data.
var sharedBenchFixture *Fixture

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedBenchFixture != nil {
		_ = sharedBenchFixture.Close()
		if err := os.RemoveAll(sharedBenchFixture.Dir); err != nil {
			_, _ = os.Stderr.WriteString("cachebench: remove fixture: " + err.Error() + "\n")
		}
	}
	os.Exit(code)
}

func benchFixture(b *testing.B) *Fixture {
	b.Helper()
	if sharedBenchFixture != nil {
		return sharedBenchFixture
	}
	dir, err := os.MkdirTemp("", "cachebench-bench-")
	if err != nil {
		b.Fatalf("temp dir: %v", err)
	}
	f, err := NewFixture(dir, DefaultEntries, DefaultSeed)
	if err != nil {
		_ = os.RemoveAll(dir)
		b.Fatalf("fixture: %v", err)
	}
	sharedBenchFixture = f
	return f
}

func BenchmarkCacheDirBrowseRegular(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := f.Store.GetShareCacheDir(ctx, f.Dataset.UID, f.Dataset.ShareID, f.Dataset.RegularDirID); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCacheDirBrowse50k(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := f.Store.GetShareCacheDir(ctx, f.Dataset.UID, f.Dataset.ShareID, f.Dataset.BigDirID); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchLikeCount(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var n int64
		if err := f.Raw.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM share_cache_entries e
JOIN cache_favorites cf ON cf.uid = e.uid AND cf.share_id = e.share_id AND cf.favorited = 1 AND cf.active = 1
WHERE e.uid = ? AND e.name_lower LIKE ? ESCAPE '\'`, f.Dataset.UID, "%流浪%").Scan(&n); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchLikeEndToEnd(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, _, err := f.Store.SearchShareCache(ctx, f.Dataset.UID, "", "", "流浪", 200); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSearchFTSEndToEnd is the >=3-character path the PR-6 acceptance
// threshold covers (p95 <=100ms after NAS calibration, dev measured single
// digit milliseconds).
func BenchmarkSearchFTSEndToEnd(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, _, err := f.Store.SearchShareCache(ctx, f.Dataset.UID, "", "", "复仇者", 200); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCountAllEntries(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var n int64
		if err := f.Raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_cache_entries`).Scan(&n); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCountShareCache(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, err := f.Store.CountShareCache(ctx, f.Dataset.UID); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReplaceShareCacheDir1000(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := f.Store.ReplaceShareCacheDir(ctx, f.Dataset.UID, f.Dataset.ShareID, "bench-write", time.Now(), true, f.WriteEntries); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkKeysetPage200(b *testing.B) {
	f := benchFixture(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := f.Raw.QueryContext(ctx, `
SELECT file_id, parent_id, name, kind, size
FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ?
  AND (name_lower, file_id) > (?, ?)
ORDER BY name_lower, file_id
LIMIT 200`, f.Dataset.UID, f.Dataset.ShareID, f.Dataset.BigDirID, f.KeysetName, f.KeysetID)
		if err != nil {
			b.Fatal(err)
		}
		if err := drain(rows, 5); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDatasetComposition(t *testing.T) {
	ds := Generate(DefaultEntries, DefaultSeed)
	if err := ds.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	st := ds.Stats()
	if st.Entries != DefaultEntries {
		t.Fatalf("entries = %d, want %d", st.Entries, DefaultEntries)
	}
	if st.Dirs != 1+1+chainDepth+regularDirs {
		t.Fatalf("dirs = %d, want %d", st.Dirs, 1+1+chainDepth+regularDirs)
	}
	if st.BigDirEntries != 50_000 {
		t.Fatalf("big dir entries = %d, want 50000", st.BigDirEntries)
	}
	if st.BigDirPages != 500 {
		t.Fatalf("big dir pages = %d, want 500", st.BigDirPages)
	}
	if st.MaxDepth != chainDepth {
		t.Fatalf("max depth = %d, want %d", st.MaxDepth, chainDepth)
	}
	for _, bucket := range []string{"1", "2", "3+"} {
		if st.CJKWordLengths[bucket] == 0 {
			t.Fatalf("no CJK words of length %s: %v", bucket, st.CJKWordLengths)
		}
	}
	if st.DuplicateNames == 0 {
		t.Fatal("dataset has no duplicate file names")
	}
	if st.Pagination.ExpiredToken == "" || st.Pagination.MalformedToken == "" || st.Pagination.RepeatedToken == "" {
		t.Fatalf("pagination plan = %+v", st.Pagination)
	}
	if !ds.IsExpiredToken(st.Pagination.ExpiredToken) {
		t.Fatal("the expired token is not recognised")
	}
}

func TestDatasetDeterministic(t *testing.T) {
	a := Generate(20_000, DefaultSeed)
	b := Generate(20_000, DefaultSeed)
	if digest(a) != digest(b) {
		t.Fatal("two generations with the same seed differ")
	}
	c := Generate(20_000, DefaultSeed+1)
	if digest(a) == digest(c) {
		t.Fatal("a different seed produced the same dataset")
	}
}

func TestDatasetValidateRejectsBrokenFixture(t *testing.T) {
	ds := Generate(5_000, DefaultSeed)
	ds.Dirs[0].Entries = ds.Dirs[0].Entries[1:]
	if err := ds.Validate(); err == nil {
		t.Fatal("Validate accepted a dataset with an entry removed")
	}
}

func TestPercentileP50P95(t *testing.T) {
	values := make([]float64, 100)
	for i := range values {
		values[i] = float64(i + 1)
	}
	if got := percentile(values, 0.50); got != 50 {
		t.Fatalf("p50 = %v, want 50", got)
	}
	if got := percentile(values, 0.95); got != 95 {
		t.Fatalf("p95 = %v, want 95", got)
	}
	if got := percentile([]float64{7}, 0.95); got != 7 {
		t.Fatalf("single sample = %v, want 7", got)
	}
}

// TestRunProducesReport exercises the whole tool path on a small dataset so
// `go test ./...` catches a broken report even though `make cache-bench` uses
// the 500k fixture.
func TestRunProducesReport(t *testing.T) {
	report, err := Run(t.TempDir(), 5_000, DefaultSeed)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Schema != 1 {
		t.Fatalf("schema = %d", report.Schema)
	}
	if report.Dataset.Entries != 5_000 {
		t.Fatalf("dataset entries = %d", report.Dataset.Entries)
	}
	if report.DBAfterSeed.DBBytes == 0 {
		t.Fatal("seeded database is empty")
	}
	want := map[string]bool{
		"dataset_generate":         true,
		"first_full_index":         true,
		"dir_browse_regular":       true,
		"dir_browse_50k":           true,
		"search_like_count":        true,
		"search_like_fetch_200":    true,
		"search_like_end_to_end":   true,
		"search_fts_end_to_end":    true,
		"count_all_entries":        true,
		"count_dir_entries":        true,
		"count_share_cache_status": true,
		"replace_dir_upsert_1000":  true,
		"keyset_page_200":          true,
	}
	for _, m := range report.Metrics {
		delete(want, m.Name)
		if m.Iterations <= 0 {
			t.Fatalf("%s has %d iterations", m.Name, m.Iterations)
		}
		if m.P50Ms <= 0 || m.P95Ms < m.P50Ms {
			t.Fatalf("%s p50/p95 = %v/%v", m.Name, m.P50Ms, m.P95Ms)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing metrics: %v", want)
	}
	if len(report.Defects) != 2 {
		t.Fatalf("defects = %d, want 2", len(report.Defects))
	}
	if _, err := json.Marshal(report); err != nil {
		t.Fatalf("marshal report: %v", err)
	}
}

func digest(ds *Dataset) uint64 {
	h := fnv.New64a()
	for _, dir := range ds.Dirs {
		_, _ = h.Write([]byte(dir.FolderID))
		_, _ = h.Write([]byte{0})
		for _, e := range dir.Entries {
			_, _ = h.Write([]byte(e.ID))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(e.Name))
			_, _ = h.Write([]byte{0})
		}
	}
	return h.Sum64()
}
