package httpapi

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

func deleteJSON(t *testing.T, h http.Handler, path, uid string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	if uid != "" {
		req.Header.Set("X-Trim-Userid", uid)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec, body
}

func TestShareCacheSearchAllFavorites(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	at := time.Now()

	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite 1: %v", err)
	}
	if _, err := st.AddShareFavorite(ctx, 1000, "VO2", "Share Two", ""); err != nil {
		t.Fatalf("add favorite 2: %v", err)
	}
	seed := map[string][]store.ShareCacheEntry{
		"VO1": {{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"}},
		"VO2": {{ID: "f2", ParentID: "", Name: "needle two.mp4", Kind: "drive#file"}},
		// Cached but not favourited: the favourite-wide search must not show it.
		"VO3": {{ID: "f3", ParentID: "", Name: "needle hidden.mp4", Kind: "drive#file"}},
	}
	for share, entries := range seed {
		if _, err := st.ReplaceShareCacheDir(ctx, 1000, share, "", at, true, entries); err != nil {
			t.Fatalf("replace %s: %v", share, err)
		}
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "d1", at, true, []store.ShareCacheEntry{
		{ID: "f1", ParentID: "d1", Name: "needle one.mp4", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace VO1 subtree: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/search?q=needle", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%v", rec.Code, body)
	}
	if body["total"] != float64(2) || body["truncated"] != false {
		t.Fatalf("total/truncated = %v/%v", body["total"], body["truncated"])
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", body["items"])
	}

	byShare := map[string]map[string]any{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		byShare[item["share_id"].(string)] = item
	}
	if _, ok := byShare["VO3"]; ok {
		t.Fatalf("unfavourited share leaked into search: %v", body["items"])
	}
	one, ok := byShare["VO1"]
	if !ok {
		t.Fatalf("missing VO1 hit: %v", body["items"])
	}
	if one["share_title"] != "Share One" || one["file_id"] != "f1" || one["name"] != "needle one.mp4" {
		t.Fatalf("VO1 item = %v", one)
	}
	path, _ := one["path"].([]any)
	if len(path) != 1 {
		t.Fatalf("VO1 path = %v", one["path"])
	}
	node, _ := path[0].(map[string]any)
	if node["id"] != "d1" || node["name"] != "Sub" {
		t.Fatalf("VO1 path node = %v", node)
	}
}

func TestShareCacheSearchSubtree(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	at := time.Now()
	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}

	for _, step := range []struct {
		folder  string
		entries []store.ShareCacheEntry
	}{
		{"", []store.ShareCacheEntry{
			{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"},
			{ID: "r1", ParentID: "", Name: "root-needle.txt", Kind: "drive#file"},
		}},
		{"d1", []store.ShareCacheEntry{
			{ID: "d2", ParentID: "d1", Name: "Grand", Kind: "drive#folder"},
			{ID: "c1", ParentID: "d1", Name: "child-needle.txt", Kind: "drive#file"},
		}},
		{"d2", []store.ShareCacheEntry{
			{ID: "g1", ParentID: "d2", Name: "needle a.txt", Kind: "drive#file"},
			{ID: "g2", ParentID: "d2", Name: "needle b.txt", Kind: "drive#file"},
			{ID: "g3", ParentID: "d2", Name: "zzz.txt", Kind: "drive#file"},
		}},
	} {
		if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", step.folder, at, true, step.entries); err != nil {
			t.Fatalf("replace %q: %v", step.folder, err)
		}
	}

	rec, body := getJSON(t, h, "/api/share-cache/search?share_id=VO1&folder_id=d2&q=needle", "1000")
	if rec.Code != http.StatusOK || body["total"] != float64(2) || body["local_total"] != float64(2) {
		t.Fatalf("status = %d total = %v local = %v body=%v", rec.Code, body["total"], body["local_total"], body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", body["items"])
	}
	first, _ := items[0].(map[string]any)
	path, _ := first["path"].([]any)
	if len(path) != 2 {
		t.Fatalf("path = %v", first["path"])
	}
	tail, _ := path[1].(map[string]any)
	if tail["id"] != "d2" || tail["name"] != "Grand" {
		t.Fatalf("path tail = %v", tail)
	}

	// A subtree hit below the current folder keeps local_total at zero, which
	// is how the browser tells "本层无匹配" from "子树无匹配".
	rec, body = getJSON(t, h, "/api/share-cache/search?share_id=VO1&folder_id=d1&q=needle", "1000")
	if rec.Code != http.StatusOK || body["total"] != float64(3) || body["local_total"] != float64(1) {
		t.Fatalf("d1 total/local = %v/%v body=%v", body["total"], body["local_total"], body)
	}
	rec, body = getJSON(t, h, "/api/share-cache/search?share_id=VO1&folder_id=d1&q=zzz", "1000")
	if rec.Code != http.StatusOK || body["total"] != float64(1) || body["local_total"] != float64(0) {
		t.Fatalf("descendant-only total/local = %v/%v body=%v", body["total"], body["local_total"], body)
	}

	// limit is clamped and limit+1 still reports truncation.
	_, limited := getJSON(t, h, "/api/share-cache/search?share_id=VO1&folder_id=d2&q=needle&limit=1", "1000")
	limitedItems, _ := limited["items"].([]any)
	if len(limitedItems) != 1 || limited["total"] != float64(2) || limited["truncated"] != true {
		t.Fatalf("limited = %v", limited)
	}

	// Single-share search does not require the share to be favourited.
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO9", "", at, true, []store.ShareCacheEntry{
		{ID: "n1", ParentID: "", Name: "needle nine.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace VO9: %v", err)
	}
	rec, body = getJSON(t, h, "/api/share-cache/search?share_id=VO9&q=needle", "1000")
	if rec.Code != http.StatusOK || body["total"] != float64(1) {
		t.Fatalf("VO9 = %d %v", rec.Code, body)
	}

	// An empty query short-circuits to the empty page.
	rec, body = getJSON(t, h, "/api/share-cache/search?q=%20%20", "1000")
	empty, _ := body["items"].([]any)
	if rec.Code != http.StatusOK || len(empty) != 0 || body["total"] != float64(0) || body["truncated"] != false {
		t.Fatalf("empty query = %d %v", rec.Code, body)
	}
}

func TestShareCacheSearchLimitClampAndOperators(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	entries := make([]store.ShareCacheEntry, 0, 501)
	for i := 0; i < 501; i++ {
		entries = append(entries, store.ShareCacheEntry{
			ID: fmt.Sprintf("f%03d", i), Name: fmt.Sprintf("clamp %03d.txt", i), Kind: "drive#file",
		})
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "", time.Now(), true, entries); err != nil {
		t.Fatalf("replace: %v", err)
	}

	// limit is capped at 500, and the bounded total reports the floor.
	rec, body := getJSON(t, h, "/api/share-cache/search?share_id=VO1&q=clamp&limit=1000", "1000")
	items, _ := body["items"].([]any)
	if rec.Code != http.StatusOK || len(items) != 500 || body["total"] != float64(500) || body["truncated"] != true {
		t.Fatalf("clamped search = %d items=%d body=%v", rec.Code, len(items), body)
	}

	// A query of only operators has nothing to match and short-circuits.
	rec, body = getJSON(t, h, "/api/share-cache/search?share_id=VO1&q=%26%7C", "1000")
	items, _ = body["items"].([]any)
	if rec.Code != http.StatusOK || len(items) != 0 || body["total"] != float64(0) || body["truncated"] != false {
		t.Fatalf("operator-only query = %d %v", rec.Code, body)
	}
}

func TestShareCacheStatusReportsProgressAndTotals(t *testing.T) {
	deps, st, crawler := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()

	renamed, err := st.AddShareFavorite(ctx, 1000, "VO1", "原始标题", "")
	if err != nil {
		t.Fatalf("add favorite 1: %v", err)
	}
	if _, err := st.RenameShareFavorite(ctx, 1000, renamed.ID, "显示名"); err != nil {
		t.Fatalf("rename favorite: %v", err)
	}
	if _, err := st.AddShareFavorite(ctx, 1000, "VO2", "第二分享", ""); err != nil {
		t.Fatalf("add favorite 2: %v", err)
	}
	// Saved without any local title: the indexed state title is the only name
	// available, and the status route must fall through to it.
	if _, err := st.AddShareFavorite(ctx, 1000, "VO3", "", ""); err != nil {
		t.Fatalf("add favorite 3: %v", err)
	}

	stamp := "2026-12-08T12:00:00Z"
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO1", Title: "原始标题", Owner: "张三",
		IndexedAt: stamp, AttemptedAt: stamp,
		Dirs: 3, Entries: 9, Truncated: true, Error: "boom",
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO3", Title: "索引标题", AttemptedAt: stamp,
	}); err != nil {
		t.Fatalf("put state 3: %v", err)
	}

	crawler.mu.Lock()
	crawler.progress[shareCacheKey(1000, "VO1")] = shareCacheProgress{Crawling: true, FoldersDone: 3, EntriesDone: 9}
	crawler.mu.Unlock()
	defer func() {
		crawler.mu.Lock()
		delete(crawler.progress, shareCacheKey(1000, "VO1"))
		crawler.mu.Unlock()
	}()

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("items = %v", body["items"])
	}
	byShare := map[string]map[string]any{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		byShare[item["share_id"].(string)] = item
	}
	one := byShare["VO1"]
	for key, want := range map[string]any{
		"share_title": "显示名", "owner": "张三",
		"indexed_at": stamp, "attempted_at": stamp,
		"dirs": float64(3), "entries": float64(9),
		"truncated": true, "error": "boom",
		"crawling": true, "folders_done": float64(3), "entries_done": float64(9),
	} {
		if one[key] != want {
			t.Fatalf("VO1 %s = %v, want %v (item %v)", key, one[key], want, one)
		}
	}
	two := byShare["VO2"]
	for key, want := range map[string]any{
		"share_title": "第二分享", "owner": "",
		"indexed_at": "", "attempted_at": "",
		"dirs": float64(0), "entries": float64(0),
		"truncated": false, "error": "",
		"crawling": false, "folders_done": float64(0), "entries_done": float64(0),
	} {
		if two[key] != want {
			t.Fatalf("VO2 %s = %v, want %v (item %v)", key, two[key], want, two)
		}
	}
	// Empty local titles fall through to the title the crawl recorded.
	if three := byShare["VO3"]; three["share_title"] != "索引标题" {
		t.Fatalf("VO3 share_title = %v, want the indexed state title", three["share_title"])
	}

	totals, _ := body["totals"].(map[string]any)
	if totals["shares"] != float64(1) || totals["dirs"] != float64(3) || totals["entries"] != float64(9) {
		t.Fatalf("totals = %v, want the maintained aggregate of indexed shares only", totals)
	}
}

// TestShareCacheStatusAllIncludesCachedNonFavorite pins the cache manager's
// listing: the default status keeps its favourite-only contract, while all=1
// adds imported shares whose rows exist without a favourite.
func TestShareCacheStatusAllIncludesCachedNonFavorite(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	at := time.Now()

	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "收藏分享", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO2", "", at, true, []store.ShareCacheEntry{
		{ID: "f2", Name: "imported.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace imported root: %v", err)
	}
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO2", Title: "导入分享", IndexedAt: at.Format(time.RFC3339Nano),
		Dirs: 1, Entries: 1,
	}); err != nil {
		t.Fatalf("put imported state: %v", err)
	}
	// An attempt that never indexed anything is not a cache and must not be
	// listed as one.
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO4", AttemptedAt: at.Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("put empty state: %v", err)
	}
	// A crawl interrupted before it could write a state row leaves only
	// directory rows; without a title or totals it is not a listed cache.
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO5", "", at, true, nil); err != nil {
		t.Fatalf("replace orphan root: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%v", rec.Code, body)
	}
	if items, _ := body["items"].([]any); len(items) != 1 {
		t.Fatalf("default status items = %v, want favourites only", body["items"])
	}

	rec, body = getJSON(t, h, "/api/share-cache/status?all=1", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("all status = %d body=%v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("all status items = %v, want favourite plus imported", body["items"])
	}
	byShare := map[string]map[string]any{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		byShare[item["share_id"].(string)] = item
	}
	if len(byShare) != 2 {
		t.Fatalf("all status shares = %v, want VO1 and VO2 only", byShare)
	}
	if byShare["VO1"]["favorited"] != true {
		t.Fatalf("VO1 favorited = %v, want true", byShare["VO1"]["favorited"])
	}
	imported := byShare["VO2"]
	for key, want := range map[string]any{
		"favorited": false, "share_title": "导入分享",
		"dirs": float64(1), "entries": float64(1),
	} {
		if imported[key] != want {
			t.Fatalf("VO2 %s = %v, want %v (item %v)", key, imported[key], want, imported)
		}
	}
}

// TestShareCacheClearOneShareKeepsOthers pins a per-share clear: only that
// share's rows and favourite stats go, its crawl is cancelled, and the rest
// of the cache is untouched.
func TestShareCacheClearOneShareKeepsOthers(t *testing.T) {
	deps, st, crawler := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	at := time.Now()

	for _, shareID := range []string{"VO1", "VO2"} {
		fav, err := st.AddShareFavorite(ctx, 1000, shareID, shareID, "")
		if err != nil {
			t.Fatalf("add favorite %s: %v", shareID, err)
		}
		if err := st.UpdateShareFavoriteMeta(ctx, 1000, fav.ID, store.ShareFavoriteMeta{
			FileCount: 5, TotalSize: 99, StatsAt: "2026-12-08T12:00:00Z",
		}); err != nil {
			t.Fatalf("count favorite %s: %v", shareID, err)
		}
		if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
			ShareID: shareID, IndexedAt: at.Format(time.RFC3339Nano),
		}); err != nil {
			t.Fatalf("put state %s: %v", shareID, err)
		}
		if _, err := st.ReplaceShareCacheDir(ctx, 1000, shareID, "", at, true, []store.ShareCacheEntry{
			{ID: shareID + "-f", Name: "a.txt", Kind: "drive#file"},
		}); err != nil {
			t.Fatalf("replace %s: %v", shareID, err)
		}
	}
	// Imported rows with no favourite must survive a clear of another share.
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO3", Title: "导入分享", IndexedAt: at.Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("put imported state: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO3", "", at, true, []store.ShareCacheEntry{
		{ID: "f3", Name: "imported.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace imported root: %v", err)
	}

	cancelled := false
	crawler.mu.Lock()
	crawler.cancels[shareCacheKey(1000, "VO1")] = func(error) { cancelled = true }
	crawler.mu.Unlock()

	rec, body := deleteJSON(t, h, "/api/share-cache?share_id=VO1", "1000")
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("clear one = %d %v", rec.Code, body)
	}
	if !cancelled {
		t.Fatal("per-share clear did not cancel that share's crawl")
	}

	if _, _, err := st.GetShareCacheDir(ctx, 1000, "VO1", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("VO1 directory survived clear: %v", err)
	}
	for _, shareID := range []string{"VO2", "VO3"} {
		if _, _, err := st.GetShareCacheDir(ctx, 1000, shareID, ""); err != nil {
			t.Fatalf("%s directory after clearing VO1: %v", shareID, err)
		}
	}
	states, err := st.ListShareCacheStates(ctx, 1000)
	if err != nil {
		t.Fatalf("list states: %v", err)
	}
	if len(states) != 2 {
		t.Fatalf("states after clear = %v, want VO2 and VO3", states)
	}

	cleared, err := st.ShareFavoriteByShareID(ctx, 1000, "VO1")
	if err != nil || cleared.FileCount != -1 || cleared.TotalSize != 0 || cleared.StatsAt != "" {
		t.Fatalf("VO1 stats after clear = %+v err=%v", cleared, err)
	}
	kept, err := st.ShareFavoriteByShareID(ctx, 1000, "VO2")
	if err != nil || kept.FileCount != 5 || kept.TotalSize != 99 || kept.StatsAt == "" {
		t.Fatalf("VO2 stats after clear = %+v err=%v", kept, err)
	}
}

// waitForShareCacheIdle waits until the crawler has no queued or running job
// for the named shares. Ensure installs the progress entry synchronously, so
// a job can never be missed between the POST response and this poll.
func waitForShareCacheIdle(t *testing.T, crawler *shareCacheCrawler, uid int, shareIDs ...string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		busy := false
		for _, shareID := range shareIDs {
			if _, ok := crawler.Progress(uid, shareID); ok {
				busy = true
			}
			crawler.mu.Lock()
			st := crawler.store
			crawler.mu.Unlock()
			if st != nil {
				if n, err := st.CountActiveCacheJobs(context.Background(), uid, shareID); err == nil && n > 0 {
					busy = true
				}
			}
		}
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("share cache crawl never finished for %v", shareIDs)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestShareCacheRebuildEnqueuesForce(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, crawler := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)
	ctx := context.Background()
	stamp := time.Now().UTC().Format(time.RFC3339Nano)

	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	// A fresh indexed state means an unforced Ensure would skip the share;
	// the route must force it.
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO1", IndexedAt: stamp, AttemptedAt: stamp,
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	baseOpen, baseList := up.counts()
	rec, body := postJSON(t, h, "/api/share-cache/rebuild", "1000", `{"share_id":"VO1"}`)
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("single rebuild = %d %v", rec.Code, body)
	}
	waitForShareCacheIdle(t, crawler, 1000, "VO1")
	if open, list := up.counts(); open == baseOpen && list == baseList {
		t.Fatalf("forced single rebuild made no upstream call: open=%d list=%d", open, list)
	}

	// Without share_id every favourite is forced.
	if _, err := st.AddShareFavorite(ctx, 1000, "VO2", "Share Two", ""); err != nil {
		t.Fatalf("add favorite 2: %v", err)
	}
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO2", IndexedAt: stamp, AttemptedAt: stamp,
	}); err != nil {
		t.Fatalf("put state 2: %v", err)
	}
	beforeAll := map[string]string{}
	for _, shareID := range []string{"VO1", "VO2"} {
		state, err := st.GetShareCacheState(ctx, 1000, shareID)
		if err != nil {
			t.Fatalf("state %s before rebuild: %v", shareID, err)
		}
		beforeAll[shareID] = state.AttemptedAt
	}
	baseOpen, baseList = up.counts()
	rec, body = postJSON(t, h, "/api/share-cache/rebuild", "1000", `{}`)
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("all rebuild = %d %v", rec.Code, body)
	}
	waitForShareCacheIdle(t, crawler, 1000, "VO1", "VO2")
	if open, list := up.counts(); open == baseOpen && list == baseList {
		t.Fatalf("forced all rebuild made no upstream call: open=%d list=%d", open, list)
	}
	// Both favourites must have been crawled, not just the first one.
	for _, shareID := range []string{"VO1", "VO2"} {
		state, err := st.GetShareCacheState(ctx, 1000, shareID)
		if err != nil {
			t.Fatalf("state %s after rebuild: %v", shareID, err)
		}
		if state.AttemptedAt == beforeAll[shareID] {
			t.Fatalf("share %s was not re-crawled: attempted_at still %s", shareID, state.AttemptedAt)
		}
	}
}

func TestShareCacheClearCancelsAndResetsStats(t *testing.T) {
	deps, st, crawler := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	at := time.Now()

	fav, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share", "")
	if err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if err := st.UpdateShareFavoriteMeta(ctx, 1000, fav.ID, store.ShareFavoriteMeta{
		FileCount: 5, TotalSize: 99, StatsAt: "2026-12-08T12:00:00Z",
	}); err != nil {
		t.Fatalf("count favorite: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []store.ShareCacheEntry{
		{ID: "f1", Name: "a.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO1", IndexedAt: at.Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	crawler.mu.Lock()
	beforeGen := crawler.generations[1000]
	crawler.mu.Unlock()

	rec, body := deleteJSON(t, h, "/api/share-cache", "1000")
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("clear = %d %v", rec.Code, body)
	}

	crawler.mu.Lock()
	afterGen := crawler.generations[1000]
	crawler.mu.Unlock()
	if afterGen <= beforeGen {
		t.Fatalf("clear did not advance the crawl generation: %d -> %d", beforeGen, afterGen)
	}

	shares, dirs, entries, err := st.CountShareCache(ctx, 1000)
	if err != nil || shares != 0 || dirs != 0 || entries != 0 {
		t.Fatalf("cache counts after clear = %d/%d/%d err=%v", shares, dirs, entries, err)
	}
	if _, _, err := st.GetShareCacheDir(ctx, 1000, "VO1", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("directory survived clear: %v", err)
	}
	if states, err := st.ListShareCacheStates(ctx, 1000); err != nil || len(states) != 0 {
		t.Fatalf("states after clear = %v err=%v", states, err)
	}

	got, err := st.ShareFavoriteByShareID(ctx, 1000, "VO1")
	if err != nil || got.FileCount != -1 || got.TotalSize != 0 || got.StatsAt != "" {
		t.Fatalf("favorite stats after clear = %+v err=%v", got, err)
	}
}

// exportShareCacheBody fetches the export and returns the recorder, the raw
// bytes, and the decoded document.
func exportShareCacheBody(t *testing.T, h http.Handler, uid string) (*httptest.ResponseRecorder, []byte, shareCacheExportDoc) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/share-cache/export", nil)
	req.Header.Set("X-Trim-Userid", uid)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	raw := rec.Body.Bytes()
	var doc shareCacheExportDoc
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("export body is not valid JSON: %v\n%s", err, raw)
		}
	}
	return rec, raw, doc
}

// TestShareCacheExportGzip pins the compressed export: a browser advertising
// gzip receives one, and its bytes still decode to the same document.
func TestShareCacheExportGzip(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)

	req := httptest.NewRequest(http.MethodGet, "/api/share-cache/export", nil)
	req.Header.Set("X-Trim-Userid", "1000")
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if got := rec.Header().Get("Vary"); got != "Accept-Encoding" {
		t.Fatalf("Vary = %q", got)
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	var doc shareCacheExportDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decompressed body is not the export document: %v\n%s", err, raw)
	}
	if doc.Format != shareCacheExportFormat || doc.Version != shareCacheExportVersion {
		t.Fatalf("export header = %+v", doc)
	}
}

// importShareCacheBody posts a raw export document and decodes the counters.
func importShareCacheBody(t *testing.T, h http.Handler, uid string, body []byte) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/share-cache/import", strings.NewReader(string(body)))
	req.Header.Set("X-Trim-Userid", uid)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func entriesByID(entries []store.ShareCacheEntry) map[string]store.ShareCacheEntry {
	out := make(map[string]store.ShareCacheEntry, len(entries))
	for _, e := range entries {
		out[e.ID] = e
	}
	return out
}

func TestShareCacheExportImportRoundTrip(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	stamp := "2026-12-08T12:00:00.123456789Z"
	fetched := time.Date(2026, 12, 8, 10, 0, 0, 123, time.UTC)

	for _, fav := range []struct{ shareID, title string }{{"VO1", "Share One"}, {"VO2", "Share Two"}} {
		if _, err := st.AddShareFavorite(ctx, 1000, fav.shareID, fav.title, ""); err != nil {
			t.Fatalf("add favorite %s: %v", fav.shareID, err)
		}
	}
	seed := []struct {
		shareID, folderID string
		entries           []store.ShareCacheEntry
	}{
		{"VO1", "", []store.ShareCacheEntry{
			{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"},
			{ID: "f1", ParentID: "", Name: "needle-one.mp4", Kind: "drive#file", Size: 123,
				Category: "video", MimeType: "video/mp4", ModifiedTime: "2026-01-01T00:00:00Z",
				Phase: "PHASE_TYPE_COMPLETE", Restored: true, Favorited: true},
		}},
		{"VO1", "d1", []store.ShareCacheEntry{
			{ID: "f2", ParentID: "d1", Name: "needle-two.mp4", Kind: "drive#file", Size: 456},
		}},
		{"VO2", "", []store.ShareCacheEntry{
			{ID: "f3", ParentID: "", Name: "needle-three.mp4", Kind: "drive#file", Size: 789},
		}},
	}
	for _, step := range seed {
		if _, err := st.ReplaceShareCacheDir(ctx, 1000, step.shareID, step.folderID, fetched, true, step.entries); err != nil {
			t.Fatalf("replace %s/%s: %v", step.shareID, step.folderID, err)
		}
	}
	for _, shareID := range []string{"VO1", "VO2"} {
		if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
			ShareID: shareID, Title: "title-" + shareID, Owner: "owner-" + shareID,
			IndexedAt: stamp, AttemptedAt: stamp,
		}); err != nil {
			t.Fatalf("put state %s: %v", shareID, err)
		}
	}

	rec, raw, doc := exportShareCacheBody(t, h, "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("export status = %d body=%s", rec.Code, raw)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	wantDisposition := fmt.Sprintf(`attachment; filename="share-cache-%s.json"`, time.Now().UTC().Format("20060102"))
	if got := rec.Header().Get("Content-Disposition"); got != wantDisposition {
		t.Fatalf("Content-Disposition = %q, want %q", got, wantDisposition)
	}
	if doc.Format != shareCacheExportFormat || doc.Version != 1 || doc.ExportedAt == "" {
		t.Fatalf("export header = %+v", doc)
	}
	if len(doc.Shares) != 2 {
		t.Fatalf("exported shares = %+v", doc.Shares)
	}
	if doc.Shares[0].ShareID != "VO1" || len(doc.Shares[0].Dirs) != 2 ||
		len(doc.Shares[0].Dirs[0].Items) != 2 || len(doc.Shares[0].Dirs[1].Items) != 1 {
		t.Fatalf("VO1 export shape = %+v", doc.Shares[0])
	}
	if doc.Shares[0].IndexedAt != stamp || doc.Shares[1].Title != "title-VO2" {
		t.Fatalf("export state fields = %+v / %+v", doc.Shares[0], doc.Shares[1])
	}

	// Clear the cache, then rebuild it purely from the exported bytes.
	if err := st.ClearShareCache(ctx, 1000); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if shares, dirs, entries, err := st.CountShareCache(ctx, 1000); err != nil || shares != 0 || dirs != 0 || entries != 0 {
		t.Fatalf("cache after clear = %d/%d/%d err=%v", shares, dirs, entries, err)
	}

	rec, out := importShareCacheBody(t, h, "1000", raw)
	if rec.Code != http.StatusOK {
		t.Fatalf("import status = %d body=%v", rec.Code, out)
	}
	for key, want := range map[string]float64{"shares": 2, "dirs": 3, "entries": 4, "skipped": 0} {
		if out[key] != want {
			t.Fatalf("import %s = %v, want %v (out %v)", key, out[key], want, out)
		}
	}

	root, rootEntries, err := st.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || !root.Complete || root.ItemCount != 2 {
		t.Fatalf("VO1 root = %+v err=%v", root, err)
	}
	rootByID := entriesByID(rootEntries)
	f1, ok := rootByID["f1"]
	if !ok {
		t.Fatalf("VO1 root entries = %+v", rootEntries)
	}
	if f1.Size != 123 || f1.Category != "video" || f1.MimeType != "video/mp4" ||
		f1.ModifiedTime != "2026-01-01T00:00:00Z" || f1.Phase != "PHASE_TYPE_COMPLETE" ||
		!f1.Restored || !f1.Favorited {
		t.Fatalf("f1 after round trip = %+v", f1)
	}
	if _, sub, err := st.GetShareCacheDir(ctx, 1000, "VO1", "d1"); err != nil || len(sub) != 1 || sub[0].ID != "f2" || sub[0].ParentID != "d1" {
		t.Fatalf("VO1 d1 after round trip = %+v err=%v", sub, err)
	}
	if _, two, err := st.GetShareCacheDir(ctx, 1000, "VO2", ""); err != nil || len(two) != 1 || two[0].ID != "f3" {
		t.Fatalf("VO2 after round trip = %+v err=%v", two, err)
	}

	for shareID, want := range map[string]struct {
		dirs, entries int64
	}{"VO1": {2, 3}, "VO2": {1, 1}} {
		stState, err := st.GetShareCacheState(ctx, 1000, shareID)
		if err != nil {
			t.Fatalf("state %s: %v", shareID, err)
		}
		if stState.IndexedAt != stamp || stState.AttemptedAt != stamp ||
			stState.Title != "title-"+shareID || stState.Owner != "owner-"+shareID ||
			stState.Dirs != want.dirs || stState.Entries != want.entries ||
			stState.Truncated || stState.Error != "" {
			t.Fatalf("state %s = %+v", shareID, stState)
		}
	}

	// The restored flag is computed from the relation table, not from the
	// imported cache column; seed the relation the import cannot carry.
	if err := st.PutShareFileCopy(ctx, 1000, store.ShareFileCopy{
		ShareID: "VO1", FileID: "f1", AccountID: "acct-a", CopyID: "df1",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}
	rec, body := getJSON(t, h, "/api/share-cache/search?q=needle", "1000")
	if rec.Code != http.StatusOK || body["total"] != float64(3) {
		t.Fatalf("search after import = %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	hit := shareItemByName(t, items, "needle-one.mp4")
	if hit == nil || hit["restored"] != true || hit["favorited"] != true || hit["size"] != float64(123) {
		t.Fatalf("search badge hit = %v", hit)
	}

	// A second export must describe exactly what was imported.
	_, _, docAgain := exportShareCacheBody(t, h, "1000")
	if !reflect.DeepEqual(docAgain.Shares, doc.Shares) {
		t.Fatalf("re-export differs:\n got %+v\nwant %+v", docAgain.Shares, doc.Shares)
	}
}

func TestShareCacheImportSkipsOlderDirs(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	newer := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	older := newer.Add(-time.Hour)

	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "", newer, true, []store.ShareCacheEntry{
		{ID: "keep", ParentID: "", Name: "keep.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("seed newer: %v", err)
	}

	doc := shareCacheExportDoc{
		Format: shareCacheExportFormat, Version: 1, ExportedAt: "2026-12-08T13:00:00Z",
		Shares: []shareCacheExportShare{{
			ShareID: "VO1", Title: "old", Owner: "old",
			IndexedAt: "2026-12-08T13:00:00Z",
			Dirs: []shareCacheExportDir{
				{FolderID: "", FetchedAt: older.Format(time.RFC3339Nano), Complete: true, ItemCount: 1,
					Items: []shareCacheExportItem{{ID: "old", ParentID: "", Name: "old.txt", Kind: "drive#file"}}},
				{FolderID: "d1", FetchedAt: "not-a-time", Complete: true, ItemCount: 1,
					Items: []shareCacheExportItem{{ID: "stale", ParentID: "d1", Name: "stale.txt", Kind: "drive#file"}}},
			},
		}},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	rec, out := importShareCacheBody(t, h, "1000", raw)
	if rec.Code != http.StatusOK {
		t.Fatalf("import status = %d body=%v", rec.Code, out)
	}
	for key, want := range map[string]float64{"shares": 1, "dirs": 0, "entries": 0, "skipped": 2} {
		if out[key] != want {
			t.Fatalf("import %s = %v, want %v (out %v)", key, out[key], want, out)
		}
	}

	dir, entries, err := st.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil {
		t.Fatalf("root after import: %v", err)
	}
	if !dir.FetchedAt.Equal(newer) || len(entries) != 1 || entries[0].ID != "keep" {
		t.Fatalf("fresher directory was overwritten: dir=%+v entries=%+v", dir, entries)
	}

	// State counts describe the cache that survived the merge, not the file:
	// both imported directories were skipped, so only the seeded root counts.
	state, err := st.GetShareCacheState(ctx, 1000, "VO1")
	if err != nil {
		t.Fatalf("state after import: %v", err)
	}
	if state.Dirs != 1 || state.Entries != 1 {
		t.Fatalf("state counts = %d dirs / %d entries, want 1/1 (file claimed 2/2)", state.Dirs, state.Entries)
	}
	if state.IndexedAt != "2026-12-08T13:00:00Z" || state.AttemptedAt != state.IndexedAt {
		t.Fatalf("state stamps = %+v", state)
	}
}

func TestShareCacheImportSkipsEqualFetchedAt(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []store.ShareCacheEntry{
		{ID: "keep", ParentID: "", Name: "keep.txt", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Same timestamp, different content: the import contract keeps the cache.
	doc := shareCacheExportDoc{
		Format: shareCacheExportFormat, Version: shareCacheExportVersion, ExportedAt: "2026-12-08T13:00:00Z",
		Shares: []shareCacheExportShare{{
			ShareID: "VO1",
			Dirs: []shareCacheExportDir{{
				FolderID: "", FetchedAt: at.Format(time.RFC3339Nano), Complete: true, ItemCount: 1,
				Items: []shareCacheExportItem{{ID: "other", ParentID: "", Name: "other.txt", Kind: "drive#file"}},
			}},
		}},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	rec, out := importShareCacheBody(t, h, "1000", raw)
	if rec.Code != http.StatusOK {
		t.Fatalf("import status = %d body=%v", rec.Code, out)
	}
	for key, want := range map[string]float64{"shares": 1, "dirs": 0, "entries": 0, "skipped": 1} {
		if out[key] != want {
			t.Fatalf("import %s = %v, want %v (out %v)", key, out[key], want, out)
		}
	}
	_, entries, err := st.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || len(entries) != 1 || entries[0].ID != "keep" {
		t.Fatalf("equal-timestamp import replaced the cache: entries=%+v err=%v", entries, err)
	}
}

func TestShareCacheExportImportScopedByUID(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()

	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "", time.Now(), true, []store.ShareCacheEntry{
		{ID: "a1", ParentID: "", Name: "mine.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("seed 1000: %v", err)
	}
	_, _, mine := exportShareCacheBody(t, h, "1000")
	if len(mine.Shares) != 1 {
		t.Fatalf("uid 1000 export = %+v", mine.Shares)
	}
	_, _, other := exportShareCacheBody(t, h, "2000")
	if len(other.Shares) != 0 {
		t.Fatalf("uid 2000 saw another user's cache: %+v", other.Shares)
	}

	raw, err := json.Marshal(mine)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	rec, out := importShareCacheBody(t, h, "2000", raw)
	if rec.Code != http.StatusOK || out["shares"] != float64(1) || out["dirs"] != float64(1) || out["entries"] != float64(1) {
		t.Fatalf("import into 2000 = %d %v", rec.Code, out)
	}
	if _, imported, err := st.GetShareCacheDir(ctx, 2000, "VO1", ""); err != nil || len(imported) != 1 || imported[0].ID != "a1" {
		t.Fatalf("uid 2000 import = %+v err=%v", imported, err)
	}
	// The source user's rows are untouched by another user's import.
	if _, owned, err := st.GetShareCacheDir(ctx, 1000, "VO1", ""); err != nil || len(owned) != 1 || owned[0].ID != "a1" {
		t.Fatalf("uid 1000 rows after other user's import = %+v err=%v", owned, err)
	}
}

func TestShareCacheImportUnknownShareStaysOutOfSearch(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()

	doc := shareCacheExportDoc{
		Format: shareCacheExportFormat, Version: 1, ExportedAt: "2026-12-08T13:00:00Z",
		Shares: []shareCacheExportShare{{
			ShareID: "VO9", Title: "Unfavourited", Owner: "someone",
			IndexedAt: "2026-12-08T12:00:00Z",
			Dirs: []shareCacheExportDir{{
				FolderID: "", FetchedAt: "2026-12-08T12:00:00Z", Complete: true, ItemCount: 1,
				Items: []shareCacheExportItem{{ID: "n1", ParentID: "", Name: "needle nine.txt", Kind: "drive#file"}},
			}},
		}},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	rec, out := importShareCacheBody(t, h, "1000", raw)
	if rec.Code != http.StatusOK || out["shares"] != float64(1) || out["dirs"] != float64(1) || out["entries"] != float64(1) {
		t.Fatalf("import = %d %v", rec.Code, out)
	}
	if _, err := st.ShareFavoriteByShareID(ctx, 1000, "VO9"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("import created a favourite: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/search?q=needle", "1000")
	if rec.Code != http.StatusOK || body["total"] != float64(0) {
		t.Fatalf("unfavourited import leaked into search = %d %v", rec.Code, body)
	}
	if items, _ := body["items"].([]any); len(items) != 0 {
		t.Fatalf("unfavourited import items = %v", items)
	}

	// Once the same share is favourited, the cache already imported is visible.
	if _, err := st.AddShareFavorite(ctx, 1000, "VO9", "Now Loved", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	rec, body = getJSON(t, h, "/api/share-cache/search?q=needle", "1000")
	items, _ := body["items"].([]any)
	if rec.Code != http.StatusOK || body["total"] != float64(1) || len(items) != 1 {
		t.Fatalf("favourited share search = %d %v", rec.Code, body)
	}
	if item, _ := items[0].(map[string]any); item["share_id"] != "VO9" {
		t.Fatalf("hit share = %v", items[0])
	}
}

func TestShareCacheExportOmitsSecrets(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()

	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Secret Share", "SECRET-PASS-9"); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "", time.Now(), true, []store.ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "a.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO1", Title: "Secret Share", Owner: "owner",
		IndexedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	rec, raw, _ := exportShareCacheBody(t, h, "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("export status = %d", rec.Code)
	}
	body := string(raw)
	if len(body) == 0 {
		t.Fatal("export body is empty")
	}
	for _, banned := range []string{"pass_code", "token", "account_id", "SECRET-PASS-9"} {
		if strings.Contains(body, banned) {
			t.Fatalf("export leaked %q: %s", banned, body)
		}
	}
}

func TestShareCacheImportRejectsBadFormat(t *testing.T) {
	deps, _, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)

	cases := map[string]string{
		"wrong format":  `{"format":"other","version":1,"shares":[]}`,
		"wrong version": `{"format":"fnos-pikpak-share-cache","version":99,"shares":[]}`,
		"no shares key": `{"format":"fnos-pikpak-share-cache","version":1}`,
		"wrong shares":  `{"format":"fnos-pikpak-share-cache","version":1,"shares":42}`,
		"truncated":     `{"format":"fnos-pikpak-share-cache","version":1,"shares":`,
		"not json":      `not json`,
	}
	for name, body := range cases {
		rec, out := importShareCacheBody(t, h, "1000", []byte(body))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body=%v", name, rec.Code, out)
		}
		errObj, _ := out["error"].(map[string]any)
		if errObj["code"] != "bad_cache_format" {
			t.Fatalf("%s: error = %v", name, out["error"])
		}
	}
}

// A hand-edited export must not be able to hang an entry under a foreign
// parent: import forces ParentID to the folder block it arrived in, exactly as
// the crawler does.
func TestShareCacheImportForcesEntryParentID(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	doc := shareCacheExportDoc{
		Format: shareCacheExportFormat, Version: 1, ExportedAt: stamp,
		Shares: []shareCacheExportShare{{
			ShareID: "VOimp", Title: "Imported", IndexedAt: stamp,
			Dirs: []shareCacheExportDir{{
				FolderID: "d1", FetchedAt: stamp, Complete: true, ItemCount: 1,
				Items: []shareCacheExportItem{{
					ID: "f1", ParentID: "somewhere-else", Name: "foreign.txt", Kind: "drive#file",
				}},
			}},
		}},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	rec, out := importShareCacheBody(t, h, "1000", raw)
	if rec.Code != http.StatusOK || out["entries"] != float64(1) {
		t.Fatalf("import = %d %v", rec.Code, out)
	}
	_, entries, err := st.GetShareCacheDir(ctx, 1000, "VOimp", "d1")
	if err != nil || len(entries) != 1 {
		t.Fatalf("imported dir = %+v err=%v", entries, err)
	}
	if entries[0].ID != "f1" || entries[0].ParentID != "d1" {
		t.Fatalf("imported entry parent = %q, want d1", entries[0].ParentID)
	}
}

// The refresh dialog's "do not refresh what is not expired" answer reaches the
// crawler as a resume: a complete, fresh cache stays untouched even though the
// share is freshly indexed, while a full rebuild still refetches everything.
func TestShareCacheRebuildResumeKeepsFreshDirs(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, crawler := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)
	ctx := context.Background()

	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "VO1", true, nil); err != nil {
		t.Fatalf("seed crawl: %v", err)
	}
	// A freshly indexed share is not due, so only a resume can run it.
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO1", IndexedAt: stamp, AttemptedAt: stamp,
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	baseOpen, baseList := up.counts()
	rec, body := postJSON(t, h, "/api/share-cache/rebuild", "1000", `{"share_id":"VO1","mode":"resume"}`)
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("resume rebuild = %d %v", rec.Code, body)
	}
	waitForShareCacheIdle(t, crawler, 1000, "VO1")
	if open, list := up.counts(); open != baseOpen || list != baseList {
		t.Fatalf("resume refetched a fresh cache: open %d->%d list %d->%d",
			baseOpen, open, baseList, list)
	}

	rec, body = postJSON(t, h, "/api/share-cache/rebuild", "1000", `{"share_id":"VO1","mode":"full"}`)
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("full rebuild = %d %v", rec.Code, body)
	}
	waitForCacheListings(t, up, baseList+1)
	waitForShareCacheIdle(t, crawler, 1000, "VO1")
	if _, list := up.counts(); list <= baseList {
		t.Fatalf("a full rebuild made no listing call: %d", list)
	}
}

// An unknown mode is a client bug: refuse it instead of silently rebuilding.
func TestShareCacheRebuildRejectsUnknownMode(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}

	baseOpen, baseList := up.counts()
	rec, _ := postJSON(t, h, "/api/share-cache/rebuild", "1000", `{"share_id":"VO1","mode":"partial"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown mode = %d, want 400", rec.Code)
	}
	if open, list := up.counts(); open != baseOpen || list != baseList {
		t.Fatalf("a rejected mode crawled anyway: open %d->%d list %d->%d",
			baseOpen, open, baseList, list)
	}
}

// A legacy truncated state (written before the directory queue) still renders
// as partial: the row carries rows that were written before the interruption,
// so "never indexed" would be wrong.
func TestShareCacheStatusReportsPartialIndex(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: "VO1", AttemptedAt: stamp, Truncated: true, Dirs: 2, Entries: 5,
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	item, _ := items[0].(map[string]any)
	if item["status"] != "partial" {
		t.Fatalf("status = %v, want partial (row %v)", item["status"], item)
	}
	if item["updated_at"] != stamp {
		t.Fatalf("updated_at = %v, want the interruption time %q", item["updated_at"], stamp)
	}
	if item["truncated"] != true {
		t.Fatalf("truncated = %v", item["truncated"])
	}
}

// A failure must carry the reason it happened and the moment the crawler will
// try again, so the UI can explain itself instead of only saying "failed".
func TestShareCacheStatusReportsRetryWindow(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setFailDetail(true)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "VO1", false, nil); err == nil {
		t.Fatal("crawl succeeded against a failing upstream")
	}

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	item, _ := items[0].(map[string]any)
	if item["status"] != "failed" {
		t.Fatalf("status = %v, want failed", item["status"])
	}
	// The fake answers with a bare 500, which is a server fault.
	if item["error_kind"] != "server" {
		t.Fatalf("error_kind = %v, want server", item["error_kind"])
	}
	if item["next_retry_at"] == "" || item["next_retry_at"] == nil {
		t.Fatalf("next_retry_at is empty: %v", item)
	}
	if item["error"] == "" || item["error"] == nil {
		t.Fatalf("error text is empty: %v", item)
	}
}

// The status payload carries a persistent failed-run id: it appears after a
// failure, matches the store's audit row, and survives a later recovery (the
// error clears but the historical event id stays).
func TestShareCacheStatusReportsLastFailureRunID(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	up.setFailDetail(true)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "VO1", false, nil); err == nil {
		t.Fatal("crawl succeeded against a failing upstream")
	}
	runs, err := st.LatestFailedCacheRunIDs(ctx, 1000)
	if err != nil || runs["VO1"] == 0 {
		t.Fatalf("failed run ids = %v err=%v, want an entry for VO1", runs, err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	item, _ := items[0].(map[string]any)
	got, _ := item["last_failure_run_id"].(float64)
	if int64(got) != runs["VO1"] {
		t.Fatalf("last_failure_run_id = %v, want %d", item["last_failure_run_id"], runs["VO1"])
	}

	// A successful retry clears the error but keeps the failure event id.
	up.setFailDetail(false)
	if _, err := st.ResetCacheJobBackoff(ctx, 1000, "VO1"); err != nil {
		t.Fatalf("reset backoff: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, "VO1", false, nil); err != nil {
		t.Fatalf("recovery crawl: %v", err)
	}
	rec, body = getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %v", rec.Code, body)
	}
	items, _ = body["items"].([]any)
	item, _ = items[0].(map[string]any)
	if item["error"] != "" {
		t.Fatalf("error after recovery = %v, want empty", item["error"])
	}
	got, _ = item["last_failure_run_id"].(float64)
	if int64(got) != runs["VO1"] {
		t.Fatalf("last_failure_run_id after recovery = %v, want the historical %d", item["last_failure_run_id"], runs["VO1"])
	}
}

// A pass that fails after writing rows is not "never indexed": the rows it
// wrote are real, so the update time is when it stopped.
func TestShareCacheStatusStampsFailedPassWithRows(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID:     "VO1",
		AttemptedAt: stamp,
		Dirs:        2,
		Entries:     5,
		Error:       "pikpak: api error (http 500)",
		ErrorKind:   "server",
	}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	item, _ := items[0].(map[string]any)
	if item["status"] != "failed" {
		t.Fatalf("status = %v, want failed", item["status"])
	}
	if item["updated_at"] != stamp {
		t.Fatalf("updated_at = %v, want the interruption time %q", item["updated_at"], stamp)
	}
}

// The cache management page needs to see the split itself and the one-time
// legacy copy's progress, not just the per-share index states.
func TestShareCacheStatusReportsCacheDatabase(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	if _, err := st.AddShareFavorite(context.Background(), 1000, "VO1", "Share One", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %v", rec.Code, body)
	}
	cache, _ := body["cache"].(map[string]any)
	if cache == nil || cache["enabled"] != true {
		t.Fatalf("cache = %v, want enabled", body["cache"])
	}
	migration, _ := cache["migration"].(map[string]any)
	if migration == nil {
		t.Fatalf("cache.migration missing: %v", cache)
	}
	for _, key := range []string{"running", "finished", "done", "total"} {
		if _, ok := migration[key]; !ok {
			t.Fatalf("cache.migration missing %q: %v", key, migration)
		}
	}
}

func TestShareCacheStatusReportsLegacyCleanup(t *testing.T) {
	deps, _, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %v", rec.Code, body)
	}
	cache, _ := body["cache"].(map[string]any)
	legacy, _ := cache["legacy"].(map[string]any)
	if legacy == nil {
		t.Fatalf("cache.legacy missing: %v", cache)
	}
	for _, key := range []string{"cleaned", "running", "rows", "reclaimable_bytes", "last_error"} {
		if _, ok := legacy[key]; !ok {
			t.Fatalf("cache.legacy missing %q: %v", key, legacy)
		}
	}
}

func TestShareCacheLegacyCleanupRejectsDisabledCache(t *testing.T) {
	t.Setenv("PIKPAK_CACHE_DB", "off")
	deps, _, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)

	rec, body := postJSON(t, h, "/api/share-cache/legacy-cleanup", "1000", `{}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d body=%v, want 409", rec.Code, body)
	}
	errBody, _ := body["error"].(map[string]any)
	if errBody["code"] != "cache_disabled" {
		t.Fatalf("error = %v, want cache_disabled", body["error"])
	}
}

func TestShareCacheLegacyCleanupRejectsBeforeMigration(t *testing.T) {
	deps, _, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	// Register the routes without NewMux so the background migration never
	// starts; that is the state a request must see as "not ready yet".
	mux := http.NewServeMux()
	registerShareCacheRoutes(mux, deps)

	rec, body := postJSON(t, mux, "/api/share-cache/legacy-cleanup", "1000", `{}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d body=%v, want 409", rec.Code, body)
	}
	errBody, _ := body["error"].(map[string]any)
	if errBody["code"] != "migration_incomplete" {
		t.Fatalf("error = %v, want migration_incomplete", body["error"])
	}
}

func TestShareCacheLegacyCleanupIsIdempotentWhenEmpty(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if migration, ok := st.CacheMigrationStatus(); ok && migration.Finished {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("migration never finished on an empty store")
		}
		time.Sleep(10 * time.Millisecond)
	}

	rec, body := postJSON(t, h, "/api/share-cache/legacy-cleanup", "1000", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%v, want 200", rec.Code, body)
	}
	if body["ok"] != true || body["started"] != false || body["cleaned"] != true {
		t.Fatalf("body = %v, want ok/cleaned and not started", body)
	}
}
