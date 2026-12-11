package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// seedPageDir writes n entries into one directory. Names and ids are zero
// padded so the store's (name_lower, file_id) order is the numeric order.
func seedPageDir(t *testing.T, s *Store, n int) {
	t.Helper()
	entries := make([]ShareCacheEntry, 0, n)
	for i := 0; i < n; i++ {
		entries = append(entries, ShareCacheEntry{
			ID:       fmt.Sprintf("id-%06d", i),
			ParentID: "dir",
			Name:     fmt.Sprintf("File-%06d.bin", i),
			Kind:     "drive#file",
			Size:     int64(i),
		})
	}
	if _, err := s.ReplaceShareCacheDir(context.Background(), 1000, "VOpage", "dir", time.Now(), true, entries); err != nil {
		t.Fatalf("seed %d entries: %v", n, err)
	}
}

// walkPages follows the returned cursor until it is empty and returns every
// id in order plus the number of responses.
func walkPages(t *testing.T, s *Store, limit, wantTotal int) ([]string, int) {
	t.Helper()
	ctx := context.Background()
	var (
		ids   []string
		pages int
		next  string
	)
	for {
		dir, rows, tok, total, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOpage", "dir", next, limit)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		if !dir.Complete {
			t.Fatalf("page %d: dir complete = false", pages)
		}
		if total != wantTotal {
			t.Fatalf("page %d: total = %d, want %d", pages, total, wantTotal)
		}
		if len(rows) > limit {
			t.Fatalf("page %d returned %d rows, limit %d", pages, len(rows), limit)
		}
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		pages++
		if tok == "" {
			break
		}
		next = tok
		if pages > 1000 {
			t.Fatal("pagination never ended")
		}
	}
	return ids, pages
}

func TestShareCacheDirPageIteratesEveryRow(t *testing.T) {
	s, _ := newStore(t)
	seedPageDir(t, s, 2500)

	ids, pages := walkPages(t, s, 200, 2500)
	if len(ids) != 2500 {
		t.Fatalf("walked %d rows, want 2500 (pages=%d)", len(ids), pages)
	}
	if pages != 13 { // 12 * 200 + 100
		t.Fatalf("pages = %d, want 13", pages)
	}
	seen := map[string]bool{}
	for i, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate id %q at row %d", id, i)
		}
		seen[id] = true
		want := fmt.Sprintf("id-%06d", i)
		if id != want {
			t.Fatalf("row %d = %q, want %q (order not keyset)", i, id, want)
		}
	}
}

// The 50k single-directory case is the acceptance size: it must walk to the
// end without duplicate or missing rows.
func TestShareCacheDirPageIterates50K(t *testing.T) {
	if testing.Short() {
		t.Skip("50k dataset is slow in -short mode")
	}
	s, _ := newStore(t)
	seedPageDir(t, s, 50000)

	ids, pages := walkPages(t, s, 200, 50000)
	if len(ids) != 50000 {
		t.Fatalf("walked %d rows, want 50000 (pages=%d)", len(ids), pages)
	}
	if pages != 250 {
		t.Fatalf("pages = %d, want 250", pages)
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = struct{}{}
	}
}

// A cursor belongs to one directory generation. A refresh between pages must
// be reported instead of mixing rows from two snapshots.
func TestShareCacheDirPageCursorGeneration(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Now()
	entries := []ShareCacheEntry{
		{ID: "a", ParentID: "dir", Name: "a.bin", Kind: "drive#file"},
		{ID: "b", ParentID: "dir", Name: "b.bin", Kind: "drive#file"},
		{ID: "c", ParentID: "dir", Name: "c.bin", Kind: "drive#file"},
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VOgen", "dir", at, true, entries); err != nil {
		t.Fatalf("seed: %v", err)
	}
	dir, rows, next, _, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOgen", "dir", "", 2)
	if err != nil || len(rows) != 2 || next == "" || dir.Generation == 0 {
		t.Fatalf("first page: dir=%+v rows=%d next=%q err=%v", dir, len(rows), next, err)
	}

	// Same rows, newer snapshot: generation increments.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VOgen", "dir", at.Add(time.Millisecond), true, entries); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, _, _, _, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOgen", "dir", next, 2); !errors.Is(err, ErrShareCachePageStale) {
		t.Fatalf("stale cursor error = %v, want ErrShareCachePageStale", err)
	}

	// A fresh first page works again and the walk can continue.
	_, _, next2, _, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOgen", "dir", "", 2)
	if err != nil || next2 == "" {
		t.Fatalf("fresh first page: next=%q err=%v", next2, err)
	}
	_, rows, next3, _, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOgen", "dir", next2, 2)
	if err != nil || len(rows) != 1 || next3 != "" {
		t.Fatalf("second page after refresh: rows=%d next=%q err=%v", len(rows), next3, err)
	}
}

// The HTTP layer asks for at most 200 rows; the store enforces the ceiling
// even when a caller asks for more.
func TestShareCacheDirPageClampsLimit(t *testing.T) {
	s, _ := newStore(t)
	seedPageDir(t, s, 2500)

	_, rows, next, total, _, err := s.GetShareCacheDirPage(context.Background(), 1000, "VOpage", "dir", "", 5000)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != ShareCachePageSize {
		t.Fatalf("rows = %d, want %d", len(rows), ShareCachePageSize)
	}
	if next == "" || total != 2500 {
		t.Fatalf("next=%q total=%d", next, total)
	}
}

// An unknown or malformed cursor is a bad request, not a silent first page.
func TestShareCacheDirPageRejectsBadCursor(t *testing.T) {
	s, _ := newStore(t)
	seedPageDir(t, s, 3)
	for _, cursor := range []string{"not-base64!!", "Zm9v"} {
		if _, _, _, _, _, err := s.GetShareCacheDirPage(context.Background(), 1000, "VOpage", "dir", cursor, 200); !errors.Is(err, ErrShareCachePageCursor) {
			t.Fatalf("cursor %q error = %v, want ErrShareCachePageCursor", cursor, err)
		}
	}
}

// A partial snapshot reports stale=true so the caller knows the row count is
// only what has been indexed so far.
func TestShareCacheDirPagePartialIsStale(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VOpart", "dir", time.Now(), false, []ShareCacheEntry{
		{ID: "a", ParentID: "dir", Name: "a.bin", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	dir, rows, next, total, stale, err := s.GetShareCacheDirPage(ctx, 1000, "VOpart", "dir", "", 200)
	if err != nil || len(rows) != 1 || next != "" || total != 1 || !stale || dir.Complete {
		t.Fatalf("partial page: dir=%+v rows=%d next=%q total=%d stale=%v err=%v", dir, len(rows), next, total, stale, err)
	}
}

// A cursor belongs to one directory; replaying it against another is a client
// bug, not a page of that other directory's rows.
func TestShareCacheDirPageRejectsCrossDirectoryCursor(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Now()
	for _, folder := range []string{"a", "b"} {
		if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VOcross", folder, at, true, []ShareCacheEntry{
			{ID: folder + "1", ParentID: folder, Name: "x.bin", Kind: "drive#file"},
			{ID: folder + "2", ParentID: folder, Name: "y.bin", Kind: "drive#file"},
			{ID: folder + "3", ParentID: folder, Name: "z.bin", Kind: "drive#file"},
		}); err != nil {
			t.Fatalf("seed %s: %v", folder, err)
		}
	}
	_, _, next, _, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOcross", "a", "", 2)
	if err != nil || next == "" {
		t.Fatalf("first page: next=%q err=%v", next, err)
	}
	if _, _, _, _, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOcross", "b", next, 2); !errors.Is(err, ErrShareCachePageCursor) {
		t.Fatalf("cross-directory cursor error = %v, want ErrShareCachePageCursor", err)
	}
}

// A name may contain the separator the old cursor format used; the token must
// still walk the directory.
func TestShareCacheDirPageHandlesControlCharacters(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	entries := []ShareCacheEntry{
		{ID: "id1", ParentID: "dir", Name: "a\x1fb.bin", Kind: "drive#file"},
		{ID: "id2", ParentID: "dir", Name: "a\x1fc.bin", Kind: "drive#file"},
		{ID: "id3", ParentID: "dir", Name: "a\x1fd.bin", Kind: "drive#file"},
		{ID: "id4", ParentID: "dir", Name: "a\x1fe.bin", Kind: "drive#file"},
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VOctl", "dir", time.Now(), true, entries); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var ids []string
	next := ""
	for {
		_, rows, tok, _, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOctl", "dir", next, 2)
		if err != nil {
			t.Fatalf("page: %v", err)
		}
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		if tok == "" {
			break
		}
		next = tok
	}
	if len(ids) != len(entries) {
		t.Fatalf("walked %d rows, want %d", len(ids), len(entries))
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] == ids[i-1] {
			t.Fatalf("duplicate id %q", ids[i])
		}
	}
}

// Identical names are legal (file_id breaks the tie); a page boundary inside
// that run must not lose or repeat a row.
func TestShareCacheDirPageDuplicateNamesAcrossPages(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	entries := make([]ShareCacheEntry, 0, 450)
	for i := 0; i < 450; i++ {
		entries = append(entries, ShareCacheEntry{
			ID: fmt.Sprintf("dup-%04d", i), ParentID: "dir", Name: "same.bin",
			Kind: "drive#file", Size: int64(i),
		})
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VOdup", "dir", time.Now(), true, entries); err != nil {
		t.Fatalf("seed: %v", err)
	}
	seen := map[string]bool{}
	next := ""
	pages := 0
	for {
		_, rows, tok, total, _, err := s.GetShareCacheDirPage(ctx, 1000, "VOdup", "dir", next, 200)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		if total != 450 {
			t.Fatalf("total = %d", total)
		}
		for _, row := range rows {
			if seen[row.ID] {
				t.Fatalf("duplicate id %q", row.ID)
			}
			seen[row.ID] = true
		}
		pages++
		if tok == "" {
			break
		}
		next = tok
	}
	if len(seen) != 450 {
		t.Fatalf("walked %d rows, want 450", len(seen))
	}
	if pages != 3 {
		t.Fatalf("pages = %d, want 3", pages)
	}
}
