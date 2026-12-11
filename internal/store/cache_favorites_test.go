package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func mirrorFavoriteRow(t *testing.T, db *sql.DB, uid int, shareID string) (favorited, active int, title, display string, ok bool) {
	t.Helper()
	err := db.QueryRow(`
SELECT favorited, active, title, display_title FROM cache_favorites
WHERE uid = ? AND share_id = ?`, uid, shareID).Scan(&favorited, &active, &title, &display)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, "", "", false
	}
	if err != nil {
		t.Fatalf("read mirror %s: %v", shareID, err)
	}
	return favorited, active, title, display, true
}

func stateFavoriteFlags(t *testing.T, db *sql.DB, uid int, shareID string) (favorited, active int) {
	t.Helper()
	if err := db.QueryRow(`
SELECT favorited, active FROM share_cache_state WHERE uid = ? AND share_id = ?`,
		uid, shareID).Scan(&favorited, &active); err != nil {
		t.Fatalf("read state flags %s: %v", shareID, err)
	}
	return favorited, active
}

func TestCacheFavoriteMirrorAddRenameDeleteMoveImport(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	cache := cacheDBForTest(t, s)

	if err := s.PutShareCacheState(ctx, 1000, ShareCacheState{ShareID: "VO1", Title: "Share"}); err != nil {
		t.Fatalf("put state: %v", err)
	}

	fav, err := s.AddShareFavorite(ctx, 1000, "VO1", "Title", "")
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	favorited, active, title, _, ok := mirrorFavoriteRow(t, cache, 1000, "VO1")
	if !ok || favorited != 1 || active != 1 || title != "Title" {
		t.Fatalf("after add mirror = %v/%v/%q/%v, want 1/1/Title/true", favorited, active, title, ok)
	}
	if favorited, active := stateFavoriteFlags(t, cache, 1000, "VO1"); favorited != 1 || active != 1 {
		t.Fatalf("after add state = %d/%d, want 1/1", favorited, active)
	}

	if _, err := s.RenameShareFavorite(ctx, 1000, fav.ID, "Local Name"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, _, _, display, _ := mirrorFavoriteRow(t, cache, 1000, "VO1"); display != "Local Name" {
		t.Fatalf("after rename display = %q, want Local Name", display)
	}

	moved, err := s.AddShareFavorite(ctx, 1000, "https://mypikpak.com/s/VO2", "Pasted Link", "")
	if err != nil {
		t.Fatalf("add pasted link: %v", err)
	}
	if _, err := s.MoveShareFavoriteShare(ctx, 1000, moved.ID, "VO2", "Pasted Link", ""); err != nil {
		t.Fatalf("move: %v", err)
	}
	if favorited, _, _, _, _ := mirrorFavoriteRow(t, cache, 1000, moved.ShareID); favorited != 0 {
		t.Fatalf("old link mirror favorited = %d, want 0", favorited)
	}
	if favorited, active, _, _, ok := mirrorFavoriteRow(t, cache, 1000, "VO2"); !ok || favorited != 1 || active != 1 {
		t.Fatalf("moved mirror = %v/%v/%v, want 1/1/true", favorited, active, ok)
	}

	inserted, err := s.InsertShareFavoriteIfAbsent(ctx, 1000, ShareFavorite{
		ShareID: "VO3", Title: "Imported", CreatedAt: time.Now().UTC(),
	})
	if err != nil || !inserted {
		t.Fatalf("import inserted=%v err=%v", inserted, err)
	}
	if favorited, active, title, _, ok := mirrorFavoriteRow(t, cache, 1000, "VO3"); !ok || favorited != 1 || active != 1 || title != "Imported" {
		t.Fatalf("import mirror = %v/%v/%q/%v", favorited, active, title, ok)
	}

	if err := s.DeleteShareFavorite(ctx, 1000, fav.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if favorited, active, _, _, ok := mirrorFavoriteRow(t, cache, 1000, "VO1"); !ok || favorited != 0 || active != 0 {
		t.Fatalf("after delete mirror = %v/%v/%v, want 0/0/true", favorited, active, ok)
	}
	if favorited, active := stateFavoriteFlags(t, cache, 1000, "VO1"); favorited != 0 || active != 0 {
		t.Fatalf("after delete state = %d/%d, want 0/0", favorited, active)
	}
}

func TestCacheFavoriteMirrorReconcileRepairsDrift(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	cache := cacheDBForTest(t, s)
	writer := cacheWriteDBForTest(t, s)

	if _, err := s.AddShareFavorite(ctx, 1000, "VO1", "Title", ""); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := s.PutShareCacheState(ctx, 1000, ShareCacheState{ShareID: "VO1", Title: "Share"}); err != nil {
		t.Fatalf("put state: %v", err)
	}
	// Simulate a crash between the business write and the mirror write.
	if _, err := writer.Exec(`DELETE FROM cache_favorites WHERE uid = 1000 AND share_id = 'VO1'`); err != nil {
		t.Fatalf("drop mirror: %v", err)
	}
	if _, err := writer.Exec(`UPDATE share_cache_state SET favorited = 0, active = 0 WHERE uid = 1000 AND share_id = 'VO1'`); err != nil {
		t.Fatalf("reset state: %v", err)
	}

	if err := s.ReconcileCacheFavorites(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if favorited, active, title, _, ok := mirrorFavoriteRow(t, cache, 1000, "VO1"); !ok || favorited != 1 || active != 1 || title != "Title" {
		t.Fatalf("repaired mirror = %v/%v/%q/%v", favorited, active, title, ok)
	}
	if favorited, active := stateFavoriteFlags(t, cache, 1000, "VO1"); favorited != 1 || active != 1 {
		t.Fatalf("repaired state = %d/%d", favorited, active)
	}

	// The reverse drift: the favorite was deleted outside the store's methods.
	if _, err := s.db.Exec(`DELETE FROM share_favorites WHERE uid = 1000 AND share_id = 'VO1'`); err != nil {
		t.Fatalf("delete business favorite: %v", err)
	}
	if err := s.ReconcileCacheFavorites(ctx); err != nil {
		t.Fatalf("reconcile again: %v", err)
	}
	if favorited, active, _, _, ok := mirrorFavoriteRow(t, cache, 1000, "VO1"); !ok || favorited != 0 || active != 0 {
		t.Fatalf("cleared mirror = %v/%v/%v", favorited, active, ok)
	}
	if favorited, active := stateFavoriteFlags(t, cache, 1000, "VO1"); favorited != 0 || active != 0 {
		t.Fatalf("cleared state = %d/%d", favorited, active)
	}
}

func TestCacheFavoriteMirrorSearchUsesIt(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Now()

	fav, err := s.AddShareFavorite(ctx, 1000, "VO1", "Share One", "")
	if err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if _, err := s.RenameShareFavorite(ctx, 1000, fav.ID, "Local Name"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := s.AddShareFavorite(ctx, 1000, "VO2", "Share Two", ""); err != nil {
		t.Fatalf("add favorite 2: %v", err)
	}
	for share, entries := range map[string][]ShareCacheEntry{
		"VO1": {{ID: "f1", ParentID: "", Name: "needle one.mp4", Kind: "drive#file"}},
		"VO2": {{ID: "f2", ParentID: "", Name: "needle two.mp4", Kind: "drive#file"}},
		"VO3": {{ID: "f3", ParentID: "", Name: "needle hidden.mp4", Kind: "drive#file"}},
	} {
		if _, err := s.ReplaceShareCacheDir(ctx, 1000, share, "", at, true, entries); err != nil {
			t.Fatalf("replace %s: %v", share, err)
		}
	}

	hits, total, _, truncated, err := s.SearchShareCache(ctx, 1000, "", "", "needle", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if total != 2 || truncated || len(hits) != 2 {
		t.Fatalf("search total=%d truncated=%v hits=%d, want 2/false/2", total, truncated, len(hits))
	}
	titles := map[string]string{}
	for _, hit := range hits {
		titles[hit.ShareID] = hit.ShareTitle
	}
	if titles["VO1"] != "Local Name" || titles["VO2"] != "Share Two" {
		t.Fatalf("titles = %v", titles)
	}
	if _, ok := titles["VO3"]; ok {
		t.Fatalf("unfavourited share leaked into the mirror search: %v", titles)
	}
}
