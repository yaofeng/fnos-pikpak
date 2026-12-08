package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestShareCacheReplaceAndList(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ok, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "Movie.MP4", Kind: "drive#file", Size: 10, Category: "VIDEO", MimeType: "video/mp4"},
		{ID: "d1", ParentID: "", Name: "子目录", Kind: "drive#folder"},
	})
	if err != nil || !ok {
		t.Fatalf("replace ok=%v err=%v", ok, err)
	}
	dir, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || !dir.Complete || dir.ItemCount != 2 || len(rows) != 2 {
		t.Fatalf("dir=%+v rows=%d err=%v", dir, len(rows), err)
	}
	ids, _ := s.ListShareCacheFolderIDs(ctx, 1000, "VO1", "")
	if len(ids) != 1 || ids[0] != "d1" {
		t.Fatalf("folders=%v", ids)
	}
}

func TestShareCacheReplaceSkipsOlderAndUpsertsMovedEntry(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	older := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	newer := older.Add(24 * time.Hour)
	_, _ = s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", newer, true, []ShareCacheEntry{{ID: "f1", ParentID: "", Name: "a", Kind: "drive#file"}})
	ok, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", older, true, []ShareCacheEntry{{ID: "f2", ParentID: "", Name: "b", Kind: "drive#file"}})
	if err != nil || ok {
		t.Fatalf("older replace ok=%v err=%v", ok, err)
	}
	// 同一 file id 换目录：第二个目录写入不能撞主键。
	_, _ = s.ReplaceShareCacheDir(ctx, 1000, "VO1", "d1", newer, true, nil)
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "d1", newer, true, []ShareCacheEntry{{ID: "f1", ParentID: "d1", Name: "a", Kind: "drive#file"}}); err != nil {
		t.Fatalf("moved entry: %v", err)
	}
	_, rows, _ := s.GetShareCacheDir(ctx, 1000, "VO1", "d1")
	if len(rows) != 1 || rows[0].ParentID != "d1" {
		t.Fatalf("rows=%+v", rows)
	}
}

func TestShareCacheIsUserScopedAndPurged(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Now()
	_, _ = s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{{ID: "f1", Name: "a", Kind: "drive#file"}})
	_, _ = s.ReplaceShareCacheDir(ctx, 1001, "VO1", "", at, true, []ShareCacheEntry{{ID: "f2", Name: "b", Kind: "drive#file"}})
	if err := s.PurgeShareCache(ctx, 1000, "VO1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.GetShareCacheDir(ctx, 1000, "VO1", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("uid 1000 still cached: %v", err)
	}
	if _, rows, err := s.GetShareCacheDir(ctx, 1001, "VO1", ""); err != nil || len(rows) != 1 {
		t.Fatalf("uid 1001 lost: %v", err)
	}
}

func TestShareCacheBadgesClearAndStatsReset(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	fav, err := s.AddShareFavorite(ctx, 1000, "VO1", "标题", "")
	if err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	counted := ShareFavoriteMeta{FileCount: 5, TotalSize: 99, StatsAt: "2026-12-08T12:00:00Z"}
	if err := s.UpdateShareFavoriteMeta(ctx, 1000, fav.ID, counted); err != nil {
		t.Fatalf("count favorite: %v", err)
	}

	at := time.Now()
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "a", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	yes, no := true, false
	if err := s.UpdateShareCacheBadges(ctx, 1000, "VO1", "f1", &yes, nil); err != nil {
		t.Fatalf("badges restored: %v", err)
	}
	_, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || len(rows) != 1 || !rows[0].Restored || rows[0].Favorited {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	if err := s.UpdateShareCacheBadges(ctx, 1000, "VO1", "f1", nil, &no); err != nil {
		t.Fatalf("badges favorited: %v", err)
	}
	// An entry that is not cached must not make the update fail.
	if err := s.UpdateShareCacheBadges(ctx, 1000, "VO1", "missing", &yes, &yes); err != nil {
		t.Fatalf("badges missing: %v", err)
	}

	if err := s.ClearShareCache(ctx, 1000); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if _, _, err := s.GetShareCacheDir(ctx, 1000, "VO1", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cache survived clear: %v", err)
	}
	got, err := s.ShareFavoriteByShareID(ctx, 1000, "VO1")
	if err != nil || got.FileCount != -1 || got.TotalSize != 0 || got.StatsAt != "" {
		t.Fatalf("stats after clear = %+v err=%v", got, err)
	}

	if err := s.UpdateShareFavoriteMeta(ctx, 1000, fav.ID, counted); err != nil {
		t.Fatalf("recount favorite: %v", err)
	}
	if err := s.ResetShareFavoriteStats(ctx, 1000); err != nil {
		t.Fatalf("reset stats: %v", err)
	}
	got, err = s.ShareFavoriteByShareID(ctx, 1000, "VO1")
	if err != nil || got.FileCount != -1 || got.TotalSize != 0 || got.StatsAt != "" {
		t.Fatalf("stats after reset = %+v err=%v", got, err)
	}
}
