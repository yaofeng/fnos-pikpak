package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

func TestCacheTTLLayers(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		lastAccess time.Time
		layer      store.ShareCacheLayer
		base       time.Duration
		checked    time.Time
		next       time.Time
	}{
		{
			"interactive is fifteen minutes", now.Add(-time.Minute),
			store.ShareCacheLayerInteractive, 15 * time.Minute,
			now, now.Add(15 * time.Minute),
		},
		{
			"hot is a day", now.Add(-2 * 24 * time.Hour),
			store.ShareCacheLayerHot, 24 * time.Hour,
			now, now.Add(24 * time.Hour),
		},
		{
			"warm is three days", now.Add(-10 * 24 * time.Hour),
			store.ShareCacheLayerWarm, 72 * time.Hour,
			now, now.Add(72 * time.Hour),
		},
		{
			"cold is seven days and has no thirty-day exemption", now.Add(-31 * 24 * time.Hour),
			store.ShareCacheLayerCold, 168 * time.Hour,
			now, now.Add(168 * time.Hour),
		},
		{
			"never accessed is cold", time.Time{},
			store.ShareCacheLayerCold, 168 * time.Hour,
			now, now.Add(168 * time.Hour),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cacheDirLayer(tc.lastAccess, now); got != tc.layer {
				t.Fatalf("layer = %q, want %q", got, tc.layer)
			}
			if got := baseTTL(tc.layer); got != tc.base {
				t.Fatalf("base TTL = %v, want %v", got, tc.base)
			}
			if got := cacheDirNextRefreshAt(tc.checked, tc.layer, 0); !got.Equal(tc.next) {
				t.Fatalf("next_refresh_at = %v, want %v", got, tc.next)
			}
		})
	}
}

func TestCacheTTLAdaptiveDoubling(t *testing.T) {
	checked := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	if got := effectiveTTL(baseTTL(store.ShareCacheLayerHot), 2); got != 24*time.Hour {
		t.Fatalf("two quiet checks = %v, want 24h", got)
	}
	// Three quiet checks double the layer's base window ...
	if got := effectiveTTL(baseTTL(store.ShareCacheLayerHot), 3); got != 48*time.Hour {
		t.Fatalf("three quiet checks = %v, want 48h", got)
	}
	// ... but never beyond seven days.
	if got := effectiveTTL(baseTTL(store.ShareCacheLayerCold), 4); got != 168*time.Hour {
		t.Fatalf("cold doubling = %v, want 168h", got)
	}
	// A detected change resets the counter, so the fourth check falls back to
	// the layer's base (here: no counter, interactive).
	if got := cacheDirNextRefreshAt(checked, store.ShareCacheLayerInteractive, 0); !got.Equal(checked.Add(15 * time.Minute)) {
		t.Fatalf("reset interactive next = %v", got)
	}
}

func TestContentHashCanonical(t *testing.T) {
	entries := []store.ShareCacheEntry{
		{ID: "b", ParentID: "d", Name: "Beta.mp4", Kind: "drive#file", Size: 2},
		{ID: "a", ParentID: "d", Name: "alpha.mp4", Kind: "drive#file", Size: 1},
	}
	first := dirContentHash(entries)
	if first == "" || first != dirContentHash([]store.ShareCacheEntry{entries[1], entries[0]}) {
		t.Fatal("content hash depends on page order")
	}
	changed := append([]store.ShareCacheEntry(nil), entries...)
	changed[0].Size = 3
	if dirContentHash(changed) == first {
		t.Fatal("a changed size did not change the hash")
	}
	badges := append([]store.ShareCacheEntry(nil), entries...)
	badges[0].Restored = true
	if dirContentHash(badges) != first {
		t.Fatal("local badges changed the upstream content hash")
	}
}

func TestCacheAuditOneTickQueuesEveryDueDir(t *testing.T) {
	deps, st := newCrawlerTestDeps(t, "")
	crawler := newShareCacheCrawler()
	deps.ShareCache = crawler
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	seed := map[string][]store.ShareCacheEntry{
		"":   {{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"}},
		"d1": {{ID: "f1", ParentID: "d1", Name: "a.bin", Kind: "drive#file"}},
	}
	for folder, entries := range seed {
		if _, err := st.ReplaceShareCacheDir(ctx, 1000, "S1", folder, now.Add(-8*24*time.Hour), true, entries); err != nil {
			t.Fatalf("seed %q: %v", folder, err)
		}
	}
	// ReplaceShareCacheDir stamps checked_at at the current clock; move the
	// rows back eight days so their seven-day promise has expired.
	db, err := sql.Open("sqlite", st.CacheDBPath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open cache db: %v", err)
	}
	defer db.Close()
	old := now.Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	if _, err := db.Exec(`
UPDATE share_cache_dirs SET checked_at = ?, next_refresh_at = ?`, old, old); err != nil {
		t.Fatalf("age dirs: %v", err)
	}

	// One tick queues every due directory, in the audit band.
	queued, err := crawler.auditDueDirs(ctx, deps, now)
	if err != nil {
		t.Fatalf("audit tick: %v", err)
	}
	if queued != 2 {
		t.Fatalf("queued %d audit jobs, want 2", queued)
	}
	jobs, err := st.ListActiveCacheJobs(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("active jobs = %d, want 2", len(jobs))
	}
	for _, job := range jobs {
		if job.Kind != store.CacheJobKindAudit || job.Priority != shareCachePriorityAudit {
			t.Fatalf("job = %+v, want kind audit and P4", job)
		}
	}

	// A second tick must not duplicate work that is already queued.
	queued, err = crawler.auditDueDirs(ctx, deps, now)
	if err != nil {
		t.Fatalf("second audit tick: %v", err)
	}
	if queued != 0 {
		t.Fatalf("second tick queued %d duplicates", queued)
	}

	// Audit tasks are ordinary durable jobs: a yielded claim keeps its
	// checkpoint and the next claim resumes from it.
	job, ok, err := st.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	cp := store.CacheJobCheckpoint{PageToken: "page-2", PagesDone: 1, EntriesDone: 10}
	if err := st.ReleaseCacheJob(ctx, job, cp, now, 1, 10, "yielded"); err != nil {
		t.Fatalf("release: %v", err)
	}
	resumed, ok, err := st.ClaimCacheJob(ctx, 0, now.Add(time.Second), time.Minute)
	if err != nil || !ok {
		t.Fatalf("re-claim: ok=%v err=%v", ok, err)
	}
	if resumed.Checkpoint.PageToken != "page-2" || resumed.Checkpoint.PagesDone != 1 {
		t.Fatalf("audit job lost its checkpoint: %+v", resumed.Checkpoint)
	}

	// A directory whose next refresh is still in the future stays out of the
	// sweep.
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "S1", "fresh", now, true,
		[]store.ShareCacheEntry{{ID: "f2", ParentID: "fresh", Name: "b.bin", Kind: "drive#file"}}); err != nil {
		t.Fatalf("seed fresh: %v", err)
	}
	queued, err = crawler.auditDueDirs(ctx, deps, now)
	if err != nil {
		t.Fatalf("third tick: %v", err)
	}
	if queued != 0 {
		t.Fatalf("third tick queued %d jobs, want 0", queued)
	}
}

// TestCacheDirDueUsesNextRefresh is the browse-path contract: staleness is the
// directory row's own next_refresh_at, not a share-level timestamp.
func TestCacheDirDueUsesNextRefresh(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	dir := store.ShareCacheDir{Complete: true, NextRefreshAt: now.Add(-time.Second)}
	if !shareCacheDirDue(dir, now) {
		t.Fatal("a directory past next_refresh_at is not due")
	}
	dir.NextRefreshAt = now.Add(time.Second)
	if shareCacheDirDue(dir, now) {
		t.Fatal("a directory before next_refresh_at is due")
	}
	// A row written before the layered policy has no stamp and must be
	// calibrated on its next visit.
	dir.NextRefreshAt = time.Time{}
	if !shareCacheDirDue(dir, now) {
		t.Fatal("a directory without next_refresh_at is not due")
	}
}

// A full pass that finds the same upstream content must be a stamps-only
// calibration: the snapshot timestamp and generation survive, and only the
// calibration counter moves.
func TestCacheCalibrationKeepsUnchangedDirectory(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "资料合集", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "S1", false, nil); err != nil {
		t.Fatalf("first crawl: %v", err)
	}
	before, err := st.GetShareCacheDirMeta(ctx, 1000, "S1", "")
	if err != nil {
		t.Fatalf("root meta: %v", err)
	}
	if !before.Complete {
		t.Fatal("first crawl did not complete the root")
	}

	// A rebuild bypasses the freshness skip, so this really re-lists the tree
	// against an unchanged upstream.
	if err := crawlShareCache(ctx, deps, 1000, "S1", true, nil); err != nil {
		t.Fatalf("second crawl: %v", err)
	}
	after, err := st.GetShareCacheDirMeta(ctx, 1000, "S1", "")
	if err != nil {
		t.Fatalf("root meta after: %v", err)
	}
	if after.Generation != before.Generation {
		t.Fatalf("unchanged calibration bumped generation: %d -> %d", before.Generation, after.Generation)
	}
	if !after.FetchedAt.Equal(before.FetchedAt) {
		t.Fatalf("unchanged calibration moved fetched_at: %v -> %v", before.FetchedAt, after.FetchedAt)
	}
	if after.NoChangeCount != before.NoChangeCount+1 {
		t.Fatalf("no_change_count = %d, want %d", after.NoChangeCount, before.NoChangeCount+1)
	}
	if !after.CheckedAt.After(before.CheckedAt) {
		t.Fatalf("checked_at did not advance: %v -> %v", before.CheckedAt, after.CheckedAt)
	}
}

// The status page exposes the root directory's heat layer and calibration
// stamps, which is where the layered policy is observable to an operator.
func TestShareCacheStatusShowsLayerAndCheckedAt(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, crawler := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)
	crawler.Stop()
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "S1", "资料合集", "")
	if err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	checked := time.Now().Add(-2 * time.Hour)
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "", checked, true,
		[]store.ShareCacheEntry{{ID: "f1", ParentID: "", Name: "a.bin", Kind: "drive#file"}}); err != nil {
		t.Fatalf("seed root: %v", err)
	}
	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	item, _ := items[0].(map[string]any)
	if item["layer"] != string(store.ShareCacheLayerCold) {
		t.Fatalf("layer = %v, want cold for a never-opened directory", item["layer"])
	}
	if item["checked_at"] != checked.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("checked_at = %v, want %v", item["checked_at"], checked.UTC().Format(time.RFC3339Nano))
	}
	if item["next_refresh_at"] != checked.Add(store.ShareCacheColdTTL).UTC().Format(time.RFC3339Nano) {
		t.Fatalf("next_refresh_at = %v", item["next_refresh_at"])
	}
}
