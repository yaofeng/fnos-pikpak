package store

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func seedRetentionShare(t *testing.T, s *Store, uid int, shareID string, fetchedAt time.Time, entries []ShareCacheEntry) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.ReplaceShareCacheDir(ctx, uid, shareID, "", fetchedAt, true, entries); err != nil {
		t.Fatalf("seed %s: %v", shareID, err)
	}
	if err := s.PutShareCacheState(ctx, uid, ShareCacheState{
		ShareID:     shareID,
		Title:       shareID,
		IndexedAt:   fetchedAt.UTC().Format(time.RFC3339Nano),
		AttemptedAt: fetchedAt.UTC().Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("seed state %s: %v", shareID, err)
	}
}

// A cold, never-favourited share is archived and deleted, while a favourited
// share of the same age is left alone; the archive imports back to the same
// directory and the same fetched_at semantics.
func TestRunRetentionArchivesColdUnfavoritedAndReimports(t *testing.T) {
	s, dir := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	old := now.Add(-120 * 24 * time.Hour)

	if _, err := s.AddShareFavorite(ctx, 1000, "KEEP", "Keep", ""); err != nil {
		t.Fatalf("add favourite: %v", err)
	}
	seedRetentionShare(t, s, 1000, "KEEP", old, []ShareCacheEntry{
		{ID: "k1", Name: "keep.txt", Kind: "drive#file", Size: 12},
	})
	seedRetentionShare(t, s, 1000, "COLD", old, []ShareCacheEntry{{
		ID: "c1", Name: "cold-needle.mp4", Kind: "drive#file", Size: 34,
		Category: "video", MimeType: "video/mp4", ModifiedTime: "2026-01-01T00:00:00Z",
		Phase: "PHASE_TYPE_COMPLETE", Restored: true, Favorited: true,
	}})
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "COLD", "d1", old, true, []ShareCacheEntry{
		{ID: "c2", ParentID: "d1", Name: "nested-needle.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("seed nested: %v", err)
	}

	beforeHits, _, _, _, err := s.SearchShareCache(ctx, 1000, "COLD", "", "needle", 10)
	if err != nil || len(beforeHits) != 2 {
		t.Fatalf("search before cleanup = %d hits err=%v", len(beforeHits), err)
	}

	res, err := s.RunRetention(ctx, 1000, RetentionOptions{
		Now: now, Archive: true, ArchiveDir: filepath.Join(dir, "archives"),
	})
	if err != nil {
		t.Fatalf("RunRetention: %v", err)
	}
	if res.DeletedShares != 1 || res.DeletedDirs != 2 || res.DeletedEntries != 2 {
		t.Fatalf("deleted = %d shares / %d dirs / %d entries, want 1/2/2", res.DeletedShares, res.DeletedDirs, res.DeletedEntries)
	}
	if res.FreedBytes <= 0 {
		t.Fatalf("FreedBytes = %d, want > 0", res.FreedBytes)
	}
	if len(res.Archived) != 1 {
		t.Fatalf("archived = %v, want one file", res.Archived)
	}
	if filepath.Ext(res.Archived[0]) != ".gz" {
		t.Fatalf("archive path = %q, want .json.gz", res.Archived[0])
	}
	if _, err := os.Stat(res.Archived[0]); err != nil {
		t.Fatalf("archive file: %v", err)
	}

	if _, _, err := s.GetShareCacheDir(ctx, 1000, "COLD", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cold share survived cleanup: err=%v", err)
	}
	if _, rows, err := s.GetShareCacheDir(ctx, 1000, "KEEP", ""); err != nil || len(rows) != 1 || rows[0].ID != "k1" {
		t.Fatalf("favourited share was removed: rows=%+v err=%v", rows, err)
	}
	hits, _, _, _, err := s.SearchShareCache(ctx, 1000, "COLD", "", "needle", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("search returned cleaned rows: %d hits err=%v", len(hits), err)
	}

	// The archive is a v1 JSON document, gzipped, and imports back.
	f, err := os.Open(res.Archived[0])
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer f.Close()
	if magic := make([]byte, 2); true {
		if _, err := f.Read(magic); err != nil || magic[0] != 0x1f || magic[1] != 0x8b {
			t.Fatalf("archive is not gzip: %x err=%v", magic, err)
		}
		if _, err := f.Seek(0, 0); err != nil {
			t.Fatalf("rewind archive: %v", err)
		}
	}
	imp, err := s.ImportShareCacheJSON(ctx, 1000, f)
	if err != nil {
		t.Fatalf("import archive: %v", err)
	}
	if imp.Shares != 1 || imp.Dirs != 2 || imp.Entries != 2 || imp.Skipped != 0 {
		t.Fatalf("import counters = %+v", imp)
	}
	coldDir, coldRows, err := s.GetShareCacheDir(ctx, 1000, "COLD", "")
	if err != nil || !coldDir.Complete || len(coldRows) != 1 || coldRows[0].ID != "c1" {
		t.Fatalf("restored root = %+v rows=%+v err=%v", coldDir, coldRows, err)
	}
	if !coldDir.FetchedAt.Equal(old) {
		t.Fatalf("restored fetched_at = %v, want %v", coldDir.FetchedAt, old)
	}
	if row := coldRows[0]; !row.Restored || !row.Favorited || row.Category != "video" ||
		row.MimeType != "video/mp4" || row.ModifiedTime != "2026-01-01T00:00:00Z" ||
		row.Phase != "PHASE_TYPE_COMPLETE" {
		t.Fatalf("restored row fields = %+v", row)
	}
	nestedDir, nested, err := s.GetShareCacheDir(ctx, 1000, "COLD", "d1")
	if err != nil || len(nested) != 1 || nested[0].ID != "c2" || !nestedDir.FetchedAt.Equal(old) {
		t.Fatalf("restored nested = %+v %+v err=%v", nestedDir, nested, err)
	}
	hits, _, _, _, err = s.SearchShareCache(ctx, 1000, "COLD", "", "needle", 10)
	if err != nil || len(hits) != 2 {
		t.Fatalf("search after import = %d hits err=%v", len(hits), err)
	}

	usage, ok := s.CacheMaintenanceStatus(ctx)
	if !ok || usage.LastRetentionAt == "" || usage.Bytes <= 0 {
		t.Fatalf("maintenance status = %+v ok=%v", usage, ok)
	}
	if usage.LastResult == nil || usage.LastResult.DeletedShares != 1 {
		t.Fatalf("last retention result = %+v", usage.LastResult)
	}
}

// Capacity pressure evicts the least-recently-used unfavourited share first;
// a favourited share is never evicted, even when it is the oldest.
func TestRunRetentionEvictsColdDataLRUAndKeepsFavorites(t *testing.T) {
	s, dir := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	if _, err := s.AddShareFavorite(ctx, 1000, "FAV", "Fav", ""); err != nil {
		t.Fatalf("add favourite: %v", err)
	}
	for _, spec := range []struct {
		id  string
		age time.Duration
	}{
		{"OLDEST", 40 * 24 * time.Hour},
		{"MIDDLE", 20 * 24 * time.Hour},
		{"NEWEST", 10 * 24 * time.Hour},
		{"FAV", 50 * 24 * time.Hour},
	} {
		entries := make([]ShareCacheEntry, 20)
		for i := range entries {
			entries[i] = ShareCacheEntry{
				ID:   fmt.Sprintf("%s-%03d", spec.id, i),
				Name: fmt.Sprintf("%s-%03d-%s.mp4", spec.id, i, strings.Repeat("x", 60)),
				Kind: "drive#file", Size: 1024,
			}
		}
		seedRetentionShare(t, s, 1000, spec.id, now.Add(-spec.age), entries)
	}

	before := s.CacheDiskBytes()
	res, err := s.RunRetention(ctx, 1000, RetentionOptions{
		Now: now, Archive: true, ArchiveDir: filepath.Join(dir, "archives"),
		MaxBytes: before - 1,
	})
	if err != nil {
		t.Fatalf("RunRetention: %v", err)
	}
	if len(res.EvictedShares) == 0 || res.EvictedShares[0] != "OLDEST" {
		t.Fatalf("eviction order = %v, want OLDEST first", res.EvictedShares)
	}
	if res.DeletedShares != len(res.EvictedShares) {
		t.Fatalf("deleted shares = %d, evicted = %v", res.DeletedShares, res.EvictedShares)
	}
	if len(res.Archived) != len(res.EvictedShares) {
		t.Fatalf("archived = %d files for %d evictions", len(res.Archived), len(res.EvictedShares))
	}
	if _, _, err := s.GetShareCacheDir(ctx, 1000, "OLDEST", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("OLDEST survived capacity eviction: %v", err)
	}
	for _, keep := range []string{"NEWEST", "FAV"} {
		if _, rows, err := s.GetShareCacheDir(ctx, 1000, keep, ""); err != nil || len(rows) == 0 {
			t.Fatalf("%s was evicted: rows=%d err=%v", keep, len(rows), err)
		}
	}
	if res.CacheBytesBefore <= 0 || res.CacheBytesAfter <= 0 {
		t.Fatalf("cache byte accounting = %d -> %d", res.CacheBytesBefore, res.CacheBytesAfter)
	}
}

// The archived v1 document round-trips a 10k-entry directory with every field,
// including fetched_at, preserved.
func TestArchiveShareCacheRoundTrip10k(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	fetched := time.Date(2026, 12, 10, 9, 0, 0, 123456789, time.UTC)
	const total = 10000
	entries := make([]ShareCacheEntry, total)
	for i := 0; i < total; i++ {
		entries[i] = ShareCacheEntry{
			ID:   fmt.Sprintf("f%05d", i),
			Name: fmt.Sprintf("item-%05d-%s.mp4", i, strings.Repeat("y", 12)),
			Kind: "drive#file", Size: int64(i), Category: "video",
			MimeType: "video/mp4", ModifiedTime: "2026-01-02T03:04:05Z",
			Phase: "PHASE_TYPE_COMPLETE", Restored: i%2 == 0, Favorited: i%3 == 0,
		}
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "BIG", "", fetched, true, entries); err != nil {
		t.Fatalf("seed big share: %v", err)
	}

	path, err := s.ArchiveShareCache(ctx, 1000, "BIG")
	if err != nil {
		t.Fatalf("ArchiveShareCache: %v", err)
	}
	if !strings.Contains(path, "cache-archives") || !strings.HasSuffix(path, ".json.gz") {
		t.Fatalf("archive path = %q", path)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("archive stat = %+v err=%v", info, err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("archive mode = %o, want 600", info.Mode().Perm())
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer f.Close()
	// Prove the file really is gzip before importing it through the same
	// auto-detecting reader the HTTP endpoint uses.
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	zr.Close()
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatalf("rewind: %v", err)
	}

	if err := s.ClearShareCache(ctx, 1000); err != nil {
		t.Fatalf("clear: %v", err)
	}
	imp, err := s.ImportShareCacheJSON(ctx, 1000, f)
	if err != nil {
		t.Fatalf("import archive: %v", err)
	}
	if imp.Shares != 1 || imp.Dirs != 1 || imp.Entries != total || imp.Skipped != 0 {
		t.Fatalf("import counters = %+v", imp)
	}
	dir, rows, err := s.GetShareCacheDir(ctx, 1000, "BIG", "")
	if err != nil {
		t.Fatalf("restored dir: %v", err)
	}
	if !dir.Complete || !dir.FetchedAt.Equal(fetched) || len(rows) != total {
		t.Fatalf("restored dir = complete %v fetched %v rows %d", dir.Complete, dir.FetchedAt, len(rows))
	}
	byID := make(map[string]ShareCacheEntry, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	for _, id := range []string{"f00000", "f00001", "f09999"} {
		row, ok := byID[id]
		if !ok {
			t.Fatalf("restored rows missing %s", id)
		}
		var i int
		if _, err := fmt.Sscanf(id, "f%05d", &i); err != nil {
			t.Fatalf("bad id %s: %v", id, err)
		}
		if row.Size != int64(i) || row.Category != "video" || row.MimeType != "video/mp4" ||
			row.ModifiedTime != "2026-01-02T03:04:05Z" || row.Phase != "PHASE_TYPE_COMPLETE" ||
			row.Restored != (i%2 == 0) || row.Favorited != (i%3 == 0) {
			t.Fatalf("restored row %s = %+v", id, row)
		}
	}
}

// VACUUM rewrites rowids, so the maintenance pass must rebuild the external
// content FTS index; the same search must still find the surviving rows.
func TestCacheMaintenanceVacuumRebuildsFTSAndShrinksDB(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	if _, err := s.AddShareFavorite(ctx, 1000, "VAC", "Vac", ""); err != nil {
		t.Fatalf("add favourite: %v", err)
	}
	const rows = 2500
	entries := make([]ShareCacheEntry, rows)
	for i := range entries {
		entries[i] = ShareCacheEntry{
			ID:   fmt.Sprintf("v%04d", i),
			Name: fmt.Sprintf("needle-%04d-%s.mp4", i, strings.Repeat("z", 240)),
			Kind: "drive#file", Size: 1,
		}
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VAC", "", now, true, entries); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if st, err := s.ShareCacheFTSStatus(); err != nil || !st.Available {
		t.Skipf("trigram FTS unavailable: %+v err=%v", st, err)
	}
	if hits, total, _, _, err := s.SearchShareCache(ctx, 1000, "VAC", "", "needle", 10); err != nil || total != ShareCacheSearchLikeCap || len(hits) != 10 {
		t.Fatalf("search before vacuum = %d hits total %d err=%v", len(hits), total, err)
	}

	// Leave a full page set behind: replace the directory with one row so the
	// file has reclaimable free pages when VACUUM runs.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VAC", "", now.Add(time.Minute), true, []ShareCacheEntry{
		{ID: "vlast", Name: "needle-final.mp4", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("shrink directory: %v", err)
	}
	sizeBefore := fileBytes(s.cache.path)
	res, err := s.RunCacheMaintenance(ctx, CacheMaintenanceOptions{Vacuum: true})
	if err != nil {
		t.Fatalf("RunCacheMaintenance: %v", err)
	}
	sizeAfter := fileBytes(s.cache.path)
	if !res.Vacuumed || !res.FTSRebuilt {
		t.Fatalf("maintenance result = %+v, want vacuum + FTS rebuild", res)
	}
	if sizeAfter >= sizeBefore {
		t.Fatalf("vacuum did not shrink the cache db: %d -> %d", sizeBefore, sizeAfter)
	}
	hits, total, _, _, err := s.SearchShareCache(ctx, 1000, "VAC", "", "needle", 10)
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID != "vlast" {
		t.Fatalf("search after vacuum = %d hits total %d err=%v", len(hits), total, err)
	}
	usage, ok := s.CacheMaintenanceStatus(ctx)
	if !ok || usage.Bytes != s.CacheDiskBytes() {
		t.Fatalf("cache_bytes meta = %d, want %d (status %+v)", usage.Bytes, s.CacheDiskBytes(), usage)
	}
}

// ImportShareCacheJSON keeps the v1 format contract: a document without a
// shares key is a format error, not an empty import.
func TestImportShareCacheJSONRejectsBadFormat(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	for name, body := range map[string]string{
		"no shares":     `{"format":"fnos-pikpak-share-cache","version":1}`,
		"wrong format":  `{"format":"other","version":1,"shares":[]}`,
		"wrong version": `{"format":"fnos-pikpak-share-cache","version":99,"shares":[]}`,
		"not json":      `not json`,
	} {
		if _, err := s.ImportShareCacheJSON(ctx, 1000, strings.NewReader(body)); !errors.Is(err, ErrShareCacheBadFormat) {
			t.Fatalf("%s: err = %v, want ErrShareCacheBadFormat", name, err)
		}
	}
}

func TestShareCacheMaxBytesEnvironment(t *testing.T) {
	t.Setenv(cacheMaxBytesEnv, "2GB")
	if got := shareCacheMaxBytes(); got != 2<<30 {
		t.Fatalf("2GB = %d", got)
	}
	t.Setenv(cacheMaxBytesEnv, "1536MB")
	if got := shareCacheMaxBytes(); got != 1536<<20 {
		t.Fatalf("1536MB = %d", got)
	}
	t.Setenv(cacheMaxBytesEnv, "123456789")
	if got := shareCacheMaxBytes(); got != 123456789 {
		t.Fatalf("plain bytes = %d", got)
	}
	t.Setenv(cacheMaxBytesEnv, "not-a-size")
	if got := shareCacheMaxBytes(); got != defaultShareCacheMaxBytes {
		t.Fatalf("invalid value = %d, want the default", got)
	}
}

func TestShareCacheMaintenanceSwitch(t *testing.T) {
	t.Setenv(cacheMaintenanceEnv, "off")
	if ShareCacheMaintenanceEnabled() {
		t.Fatal("PIKPAK_CACHE_MAINTENANCE=off left maintenance enabled")
	}
	t.Setenv(cacheMaintenanceEnv, "")
	if !ShareCacheMaintenanceEnabled() {
		t.Fatal("maintenance disabled without the switch")
	}
}

// The hard constraint from PR-6: VACUUM rewrites rowids of the external-content
// table, so a maintenance pass must leave search results byte-for-byte equal.
func TestCacheMaintenanceVacuumKeepsSearchResults(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	if _, err := s.AddShareFavorite(ctx, 1000, "FTSV", "FTS Vacuum", ""); err != nil {
		t.Fatalf("add favourite: %v", err)
	}
	entries := make([]ShareCacheEntry, 40)
	for i := range entries {
		entries[i] = ShareCacheEntry{
			ID:   fmt.Sprintf("s%03d", i),
			Name: fmt.Sprintf("shared-needle-%03d.mp4", i),
			Kind: "drive#file", Size: int64(i),
		}
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "FTSV", "", now, true, entries); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if st, err := s.ShareCacheFTSStatus(); err != nil || !st.Available {
		t.Skipf("trigram FTS unavailable: %+v err=%v", st, err)
	}

	before, beforeTotal, _, beforeTruncated, err := s.SearchShareCache(ctx, 1000, "FTSV", "", "needle", 50)
	if err != nil || len(before) != 40 || beforeTotal != 40 || beforeTruncated {
		t.Fatalf("search before vacuum = %d hits total %d truncated %v err=%v",
			len(before), beforeTotal, beforeTruncated, err)
	}
	res, err := s.RunCacheMaintenance(ctx, CacheMaintenanceOptions{Vacuum: true})
	if err != nil {
		t.Fatalf("RunCacheMaintenance: %v", err)
	}
	if !res.Vacuumed || !res.FTSRebuilt {
		t.Fatalf("maintenance result = %+v", res)
	}
	after, afterTotal, _, afterTruncated, err := s.SearchShareCache(ctx, 1000, "FTSV", "", "needle", 50)
	if err != nil || afterTotal != beforeTotal || afterTruncated != beforeTruncated {
		t.Fatalf("search after vacuum = %d hits total %d truncated %v err=%v",
			len(after), afterTotal, afterTruncated, err)
	}
	if len(after) != len(before) {
		t.Fatalf("vacuum changed the result count: %d -> %d", len(before), len(after))
	}
	for i := range before {
		if before[i].ID != after[i].ID || before[i].Name != after[i].Name {
			t.Fatalf("vacuum changed hit %d: %+v -> %+v", i, before[i], after[i])
		}
	}
}
