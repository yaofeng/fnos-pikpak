package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// TestShareCacheSearchBoundedTotal pins the two total contracts: a short query
// has no exact COUNT and reports a lower bound, while an FTS query keeps an
// exact total.
func TestShareCacheSearchBoundedTotal(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)
	ctx := context.Background()
	at := time.Now()
	if _, err := st.AddShareFavorite(ctx, 1000, "VO1", "Share", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	entries := make([]store.ShareCacheEntry, 0, 501)
	for i := 0; i < 501; i++ {
		entries = append(entries, store.ShareCacheEntry{
			ID: fmt.Sprintf("f%03d", i), Name: fmt.Sprintf("复仇者 流浪 %03d.mkv", i), Kind: "drive#file",
		})
	}
	if _, err := st.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, entries); err != nil {
		t.Fatalf("replace: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share-cache/search?q=流浪&limit=500", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("short query status = %d body=%v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if body["total"] != float64(store.ShareCacheSearchLikeCap) || body["truncated"] != true {
		t.Fatalf("short query total/truncated = %v/%v", body["total"], body["truncated"])
	}
	if len(items) != store.ShareCacheSearchLikeCap {
		t.Fatalf("short query items = %d", len(items))
	}
	if body["total_at_least"] != true {
		t.Fatalf("short query total_at_least = %v, want true", body["total_at_least"])
	}

	rec, body = getJSON(t, h, "/api/share-cache/search?q=复仇者&limit=200", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("fts query status = %d body=%v", rec.Code, body)
	}
	items, _ = body["items"].([]any)
	// The FTS path also bounds its total at 500 matches: a common three-character
	// term must not pay an exact COUNT over tens of thousands of rows.
	if body["total"] != float64(store.ShareCacheSearchLikeCap) || body["truncated"] != true || len(items) != 200 {
		t.Fatalf("fts query total/truncated/items = %v/%v/%d, want %d/true/200",
			body["total"], body["truncated"], len(items), store.ShareCacheSearchLikeCap)
	}
	if body["total_at_least"] != true {
		t.Fatalf("bounded fts total = %v, want total_at_least=true", body["total_at_least"])
	}

	// A selective FTS term below the cap keeps an exact total and no marker.
	rec, body = getJSON(t, h, "/api/share-cache/search?q=星际穿越&limit=200", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("selective fts status = %d body=%v", rec.Code, body)
	}
	if body["total"] != float64(0) || body["truncated"] != false {
		t.Fatalf("selective fts total/truncated = %v/%v, want 0/false", body["total"], body["truncated"])
	}
	if _, ok := body["total_at_least"]; ok {
		t.Fatalf("exact fts total must not be marked as a lower bound: %v", body["total_at_least"])
	}
}

func TestShareCacheStatusReportsFTSProgress(t *testing.T) {
	deps, _, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	h := NewMux(deps)

	rec, body := getJSON(t, h, "/api/share-cache/status", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%v", rec.Code, body)
	}
	cache, _ := body["cache"].(map[string]any)
	fts, _ := cache["fts"].(map[string]any)
	if fts == nil {
		t.Fatalf("status cache.fts missing: %v", body["cache"])
	}
	if fts["available"] != true || fts["ready"] != true {
		t.Fatalf("fresh cache fts = %v, want available+ready", fts)
	}
	if _, ok := fts["backfill_total"]; !ok {
		t.Fatalf("status cache.fts missing backfill_total: %v", fts)
	}
}
