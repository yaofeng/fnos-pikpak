package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// seedShareDirEntries writes n deterministic rows into one directory.
func seedShareDirEntries(t *testing.T, st *store.Store, uid int, shareID, folderID string, n int, complete bool) {
	t.Helper()
	entries := make([]store.ShareCacheEntry, 0, n)
	for i := 0; i < n; i++ {
		entries = append(entries, store.ShareCacheEntry{
			ID:       fmt.Sprintf("id-%06d", i),
			ParentID: folderID,
			Name:     fmt.Sprintf("File-%06d.bin", i),
			Kind:     "drive#file",
			Size:     int64(i),
		})
	}
	if _, err := st.ReplaceShareCacheDir(context.Background(), uid, shareID, folderID, time.Now(), complete, entries); err != nil {
		t.Fatalf("seed %d entries: %v", n, err)
	}
}

// readSharePages walks /api/share/files through its next_page_token and
// returns every id in order, the number of responses and the first total.
func readSharePages(t *testing.T, h http.Handler, shareID, folderID, uid string) ([]string, int, int64) {
	t.Helper()
	var (
		ids       []string
		pages     int
		firstTot  int64
		pageToken string
	)
	for {
		path := "/api/share/files?share_id=" + url.QueryEscape(shareID) + "&parent_id=" + url.QueryEscape(folderID)
		if pageToken != "" {
			path += "&page_token=" + url.QueryEscape(pageToken)
		}
		rec, body := getJSON(t, h, path, uid)
		if rec.Code != http.StatusOK {
			t.Fatalf("page %d: status %d body %v", pages, rec.Code, body)
		}
		items, _ := body["items"].([]any)
		if len(items) > shareCachePageSize {
			t.Fatalf("page %d returned %d rows, cap %d", pages, len(items), shareCachePageSize)
		}
		total, _ := body["total"].(float64)
		if pages == 0 {
			firstTot = int64(total)
		} else if int64(total) != firstTot {
			t.Fatalf("page %d total = %v, first page %d", pages, total, firstTot)
		}
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			id, _ := item["id"].(string)
			ids = append(ids, id)
		}
		pages++
		pageToken, _ = body["next_page_token"].(string)
		if pageToken == "" {
			return ids, pages, firstTot
		}
		if pages > 1000 {
			t.Fatal("pagination never ended")
		}
	}
}

// A complete cached 2500-row directory pages to the end with 200 rows per
// response, no duplicates and no upstream traffic.
func TestShareFilesPagesThroughCachedDirectory(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-page", "大目录", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	seedShareDirEntries(t, st, 1000, fav.ShareID, "big", 2500, true)
	h := NewMux(deps)

	beforeOpen, beforeList := up.counts()
	ids, pages, total := readSharePages(t, h, fav.ShareID, "big", "1000")
	afterOpen, afterList := up.counts()
	if afterOpen != beforeOpen || afterList != beforeList {
		t.Fatalf("paging touched upstream: open %d->%d list %d->%d", beforeOpen, afterOpen, beforeList, afterList)
	}
	if total != 2500 {
		t.Fatalf("total = %d, want 2500", total)
	}
	if len(ids) != 2500 {
		t.Fatalf("walked %d rows, want 2500", len(ids))
	}
	if pages != 13 {
		t.Fatalf("pages = %d, want 13", pages)
	}
	seen := map[string]bool{}
	for i, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate id %q at row %d", id, i)
		}
		seen[id] = true
		if want := fmt.Sprintf("id-%06d", i); id != want {
			t.Fatalf("row %d = %q, want %q", i, id, want)
		}
	}
}

// A cursor issued before a directory refresh must be rejected: appending rows
// from two snapshots is exactly what the generation is for.
func TestShareFilesPageTokenStalesOnRefresh(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-page-gen", "大目录", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	seedShareDirEntries(t, st, 1000, fav.ShareID, "big", 250, true)
	h := NewMux(deps)

	_, body := getJSON(t, h, "/api/share/files?share_id="+url.QueryEscape(fav.ShareID)+"&parent_id=big", "1000")
	next, _ := body["next_page_token"].(string)
	if next == "" {
		t.Fatalf("first page has no token: %v", body)
	}
	// A newer snapshot swaps the directory and advances its generation.
	entries := make([]store.ShareCacheEntry, 0, 250)
	for i := 0; i < 250; i++ {
		entries = append(entries, store.ShareCacheEntry{
			ID: fmt.Sprintf("id-%06d", i), ParentID: "big",
			Name: fmt.Sprintf("File-%06d.bin", i), Kind: "drive#file",
		})
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "big", time.Now().Add(time.Second), true, entries); err != nil {
		t.Fatalf("refresh dir: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share/files?share_id="+url.QueryEscape(fav.ShareID)+"&parent_id=big&page_token="+url.QueryEscape(next), "1000")
	if rec.Code != http.StatusConflict || errCode(body) != "share_cache_page_stale" {
		t.Fatalf("stale token = %d %v, want 409 share_cache_page_stale", rec.Code, body)
	}
}

func TestShareFilesRejectsBadPageToken(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, _, _ := newShareCacheRouteDeps(t, up)
	h := NewMux(deps)

	rec, body := getJSON(t, h, "/api/share/files?share_id=share-bad-token&page_token=%21%21bad", "1000")
	if rec.Code != http.StatusBadRequest || errCode(body) != "bad_page_token" {
		t.Fatalf("bad token = %d %v, want 400 bad_page_token", rec.Code, body)
	}
}

// The first screen of an uncached link share is filled synchronously with at
// most three upstream pages. The response is the first 200-row page; the rest
// of the directory continues in a P0 link job.
func TestShareFilesLinkFirstScreenAndBackgroundFill(t *testing.T) {
	const totalPages = 10
	pageFiles := func(page string) []map[string]any {
		idx := 0
		if page != "" {
			if _, err := fmt.Sscanf(page, "p%d", &idx); err != nil {
				t.Fatalf("bad fake page token %q: %v", page, err)
			}
		}
		files := make([]map[string]any, 0, 100)
		for i := 0; i < 100; i++ {
			n := idx*100 + i
			files = append(files, map[string]any{
				"id":   fmt.Sprintf("link-%04d", n),
				"name": fmt.Sprintf("Link-%04d.bin", n),
				"kind": "drive#file",
				"size": "1",
			})
		}
		return files
	}
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		if parent != "dir" {
			return map[string]any{"files": []map[string]any{}}
		}
		idx := 0
		if page != "" {
			_, _ = fmt.Sscanf(page, "p%d", &idx)
		}
		next := ""
		if idx+1 < totalPages {
			next = fmt.Sprintf("p%d", idx+1)
		}
		return map[string]any{"files": pageFiles(page), "next_page_token": next}
	})
	up.before = func(shareID, parent, page string) {
		if parent == "dir" {
			time.Sleep(15 * time.Millisecond)
		}
	}
	deps, st, _ := newShareCacheRouteDeps(t, up)
	const shareID = "share-link-fill"
	deps.ShareSessions.put(1000, testAccountID(1000), shareID, "tok-1", "", time.Now())
	h := NewMux(deps)
	ctx := context.Background()

	rec, body := getJSON(t, h, "/api/share/files?share_id="+shareID+"&parent_id=dir", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("first browse: %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	next, _ := body["next_page_token"].(string)
	if len(items) != shareCachePageSize || next == "" {
		t.Fatalf("first screen = %d items token=%q, want %d and a token", len(items), next, shareCachePageSize)
	}
	if body["total"] != float64(3*100) || body["truncated"] != true {
		t.Fatalf("first screen total/truncated = %v/%v, want 300/true", body["total"], body["truncated"])
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, shareID, "dir")
	if err != nil || dir.Complete || len(rows) != 300 {
		t.Fatalf("sync fill dir=%+v rows=%d err=%v", dir, len(rows), err)
	}
	job, ok, err := st.ActiveCacheJob(ctx, 1000, shareID, "dir")
	if err != nil || !ok || job.Kind != store.CacheJobKindLink {
		t.Fatalf("link continuation job = %+v ok=%v err=%v", job, ok, err)
	}

	// The seeded checkpoint lets the worker resume at page 4: exactly ten
	// upstream page calls in total, not thirteen.
	deadline := time.Now().Add(10 * time.Second)
	for {
		meta, err := st.GetShareCacheDirMeta(ctx, 1000, shareID, "dir")
		if err == nil && meta.Complete && meta.ItemCount == totalPages*100 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background fill never completed: meta=%+v err=%v", meta, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, lists := up.counts(); lists != totalPages {
		t.Fatalf("upstream page calls = %d, want %d (checkpoint was not reused)", lists, totalPages)
	}

	ids, pages, total := readSharePages(t, h, shareID, "dir", "1000")
	if total != totalPages*100 || len(ids) != totalPages*100 || pages != totalPages/2 {
		t.Fatalf("completed walk total=%d rows=%d pages=%d", total, len(ids), pages)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate id %q after background fill", id)
		}
		seen[id] = true
	}
}

// The open response carries the first page of the root and the same cursor
// the browse endpoint understands, so a >200-row root can page too.
func TestShareOpenReturnsFirstRootPageAndCursor(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-root-page", "大分享", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	seedShareDirEntries(t, st, 1000, fav.ShareID, "", 2500, true)
	deps.ShareSessions.put(1000, testAccountID(1000), fav.ShareID, "tok-1", "", time.Now())
	h := NewMux(deps)

	rec, body := getJSON(t, h, "/api/share?favorite_id="+strconv.FormatInt(fav.ID, 10), "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("open: %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	next, _ := body["next_page_token"].(string)
	if len(items) != shareCachePageSize || next == "" || body["total"] != float64(2500) {
		t.Fatalf("open root = %d items token=%q total=%v", len(items), next, body["total"])
	}

	ids, pages, total := readSharePages(t, h, fav.ShareID, "", "1000")
	if total != 2500 || len(ids) != 2500 || pages != 13 {
		t.Fatalf("root walk total=%d rows=%d pages=%d", total, len(ids), pages)
	}
}

// With the durable queue switched off (either rollback switch) nothing will
// finish the directory in the background, so the first request keeps the old
// synchronous 20-page budget instead of returning only three pages.
func TestShareFilesQueueOffKeepsSynchronousPageBudget(t *testing.T) {
	for _, tc := range []struct{ name, env string }{
		{"jobs_off", shareCacheJobsEnv},
		{"cache_db_off", "PIKPAK_CACHE_DB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, "off")
			up := newCacheUpstream(t, func(parent, page string) map[string]any {
				files := make([]map[string]any, 0, 100)
				for i := 0; i < 100; i++ {
					files = append(files, map[string]any{
						"id":   fmt.Sprintf("f-%s-%d", page, i),
						"name": fmt.Sprintf("f-%s-%d.bin", page, i),
						"kind": "drive#file",
						"size": "1",
					})
				}
				return map[string]any{"files": files, "next_page_token": page + "x"}
			})
			deps, st, _ := newShareCacheRouteDeps(t, up)
			deps.ShareSessions.put(1000, testAccountID(1000), "share-off-cap", "tok-1", "", time.Now())
			h := NewMux(deps)

			_, beforeList := up.counts()
			rec, body := getJSON(t, h, "/api/share/files?share_id=share-off-cap", "1000")
			if rec.Code != http.StatusOK {
				t.Fatalf("browse: %d %v", rec.Code, body)
			}
			_, afterList := up.counts()
			if afterList-beforeList != 20 {
				t.Fatalf("queue-off fetch listed %d pages, want 20", afterList-beforeList)
			}
			items, _ := body["items"].([]any)
			if len(items) != shareCachePageSize || body["total"] != float64(2000) || body["truncated"] != true {
				t.Fatalf("queue-off first page = %d items total=%v truncated=%v", len(items), body["total"], body["truncated"])
			}
			dir, rows, err := st.GetShareCacheDir(context.Background(), 1000, "share-off-cap", "")
			if err != nil || dir.Complete || len(rows) != 2000 {
				t.Fatalf("queue-off cached dir = %+v rows=%d err=%v", dir, len(rows), err)
			}
		})
	}
}

// Browsing a link caches one directory and stamps its state. Favouriting the
// share afterwards must still queue the whole-share crawl (and count its
// files), otherwise the favourite would be stuck with the link job's snapshot.
func TestFavoritingALinkShareIndexesTheWholeShare(t *testing.T) {
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		switch {
		case parent == "":
			return map[string]any{"files": []map[string]any{
				{"id": "dir", "name": "子目录", "kind": "drive#folder"},
			}}
		case parent == "dir" && page == "":
			files := make([]map[string]any, 0, 100)
			for i := 0; i < 100; i++ {
				files = append(files, map[string]any{
					"id": fmt.Sprintf("f-%03d", i), "name": fmt.Sprintf("f-%03d.bin", i),
					"kind": "drive#file", "size": "1",
				})
			}
			return map[string]any{"files": files, "next_page_token": "p2"}
		case parent == "dir" && page != "":
			idx := 1
			if page != "p2" {
				idx = 2
			}
			if page == "p4" {
				idx = 3
			}
			files := make([]map[string]any, 0, 100)
			for i := idx * 100; i < (idx+1)*100; i++ {
				files = append(files, map[string]any{
					"id": fmt.Sprintf("f-%03d", i), "name": fmt.Sprintf("f-%03d.bin", i),
					"kind": "drive#file", "size": "1",
				})
			}
			next := ""
			switch page {
			case "p2":
				next = "p3"
			case "p3":
				next = "p4"
			}
			return map[string]any{"files": files, "next_page_token": next}
		}
		return map[string]any{"files": []map[string]any{}}
	})
	deps, st, _ := newShareCacheRouteDeps(t, up)
	const shareID = "share-link-favourite"
	deps.ShareSessions.put(1000, testAccountID(1000), shareID, "tok-1", "", time.Now())
	h := NewMux(deps)
	ctx := context.Background()

	rec, body := getJSON(t, h, "/api/share/files?share_id="+shareID+"&parent_id=dir", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse: %d %v", rec.Code, body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		meta, err := st.GetShareCacheDirMeta(ctx, 1000, shareID, "dir")
		if err == nil && meta.Complete && meta.ItemCount == 400 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("link fill never completed: %+v err=%v", meta, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	rec, body = postJSON(t, h, "/api/share-favorites", "1000", `{"share_id":"`+shareID+`","title":"资料合集"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("favourite: %d %v", rec.Code, body)
	}
	got := waitForShareStats(t, st, 1000, int64(body["id"].(float64)), 400)
	if got.TotalSize != 400 {
		t.Fatalf("favourite totals = %d files / %d bytes, want 400/400", got.FileCount, got.TotalSize)
	}
}
