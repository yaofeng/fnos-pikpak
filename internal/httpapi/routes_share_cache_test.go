package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	if rec.Code != http.StatusOK || body["total"] != float64(2) {
		t.Fatalf("status = %d total = %v body=%v", rec.Code, body["total"], body)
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

	// limit is capped at 500, and limit+1 still reports the truncation.
	rec, body := getJSON(t, h, "/api/share-cache/search?share_id=VO1&q=clamp&limit=1000", "1000")
	items, _ := body["items"].([]any)
	if rec.Code != http.StatusOK || len(items) != 500 || body["total"] != float64(501) || body["truncated"] != true {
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
	at := time.Now()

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
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []store.ShareCacheEntry{
		{ID: "d1", Name: "Sub", Kind: "drive#folder"},
		{ID: "f1", Name: "a.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace root: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "d1", at, true, []store.ShareCacheEntry{
		{ID: "f2", ParentID: "d1", Name: "b.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace subtree: %v", err)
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
	if totals["shares"] != float64(1) || totals["dirs"] != float64(2) || totals["entries"] != float64(3) {
		t.Fatalf("totals = %v, want indexed shares only", totals)
	}
}

// waitForShareCacheIdle waits until the crawler has no queued or running job
// for the named shares. Ensure installs the progress entry synchronously, so
// a job can never be missed between the POST response and this poll.
func waitForShareCacheIdle(t *testing.T, crawler *shareCacheCrawler, uid int, shareIDs ...string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		busy := false
		for _, shareID := range shareIDs {
			if _, ok := crawler.Progress(uid, shareID); ok {
				busy = true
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
