package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// The status endpoint exposes the maintenance view: cache bytes, the limit,
// cold data and the last retention result. The retention endpoint runs the
// same pass on demand, which is what the management page's button calls.
func TestShareCacheStatusReportsUsageAndRetention(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	old := time.Now().UTC().Add(-120 * 24 * time.Hour)

	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VOold", "", old, true, []store.ShareCacheEntry{
		{ID: "o1", Name: "old-needle.txt", Kind: "drive#file", Size: 7},
	}); err != nil {
		t.Fatalf("seed orphan cache: %v", err)
	}

	rec, body := postJSON(t, h, "/api/share-cache/retention", "1000", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("retention status = %d body=%v", rec.Code, body)
	}
	if body["deleted_shares"] != float64(1) || body["deleted_entries"] != float64(1) {
		t.Fatalf("retention result = %v", body)
	}

	rec, status := getJSON(t, h, "/api/share-cache/status?all=1", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%v", rec.Code, status)
	}
	cache, _ := status["cache"].(map[string]any)
	usage, _ := cache["usage"].(map[string]any)
	if usage == nil {
		t.Fatalf("cache.usage missing: %v", cache)
	}
	if used, _ := usage["bytes"].(float64); used <= 0 {
		t.Fatalf("usage.bytes = %v", usage["bytes"])
	}
	if limit, _ := usage["limit_bytes"].(float64); limit <= 0 {
		t.Fatalf("usage.limit_bytes = %v", usage["limit_bytes"])
	}
	if got, _ := usage["last_retention_at"].(string); got == "" {
		t.Fatalf("usage.last_retention_at = %v", usage["last_retention_at"])
	}
	last, _ := usage["last_result"].(map[string]any)
	if last == nil || last["deleted_shares"] != float64(1) {
		t.Fatalf("usage.last_result = %v", usage["last_result"])
	}
}

// The import endpoint accepts a gzipped v1 document, which is exactly what
// ArchiveShareCache writes.
func TestShareCacheImportAcceptsGzip(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	stamp := time.Now().UTC().Format(time.RFC3339Nano)

	doc := shareCacheExportDoc{
		Format: shareCacheExportFormat, Version: 1, ExportedAt: stamp,
		Shares: []shareCacheExportShare{{
			ShareID: "VOgz", Title: "Gzip", IndexedAt: stamp,
			Dirs: []shareCacheExportDir{{
				FolderID: "", FetchedAt: stamp, Complete: true, ItemCount: 1,
				Items: []shareCacheExportItem{{ID: "g1", ParentID: "", Name: "gzip-needle.txt", Kind: "drive#file"}},
			}},
		}},
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}

	rec, out := importShareCacheBody(t, h, "1000", buf.Bytes())
	if rec.Code != http.StatusOK || out["entries"] != float64(1) || out["skipped"] != float64(0) {
		t.Fatalf("gzip import = %d %v", rec.Code, out)
	}
	if _, entries, err := st.GetShareCacheDir(ctx, 1000, "VOgz", ""); err != nil || len(entries) != 1 || entries[0].ID != "g1" {
		t.Fatalf("gzip import rows = %+v err=%v", entries, err)
	}
}

// Removing a favourite keeps the pre-v2 behavior: its cached rows for that uid
// and share id disappear immediately, so re-adding starts from an empty cache.
func TestDeletingFavoritePurgesItsCacheImmediately(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()

	fav, err := st.AddShareFavorite(ctx, 1000, "VOfav", "Fav", "")
	if err != nil {
		t.Fatalf("add favourite: %v", err)
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VOfav", "", time.Now().UTC(), true, []store.ShareCacheEntry{
		{ID: "p1", Name: "purge-me.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	rec, body := deleteJSON(t, h, "/api/share-favorites/"+strconv.FormatInt(fav.ID, 10), "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete favourite = %d body=%v", rec.Code, body)
	}
	if _, _, err := st.GetShareCacheDir(ctx, 1000, "VOfav", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cache survived favourite deletion: %v", err)
	}
	if shares, dirs, entries, err := st.CountShareCache(ctx, 1000); err != nil || shares != 0 || dirs != 0 || entries != 0 {
		t.Fatalf("cache counts after deletion = %d/%d/%d err=%v", shares, dirs, entries, err)
	}
}
