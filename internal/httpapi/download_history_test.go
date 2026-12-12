package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// 我的文件 lights up from the two tables: a relation makes the row a share
// copy, and the history makes it a downloaded one.
func TestFilesRouteMarksRelationAndHistory(t *testing.T) {
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", fileEntry("f1", "a.mp4", 10, "2026-11-01T00:00:00Z"),
			fileEntry("f2", "b.mp4", 20, "2026-11-01T00:00:00Z"),
			fileEntry("f3", "c.mp4", 30, "2026-11-01T00:00:00Z"))
	})
	_ = up
	for _, rel := range []store.ShareFileCopy{
		{ShareID: "VO1", FileID: "sf1", AccountID: testAccountID(1000), CopyID: "f1"},
		{ShareID: "VO1", FileID: "sf2", AccountID: testAccountID(1000), CopyID: "f2"},
	} {
		if err := deps.Store.PutShareFileCopy(t.Context(), 1000, rel); err != nil {
			t.Fatalf("relation: %v", err)
		}
	}
	if err := deps.Store.UpsertShareDownloads(t.Context(), 1000, []store.ShareDownloadRecord{
		{ShareID: "VO1", FileID: "sf1", Name: "a.mp4"},
	}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}

	rec, body := getJSON(t, h, "/api/files", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("files = %d %v", rec.Code, body)
	}
	byID := map[string]map[string]any{}
	for _, raw := range body["items"].([]any) {
		item := raw.(map[string]any)
		byID[item["id"].(string)] = item
	}
	if byID["f1"]["downloaded"] != true || byID["f1"]["share_origin"] != true {
		t.Fatalf("f1 = %v", byID["f1"])
	}
	if byID["f2"]["downloaded"] == true || byID["f2"]["share_origin"] != true {
		t.Fatalf("f2 = %v", byID["f2"])
	}
	if _, ok := byID["f3"]["downloaded"]; ok {
		t.Fatalf("f3 = %v", byID["f3"])
	}
	if _, ok := byID["f3"]["share_origin"]; ok {
		t.Fatalf("f3 = %v", byID["f3"])
	}
}

// The share flags are computed per response: adding a relation later flips the
// flag without touching the cache.
func TestShareFlagsAreComputedPerResponse(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	seedCacheEntries(t, deps, "VOabc123", store.ShareCacheEntry{
		ID: "sf2", Name: "new.mp4", Kind: "drive#file", Size: 50,
	})
	_, first := getJSON(t, h, "/api/share/files?share_id=VOabc123", "1000")
	if got := first["items"].([]any)[0].(map[string]any)["restored"]; got != false {
		t.Fatalf("restored before the relation = %v", got)
	}

	if err := deps.Store.PutShareFileCopy(t.Context(), 1000, store.ShareFileCopy{
		ShareID: "VOabc123", FileID: "sf2", AccountID: testAccountID(1000), CopyID: "df1",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}
	_, second := getJSON(t, h, "/api/share/files?share_id=VOabc123", "1000")
	if got := second["items"].([]any)[0].(map[string]any)["restored"]; got != true {
		t.Fatalf("restored after the relation = %v", got)
	}
}

// Search hits carry both flags too.
func TestShareSearchMarksBothFlags(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	seedCacheEntries(t, deps, "VOabc123", store.ShareCacheEntry{
		ID: "sf2", ParentID: "", Name: "new.mp4", Kind: "drive#file", Size: 50,
	})
	if err := deps.Store.PutShareFileCopy(t.Context(), 1000, store.ShareFileCopy{
		ShareID: "VOabc123", FileID: "sf2", AccountID: testAccountID(1000), CopyID: "df1",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}
	if err := deps.Store.UpsertShareDownloads(t.Context(), 1000, []store.ShareDownloadRecord{
		{ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4"},
	}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/search?q=new&share_id=VOabc123", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("search = %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	item := items[0].(map[string]any)
	if item["restored"] != true || item["downloaded"] != true {
		t.Fatalf("flags = %v", item)
	}
}

// 视频收藏夹 carries both flags as well.
func TestVideoFavoritesMarksRestoredAndDownloaded(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	if _, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50,
	}); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if err := deps.Store.PutShareFileCopy(t.Context(), 1000, store.ShareFileCopy{
		ShareID: "VOabc123", FileID: "sf2", AccountID: testAccountID(1000), CopyID: "df1",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}
	if err := deps.Store.UpsertShareDownloads(t.Context(), 1000, []store.ShareDownloadRecord{
		{ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4"},
	}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}

	_, list := getJSON(t, h, "/api/video-favorites", "1000")
	item := list["items"].([]any)[0].(map[string]any)
	if item["restored"] != true || item["downloaded"] != true {
		t.Fatalf("flags = %v", item)
	}

	if err := deps.Store.DeleteShareDownloads(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VOabc123", FileID: "sf2"}}); err != nil {
		t.Fatalf("delete history: %v", err)
	}
	_, list = getJSON(t, h, "/api/video-favorites", "1000")
	item = list["items"].([]any)[0].(map[string]any)
	if item["downloaded"] != false {
		t.Fatalf("downloaded after history removal = %v", item["downloaded"])
	}
}
