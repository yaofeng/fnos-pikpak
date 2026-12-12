package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

// cacheUpstream fakes the share endpoints the executor uses. detail can answer
// per (parent, page), and failDetail turns every listing into a 500 with no
// retry delay so failure tests stay fast.
type cacheUpstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	open int
	list int

	failDetail bool
	failParent string
	failOpen   bool
	// truncateDetail cuts the next N detail responses mid-JSON, exercising the
	// client's transport retry against a real executor crawl.
	truncateDetail int
	detail         func(parent, page string) map[string]any
	before         func(shareID, parent, page string)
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
			answer, before := up.detail, up.before
			up.mu.Unlock()
			if before != nil {
				before(r.URL.Query().Get("share_id"), r.URL.Query().Get("parent_id"), r.URL.Query().Get("page_token"))
			}
			up.mu.Lock()
			fail := up.failDetail || (up.failParent != "" && up.failParent == r.URL.Query().Get("parent_id"))
			truncate := up.truncateDetail > 0
			if truncate {
				up.truncateDetail--
			}
			up.mu.Unlock()
			if truncate {
				writeTruncatedDetail(t, w)
				return
			}
			if fail {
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

func (u *cacheUpstream) setFailParent(parent string) {
	u.mu.Lock()
	u.failParent = parent
	u.mu.Unlock()
}

func (u *cacheUpstream) setFailOpen(v bool) {
	u.mu.Lock()
	u.failOpen = v
	u.mu.Unlock()
}

func (u *cacheUpstream) setTruncateDetail(n int) {
	u.mu.Lock()
	u.truncateDetail = n
	u.mu.Unlock()
}

// writeTruncatedDetail closes one detail response mid-JSON. The client sees
// io.ErrUnexpectedEOF while reading the body, which is the production failure
// this test class reproduces.
func writeTruncatedDetail(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	hj, ok := w.(http.Hijacker)
	if !ok {
		t.Fatal("response writer does not support hijacking")
	}
	conn, buf, err := hj.Hijack()
	if err != nil {
		t.Fatalf("hijack: %v", err)
	}
	_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 4096\r\n\r\n{\"files\":[")
	_ = buf.Flush()
	_ = conn.Close()
}

func (u *cacheUpstream) setBefore(fn func(shareID, parent, page string)) {
	u.mu.Lock()
	u.before = fn
	u.mu.Unlock()
}

// newCrawlerTestDeps binds uid 1000 and gives the scheduler the same in-memory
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

// The full tree is written through the same staged/swap path a worker uses;
// totals, favourite stats and the indexed stamp are all maintained.
func TestCacheTreeCrawlWritesTreeAndTotals(t *testing.T) {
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

// A connection cut mid-page is retried inside the client, so the crawl has to
// finish cleanly with no recorded failure and exactly one extra upstream call.
func TestCacheCrawlerRetriesTruncatedPageOnce(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()

	// A clean crawl of one share establishes how many detail calls the tree
	// needs; the truncated crawl below runs on its own share so the retry is
	// its only difference from the first.
	if _, err := st.AddShareFavorite(ctx, 1000, "BASE", "基线", "7f3a"); err != nil {
		t.Fatalf("seed baseline favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "BASE", false, nil); err != nil {
		t.Fatalf("baseline crawl: %v", err)
	}
	_, normal := up.counts()
	if normal == 0 {
		t.Fatal("baseline crawl made no detail calls")
	}

	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	up.setTruncateDetail(1)
	if err := crawlShareCache(ctx, deps, 1000, "VOcache", false, nil); err != nil {
		t.Fatalf("crawl after truncation: %v", err)
	}
	if _, got := up.counts(); got != 2*normal+1 {
		t.Fatalf("detail calls = %d (baseline %d), want %d (one extra for the retry)", got, normal, 2*normal+1)
	}
	state, err := st.GetShareCacheState(ctx, 1000, "VOcache")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.Error != "" || state.ErrorKind != "" {
		t.Fatalf("state error = %q/%q, want none after a successful retry", state.ErrorKind, state.Error)
	}
}

// A task that exceeds its per-claim page budget must return to pending with its
// staging and checkpoint intact, and the next claim continues from the next
// page instead of re-listing page one.
func TestCacheExecutorBudgetYieldsAndResumes(t *testing.T) {
	oldPages := shareCacheClaimPages
	shareCacheClaimPages = 1
	t.Cleanup(func() { shareCacheClaimPages = oldPages })

	var mu sync.Mutex
	var pages []string
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		files := make([]map[string]any, 0, 100)
		for i := 0; i < 100; i++ {
			files = append(files, map[string]any{
				"id": fmt.Sprintf("f-%s-%03d", page, i), "name": fmt.Sprintf("f-%s-%03d.bin", page, i),
				"kind": "drive#file", "size": "1",
			})
		}
		next := ""
		switch page {
		case "":
			next = "p2"
		case "p2":
			next = "p3"
		}
		return map[string]any{"files": files, "next_page_token": next}
	})
	up.setBefore(func(shareID, parent, page string) {
		mu.Lock()
		pages = append(pages, parent+"/"+page)
		mu.Unlock()
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "大目录", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	deps.ShareCache = newShareCacheCrawler()
	deps.ShareCache.mu.Lock()
	deps.ShareCache.store = st
	deps.ShareCache.mu.Unlock()
	if _, err := st.EnqueueCacheJob(ctx, store.CacheJob{
		UID: 1000, ShareID: "S1", FolderID: "", Priority: 0,
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// One claim: page one is staged, then the budget yields the task.
	job, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	deps.ShareCache.executeJob(ctx, deps, job)
	after, err := st.CacheJobByID(ctx, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if after.State != store.CacheJobPending || after.Checkpoint.PageToken != "p2" {
		t.Fatalf("after budget = state %s cp %+v, want pending at p2", after.State, after.Checkpoint)
	}
	if n, err := st.CacheJobStageCount(ctx, job.ID); err != nil || n != 100 {
		t.Fatalf("stage after yield = %d err=%v, want 100", n, err)
	}

	for {
		job, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease)
		if err != nil {
			t.Fatalf("reclaim: %v", err)
		}
		if !ok {
			break
		}
		deps.ShareCache.executeJob(ctx, deps, job)
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, "S1", "")
	if err != nil || !dir.Complete || len(rows) != 300 {
		t.Fatalf("dir = %+v rows=%d err=%v, want complete/300", dir, len(rows), err)
	}
	mu.Lock()
	got := append([]string(nil), pages...)
	mu.Unlock()
	if want := []string{"/", "/p2", "/p3"}; !equalStrings(got, want) {
		t.Fatalf("page calls = %v, want %v (page one once)", got, want)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A directory larger than the old 2000-entry/20-page cap must index to the end:
// complete=1, every page fetched, and the stored row count matches upstream.
func TestCacheExecutorLargeDirectoryCompletesWithoutCap(t *testing.T) {
	const (
		entries  = 2500 // 25 pages of 100: past the old 20-page browsing cap
		pageSize = 100
	)
	var mu sync.Mutex
	seen := map[string]int{}
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		if parent == "" {
			return map[string]any{"files": []map[string]any{
				{"id": "big", "parent_id": "", "name": "大目录", "kind": "drive#folder"},
			}}
		}
		start := 0
		if page != "" {
			n, _ := strconv.Atoi(page[1:])
			start = (n - 1) * pageSize
		}
		if start >= entries {
			return map[string]any{"files": []map[string]any{}}
		}
		end := start + pageSize
		if end > entries {
			end = entries
		}
		files := make([]map[string]any, 0, end-start)
		for i := start; i < end; i++ {
			files = append(files, map[string]any{
				"id": fmt.Sprintf("f%04d", i), "name": fmt.Sprintf("e%04d.bin", i),
				"kind": "drive#file", "size": "1",
			})
		}
		next := ""
		if end < entries {
			next = fmt.Sprintf("p%d", end/pageSize+1)
		}
		return map[string]any{"files": files, "next_page_token": next}
	})
	up.setBefore(func(shareID, parent, page string) {
		if parent == "big" {
			mu.Lock()
			seen[page]++
			mu.Unlock()
		}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "大分享", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "S1", false, nil); err != nil {
		t.Fatalf("crawl: %v", err)
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, "S1", "big")
	if err != nil {
		t.Fatalf("dir: %v", err)
	}
	if !dir.Complete || len(rows) != entries {
		t.Fatalf("big dir complete=%v rows=%d, want complete/%d", dir.Complete, len(rows), entries)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != entries/pageSize {
		t.Fatalf("distinct pages = %d, want %d (map %v)", len(seen), entries/pageSize, seen)
	}
	for page, n := range seen {
		if n != 1 {
			t.Fatalf("page %q listed %d times", page, n)
		}
	}
}

// Simulating kill -9: a running task with an expired lease and a committed
// checkpoint is recovered on the next start, and the directory continues from
// the next page with at most that page repeated.
func TestCacheExecutorResumeAfterKill(t *testing.T) {
	oldPages := shareCacheClaimPages
	shareCacheClaimPages = 2
	t.Cleanup(func() { shareCacheClaimPages = oldPages })

	var mu sync.Mutex
	var listed []string
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		files := []map[string]any{
			{"id": "f-" + page, "name": "f-" + page + ".bin", "kind": "drive#file", "size": "1"},
		}
		next := ""
		switch page {
		case "":
			next = "p2"
		case "p2":
			next = "p3"
		}
		return map[string]any{"files": files, "next_page_token": next}
	})
	up.setBefore(func(shareID, parent, page string) {
		mu.Lock()
		listed = append(listed, page)
		mu.Unlock()
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "断点", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.mu.Lock()
	c.store = st
	c.mu.Unlock()
	if _, err := st.EnqueueCacheJob(ctx, store.CacheJob{UID: 1000, ShareID: "S1", Priority: 0}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	job, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	c.executeJob(ctx, deps, job)
	after, err := st.CacheJobByID(ctx, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if after.State != store.CacheJobPending || after.Checkpoint.PageToken != "p3" {
		t.Fatalf("after first claim = state %s cp %+v, want pending at p3", after.State, after.Checkpoint)
	}

	// Simulate the process being killed after the second page was committed:
	// claim the task with a short lease, do no work, and let the lease expire.
	oldLease := shareCacheJobLease
	shareCacheJobLease = 50 * time.Millisecond
	if _, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease); err != nil || !ok {
		shareCacheJobLease = oldLease
		t.Fatalf("simulated claim: ok=%v err=%v", ok, err)
	}
	time.Sleep(80 * time.Millisecond)
	shareCacheJobLease = oldLease
	if _, err := st.RequeueExpiredCacheJobs(ctx, time.Now()); err != nil {
		t.Fatalf("recover: %v", err)
	}

	// A fresh process opens the same store and starts the queue.
	c2 := newShareCacheCrawler()
	deps.ShareCache = c2
	for {
		job, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease)
		if err != nil {
			t.Fatalf("reclaim: %v", err)
		}
		if !ok {
			break
		}
		c2.mu.Lock()
		c2.store = st
		c2.mu.Unlock()
		c2.executeJob(ctx, deps, job)
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, "S1", "")
	if err != nil || !dir.Complete || len(rows) != 3 {
		t.Fatalf("resumed dir = %+v rows=%d err=%v, want complete/3", dir, len(rows), err)
	}
	if n, err := st.CacheJobStageCount(ctx, job.ID); err != nil || n != 0 {
		t.Fatalf("staging after completion = %d err=%v", n, err)
	}
	mu.Lock()
	got := append([]string(nil), listed...)
	mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("pages listed = %v, want exactly 3 with no page repeated", got)
	}
}

// A failed directory must not block another directory of the same share, and
// the failed one keeps its previous complete snapshot readable.
func TestCacheExecutorFailureIsIsolated(t *testing.T) {
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		switch parent {
		case "":
			return map[string]any{"files": []map[string]any{
				{"id": "A", "name": "失败目录", "kind": "drive#folder"},
				{"id": "B", "name": "正常目录", "kind": "drive#folder"},
			}}
		case "A":
			return map[string]any{"files": []map[string]any{}}
		case "B":
			return map[string]any{"files": []map[string]any{
				{"id": "b1", "name": "b.bin", "kind": "drive#file", "size": "2"},
			}}
		}
		return map[string]any{"files": []map[string]any{}}
	})
	up.setFailParent("A")
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "隔离", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	// A has an older, readable snapshot.
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "S1", "A", time.Now().Add(-8*24*time.Hour), true,
		[]store.ShareCacheEntry{{ID: "old", ParentID: "A", Name: "old.bin", Kind: "drive#file"}}); err != nil {
		t.Fatalf("seed A: %v", err)
	}

	if err := crawlShareCache(ctx, deps, 1000, "S1", false, nil); err == nil {
		t.Fatal("the crawl reported success although A failed")
	}
	_, rowsA, err := st.GetShareCacheDir(ctx, 1000, "S1", "A")
	if err != nil || len(rowsA) != 1 || rowsA[0].ID != "old" {
		t.Fatalf("A's old snapshot = %+v err=%v, want the old row", rowsA, err)
	}
	dirB, rowsB, err := st.GetShareCacheDir(ctx, 1000, "S1", "B")
	if err != nil || !dirB.Complete || len(rowsB) != 1 || rowsB[0].ID != "b1" {
		t.Fatalf("B = %+v rows=%+v err=%v, want complete", dirB, rowsB, err)
	}
	state, err := st.GetShareCacheState(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.ErrorKind != string(shareCacheFailServer) {
		t.Fatalf("state error kind = %q, want server", state.ErrorKind)
	}
}

// Four users with due work must all run: the claim cursor rotates by uid, so a
// user with a deep tree cannot starve the others. One worker and a one-page
// claim make the rotation observable.
func TestCacheFairnessAcrossUsers(t *testing.T) {
	oldWorkers, oldPages := shareCacheWorkers, shareCacheClaimPages
	shareCacheWorkers, shareCacheClaimPages = 1, 1
	t.Cleanup(func() { shareCacheWorkers, shareCacheClaimPages = oldWorkers, oldPages })

	var mu sync.Mutex
	var firstSeen []string
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setBefore(func(shareID, parent, page string) {
		if parent == "" && page == "" {
			mu.Lock()
			firstSeen = append(firstSeen, shareID)
			mu.Unlock()
		}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	uids := []int{1000, 1001, 1002, 1003}
	for _, uid := range uids {
		if uid != 1000 {
			bindTestUser(t, st, uid)
		}
		shareID := "S-" + strconv.Itoa(uid)
		if _, err := st.AddShareFavorite(ctx, uid, shareID, "share", ""); err != nil {
			t.Fatalf("favorite %d: %v", uid, err)
		}
	}

	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.Start(deps)
	t.Cleanup(c.Stop)
	for _, uid := range uids {
		c.Ensure(deps, uid, "S-"+strconv.Itoa(uid), true)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		busy := false
		for _, uid := range uids {
			if n, err := st.CountActiveCacheJobs(ctx, uid, "S-"+strconv.Itoa(uid)); err == nil && n > 0 {
				busy = true
			}
		}
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the four users' queues never drained")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, uid := range uids {
		stState, err := st.GetShareCacheState(ctx, uid, "S-"+strconv.Itoa(uid))
		if err != nil || stState.IndexedAt == "" {
			t.Fatalf("uid %d was never indexed: state=%+v err=%v", uid, stState, err)
		}
	}
	mu.Lock()
	got := append([]string(nil), firstSeen...)
	mu.Unlock()
	if len(got) < 4 {
		t.Fatalf("first pages = %v, want the four users", got)
	}
	seenUsers := map[string]bool{}
	for _, shareID := range got[:4] {
		seenUsers[shareID] = true
	}
	if len(seenUsers) != 4 {
		t.Fatalf("the first four page-one listings did not cover four users: %v", got)
	}
}

// A hundred triggers for the same stale directory must create one durable task
// and one upstream traversal, not one crawl per request.
func TestCacheSchedulerDedupSingleTraversal(t *testing.T) {
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		return map[string]any{"files": []map[string]any{
			{"id": "f1", "name": "a.bin", "kind": "drive#file", "size": "1"},
		}}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "并发", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.mu.Lock()
	c.store = st
	c.mu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.enqueue(deps, store.CacheJob{
				UID: 1000, ShareID: "S1", FolderID: "", Kind: store.CacheJobKindRefresh,
				Priority: shareCachePriorityInteractive,
			})
		}()
	}
	wg.Wait()
	if n, err := st.CountActiveCacheJobs(ctx, 1000, "S1"); err != nil || n != 1 {
		t.Fatalf("active jobs = %d err=%v, want 1", n, err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "S1", false, nil); err != nil {
		t.Fatalf("crawl: %v", err)
	}
	if _, list := up.counts(); list != 1 {
		t.Fatalf("listing calls = %d, want exactly 1 traversal", list)
	}
}

// Cancelling a share while a page is in flight must discard its staging and
// leave no rows behind, so a later clear cannot be undone by a late write.
func TestCacheExecutorCancelDiscardsStaging(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setBefore(func(shareID, parent, page string) {
		if parent == "" && page == "p2" {
			once.Do(func() { close(entered) })
			<-release
		}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "取消", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.Start(deps)
	t.Cleanup(c.Stop)
	c.Ensure(deps, 1000, "S1", true)

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the crawl never reached page two")
	}
	c.CancelShare(1000, "S1")
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if n, err := st.CountActiveCacheJobs(ctx, 1000, "S1"); err == nil && n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the canceled job never settled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, _, err := st.GetShareCacheDir(ctx, 1000, "S1", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a canceled crawl wrote a directory: %v", err)
	}
	// A clear is not an indexing failure: nothing may surface on the share's
	// state row.
	if state, err := st.GetShareCacheState(ctx, 1000, "S1"); err == nil && (state.Error != "" || state.ErrorKind != "") {
		t.Fatalf("canceled crawl recorded error %q/%q", state.ErrorKind, state.Error)
	}
}

// claimStagedCacheJob seeds a favourite, enqueues and claims its root task and
// stages one page, so the failure/cancellation paths have durable state to
// preserve or discard.
func claimStagedCacheJob(t *testing.T, st *store.Store, uid int, shareID string) (store.CacheJob, store.CacheJobCheckpoint) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, uid, shareID, "测试", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if _, err := st.EnqueueCacheJob(ctx, store.CacheJob{UID: uid, ShareID: shareID, Priority: 0}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	job, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	cp := store.CacheJobCheckpoint{PageToken: "p2", PagesDone: 1, EntriesDone: 1}
	if err := st.StageCacheJobPage(ctx, job, []store.ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "a.bin", Kind: "drive#file", Size: 1},
	}, cp); err != nil {
		t.Fatalf("stage: %v", err)
	}
	return job, cp
}

// A worker shutdown is not an indexing failure: the task goes back to pending
// with its checkpoint and staging, ready for the next process to resume.
func TestFailJobReleasesOnShutdownInsteadOfRecordingFailure(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	c := newShareCacheCrawler()
	c.mu.Lock()
	c.store = st
	c.mu.Unlock()

	job, cp := claimStagedCacheJob(t, st, 1000, "S1")
	shareCtx, cancel := context.WithCancelCause(context.Background())
	cancel(errShareCacheStopped)
	if err := c.failJob(ctx, shareCtx, deps, job, errors.New("boom"), time.Now(), cp, 1); err != nil {
		t.Fatalf("failJob: %v", err)
	}

	after, err := st.CacheJobByID(ctx, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if after.State != store.CacheJobPending {
		t.Fatalf("state = %s, want pending after shutdown", after.State)
	}
	if after.Checkpoint.PageToken != "p2" || after.Checkpoint.PagesDone != 1 {
		t.Fatalf("checkpoint = %+v, want the staged first page", after.Checkpoint)
	}
	if n, err := st.CacheJobStageCount(ctx, job.ID); err != nil || n != 1 {
		t.Fatalf("staged rows = %d err=%v, want 1 preserved", n, err)
	}
	if state, err := st.GetShareCacheState(ctx, 1000, "S1"); err == nil && (state.Error != "" || state.ErrorKind != "") {
		t.Fatalf("shutdown recorded failure %q/%q", state.ErrorKind, state.Error)
	}
}

// A user clear retires the task and its staging without recording a failure.
func TestFailJobCancelsOnUserClear(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	c := newShareCacheCrawler()
	c.mu.Lock()
	c.store = st
	c.mu.Unlock()

	job, cp := claimStagedCacheJob(t, st, 1000, "S1")
	shareCtx, cancel := context.WithCancelCause(context.Background())
	cancel(errShareCacheUserCanceled)
	if err := c.failJob(ctx, shareCtx, deps, job, errors.New("boom"), time.Now(), cp, 1); err != nil {
		t.Fatalf("failJob: %v", err)
	}

	after, err := st.CacheJobByID(ctx, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if after.State != store.CacheJobCanceled {
		t.Fatalf("state = %s, want canceled", after.State)
	}
	if n, err := st.CacheJobStageCount(ctx, job.ID); err != nil || n != 0 {
		t.Fatalf("staged rows = %d err=%v, want 0", n, err)
	}
	if state, err := st.GetShareCacheState(ctx, 1000, "S1"); err == nil && (state.Error != "" || state.ErrorKind != "") {
		t.Fatalf("user clear recorded failure %q/%q", state.ErrorKind, state.Error)
	}
}

// A real failure still lands on the job and the share state, and now leaves a
// structured log line: the database used to be the only explanation.
func TestFailJobRecordsRealFailureAndLogsIt(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	var logBuf bytes.Buffer
	deps.Logger = slog.New(slog.NewTextHandler(&logBuf, nil))
	c := newShareCacheCrawler()
	c.mu.Lock()
	c.store = st
	c.mu.Unlock()

	job, cp := claimStagedCacheJob(t, st, 1000, "S1")
	cause := &pikpak.TransportError{Err: io.ErrUnexpectedEOF}
	if err := c.failJob(ctx, context.Background(), deps, job, cause, time.Now(), cp, 1); err != nil {
		t.Fatalf("failJob: %v", err)
	}

	after, err := st.CacheJobByID(ctx, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if after.LastError == "" || after.LastErrorKind != string(shareCacheFailNetwork) {
		t.Fatalf("job error = %q/%q, want network", after.LastErrorKind, after.LastError)
	}
	if n, err := st.CacheJobStageCount(ctx, job.ID); err != nil || n != 0 {
		t.Fatalf("staged rows = %d err=%v, want 0", n, err)
	}
	state, err := st.GetShareCacheState(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.ErrorKind != string(shareCacheFailNetwork) || state.Error == "" {
		t.Fatalf("state error = %q/%q, want network", state.ErrorKind, state.Error)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "job_id=") || !strings.Contains(logged, "error_kind=network") {
		t.Fatalf("failure log = %q, want job_id and error_kind", logged)
	}
}

// Stopping the worker mid-page must keep the committed checkpoint: the next
// process resumes at page two instead of re-listing page one, and the
// interruption is not recorded as a failure.
func TestCacheExecutorShutdownKeepsCheckpoint(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	var listed []string
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setBefore(func(shareID, parent, page string) {
		mu.Lock()
		listed = append(listed, parent+"/"+page)
		mu.Unlock()
		if parent == "" && page == "p2" {
			once.Do(func() { close(entered) })
			<-release
		}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "停机", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.Start(deps)
	c.Ensure(deps, 1000, "S1", true)

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the crawl never reached page two")
	}

	stopped := make(chan struct{})
	go func() {
		c.Stop()
		close(stopped)
	}()
	// Wait until the cancellation reached the executor and the task was
	// released, then let the blocked test handler finish.
	deadline := time.Now().Add(5 * time.Second)
	for {
		job, err := st.CacheJobByID(ctx, activeRootJobID(t, st, 1000, "S1"))
		if err == nil && job.State == store.CacheJobPending {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("the stopped task was never released")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return")
	}

	jobs, err := st.ListActiveCacheJobs(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("jobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("active jobs = %d, want the released root", len(jobs))
	}
	if jobs[0].State != store.CacheJobPending || jobs[0].Checkpoint.PagesDone != 1 || jobs[0].Checkpoint.PageToken != "p2" {
		t.Fatalf("released job = %s %+v, want pending after page one", jobs[0].State, jobs[0].Checkpoint)
	}
	if state, err := st.GetShareCacheState(ctx, 1000, "S1"); err == nil && state.Error != "" {
		t.Fatalf("shutdown recorded error %q", state.Error)
	}

	// A fresh process picks the task up and continues from page two.
	c2 := newShareCacheCrawler()
	deps.ShareCache = c2
	c2.Start(deps)
	t.Cleanup(c2.Stop)
	waitForCrawlerIdle(t, c2, deps, 1000, "S1")

	mu.Lock()
	pageOne, pages := 0, fmt.Sprintf("%v", listed)
	for _, call := range listed {
		if call == "/" {
			pageOne++
		}
	}
	mu.Unlock()
	if pageOne != 1 {
		t.Fatalf("page one listed %d times, want 1 (resume must start at page two); pages %s", pageOne, pages)
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, "S1", "")
	if err != nil || !dir.Complete || len(rows) != 3 {
		t.Fatalf("root after resume = complete %v rows %d err %v, want complete/3", dir.Complete, len(rows), err)
	}
}

// A shutdown that lands inside a staging write must persist the last checkpoint
// the store actually committed. The in-memory checkpoint already points at the
// next page by then, and releasing that would make the resume skip the page
// whose transaction rolled back.
func TestCacheExecutorShutdownDuringStageKeepsCommittedCheckpoint(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "停机", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.mu.Lock()
	c.store = st
	c.mu.Unlock()

	oldStage := shareCacheStagePage
	t.Cleanup(func() { shareCacheStagePage = oldStage })
	calls := 0
	shareCacheStagePage = func(stageCtx context.Context, d Deps, job store.CacheJob, entries []store.ShareCacheEntry, cp store.CacheJobCheckpoint) error {
		calls++
		if calls == 2 {
			// Stop() cancels the share context; the stage transaction that
			// follows is rolled back.
			c.mu.Lock()
			if cancel, ok := c.cancels[shareCacheKey(job.UID, job.ShareID)]; ok {
				cancel(errShareCacheStopped)
			}
			c.mu.Unlock()
			return context.Canceled
		}
		return d.Store.StageCacheJobPage(stageCtx, job, entries, cp)
	}
	c.enqueue(deps, store.CacheJob{UID: 1000, ShareID: "S1", Priority: 0})
	job, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	c.executeJob(ctx, deps, job)

	after, err := st.CacheJobByID(ctx, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if after.State != store.CacheJobPending {
		t.Fatalf("state = %s, want pending after shutdown", after.State)
	}
	if after.Checkpoint.PagesDone != 1 || after.Checkpoint.PageToken != "p2" {
		t.Fatalf("released checkpoint = %+v, want the committed first page (p2, 1)", after.Checkpoint)
	}
	if n, err := st.CacheJobStageCount(ctx, job.ID); err != nil || n != 2 {
		t.Fatalf("staged rows = %d err=%v, want the committed first page's 2 entries", n, err)
	}
}

// activeRootJobID returns the id of the share's active root task.
func activeRootJobID(t *testing.T, st *store.Store, uid int, shareID string) int64 {
	t.Helper()
	jobs, err := st.ListActiveCacheJobs(context.Background(), uid, shareID)
	if err != nil || len(jobs) == 0 {
		t.Fatalf("active jobs: %v %d", err, len(jobs))
	}
	return jobs[0].ID
}

// The window between "no active jobs" and the final cancel is where a new
// executor can take over the share. It must keep the context it inherited,
// and the last executor out still reclaims it.
func TestReleaseShareKeepsContextOfNewExecutor(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	_, st := newCrawlerTestDeps(t, up.srv.URL)
	c := newShareCacheCrawler()
	c.mu.Lock()
	c.store = st
	c.mu.Unlock()

	key := shareCacheKey(1000, "S1")
	shareCtx, cancel := context.WithCancelCause(context.Background())
	c.mu.Lock()
	c.shareCtxs[key] = shareCtx
	c.cancels[key] = cancel
	c.shareActive[key] = 1
	c.mu.Unlock()

	oldProbe := shareCacheReleaseAfterCount
	t.Cleanup(func() { shareCacheReleaseAfterCount = oldProbe })
	tookOver := false
	shareCacheReleaseAfterCount = func() {
		// A new executor claims the same share after the count saw zero.
		c.mu.Lock()
		c.shareActive[key]++
		tookOver = c.shareCtxs[key] == shareCtx
		c.mu.Unlock()
	}
	c.releaseShare(1000, "S1")
	if !tookOver {
		t.Fatal("the new executor did not see the share context")
	}
	if shareCtx.Err() != nil {
		t.Fatal("a new executor inherited a canceled share context")
	}
	c.mu.Lock()
	_, kept := c.shareCtxs[key]
	c.mu.Unlock()
	if !kept {
		t.Fatal("releaseShare dropped the context of a running executor")
	}

	// The last executor out reclaims the context.
	shareCacheReleaseAfterCount = nil
	c.releaseShare(1000, "S1")
	if !errors.Is(context.Cause(shareCtx), errShareCacheShareReleased) {
		t.Fatalf("final release cause = %v, want share released", context.Cause(shareCtx))
	}
	c.mu.Lock()
	_, kept = c.shareCtxs[key]
	_, active := c.shareActive[key]
	c.mu.Unlock()
	if kept || active {
		t.Fatalf("final release left context=%v active=%v", kept, active)
	}
}

// The rollback switch stops the queue without touching the synchronous path.
func TestCacheJobsOffCreatesNoWork(t *testing.T) {
	t.Setenv(shareCacheJobsEnv, "off")
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "关闭", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.Ensure(deps, 1000, "S1", true)
	c.EnsureDue(deps, 1000)
	if n, err := st.CountActiveCacheJobs(ctx, 1000, "S1"); err != nil || n != 0 {
		t.Fatalf("active jobs with the queue off = %d err=%v, want 0", n, err)
	}
}

// A resumed share walks only what is missing: Complete, fresh directories are
// skipped, but they still expand their child folders so an unvisited
// descendant is discovered and fetched exactly once.
func TestCacheResumeFetchesOnlyMissingDirs(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VOcache", "资料合集", "7f3a"); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}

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

	stamp := cacheStamp(time.Now())
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VOcache", IndexedAt: stamp, AttemptedAt: stamp,
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.Start(deps)
	t.Cleanup(c.Stop)
	_, before := up.counts()
	c.Ensure(deps, 1000, "VOcache", false)
	time.Sleep(50 * time.Millisecond)
	if _, now := up.counts(); now != before {
		t.Fatalf("a fresh index was crawled without force: %d -> %d", before, now)
	}

	c.Resume(deps, 1000, "VOcache")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if n, err := st.CountActiveCacheJobs(ctx, 1000, "VOcache"); err == nil && n == 0 {
			if _, list := up.counts(); list > before {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("resume never fetched the missing directory")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, list := up.counts(); list != before+1 {
		t.Fatalf("resume listed %d directories, want 1 (only the missing C)", list-before)
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, "VOcache", "C")
	if err != nil || !dir.Complete || len(rows) != 1 || rows[0].ID != "f3" {
		t.Fatalf("C after resume: complete=%v rows=%+v err=%v", dir.Complete, rows, err)
	}
}

// Failure policy windows are unchanged by the queue rewrite. Jitter is pinned
// off here so the base windows stay exact; the jitter itself has its own test.
func TestShareCacheFailurePolicy(t *testing.T) {
	prevJitter := shareCacheFailureJitter
	shareCacheFailureJitter = func(d time.Duration) time.Duration { return d }
	t.Cleanup(func() { shareCacheFailureJitter = prevJitter })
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
		{"truncated transport", &pikpak.TransportError{Err: io.ErrUnexpectedEOF},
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

// While a directory is being staged page by page, browsing the cache and
// searching it must not queue behind the writer. The private cache database
// has one write connection and four read-only connections, so this pins the
// split's promise at the scheduler/executor level.
func TestShareCacheBrowseStaysResponsiveWhileCrawling(t *testing.T) {
	if raceBuild {
		t.Skip("timing thresholds are not meaningful under the race detector")
	}
	oldPages, oldBudget := shareCacheClaimPages, shareCacheClaimBudget
	shareCacheClaimPages, shareCacheClaimBudget = 100000, time.Hour
	t.Cleanup(func() { shareCacheClaimPages, shareCacheClaimBudget = oldPages, oldBudget })

	const pages = 30
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		if parent == "" {
			return map[string]any{"files": []map[string]any{
				{"id": "big", "name": "大目录", "kind": "drive#folder"},
			}}
		}
		time.Sleep(500 * time.Microsecond)
		files := make([]map[string]any, 0, 100)
		for i := 0; i < 100; i++ {
			files = append(files, map[string]any{
				"id": fmt.Sprintf("b-%s-%03d", page, i), "name": fmt.Sprintf("b-%s-%03d.bin", page, i),
				"kind": "drive#file", "size": "1",
			})
		}
		next := ""
		if page == "" {
			next = "p1"
		} else {
			n, _ := strconv.Atoi(page[1:])
			if n < pages-1 {
				next = fmt.Sprintf("p%d", n+1)
			}
		}
		return map[string]any{"files": files, "next_page_token": next}
	})
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "S1", "压测", ""); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	// A regular directory to browse and search while the crawl writes.
	seed := make([]store.ShareCacheEntry, 0, 200)
	for i := 0; i < 200; i++ {
		seed = append(seed, store.ShareCacheEntry{
			ID: fmt.Sprintf("r-%03d", i), ParentID: "r", Name: fmt.Sprintf("needle 文件 %03d.mp4", i),
			Kind: "drive#file", Size: 1,
		})
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "S1", "r", time.Now(), true, seed); err != nil {
		t.Fatalf("seed browse dir: %v", err)
	}

	measure := func(iterations int) (browse, search time.Duration) {
		var browseDur, searchDur []time.Duration
		for i := 0; i < iterations; i++ {
			start := time.Now()
			if _, _, err := st.GetShareCacheDir(ctx, 1000, "S1", "r"); err != nil {
				t.Fatalf("browse: %v", err)
			}
			browseDur = append(browseDur, time.Since(start))
			start = time.Now()
			if _, _, _, _, err := st.SearchShareCache(ctx, 1000, "S1", "", "needle", 200); err != nil {
				t.Fatalf("search: %v", err)
			}
			searchDur = append(searchDur, time.Since(start))
		}
		return p95HTTP(browseDur), p95HTTP(searchDur)
	}
	idleBrowse, idleSearch := measure(200)

	c := newShareCacheCrawler()
	deps.ShareCache = c
	c.mu.Lock()
	c.store = st
	c.mu.Unlock()
	if _, err := st.EnqueueCacheJob(ctx, store.CacheJob{UID: 1000, ShareID: "S1", FolderID: "big", Priority: 0}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	job, ok, err := st.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	entered := make(chan struct{})
	go func() {
		c.executeJob(ctx, deps, job)
		close(entered)
	}()
	// Give the executor a moment to stage its first pages, then measure while
	// it keeps writing in the background.
	time.Sleep(30 * time.Millisecond)
	duringBrowse, duringSearch := measure(200)
	<-entered

	if duringBrowse > idleBrowse*2+25*time.Millisecond {
		t.Fatalf("browse p95 under crawl = %v, idle = %v (want <= 2x + 25ms noise floor)", duringBrowse, idleBrowse)
	}
	if duringSearch > idleSearch*2+25*time.Millisecond {
		t.Fatalf("search p95 under crawl = %v, idle = %v (want <= 2x + 25ms noise floor)", duringSearch, idleSearch)
	}
	t.Logf("browse p95 idle=%v crawl=%v; search p95 idle=%v crawl=%v",
		idleBrowse, duringBrowse, idleSearch, duringSearch)
}

func p95HTTP(values []time.Duration) time.Duration {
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

// waitForCrawlerIdle waits until both the in-memory progress and the durable
// queue are empty for the share.
func waitForCrawlerIdle(t *testing.T, c *shareCacheCrawler, deps Deps, uid int, shareID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		n, _ := deps.Store.CountActiveCacheJobs(context.Background(), uid, shareID)
		if _, running := c.Progress(uid, shareID); !running && n == 0 {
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
