package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"fnos-pikpak/internal/pikpak"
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
	failOpen   bool
	detail     func(parent, page string) map[string]any
	// before runs before a listing is answered; tests use it to block or to
	// observe which share reached upstream.
	before func(shareID, parent, page string)
}

func newCacheUpstream(t *testing.T, detail func(parent, page string) map[string]any) *cacheUpstream {
	t.Helper()
	up := &cacheUpstream{detail: detail}
	up.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/share":
			up.mu.Lock()
			up.open++
			fail := up.failOpen
			up.mu.Unlock()
			if fail {
				// A bare 500 is retried by the client; zero wait keeps the
				// test from sleeping through the backoff.
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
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
			fail, answer, before := up.failDetail, up.detail, up.before
			up.mu.Unlock()
			if before != nil {
				before(r.URL.Query().Get("share_id"), r.URL.Query().Get("parent_id"), r.URL.Query().Get("page_token"))
			}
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

func (u *cacheUpstream) setFailOpen(v bool) {
	u.mu.Lock()
	u.failOpen = v
	u.mu.Unlock()
}

func (u *cacheUpstream) setBefore(fn func(shareID, parent, page string)) {
	u.mu.Lock()
	u.before = fn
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
		// parent_id is deliberately omitted here: the crawler must force it
		// to the folder the page came from.
		return map[string]any{
			"files": []map[string]any{
				{"id": "f2", "parent_id": "", "name": "b.bin", "kind": "drive#file", "size": "7"},
				{"id": "C", "parent_id": "", "name": "深层", "kind": "drive#folder"},
			},
		}
	case parent == "C":
		return map[string]any{
			"files": []map[string]any{
				{"id": "f3", "parent_id": "", "name": "c.bin", "kind": "drive#file", "size": "11"},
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

// An open that fails before the walk must still stamp attempted_at: otherwise
// the share looks "never attempted" forever and every list request re-opens it.
func TestShareCacheOpenFailureIsRecordedAndBacksOff(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setFailOpen(true)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

	if err := crawlShareCache(ctx, deps, 1000, "VOcache", false, nil); err == nil {
		t.Fatal("crawl succeeded against a failing share open")
	}
	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.AttemptedAt == "" || state.Error == "" {
		t.Fatalf("open failure did not record an attempt: %+v", state)
	}
	if state.IndexedAt != "" {
		t.Fatalf("open failure marked the share indexed: %+v", state)
	}
	if shareCacheDue(state, time.Now()) {
		t.Fatal("a failed open is due again inside the backoff")
	}

	openBefore, listBefore := up.counts()
	if listBefore != 0 {
		t.Fatalf("the open failed but listings were attempted: %d", listBefore)
	}
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.EnsureDue(deps, 1000)
	time.Sleep(100 * time.Millisecond)
	openAfter, listAfter := up.counts()
	if openAfter != openBefore || listAfter != listBefore {
		t.Fatalf("a failed open was retried inside the hour: %d/%d -> %d/%d", openBefore, listBefore, openAfter, listAfter)
	}
}

// A failed re-crawl must not blank the last successful index in the status
// view or overwrite the remembered totals.
func TestShareCacheFailureKeepsLastSuccessfulIndex(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "VOcache", true, nil); err != nil {
		t.Fatalf("seed crawl: %v", err)
	}
	good, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if good.IndexedAt == "" {
		t.Fatalf("seed state has no indexed_at: %+v", good)
	}

	up.setFailDetail(true)
	if err := crawlShareCache(ctx, deps, 1000, "VOcache", true, nil); err == nil {
		t.Fatal("re-crawl succeeded against a failing upstream")
	}
	failed, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if failed.Error == "" || failed.AttemptedAt == good.AttemptedAt {
		t.Fatalf("failed state = %+v", failed)
	}
	if failed.IndexedAt != good.IndexedAt {
		t.Fatalf("indexed_at = %q, want the last success %q", failed.IndexedAt, good.IndexedAt)
	}
	if failed.Dirs != good.Dirs || failed.Entries != good.Entries {
		t.Fatalf("counts = %d/%d, want the last success %d/%d", failed.Dirs, failed.Entries, good.Dirs, good.Entries)
	}
	if failed.Truncated {
		t.Fatalf("a failure was marked truncated: %+v", failed)
	}
	fav, err := st.GetShareFavorite(ctx, 1000, 1)
	if err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if fav.FileCount != 4 || fav.TotalSize != 36 || !fav.StatsReady {
		t.Fatalf("failed crawl changed the remembered totals: %+v", fav)
	}
}

// A forced rebuild that arrives while the share is already running must run
// once more with force rather than being silently dropped.
func TestShareCacheForceWhileRunningReruns(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setBefore(func(shareID, parent, page string) {
		if parent == "" && page == "" {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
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
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first crawl never reached upstream")
	}

	c.Ensure(deps, 1000, "VOcache", true)
	close(release)
	waitForCrawlerIdle(t, c, 1000, "VOcache")

	// One pass over the tree needs four listing calls (two root pages, A, C);
	// the queued force must add four more.
	if _, list := up.counts(); list < 8 {
		t.Fatalf("listing calls = %d, want at least 8 for a forced re-run", list)
	}
	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.Truncated || state.Error != "" || state.IndexedAt == "" {
		t.Fatalf("final state = %+v", state)
	}
}

// The 15-minute clock belongs to the crawl, not to time spent queued behind
// another share. A job that waits longer than the budget must still run.
func TestShareCacheQueueWaitIsNotChargedToTheJob(t *testing.T) {
	oldTimeout := shareCacheJobTimeout
	shareCacheJobTimeout = 300 * time.Millisecond
	t.Cleanup(func() { shareCacheJobTimeout = oldTimeout })

	slowEntered := make(chan struct{})
	slowRelease := make(chan struct{})
	var slowOnce sync.Once
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setBefore(func(shareID, parent, page string) {
		if shareID == "VOslow" {
			slowOnce.Do(func() {
				close(slowEntered)
				<-slowRelease
			})
		}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	for _, id := range []string{"VOslow", "VOfast"} {
		if _, err := st.AddShareFavorite(ctx, 1000, id, "资料合集", "7f3a"); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.Ensure(deps, 1000, "VOslow", false)
	select {
	case <-slowEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("the slow crawl never reached upstream")
	}
	c.Ensure(deps, 1000, "VOfast", false)

	fast, err := st.GetShareCacheState(ctx, 1000, "VOfast")
	deadline := time.Now().Add(5 * time.Second)
	for (err != nil || fast.AttemptedAt == "") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		fast, err = st.GetShareCacheState(ctx, 1000, "VOfast")
	}
	if err != nil || fast.AttemptedAt == "" {
		t.Fatalf("the queued share never ran: state=%+v err=%v", fast, err)
	}
	if fast.Truncated || fast.Error != "" || fast.IndexedAt == "" {
		t.Fatalf("queue wait was charged to the crawl: %+v", fast)
	}
	close(slowRelease)
	waitForCrawlerIdle(t, c, 1000, "VOslow")
	waitForCrawlerIdle(t, c, 1000, "VOfast")
}

// The failure writer and error classifier must not persist a state row after
// a clear/delete cancellation, including a cancellation that lands mid-store.
func TestShareCacheFailureWriteRefusesAfterCancel(t *testing.T) {
	deps, st := newCrawlerTestDeps(t, "http://127.0.0.1:1")
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := writeShareCacheFailure(canceled, deps, 1000, "VOcache", fav, 0, 0, errors.New("boom")); !errors.Is(err, errShareCacheCanceled) {
		t.Fatalf("canceled writer err = %v, want the cancel sentinel", err)
	}
	if _, err := st.GetShareCacheState(ctx, 1000, "VOcache"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a canceled failure wrote state: %v", err)
	}

	stale := context.WithValue(ctx, shareCacheGenerationKey{}, func() bool { return true })
	if err := writeShareCacheFailure(stale, deps, 1000, "VOcache", fav, 0, 0, errors.New("boom")); !errors.Is(err, errShareCacheCanceled) {
		t.Fatalf("stale-generation writer err = %v", err)
	}
	if _, err := st.GetShareCacheState(ctx, 1000, "VOcache"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a generation-changed failure wrote state: %v", err)
	}

	if err := writeShareCacheFailure(ctx, deps, 1000, "VOcache", fav, 0, 0, errors.New("boom")); err != nil {
		t.Fatalf("live writer: %v", err)
	}
	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil || state.Error == "" || state.AttemptedAt == "" {
		t.Fatalf("live failure state = %+v err=%v", state, err)
	}

	truncated := false
	if err := classifyCrawlErr(ctx, context.Canceled, &truncated); !errors.Is(err, errShareCacheCanceled) {
		t.Fatalf("canceled store error classified as %v", err)
	}
	if truncated {
		t.Fatal("a cancellation was classified as truncation")
	}
	if err := classifyCrawlErr(ctx, context.DeadlineExceeded, &truncated); err != nil || !truncated {
		t.Fatalf("deadline classified as err=%v truncated=%v", err, truncated)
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

// Resume is the "continue where it stopped" path behind the cache manager's
// refresh dialog: every complete, fresh directory is served from the cache, so
// only the folders a previous pass never reached are fetched upstream.
func TestShareCacheResumeFetchesOnlyMissingDirs(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

	// A cache that stopped after two directories: the root and A are complete
	// and fresh, C was never reached.
	fresh := time.Now()
	seed := func(folder string, rows ...store.ShareCacheEntry) {
		t.Helper()
		for i := range rows {
			rows[i].ParentID = folder
		}
		if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VOcache", folder, fresh, true, rows); err != nil {
			t.Fatalf("seed dir %q: %v", folder, err)
		}
	}
	seed("",
		store.ShareCacheEntry{ID: "f1", Name: "a.bin", Kind: "drive#file", Size: 5},
		store.ShareCacheEntry{ID: "A", Name: "子目录", Kind: "drive#folder"},
		store.ShareCacheEntry{ID: "f4", Name: "d.bin", Kind: "drive#file", Size: 13})
	seed("A",
		store.ShareCacheEntry{ID: "f2", Name: "b.bin", Kind: "drive#file", Size: 7},
		store.ShareCacheEntry{ID: "C", Name: "深层", Kind: "drive#folder"})

	// The share looks freshly indexed, so the background path must leave it
	// alone and only the explicit resume may run.
	stamp := cacheStamp(time.Now())
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VOcache", IndexedAt: stamp, AttemptedAt: stamp,
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	c := newShareCacheCrawler()
	deps.ShareCache = c
	_, before := up.counts()
	c.Ensure(deps, 1000, "VOcache", false)
	time.Sleep(100 * time.Millisecond)
	if _, now := up.counts(); now != before {
		t.Fatalf("a fresh index was crawled without force: %d -> %d listing calls", before, now)
	}

	c.Resume(deps, 1000, "VOcache")
	waitForCacheListings(t, up, before+1)
	waitForCrawlerIdle(t, c, 1000, "VOcache")
	if _, list := up.counts(); list != before+1 {
		t.Fatalf("resume listed %d directories, want 1 (only the missing C)", list-before)
	}

	// The missing directory is filled in; the cached ones were not rewritten
	// from upstream.
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, "VOcache", "C")
	if err != nil || !dir.Complete || len(rows) != 1 || rows[0].ID != "f3" {
		t.Fatalf("C after resume: complete=%v rows=%+v err=%v", dir.Complete, rows, err)
	}
	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.Error != "" || state.Truncated || state.AttemptedAt == stamp {
		t.Fatalf("state after resume = %+v", state)
	}
	if state.Dirs != 3 || state.Entries != 6 {
		t.Fatalf("state dirs/entries after resume = %d/%d, want 3/6", state.Dirs, state.Entries)
	}
}

// Every failure reason earns its own retry window: a throttle clears in
// minutes, a dead share does not come back, and re-authorizing is the user's
// move rather than the crawler's.
func TestShareCacheFailurePolicy(t *testing.T) {
	unavailable := fmt.Errorf("%w: DELETED", pikpak.ErrShareUnavailable)
	cases := []struct {
		name    string
		err     error
		kind    shareCacheFailureKind
		backoff time.Duration
	}{
		{"rate limited", &pikpak.APIError{Status: http.StatusTooManyRequests},
			shareCacheFailRateLimited, 10 * time.Minute},
		{"rate limited honours retry-after", &pikpak.APIError{Status: http.StatusTooManyRequests, RetryAfter: time.Hour},
			shareCacheFailRateLimited, time.Hour},
		{"needs reauth", &pikpak.APIError{Status: http.StatusUnauthorized, Kind: "unauthenticated"},
			shareCacheFailAuth, 6 * time.Hour},
		{"expired grant", &pikpak.APIError{Code: 4126},
			shareCacheFailAuth, 6 * time.Hour},
		{"share gone", unavailable,
			shareCacheFailUnavailable, 24 * time.Hour},
		{"server fault", &pikpak.APIError{Status: http.StatusBadGateway},
			shareCacheFailServer, 30 * time.Minute},
		{"network", &net.DNSError{Err: "no such host", Name: "api-drive.mypikpak.com"},
			shareCacheFailNetwork, 15 * time.Minute},
		{"anything else", errors.New("boom"),
			shareCacheFailOther, time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, backoff := shareCacheFailurePolicy(tc.err)
			if kind != tc.kind || backoff != tc.backoff {
				t.Fatalf("policy = %s/%v, want %s/%v", kind, backoff, tc.kind, tc.backoff)
			}
		})
	}
}

// A recorded failure carries its cause, and the retry time follows from it;
// the due checks trust that derived time over the fallback window.
func TestShareCacheFailureStoresRetryWindow(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setFailDetail(true)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	before := time.Now()
	if err := crawlShareCache(ctx, deps, 1000, "VOcache", false, nil); err == nil {
		t.Fatal("crawl succeeded against a failing upstream")
	}

	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.ErrorKind != string(shareCacheFailServer) {
		t.Fatalf("error_kind = %q, want server", state.ErrorKind)
	}
	retryAt, ok := shareCacheRetryAt(state)
	if !ok {
		t.Fatalf("no retry time for %+v", state)
	}
	if retryAt.Before(before.Add(29*time.Minute)) || retryAt.After(time.Now().Add(31*time.Minute)) {
		t.Fatalf("retry at = %v, want about 30 minutes out", retryAt)
	}
	if shareCacheDue(state, time.Now()) {
		t.Fatal("a share is due before its recorded retry time")
	}
	if !shareCacheDue(state, retryAt.Add(time.Second)) {
		t.Fatal("a share is not due after its recorded retry time")
	}
}
