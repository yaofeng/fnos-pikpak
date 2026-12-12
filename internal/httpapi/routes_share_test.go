package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"fnos-pikpak/internal/playtoken"
	"fnos-pikpak/internal/store"
)

// shareUpstream fakes PikPak's share endpoints. The media server is separate so
// the signed link points at bytes.
func shareUpstream(t *testing.T) (*httptest.Server, *httptest.Server) {
	t.Helper()
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "PDF-BYTES")
	}))
	t.Cleanup(media.Close)

	var restoreBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/share":
			pass := r.URL.Query().Get("pass_code")
			status := "OK"
			if pass == "" {
				status = "PASS_CODE_EMPTY"
			} else if pass == "bad" {
				status = "PASS_CODE_ERROR"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"share_status":    status,
				"pass_code_token": "tok-1",
				"title":           "大模型资料",
				"share_creator":   map[string]any{"name": "张三"},
				"files": []map[string]any{
					{"id": "sf1", "parent_id": "", "name": "资料", "kind": "drive#folder"},
					{"id": "sf2", "parent_id": "", "name": "notes.pdf", "kind": "drive#file", "size": "9"},
				},
			})
		case "/drive/v1/share/detail":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{"id": "sf3", "parent_id": "sf1", "name": "inner.bin", "kind": "drive#file", "size": "3"},
				},
			})
		case "/drive/v1/share/file_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"file_info": map[string]any{
					"id":               r.URL.Query().Get("file_id"),
					"name":             "notes.pdf",
					"mime_type":        "application/pdf",
					"size":             "9",
					"web_content_link": media.URL + "/notes.pdf",
				},
			})
		case "/drive/v1/share/restore":
			_ = json.NewDecoder(r.Body).Decode(&restoreBody)
			_ = json.NewEncoder(w).Encode(map[string]any{"task_id": "t1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, media
}

func TestShareOpenAsksForThePassCodeThenKeepsTheTokenServerSide(t *testing.T) {
	srv, _ := shareUpstream(t)
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)

	rec, body := getJSON(t, h, "/api/share?url=https%3A%2F%2Fmypikpak.com%2Fs%2FVOabc123", "1000")
	if rec.Code != http.StatusBadRequest || errCode(body) != "pass_code_required" {
		t.Fatalf("no code: status=%d body=%v", rec.Code, body)
	}
	rec, body = getJSON(t, h, "/api/share?url=https%3A%2F%2Fmypikpak.com%2Fs%2FVOabc123&pass_code=bad", "1000")
	if rec.Code != http.StatusBadRequest || errCode(body) != "pass_code_wrong" {
		t.Fatalf("wrong code: status=%d body=%v", rec.Code, body)
	}

	rec, body = getJSON(t, h, "/api/share?url=https%3A%2F%2Fmypikpak.com%2Fs%2FVOabc123&pass_code=7f3a", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%v", rec.Code, body)
	}
	if body["title"] != "大模型资料" || body["protected"] != true {
		t.Fatalf("body = %v", body)
	}
	if body["owner"] != "张三" {
		t.Fatalf("owner = %v", body["owner"])
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", body["items"])
	}
	if strings.Contains(rec.Body.String(), "tok-1") {
		t.Fatal("the pass-code token reached the client")
	}

	// Browsing uses the cached token; the client sends only the share id.
	rec, body = getJSON(t, h, "/api/share/files?share_id=VOabc123&parent_id=sf1", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse status = %d body=%v", rec.Code, body)
	}
	browsed, _ := body["items"].([]any)
	if len(browsed) != 1 {
		t.Fatalf("browsed = %v", body["items"])
	}
}

func TestShareFileIssuesSignedStreamAndDownloadURLs(t *testing.T) {
	srv, _ := shareUpstream(t)
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)

	if rec, body := getJSON(t, h, "/api/share?url=VOabc123&pass_code=7f3a", "1000"); rec.Code != http.StatusOK {
		t.Fatalf("open: %d %v", rec.Code, body)
	}
	rec, body := getJSON(t, h, "/api/share/file?share_id=VOabc123&file_id=sf2", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("file status = %d body=%v", rec.Code, body)
	}
	stream, _ := body["stream_url"].(string)
	download, _ := body["download_url"].(string)
	if !strings.HasPrefix(stream, "/api/share/stream/VOabc123/sf2?t=") {
		t.Fatalf("stream_url = %q", stream)
	}
	if !strings.HasPrefix(download, "/api/share/download/VOabc123/sf2?t=") {
		t.Fatalf("download_url = %q", download)
	}

	// The signed URLs work without the gateway header, like /api/stream.
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	resp, err := http.Get(ts.URL + download)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(got) != "PDF-BYTES" {
		t.Fatalf("download status=%d body=%q", resp.StatusCode, got)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("Content-Disposition = %q", cd)
	}

	// A drive-file token must not open a share stream.
	driveToken, err := playtoken.Sign(deps.PlaySecret, 1000, testAccountID(1000), "sf2", time.Hour, time.Now())
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	resp, err = http.Get(ts.URL + "/api/share/stream/VOabc123/sf2?t=" + driveToken)
	if err != nil {
		t.Fatalf("cross token: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("drive token opened a share: %d", resp.StatusCode)
	}
}

func TestShareRestoreSavesFilesToTheDrive(t *testing.T) {
	srv, _ := shareUpstream(t)
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)

	if rec, body := getJSON(t, h, "/api/share?url=VOabc123&pass_code=7f3a", "1000"); rec.Code != http.StatusOK {
		t.Fatalf("open: %d %v", rec.Code, body)
	}
	rec, body := postJSON(t, h, "/api/share/restore", "1000", `{"share_id":"VOabc123","file_ids":["sf2"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore status = %d body=%v", rec.Code, body)
	}
}

func TestShareFavoritesAreListedAndDeleted(t *testing.T) {
	srv, _ := shareUpstream(t)
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)

	rec, body := postJSON(t, h, "/api/share-favorites", "1000",
		`{"url":"https://mypikpak.com/s/VOabc123?pwd=7f3a","title":"大模型资料"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add status = %d body=%v", rec.Code, body)
	}
	if strings.Contains(rec.Body.String(), "7f3a") {
		t.Fatal("the pass code reached the response")
	}

	_, list := getJSON(t, h, "/api/share-favorites", "1000")
	items, _ := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", list["items"])
	}
	first, _ := items[0].(map[string]any)
	if first["share_id"] != "VOabc123" || first["protected"] != true {
		t.Fatalf("favorite = %v", first)
	}

	// Opening the favourite decrypts the code and opens the share.
	id := strconv.FormatInt(int64(first["id"].(float64)), 10)
	rec, opened := getJSON(t, h, "/api/share?favorite_id="+id, "1000")
	if rec.Code != http.StatusOK || opened["title"] != "大模型资料" {
		t.Fatalf("open favorite: %d %v", rec.Code, opened)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/share-favorites/"+id, nil)
	req.Header.Set("X-Trim-Userid", "1000")
	recDel := httptest.NewRecorder()
	h.ServeHTTP(recDel, req)
	if recDel.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", recDel.Code, recDel.Body.String())
	}
	_, list = getJSON(t, h, "/api/share-favorites", "1000")
	if items, _ := list["items"].([]any); len(items) != 0 {
		t.Fatalf("items after delete = %v", items)
	}
}

func TestShareFavoritesPatch(t *testing.T) {
	srv, _ := shareUpstream(t)
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	bindTestUser(t, deps.Store, 2000)
	h := NewMux(deps)

	rec, fav := postJSON(t, h, "/api/share-favorites", "1000",
		`{"url":"https://mypikpak.com/s/VOabc123?pwd=7f3a","title":"大模型资料"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %v", rec.Code, fav)
	}
	id := strconv.FormatInt(int64(fav["id"].(float64)), 10)

	rec, out := patchJSON(t, h, "/api/share-favorites/"+id, "1000", `{"title":"网课"}`)
	if rec.Code != http.StatusOK || out["display_title"] != "网课" || out["title"] != "大模型资料" {
		t.Fatalf("patch = %d %v", rec.Code, out)
	}

	rec, list := getJSON(t, h, "/api/share-favorites", "1000")
	items, _ := list["items"].([]any)
	first, _ := items[0].(map[string]any)
	if first["display_title"] != "网课" {
		t.Fatalf("list = %v", list)
	}
	if strings.Contains(rec.Body.String(), "7f3a") {
		t.Fatal("the list leaked the pass code")
	}

	// Another user cannot rename it.
	if rec, _ := patchJSON(t, h, "/api/share-favorites/"+id, "2000", `{"title":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("other user = %d", rec.Code)
	}

	// An empty title restores the share's own name.
	rec, cleared := patchJSON(t, h, "/api/share-favorites/"+id, "1000", `{"title":""}`)
	if rec.Code != http.StatusOK || cleared["display_title"] != "" {
		t.Fatalf("clear = %d %v", rec.Code, cleared)
	}
}

func TestShareFileHandsIINATheDirectLink(t *testing.T) {
	srv, media := shareUpstream(t)
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)

	if rec, body := getJSON(t, h, "/api/share?url=VOabc123&pass_code=7f3a", "1000"); rec.Code != http.StatusOK {
		t.Fatalf("open: %d %v", rec.Code, body)
	}
	_, builtin := getJSON(t, h, "/api/share/file?share_id=VOabc123&file_id=sf2", "1000")
	if _, ok := builtin["direct_url"]; ok {
		t.Fatalf("builtin player got a direct link: %v", builtin["direct_url"])
	}

	if err := deps.Store.SetUserSetting(context.Background(), 1000, "player", "iina"); err != nil {
		t.Fatalf("set player: %v", err)
	}
	_, body := getJSON(t, h, "/api/share/file?share_id=VOabc123&file_id=sf2", "1000")
	if body["direct_url"] != media.URL+"/notes.pdf" {
		t.Fatalf("direct_url = %v", body["direct_url"])
	}
}

// Older favorites stored the pasted link; opening 分享收藏夹 rewrites the row
// to the share id (keeping the sealed code) so every consumer sees an id.
func TestShareFavoritesMigrateStoredLinksToShareIDs(t *testing.T) {
	srv, _ := shareUpstream(t)
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)

	stale, err := deps.Store.AddShareFavorite(context.Background(), 1000,
		"https://mypikpak.com/s/VOabc123?pwd=7f3a", "", "7f3a")
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, body := getJSON(t, h, "/api/share-favorites", "1000")
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	first := items[0].(map[string]any)
	if first["share_id"] != "VOabc123" {
		t.Fatalf("share_id = %v", first["share_id"])
	}
	if first["title"] != "VOabc123" {
		t.Fatalf("title = %v", first["title"])
	}
	got, err := deps.Store.GetShareFavorite(context.Background(), 1000, stale.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ShareID != "VOabc123" || got.PassCode != "7f3a" {
		t.Fatalf("migrated row = %+v", got)
	}
}

// TestRestoreRotatesAccounts pins the restore rotation: an account-level
// upstream failure moves the restore to the next account, while a share-level
// refusal (a wrong pass code travels with the link) ends the request at the
// first account — no other account is asked for anything.
func TestRestoreRotatesAccounts(t *testing.T) {
	var mu sync.Mutex
	type tally struct{ open, restore int }
	calls := map[string]*tally{"at-acct-a": {}, "at-acct-b": {}}
	passGone := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/drive/v1/share":
			calls[token].open++
			if passGone {
				_ = json.NewEncoder(w).Encode(map[string]any{"share_status": "PASS_CODE_ERROR"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"share_status":    "OK",
				"pass_code_token": "tok-1",
				"title":           "资料",
				"files":           []map[string]any{},
			})
		case "/drive/v1/files":
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []map[string]any{}})
		case "/drive/v1/share/restore":
			calls[token].restore++
			if token == "at-acct-a" {
				// An account-level refusal the rotation must move past. The
				// daily-quota shape is used because a bare 500 would be
				// retried three times inside the client first (same fake as
				// the offline-task rotation).
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "file_task_quota_exceeded", "error_code": 11})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"task_id": "t1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	deps, st := newAuthTestDeps(t, srv.URL)
	bindAccount(t, st, 1000, "acct-a", "sub-a", "active")
	bindAccount(t, st, 1000, "acct-b", "sub-b", "active")
	h := NewMux(deps)

	snapshot := func() map[string]tally {
		mu.Lock()
		defer mu.Unlock()
		out := map[string]tally{}
		for k, v := range calls {
			out[k] = *v
		}
		return out
	}

	// Opening the share seeds the default account's session, pass code
	// included; the restore reads that code back to reopen per account.
	if rec, body := getJSON(t, h, "/api/share?url=VOabc123&pass_code=7f3a", "1000"); rec.Code != http.StatusOK {
		t.Fatalf("open: %d %v", rec.Code, body)
	}

	// The shuffle order is random, so the request repeats until the failing
	// account has actually been tried; every repetition must succeed on
	// acct-b with exactly one restore there and at most one on acct-a.
	rotated := false
	for i := 0; i < 30 && !rotated; i++ {
		before := snapshot()
		rec, body := postJSON(t, h, "/api/share/restore", "1000", `{"share_id":"VOabc123","file_ids":["sf2"]}`)
		after := snapshot()
		if rec.Code != http.StatusOK {
			t.Fatalf("restore status = %d body=%v", rec.Code, body)
		}
		if body["account_id"] != "acct-b" || body["account_name"] != "账号acct-b" {
			t.Fatalf("stamp = %v/%v", body["account_id"], body["account_name"])
		}
		if d := after["at-acct-b"].restore - before["at-acct-b"].restore; d != 1 {
			t.Fatalf("healthy account restore calls per request = %d, want 1", d)
		}
		d := after["at-acct-a"].restore - before["at-acct-a"].restore
		if d > 1 {
			t.Fatalf("failing account restore calls per request = %d, want at most one", d)
		}
		rotated = d == 1
	}
	if !rotated {
		t.Fatal("the failing account was never tried; rotation never happened")
	}

	// With the pass code refused upstream, the first account's refusal is the
	// answer: exactly one upstream touch per request, and acct-b never
	// restored anything during this phase.
	mu.Lock()
	passGone = true
	mu.Unlock()
	aRefused := false
	for i := 0; i < 30 && !aRefused; i++ {
		before := snapshot()
		rec, body := postJSON(t, h, "/api/share/restore", "1000", `{"share_id":"VOabc123","file_ids":["sf2"]}`)
		after := snapshot()
		if rec.Code != http.StatusBadRequest || errCode(body) != "pass_code_wrong" {
			t.Fatalf("refusal = %d %v, want 400 pass_code_wrong", rec.Code, body)
		}
		touched := (after["at-acct-a"].open - before["at-acct-a"].open) +
			(after["at-acct-a"].restore - before["at-acct-a"].restore) +
			(after["at-acct-b"].open - before["at-acct-b"].open) +
			(after["at-acct-b"].restore - before["at-acct-b"].restore)
		if touched != 1 {
			t.Fatalf("upstream calls per refused request = %d, want exactly 1 (no rotation)", touched)
		}
		if after["at-acct-a"].open-before["at-acct-a"].open == 0 {
			continue // acct-b went first this time; keep drawing
		}
		bDelta := (after["at-acct-b"].open - before["at-acct-b"].open) +
			(after["at-acct-b"].restore - before["at-acct-b"].restore)
		if bDelta != 0 {
			t.Fatalf("acct-b was asked %d times past a share-level refusal, want 0", bDelta)
		}
		aRefused = true
	}
	if !aRefused {
		t.Fatal("acct-a never went first during the refusal phase")
	}
}

// newShareCacheRouteDeps binds uid 1000 and exposes the crawler so a test can
// observe the background reindex the cache-first routes schedule.
func newShareCacheRouteDeps(t *testing.T, up *cacheUpstream) (Deps, *store.Store, *shareCacheCrawler) {
	t.Helper()
	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	crawler := newShareCacheCrawler()
	deps.ShareCache = crawler
	return deps, st, crawler
}

func shareItemByName(t *testing.T, items []any, name string) map[string]any {
	t.Helper()
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item["name"] == name {
			return item
		}
	}
	return nil
}

// waitForShareCrawl waits until the crawler either reports the share running or
// has recorded an attempt. The progress flag is set synchronously by Ensure, so
// a fast crawl can finish before the first read; the attempt stamp covers that.
func waitForShareCrawl(t *testing.T, crawler *shareCacheCrawler, st *store.Store, uid int, shareID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := crawler.Progress(uid, shareID); ok {
			return
		}
		if state, err := st.GetShareCacheState(context.Background(), uid, shareID); err == nil && state.AttemptedAt != "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("crawler never ran for share %s", shareID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A fresh root cache answers an unprotected favourite with no PikPak traffic at
// all, badges included, once the pass-code session is in place.
func TestShareCacheOpenServesFreshRootWithoutUpstream(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-open-cache", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, fav.ShareID, false, nil); err != nil {
		t.Fatalf("crawl: %v", err)
	}
	yes := true
	if err := st.UpdateShareCacheBadges(ctx, 1000, fav.ShareID, "f1", nil, &yes); err != nil {
		t.Fatalf("badge: %v", err)
	}
	// restored is computed from the relation table on every response.
	if err := st.PutShareFileCopy(ctx, 1000, store.ShareFileCopy{
		ShareID: fav.ShareID, FileID: "f1", AccountID: "acct-a", CopyID: "df1",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}
	h := NewMux(deps)

	beforeOpen, beforeList := up.counts()
	rec, body := getJSON(t, h, "/api/share?favorite_id="+strconv.FormatInt(fav.ID, 10), "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("open: %d %v", rec.Code, body)
	}
	afterOpen, afterList := up.counts()
	if afterOpen != beforeOpen || afterList != beforeList {
		t.Fatalf("cache open touched upstream: open %d->%d list %d->%d", beforeOpen, afterOpen, beforeList, afterList)
	}
	if body["title"] != "资料合集" || body["owner"] != "张三" {
		t.Fatalf("title/owner = %v/%v", body["title"], body["owner"])
	}
	if body["next_page_token"] != "" {
		t.Fatalf("next_page_token = %v", body["next_page_token"])
	}
	items, _ := body["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("items = %v", body["items"])
	}
	got := shareItemByName(t, items, "a.bin")
	if got == nil || got["restored"] != true || got["favorited"] != true {
		t.Fatalf("cached badges = %v", got)
	}
}

// A restart empties the in-memory share sessions but keeps the cache. Opening
// the favourite must seed the session again with exactly one GetShare, or the
// next browse dies with share_session_missing.
func TestShareCacheOpenSeedsMissingSession(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-seed", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, fav.ShareID, false, nil); err != nil {
		t.Fatalf("crawl: %v", err)
	}

	deps.ShareSessions = newShareSessions()
	h := NewMux(deps)

	beforeOpen, _ := up.counts()
	rec, body := getJSON(t, h, "/api/share?favorite_id="+strconv.FormatInt(fav.ID, 10), "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("open: %d %v", rec.Code, body)
	}
	afterOpen, _ := up.counts()
	if afterOpen != beforeOpen+1 {
		t.Fatalf("session seeding opened the share %d times, want 1", afterOpen-beforeOpen)
	}
	if _, _, ok := deps.ShareSessions.get(1000, testAccountID(1000), fav.ShareID, time.Now()); !ok {
		t.Fatal("the session was not seeded")
	}
	// The fake's open carries no files array; that must not shrink the response
	// or destroy the good root the crawler already wrote.
	items, _ := body["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("seeded response lost the cached rows: %v", body["items"])
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, fav.ShareID, "")
	if err != nil || !dir.Complete || len(rows) != 3 {
		t.Fatalf("seed wiped the root cache: dir=%+v rows=%d err=%v", dir, len(rows), err)
	}

	// Drop the cache so the browse must use the seeded session, not a cache hit.
	if err := st.PurgeShareCache(ctx, 1000, fav.ShareID); err != nil {
		t.Fatalf("purge: %v", err)
	}
	_, beforeList := up.counts()
	rec, body = getJSON(t, h, "/api/share/files?share_id="+fav.ShareID, "1000")
	if rec.Code != http.StatusOK || errCode(body) == "share_session_missing" {
		t.Fatalf("browse after seeding: %d %v", rec.Code, body)
	}
	if _, afterList := up.counts(); afterList <= beforeList {
		t.Fatalf("the seeded session was not used for the fetch: %d -> %d", beforeList, afterList)
	}
	items, _ = body["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("browse after seeding = %v", body["items"])
	}
}

// refresh=1 is the escape hatch: it skips even a fresh root cache.
func TestShareCacheOpenRefreshForcesUpstream(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-refresh-open", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, fav.ShareID, false, nil); err != nil {
		t.Fatalf("crawl: %v", err)
	}
	h := NewMux(deps)

	beforeOpen, _ := up.counts()
	rec, body := getJSON(t, h, "/api/share?favorite_id="+strconv.FormatInt(fav.ID, 10)+"&refresh=1", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh open: %d %v", rec.Code, body)
	}
	afterOpen, _ := up.counts()
	if afterOpen != beforeOpen+1 {
		t.Fatalf("refresh opened the share %d times, want 1", afterOpen-beforeOpen)
	}
}

// A fresh cached directory is browsed without an upstream listing.
func TestShareCacheFilesServesFreshDirWithoutUpstream(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-files-cache", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if err := crawlShareCache(ctx, deps, 1000, fav.ShareID, false, nil); err != nil {
		t.Fatalf("crawl: %v", err)
	}
	h := NewMux(deps)

	beforeOpen, beforeList := up.counts()
	rec, body := getJSON(t, h, "/api/share/files?share_id="+fav.ShareID+"&parent_id=A", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse: %d %v", rec.Code, body)
	}
	afterOpen, afterList := up.counts()
	if afterOpen != beforeOpen || afterList != beforeList {
		t.Fatalf("cache browse touched upstream: open %d->%d list %d->%d", beforeOpen, afterOpen, beforeList, afterList)
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", body["items"])
	}
	if body["total"] != float64(2) || body["truncated"] != false || body["next_page_token"] != "" {
		t.Fatalf("total/truncated/token = %v/%v/%v", body["total"], body["truncated"], body["next_page_token"])
	}
}

// A stale directory still answers from its old rows immediately, and the visit
// queues a background reindex.
func TestShareCacheFilesStaleServesAndRequeues(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, crawler := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-stale-dir", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	staleAt := time.Now().Add(-8 * 24 * time.Hour)
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "", staleAt, true, []store.ShareCacheEntry{
		{ID: "old1", ParentID: "", Name: "old.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed stale dir: %v", err)
	}
	h := NewMux(deps)

	rec, body := getJSON(t, h, "/api/share/files?share_id="+fav.ShareID, "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("stale browse: %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 || shareItemByName(t, items, "old.bin") == nil {
		t.Fatalf("stale items = %v", body["items"])
	}
	waitForShareCrawl(t, crawler, st, 1000, fav.ShareID)
}

// A stale directory refreshes even when the share-level index still looks
// fresh: indexed_at can be newer than a directory's fetched_at (the crawler
// skips fresh directories), so the share TTL alone must not suppress the
// refresh the user's stale rows need.
func TestShareCacheFilesStaleDirRefreshesDespiteFreshState(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-stale-fresh-state", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	staleAt := time.Now().Add(-8 * 24 * time.Hour)
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "", staleAt, true, []store.ShareCacheEntry{
		{ID: "old1", ParentID: "", Name: "old.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed stale dir: %v", err)
	}
	freshStamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: fav.ShareID, IndexedAt: freshStamp, AttemptedAt: freshStamp,
	}); err != nil {
		t.Fatalf("seed fresh state: %v", err)
	}
	h := NewMux(deps)

	_, beforeList := up.counts()
	rec, body := getJSON(t, h, "/api/share/files?share_id="+fav.ShareID, "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("stale browse: %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 || shareItemByName(t, items, "old.bin") == nil {
		t.Fatalf("stale items = %v", body["items"])
	}

	// The refresh is crawler-backed: it must list upstream and stamp a new
	// attempt despite the fresh indexed_at that used to make Ensure a no-op.
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, list := up.counts()
		state, stateErr := st.GetShareCacheState(ctx, 1000, fav.ShareID)
		if list > beforeList && stateErr == nil && state.AttemptedAt != freshStamp {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stale directory did not queue a crawl: lists %d->%d state=%+v err=%v",
				beforeList, list, state, stateErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A link-opened (non-favourite) share is never crawled, so its stale rows are
// treated as a miss and fetched synchronously rather than served forever.
func TestShareCacheFilesStaleDirNonFavoriteFetchesSynchronously(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	shareID := "share-stale-link"
	deps.ShareSessions.put(1000, testAccountID(1000), shareID, "tok-1", "", time.Now())
	staleAt := time.Now().Add(-8 * 24 * time.Hour)
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, shareID, "", staleAt, true, []store.ShareCacheEntry{
		{ID: "old1", ParentID: "", Name: "old.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed stale dir: %v", err)
	}
	h := NewMux(deps)

	_, beforeList := up.counts()
	rec, body := getJSON(t, h, "/api/share/files?share_id="+shareID, "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("stale browse: %d %v", rec.Code, body)
	}
	_, afterList := up.counts()
	if afterList <= beforeList {
		t.Fatalf("stale non-favourite was served without a fetch: %d -> %d", beforeList, afterList)
	}
	items, _ := body["items"].([]any)
	if len(items) != 3 || shareItemByName(t, items, "old.bin") != nil {
		t.Fatalf("stale non-favourite items = %v", body["items"])
	}
}

// A cache hit is one keyset page: at most 200 rows, the directory's full
// total, a cursor, and truncated=true. Both the fresh and stale cache paths
// must do this.
func TestShareCacheFilesPagesCacheHits(t *testing.T) {
	manyEntries := func(n int) []store.ShareCacheEntry {
		out := make([]store.ShareCacheEntry, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, store.ShareCacheEntry{
				ID: fmt.Sprintf("f%04d", i), Name: fmt.Sprintf("e%04d.bin", i), Kind: "drive#file", Size: 1,
			})
		}
		return out
	}
	check := func(t *testing.T, h http.Handler, shareID string) {
		t.Helper()
		rec, body := getJSON(t, h, "/api/share/files?share_id="+shareID, "1000")
		if rec.Code != http.StatusOK {
			t.Fatalf("browse: %d %v", rec.Code, body)
		}
		items, _ := body["items"].([]any)
		next, _ := body["next_page_token"].(string)
		if len(items) != shareCachePageSize {
			t.Fatalf("items = %d, want %d", len(items), shareCachePageSize)
		}
		if body["total"] != float64(shareCachePageSize+1) {
			t.Fatalf("total = %v, want %d", body["total"], shareCachePageSize+1)
		}
		if body["truncated"] != true || next == "" {
			t.Fatalf("truncated/token = %v/%q, want true and a token", body["truncated"], next)
		}
		// The cursor reaches the final row of the same snapshot.
		rec, body = getJSON(t, h, "/api/share/files?share_id="+shareID+"&page_token="+url.QueryEscape(next), "1000")
		if rec.Code != http.StatusOK {
			t.Fatalf("second page: %d %v", rec.Code, body)
		}
		items, _ = body["items"].([]any)
		if len(items) != 1 || body["next_page_token"] != "" {
			t.Fatalf("second page = %d items token=%v", len(items), body["next_page_token"])
		}
	}

	t.Run("fresh", func(t *testing.T) {
		up := newCacheUpstream(t, cacheTreeAnswer)
		deps, st, _ := newShareCacheRouteDeps(t, up)
		ctx := context.Background()
		shareID := "share-cap-cache"
		if _, err := st.ReplaceShareCacheDir(ctx, 1000, shareID, "", time.Now(), true, manyEntries(shareCachePageSize+1)); err != nil {
			t.Fatalf("seed dir: %v", err)
		}
		h := NewMux(deps)
		check(t, h, shareID)
	})

	t.Run("stale", func(t *testing.T) {
		up := newCacheUpstream(t, cacheTreeAnswer)
		deps, st, _ := newShareCacheRouteDeps(t, up)
		ctx := context.Background()
		fav, err := st.AddShareFavorite(ctx, 1000, "share-cap-cache-stale", "资料合集", "")
		if err != nil {
			t.Fatalf("seed favorite: %v", err)
		}
		if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "", time.Now().Add(-8*24*time.Hour), true, manyEntries(shareCachePageSize+1)); err != nil {
			t.Fatalf("seed stale dir: %v", err)
		}
		// A failure attempt within the hour keeps the stale path from queuing a
		// crawl, so the response assertions are not racing a rewrite.
		if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
			ShareID: fav.ShareID, AttemptedAt: time.Now().UTC().Format(time.RFC3339Nano), Error: "boom",
		}); err != nil {
			t.Fatalf("seed state: %v", err)
		}
		h := NewMux(deps)
		check(t, h, fav.ShareID)
	})
}

// Deleting a favourite drops its cached tree and cancels an in-flight crawl,
// so re-adding the share starts from an empty index instead of serving the old
// tree and leaving phantom totals behind.
func TestShareCacheFavoriteDeletePurgesCacheAndCancelsCrawl(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, crawler := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-delete-purge", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "", time.Now(), true, []store.ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "a.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed dir: %v", err)
	}
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: fav.ShareID, IndexedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	cancelled := false
	crawler.mu.Lock()
	crawler.cancels[shareCacheKey(1000, fav.ShareID)] = func(error) { cancelled = true }
	crawler.mu.Unlock()
	h := NewMux(deps)

	rec, body := deleteJSON(t, h, "/api/share-favorites/"+strconv.FormatInt(fav.ID, 10), "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %v", rec.Code, body)
	}
	if _, err := st.GetShareFavorite(ctx, 1000, fav.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("favorite after delete: err=%v", err)
	}
	if _, _, err := st.GetShareCacheDir(ctx, 1000, fav.ShareID, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cached dir after delete: err=%v", err)
	}
	if _, err := st.GetShareCacheState(ctx, 1000, fav.ShareID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cache state after delete: err=%v", err)
	}
	if shares, dirs, entries, err := st.CountShareCache(ctx, 1000); err != nil || shares != 0 || dirs != 0 || entries != 0 {
		t.Fatalf("cache after delete = %d/%d/%d err=%v", shares, dirs, entries, err)
	}
	if !cancelled {
		t.Fatal("the deleted share's crawl was not cancelled")
	}
}

// With nothing cached the directory is fetched across every page, written once,
// and the next browse is served from the cache.
func TestShareCacheFilesNoCacheFetchesAndWrites(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	deps.ShareSessions.put(1000, testAccountID(1000), "share-miss", "tok-1", "", time.Now())
	h := NewMux(deps)

	_, beforeList := up.counts()
	rec, body := getJSON(t, h, "/api/share/files?share_id=share-miss&parent_id=A", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("first browse: %d %v", rec.Code, body)
	}
	_, afterList := up.counts()
	if afterList <= beforeList {
		t.Fatalf("missing cache did not fetch upstream: %d -> %d", beforeList, afterList)
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", body["items"])
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, "share-miss", "A")
	if err != nil || !dir.Complete || len(rows) != 2 {
		t.Fatalf("cached dir = %+v rows=%d err=%v", dir, len(rows), err)
	}

	_, beforeSecond := up.counts()
	rec, body = getJSON(t, h, "/api/share/files?share_id=share-miss&parent_id=A", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("second browse: %d %v", rec.Code, body)
	}
	_, afterSecond := up.counts()
	if afterSecond != beforeSecond {
		t.Fatalf("second browse touched upstream: %d -> %d", beforeSecond, afterSecond)
	}
}

// refresh=1 on a directory bypasses even a fresh cached copy.
func TestShareCacheFilesRefreshBypassesCache(t *testing.T) {
	up := newCacheUpstream(t, cacheTreeAnswer)
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	deps.ShareSessions.put(1000, testAccountID(1000), "share-refresh-dir", "tok-1", "", time.Now())
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "share-refresh-dir", "A", time.Now(), true, []store.ShareCacheEntry{
		{ID: "old1", ParentID: "A", Name: "old.bin", Kind: "drive#file", Size: 1},
	}); err != nil {
		t.Fatalf("seed dir: %v", err)
	}
	h := NewMux(deps)

	_, beforeList := up.counts()
	rec, body := getJSON(t, h, "/api/share/files?share_id=share-refresh-dir&parent_id=A&refresh=1", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh browse: %d %v", rec.Code, body)
	}
	_, afterList := up.counts()
	if afterList != beforeList+1 {
		t.Fatalf("refresh listed upstream %d times, want 1", afterList-beforeList)
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", body["items"])
	}
}

// A directory listing must follow every page and report the combined result.
func TestShareCacheFilesFetchesEveryPage(t *testing.T) {
	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		if parent != "" {
			return map[string]any{"files": []map[string]any{}}
		}
		switch page {
		case "":
			return map[string]any{
				"files": []map[string]any{
					{"id": "pg1", "name": "a.bin", "kind": "drive#file", "size": "1"},
					{"id": "pg2", "name": "b.bin", "kind": "drive#file", "size": "2"},
				},
				"next_page_token": "p2",
			}
		case "p2":
			return map[string]any{
				"files": []map[string]any{
					{"id": "pg3", "name": "c.bin", "kind": "drive#file", "size": "3"},
				},
			}
		}
		return map[string]any{"files": []map[string]any{}}
	})
	deps, st, _ := newShareCacheRouteDeps(t, up)
	ctx := context.Background()
	deps.ShareSessions.put(1000, testAccountID(1000), "share-paged", "tok-1", "", time.Now())
	h := NewMux(deps)

	_, beforeList := up.counts()
	rec, body := getJSON(t, h, "/api/share/files?share_id=share-paged", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse: %d %v", rec.Code, body)
	}
	_, afterList := up.counts()
	if afterList-beforeList != 2 {
		t.Fatalf("paged fetch listed %d pages, want 2", afterList-beforeList)
	}
	items, _ := body["items"].([]any)
	if len(items) != 3 || body["total"] != float64(3) || body["truncated"] != false || body["next_page_token"] != "" {
		t.Fatalf("paged response = %v items=%d", body, len(items))
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, "share-paged", "")
	if err != nil || !dir.Complete || len(rows) != 3 {
		t.Fatalf("cached dir = %+v rows=%d err=%v", dir, len(rows), err)
	}
}

// A listing that never ends stops at the 20-page cap and says it was truncated.
// A directory that never ends is filled with exactly three upstream pages for
// the first screen; the response is one 200-row page with a cursor and the
// snapshot stays partial so the queue can finish it.
func TestShareCacheFilesFillsFirstScreenOnly(t *testing.T) {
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
	ctx := context.Background()
	// A favourite with a recent failure: the queue is enabled (so the budget
	// is three pages), but the failure backoff keeps the continuation job from
	// starting and racing the assertions.
	fav, err := st.AddShareFavorite(ctx, 1000, "share-cap", "大目录", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID: fav.ShareID, AttemptedAt: time.Now().UTC().Format(time.RFC3339Nano), Error: "boom",
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	deps.ShareSessions.put(1000, testAccountID(1000), fav.ShareID, "tok-1", "", time.Now())
	h := NewMux(deps)

	_, beforeList := up.counts()
	rec, body := getJSON(t, h, "/api/share/files?share_id="+fav.ShareID, "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("browse: %d %v", rec.Code, body)
	}
	_, afterList := up.counts()
	if afterList-beforeList != shareDirFirstPages {
		t.Fatalf("first-screen fetch listed %d pages, want %d", afterList-beforeList, shareDirFirstPages)
	}
	items, _ := body["items"].([]any)
	next, _ := body["next_page_token"].(string)
	if len(items) != shareCachePageSize || next == "" {
		t.Fatalf("first screen = %d items token=%q", len(items), next)
	}
	if body["total"] != float64(shareDirFirstPages*100) || body["truncated"] != true {
		t.Fatalf("first screen = total %v truncated %v", body["total"], body["truncated"])
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, fav.ShareID, "")
	if err != nil || dir.Complete || len(rows) != shareDirFirstPages*100 {
		t.Fatalf("cached first screen = %+v rows=%d err=%v", dir, len(rows), err)
	}
}

// An open that only saw a partial root must not downgrade a complete cached
// row: the crawler or a fetch-all may already hold the whole directory.
func TestShareCacheOpenKeepsCompleteRootOverPartialOpen(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/share":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"share_status":    "OK",
				"pass_code_token": "tok-2",
				"title":           "资料合集",
				"files": []map[string]any{
					{"id": "live1", "name": "live.bin", "kind": "drive#file", "size": "1"},
				},
				"next_page_token": "more",
			})
		case "/drive/v1/share/detail":
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []map[string]any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	deps, st := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, st, 1000)
	deps.ShareSessions = newShareSessions()
	deps.ShareCache = newShareCacheCrawler()
	ctx := context.Background()
	fav, err := st.AddShareFavorite(ctx, 1000, "share-partial", "资料合集", "")
	if err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	now := time.Now()
	deps.ShareSessions.put(1000, testAccountID(1000), fav.ShareID, "tok-1", "", now)
	if err := st.PutShareCacheState(ctx, 1000, store.ShareCacheState{
		ShareID:     fav.ShareID,
		AttemptedAt: cacheStamp(now),
		IndexedAt:   cacheStamp(now),
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, fav.ShareID, "", now, true, []store.ShareCacheEntry{
		{ID: "kept1", ParentID: "", Name: "kept-a.bin", Kind: "drive#file", Size: 1},
		{ID: "kept2", ParentID: "", Name: "kept-b.bin", Kind: "drive#file", Size: 2},
	}); err != nil {
		t.Fatalf("seed root: %v", err)
	}
	h := NewMux(deps)

	rec, body := getJSON(t, h, "/api/share?favorite_id="+strconv.FormatInt(fav.ID, 10)+"&refresh=1", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("partial open: %d %v", rec.Code, body)
	}
	dir, rows, err := st.GetShareCacheDir(ctx, 1000, fav.ShareID, "")
	if err != nil || !dir.Complete || len(rows) != 2 {
		t.Fatalf("partial open downgraded the root: dir=%+v rows=%d err=%v", dir, len(rows), err)
	}
}
