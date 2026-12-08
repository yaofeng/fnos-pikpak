package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// seedShareCacheEntry writes a complete root row holding one file, so the
// badge writes under test have a cached entry to update.
func seedShareCacheEntry(t *testing.T, st *store.Store, uid int, shareID, fileID string) {
	t.Helper()
	if _, err := st.ReplaceShareCacheDir(context.Background(), uid, shareID, "", time.Now(), true, []store.ShareCacheEntry{
		{ID: fileID, ParentID: "", Name: "new.mp4", Kind: "drive#file", Size: 50},
	}); err != nil {
		t.Fatalf("seed share cache: %v", err)
	}
}

// shareCacheBadge reads the cached badges for one file. The entry must exist;
// a missing one means the write under test never landed.
func shareCacheBadge(t *testing.T, st *store.Store, uid int, shareID, fileID string) (restored, favorited bool) {
	t.Helper()
	_, entries, err := st.GetShareCacheDir(context.Background(), uid, shareID, "")
	if err != nil {
		t.Fatalf("get share cache: %v", err)
	}
	for _, e := range entries {
		if e.ID == fileID {
			return e.Restored, e.Favorited
		}
	}
	t.Fatalf("cache entry %s/%s missing", shareID, fileID)
	return false, false
}

// 完整播放 writes the restored badge back into the cache for both a share tab
// (no saved favorite) and a saved video. The share-tab case is the one that
// would be lost if the write hid behind recordRestoredCopy's favorite check.
func TestShareCacheBadgeRestoredAfterPrepare(t *testing.T) {
	t.Run("share tab", func(t *testing.T) {
		deps, h, _ := newVideoEnv(t, nil)
		seedShareCacheEntry(t, deps.Store, 1000, "VOabc123", "sf2")

		job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
		if job["state"] != "ready" {
			t.Fatalf("job = %v", job)
		}
		restored, _ := shareCacheBadge(t, deps.Store, 1000, "VOabc123", "sf2")
		if !restored {
			t.Fatal("restored badge was not written to the cache")
		}
	})

	t.Run("video favorite", func(t *testing.T) {
		deps, h, _ := newVideoEnv(t, nil)
		seedShareCacheEntry(t, deps.Store, 1000, "VOabc123", "sf2")
		fav, err := deps.Store.AddVideoFavorite(context.Background(), 1000, store.VideoFavorite{
			ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50,
		})
		if err != nil {
			t.Fatalf("favorite: %v", err)
		}

		job := readyVideoJob(t, h, `{"video_favorite_id":`+jsonInt(fav.ID)+`}`)
		if job["state"] != "ready" {
			t.Fatalf("job = %v", job)
		}
		restored, _ := shareCacheBadge(t, deps.Store, 1000, "VOabc123", "sf2")
		if !restored {
			t.Fatal("restored badge was not written to the cache")
		}
	})
}

// A successful bulk restore marks every restored file in the cache.
func TestShareCacheBadgeRestoredAfterRestoreRoute(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	seedShareCacheEntry(t, deps.Store, 1000, "VOabc123", "sf2")

	rec, body := postJSON(t, h, "/api/share/restore", "1000", `{"share_id":"VOabc123","file_ids":["sf2"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %v", rec.Code, body)
	}
	restored, _ := shareCacheBadge(t, deps.Store, 1000, "VOabc123", "sf2")
	if !restored {
		t.Fatal("restored badge was not written to the cache")
	}
}

// Collecting a video sets the favorited badge; removing it clears the badge
// again. Neither action may disturb the restored badge.
func TestShareCacheBadgeFavoriteAddAndDelete(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	seedShareCacheEntry(t, deps.Store, 1000, "VOabc123", "sf2")

	rec, out := postJSON(t, h, "/api/video-favorites", "1000",
		`{"share_id":"VOabc123","file_id":"sf2","name":"new.mp4","size":50}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("collect = %d %v", rec.Code, out)
	}
	if _, favorited := shareCacheBadge(t, deps.Store, 1000, "VOabc123", "sf2"); !favorited {
		t.Fatal("favorited badge was not written to the cache")
	}

	favID := int64(out["id"].(float64))
	req := httptest.NewRequest(http.MethodDelete, "/api/video-favorites/"+strconv.FormatInt(favID, 10), nil)
	req.Header.Set("X-Trim-Userid", "1000")
	recDel := httptest.NewRecorder()
	h.ServeHTTP(recDel, req)
	if recDel.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", recDel.Code, recDel.Body.String())
	}
	restored, favorited := shareCacheBadge(t, deps.Store, 1000, "VOabc123", "sf2")
	if favorited {
		t.Fatal("favorited badge was not cleared after the delete")
	}
	if restored {
		t.Fatal("the delete disturbed the restored badge")
	}
}

// A failed delete must not clear a badge: the favorite still exists to the
// user, so the cache keeps saying it is starred.
func TestShareCacheBadgeFavoriteDeleteMissKeepsBadge(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	if _, err := deps.Store.ReplaceShareCacheDir(context.Background(), 1000, "VOabc123", "", time.Now(), true, []store.ShareCacheEntry{
		{ID: "sf2", ParentID: "", Name: "new.mp4", Kind: "drive#file", Size: 50, Favorited: true},
	}); err != nil {
		t.Fatalf("seed share cache: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/video-favorites/999", nil)
	req.Header.Set("X-Trim-Userid", "1000")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete miss = %d %s", rec.Code, rec.Body.String())
	}
	if _, favorited := shareCacheBadge(t, deps.Store, 1000, "VOabc123", "sf2"); !favorited {
		t.Fatal("a failed delete cleared the favorited badge")
	}
}