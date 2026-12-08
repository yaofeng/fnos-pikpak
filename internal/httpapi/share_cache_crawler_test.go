package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// cacheUpstream fakes the share share endpoints the crawler uses. detail can
// answer per (parent, page), and failDetail turns every listing into a 500
// with no retry delay so the failure path stays fast.
type cacheUpstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	open int
	list int

	failDetail bool
	detail     func(parent, page string) map[string]any
}

func newCacheUpstream(t *testing.T, detail func(parent, page string) map[string]any) *cacheUpstream {
	t.Helper()
	up := &cacheUpstream{detail: detail}
	up.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/share":
			up.mu.Lock()
			up.open++
			up.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"share_status":    "OK",
				"pass_code_token": "tok-cache",
				"title":           "资料合集",
				"created_time":    "2025-11-22T16:05:25.004+08:00",
				"user_info":       map[string]any{"nickname": "张三"},
			})
		case "/drive/v1/share/detail":
			up.mu.Lock()
			up.list++
			fail, answer := up.failDetail, up.detail
			up.mu.Unlock()
			if fail {
				// A bare 500 is retried by the client; zero wait keeps the
				// test from sleeping through the backoff.
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			body := map[string]any{"files": []map[string]any{}}
			if answer != nil {
				body = answer(r.URL.Query().Get("parent_id"), r.URL.Query().Get("page_token"))
			}
			_ = json.NewEncoder(w).Encode(body)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(up.srv.Close)
	return up
}

func (u *cacheUpstream) counts() (open, list int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.open, u.list
}

func (u *cacheUpstream) setFailDetail(v bool) {
	u.mu.Lock()
	u.failDetail = v
	u.mu.Unlock()
}

// newCrawlerTestDeps binds uid 1000 and gives the crawler the same in-memory
// share sessions NewMux would build.
func newCrawlerTestDeps(t *testing.T, upstream string) (Deps, *store.Store) {
	t.Helper()
	deps, st := newAuthTestDeps(t, upstream)
	bindTestUser(t, st, 1000)
	deps.ShareSessions = newShareSessions()
	return deps, st
}

// cacheTreeAnswer serves the same two-page root / nested tree the stats tests
// use: four files totalling 36 bytes across three directories.
func cacheTreeAnswer(parent, page string) map[string]any {
	switch {
	case parent == "" && page == "":
		return map[string]any{
			"files": []map[string]any{
				{"id": "f1", "parent_id": "", "name": "a.bin", "kind": "drive#file", "size": "5"},
				{"id": "A", "parent_id": "", "name": "子目录", "kind": "drive#folder"},
			},
			"next_page_token": "p2",
		}
	case parent == "" && page == "p2":
		return map[string]any{
			"files": []map[string]any{
				{"id": "f4", "parent_id": "", "name": "d.bin", "kind": "drive#file", "size": "13"},
			},
		}
	case parent == "A":
		return map[string]any{
			"files": []map[string]any{
				{"id": "f2", "parent_id": "A", "name": "b.bin", "kind": "drive#file", "size": "7"},
				{"id": "C", "parent_id": "A", "name": "深层", "kind": "drive#folder"},
			},
		}
	case parent == "C":
		return map[string]any{
			"files": []map[string]any{
				{"id": "f3", "parent_id": "C", "name": "c.bin", "kind": "drive#file", "size": "11"},
			},
		}
	}
	return map[string]any{"files": []map[string]any{}}
}

func cacheStamp(at time.Time) string {
	return at.UTC().Format(time.RFC3339Nano)
}

func TestShareCacheDue(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		state store.ShareCacheState
		want  bool
	}{
		{"never attempted", store.ShareCacheState{}, true},
		{"fresh success", store.ShareCacheState{
			AttemptedAt: cacheStamp(now.Add(-time.Hour)),
			IndexedAt:   cacheStamp(now.Add(-time.Hour)),
		}, false},
		{"stale success", store.ShareCacheState{
			AttemptedAt: cacheStamp(now.Add(-25 * time.Hour)),
			IndexedAt:   cacheStamp(now.Add(-25 * time.Hour)),
		}, true},
		{"failure inside the hour", store.ShareCacheState{
			AttemptedAt: cacheStamp(now.Add(-30 * time.Minute)),
			Error:       "boom",
		}, false},
		{"failure after the hour", store.ShareCacheState{
			AttemptedAt: cacheStamp(now.Add(-2 * time.Hour)),
			Error:       "boom",
		}, true},
		{"truncated inside the day", store.ShareCacheState{
			AttemptedAt: cacheStamp(now.Add(-time.Hour)),
			Truncated:   true,
		}, false},
		{"truncated after the day", store.ShareCacheState{
			AttemptedAt: cacheStamp(now.Add(-25 * time.Hour)),
			Truncated:   true,
		}, true},
		{"unreadable timestamp", store.ShareCacheState{AttemptedAt: "not-a-time"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shareCacheDue(tc.state, now); got != tc.want {
				t.Fatalf("shareCacheDue(%+v) = %v, want %v", tc.state, got, tc.want)
			}
		})
	}
}

func TestShareCacheCrawlWritesTreeAndTotals(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

	if err := crawlShareCache(ctx, deps, 1000, "VOcache", false, nil); err != nil {
		t.Fatalf("crawl: %v", err)
	}

	assertDir := func(folder string, want int, kindByID map[string]string) {
		t.Helper()
		dir, rows, err := st.GetShareCacheDir(ctx, 1000, "VOcache", folder)
		if err != nil {
			t.Fatalf("dir %q: %v", folder, err)
		}
		if !dir.Complete || len(rows) != want {
			t.Fatalf("dir %q = complete %v rows %d, want complete and %d", folder, dir.Complete, len(rows), want)
		}
		seen := map[string]bool{}
		for _, row := range rows {
			if row.ParentID != folder {
				t.Fatalf("entry %q under %q has parent %q", row.ID, folder, row.ParentID)
			}
			if kindByID[row.ID] != row.Kind {
				t.Fatalf("entry %q kind = %q, want %q", row.ID, row.Kind, kindByID[row.ID])
			}
			seen[row.ID] = true
		}
		for id := range kindByID {
			if !seen[id] {
				t.Fatalf("dir %q is missing %q", folder, id)
			}
		}
	}
	assertDir("", 3, map[string]string{"f1": "drive#file", "A": "drive#folder", "f4": "drive#file"})
	assertDir("A", 2, map[string]string{"f2": "drive#file", "C": "drive#folder"})
	assertDir("C", 1, map[string]string{"f3": "drive#file"})

	// The second root page must have made it in too.
	_, rootRows, err := st.GetShareCacheDir(ctx, 1000, "VOcache", "")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	foundPageTwo := false
	for _, row := range rootRows {
		if row.ID == "f4" {
			foundPageTwo = true
		}
	}
	if !foundPageTwo {
		t.Fatal("the root's second page was not cached")
	}

	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.IndexedAt == "" || state.AttemptedAt == "" {
		t.Fatalf("state timestamps = %+v", state)
	}
	if state.Truncated || state.Error != "" {
		t.Fatalf("state = %+v", state)
	}
	if state.Dirs != 3 || state.Entries != 6 {
		t.Fatalf("state dirs/entries = %d/%d, want 3/6", state.Dirs, state.Entries)
	}

	fav, err := st.GetShareFavorite(ctx, 1000, 1)
	if err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if fav.FileCount != 4 || fav.TotalSize != 36 || !fav.StatsReady {
		t.Fatalf("favorite totals = %d files / %d bytes ready=%v, want 4/36", fav.FileCount, fav.TotalSize, fav.StatsReady)
	}
}

func TestShareCacheCrawlTruncatedDoesNotRequeue(t *testing.T) {
	old := shareCacheMaxPages
	shareCacheMaxPages = 3
	t.Cleanup(func() { shareCacheMaxPages = old })

	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		return map[string]any{
			"files": []map[string]any{
				{"id": "f" + page, "parent_id": parent, "name": "x.bin", "kind": "drive#file", "size": "1"},
			},
			"next_page_token": "more",
		}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "VOcache", false, nil); err != nil {
		t.Fatalf("crawl: %v", err)
	}

	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if !state.Truncated || state.AttemptedAt == "" || state.IndexedAt != "" {
		t.Fatalf("state = %+v", state)
	}
	if shareCacheDue(state, time.Now()) {
		t.Fatal("a truncated share is due again immediately")
	}

	openBefore, listBefore := up.counts()
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.EnsureDue(deps, 1000)
	time.Sleep(100 * time.Millisecond)
	openAfter, listAfter := up.counts()
	if openAfter != openBefore || listAfter != listBefore {
		t.Fatalf("a truncated share was requeued: upstream %d/%d -> %d/%d", openBefore, listBefore, openAfter, listAfter)
	}
	if _, running := c.Progress(1000, "VOcache"); running {
		t.Fatal("the crawler is still running after EnsureDue")
	}
}

func TestShareCacheCrawlFailureBacksOff(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setFailDetail(true)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

	if err := crawlShareCache(ctx, deps, 1000, "VOcache", false, nil); err == nil {
		t.Fatal("crawl succeeded against a failing upstream")
	}
	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.AttemptedAt == "" || state.Error == "" {
		t.Fatalf("failure state = %+v", state)
	}
	if state.Truncated || state.IndexedAt != "" {
		t.Fatalf("failure state = %+v", state)
	}
	if shareCacheDue(state, time.Now()) {
		t.Fatal("a share that just failed is due again inside the backoff")
	}
	fav, err := st.GetShareFavorite(ctx, 1000, 1)
	if err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if fav.StatsReady || fav.FileCount >= 0 {
		t.Fatalf("a failed crawl wrote stats: %+v", fav)
	}

	openBefore, listBefore := up.counts()
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.Ensure(deps, 1000, "VOcache", false)
	time.Sleep(100 * time.Millisecond)
	openAfter, listAfter := up.counts()
	if openAfter != openBefore || listAfter != listBefore {
		t.Fatalf("a failed share was retried inside the hour: upstream %d/%d -> %d/%d", openBefore, listBefore, openAfter, listAfter)
	}
}

func TestShareCacheRebuildForcesFetch(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

	// Seed a fresh, complete cache.
	if err := crawlShareCache(ctx, deps, 1000, "VOcache", true, nil); err != nil {
		t.Fatalf("seed crawl: %v", err)
	}
	c := newShareCacheCrawler()
	deps.ShareCache = c

	_, before := up.counts()
	c.Ensure(deps, 1000, "VOcache", false)
	time.Sleep(100 * time.Millisecond)
	if _, now := up.counts(); now != before {
		t.Fatalf("a fresh cache was crawled without force: %d -> %d listing calls", before, now)
	}

	c.Ensure(deps, 1000, "VOcache", true)
	waitForCacheListings(t, up, before+1)
	waitForCrawlerIdle(t, c, 1000, "VOcache")
}

func TestShareCacheClearCancelsRunning(t *testing.T) {
	blocked := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		if parent == "" {
			return map[string]any{
				"files": []map[string]any{
					{"id": "A", "parent_id": "", "name": "子目录", "kind": "drive#folder"},
				},
			}
		}
		once.Do(func() { close(blocked) })
		<-release
		return map[string]any{"files": []map[string]any{}}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.Ensure(deps, 1000, "VOcache", false)

	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("the crawler never reached the second listing")
	}

	// DELETE /api/share-cache: stop the crawl, then empty the cache. The
	// released crawl must not write anything back.
	c.CancelUser(1000)
	if err := st.ClearShareCache(ctx, 1000); err != nil {
		t.Fatalf("clear: %v", err)
	}
	close(release)
	waitForCrawlerIdle(t, c, 1000, "VOcache")
	time.Sleep(50 * time.Millisecond)

	if _, _, err := st.GetShareCacheDir(ctx, 1000, "VOcache", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a cleared directory came back: %v", err)
	}
	if _, err := st.GetShareCacheState(ctx, 1000, "VOcache"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a cleared state came back: %v", err)
	}
}

func TestShareCacheCrawlPrunesVanished(t *testing.T) {
	var mu sync.Mutex
	tree := map[string][]map[string]any{
		"": {
			{"id": "A", "parent_id": "", "name": "子目录", "kind": "drive#folder"},
			{"id": "f1", "parent_id": "", "name": "a.bin", "kind": "drive#file", "size": "5"},
		},
		"A": {
			{"id": "f2", "parent_id": "A", "name": "b.bin", "kind": "drive#file", "size": "7"},
		},
	}
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		mu.Lock()
		files := tree[parent]
		mu.Unlock()
		return map[string]any{"files": files}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

	if err := crawlShareCache(ctx, deps, 1000, "VOcache", false, nil); err != nil {
		t.Fatalf("first crawl: %v", err)
	}
	if _, rows, err := st.GetShareCacheDir(ctx, 1000, "VOcache", "A"); err != nil || len(rows) != 1 {
		t.Fatalf("child before prune: rows=%d err=%v", len(rows), err)
	}

	mu.Lock()
	tree[""] = []map[string]any{
		{"id": "f1", "parent_id": "", "name": "a.bin", "kind": "drive#file", "size": "5"},
	}
	delete(tree, "A")
	mu.Unlock()

	if err := crawlShareCache(ctx, deps, 1000, "VOcache", true, nil); err != nil {
		t.Fatalf("second crawl: %v", err)
	}
	if _, _, err := st.GetShareCacheDir(ctx, 1000, "VOcache", "A"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the vanished directory survived: %v", err)
	}
	_, rows, err := st.GetShareCacheDir(ctx, 1000, "VOcache", "")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != "f1" {
		t.Fatalf("root rows after prune = %+v", rows)
	}
	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.Dirs != 1 || state.Entries != 1 {
		t.Fatalf("state dirs/entries = %d/%d, want 1/1", state.Dirs, state.Entries)
	}
}

func waitForCrawlerIdle(t *testing.T, c *shareCacheCrawler, uid int, shareID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, running := c.Progress(uid, shareID); !running {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("crawler for %s never went idle", shareID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitForCacheListings(t *testing.T, up *cacheUpstream, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, list := up.counts(); list >= want {
			return
		}
		if time.Now().After(deadline) {
			_, list := up.counts()
			t.Fatalf("listing calls never reached %d: %d", want, list)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
