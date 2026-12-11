package store

import (
	"context"
	"errors"
	"reflect"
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

func TestShareCacheSearchAcrossFavorites(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	fav1, err := s.AddShareFavorite(ctx, 1000, "VO1", "Share One", "")
	if err != nil {
		t.Fatalf("add favorite 1: %v", err)
	}
	if _, err := s.RenameShareFavorite(ctx, 1000, fav1.ID, "My Share"); err != nil {
		t.Fatalf("rename favorite: %v", err)
	}
	if _, err := s.AddShareFavorite(ctx, 1000, "VO2", "Share Two", ""); err != nil {
		t.Fatalf("add favorite 2: %v", err)
	}

	for share, entries := range map[string][]ShareCacheEntry{
		"VO1": {{ID: "f1", ParentID: "", Name: "Needle One.mp4", Kind: "drive#file"},
			{ID: "f2", ParentID: "", Name: "other.txt", Kind: "drive#file"}},
		"VO2": {{ID: "f3", ParentID: "", Name: "needle two.mp4", Kind: "drive#file"}},
		// Cached but not favourited: must stay out of the favourite-wide search.
		"VO3": {{ID: "f4", ParentID: "", Name: "needle hidden.mp4", Kind: "drive#file"}},
	} {
		if _, err := s.ReplaceShareCacheDir(ctx, 1000, share, "", at, true, entries); err != nil {
			t.Fatalf("replace %s: %v", share, err)
		}
	}

	hits, total, _, truncated, err := s.SearchShareCache(ctx, 1000, "", "", "needle", 50)
	if err != nil || truncated || total != 2 || len(hits) != 2 {
		t.Fatalf("hits=%d total=%d truncated=%v err=%v", len(hits), total, truncated, err)
	}
	if hits[0].ShareID != "VO1" || hits[0].ShareTitle != "My Share" || hits[0].Name != "Needle One.mp4" {
		t.Fatalf("hit[0] = %+v", hits[0])
	}
	if hits[1].ShareID != "VO2" || hits[1].ShareTitle != "Share Two" || hits[1].Name != "needle two.mp4" {
		t.Fatalf("hit[1] = %+v", hits[1])
	}
	if len(hits[0].Path) != 0 || len(hits[1].Path) != 0 {
		t.Fatalf("root hits should have empty paths: %+v %+v", hits[0].Path, hits[1].Path)
	}

	if hits, total, _, _, err := s.SearchShareCache(ctx, 1001, "", "", "needle", 50); err != nil || total != 0 || len(hits) != 0 {
		t.Fatalf("uid 1001 sees hits=%d total=%d err=%v", len(hits), total, err)
	}
}

func TestShareCacheSearchSubtree(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if _, err := s.AddShareFavorite(ctx, 1000, "VO1", "Share", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}

	steps := []struct {
		folder  string
		entries []ShareCacheEntry
	}{
		{"", []ShareCacheEntry{
			{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"},
			{ID: "r1", ParentID: "", Name: "root-needle.txt", Kind: "drive#file"},
		}},
		{"d1", []ShareCacheEntry{
			{ID: "d2", ParentID: "d1", Name: "Grand", Kind: "drive#folder"},
			{ID: "c1", ParentID: "d1", Name: "child-needle.txt", Kind: "drive#file"},
		}},
		{"d2", []ShareCacheEntry{
			{ID: "g1", ParentID: "d2", Name: "needle a.txt", Kind: "drive#file"},
			{ID: "g2", ParentID: "d2", Name: "needle b.txt", Kind: "drive#file"},
			{ID: "g3", ParentID: "d2", Name: "zzz.txt", Kind: "drive#file"},
		}},
	}
	for _, st := range steps {
		if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", st.folder, at, true, st.entries); err != nil {
			t.Fatalf("replace %q: %v", st.folder, err)
		}
	}

	hits, total, local, truncated, err := s.SearchShareCache(ctx, 1000, "VO1", "d2", "needle", 50)
	if err != nil || truncated || total != 2 || local != 2 || len(hits) != 2 {
		t.Fatalf("d2 hits=%d total=%d local=%d truncated=%v err=%v", len(hits), total, local, truncated, err)
	}
	if hits[0].Name != "needle a.txt" || hits[1].Name != "needle b.txt" {
		t.Fatalf("order = %q, %q", hits[0].Name, hits[1].Name)
	}
	for _, h := range hits {
		want := []ShareCachePathNode{{ID: "d1", Name: "Sub"}, {ID: "d2", Name: "Grand"}}
		if !reflect.DeepEqual(h.Path, want) {
			t.Fatalf("path = %+v, want %+v", h.Path, want)
		}
	}

	// folder_id="" searches the whole share; only r1 is in the root itself.
	if _, total, local, _, err := s.SearchShareCache(ctx, 1000, "VO1", "", "needle", 50); err != nil || total != 4 || local != 1 {
		t.Fatalf("whole share total=%d local=%d err=%v", total, local, err)
	}
	// d1 still includes its own hits and every descendant; one hit is local.
	if _, total, local, _, err := s.SearchShareCache(ctx, 1000, "VO1", "d1", "needle", 50); err != nil || total != 3 || local != 1 {
		t.Fatalf("d1 subtree total=%d local=%d err=%v", total, local, err)
	}
	// The local count stays distinct from the subtree total when only
	// descendants match.
	if _, total, local, _, err := s.SearchShareCache(ctx, 1000, "VO1", "d1", "zzz", 50); err != nil || total != 1 || local != 0 {
		t.Fatalf("d1 descendant-only total=%d local=%d err=%v", total, local, err)
	}

	// limit+1 probes truncation; total still counts every match.
	hits, total, _, truncated, err = s.SearchShareCache(ctx, 1000, "VO1", "d2", "needle", 1)
	if err != nil || !truncated || total != 2 || len(hits) != 1 {
		t.Fatalf("limited hits=%d total=%d truncated=%v err=%v", len(hits), total, truncated, err)
	}

	// Another share with the same word must not leak into this single-share search.
	if _, err := s.AddShareFavorite(ctx, 1000, "VO2", "Other", ""); err != nil {
		t.Fatalf("add favorite 2: %v", err)
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO2", "", at, true, []ShareCacheEntry{
		{ID: "o1", ParentID: "", Name: "needle other.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace VO2: %v", err)
	}
	if _, total, _, _, err := s.SearchShareCache(ctx, 1000, "VO1", "", "needle", 50); err != nil || total != 4 {
		t.Fatalf("VO1 total after VO2 = %d err=%v", total, err)
	}
}

func TestShareCacheSearchEscapesWildcards(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if _, err := s.AddShareFavorite(ctx, 1000, "VO1", "Share", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "100% real.mp4", Kind: "drive#file"},
		{ID: "f2", ParentID: "", Name: "a_b.txt", Kind: "drive#file"},
		{ID: "f3", ParentID: "", Name: `back\slash.txt`, Kind: "drive#file"},
		{ID: "f4", ParentID: "", Name: "plain.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"%", []string{"100% real.mp4"}},
		{"_", []string{"a_b.txt"}},
		{`\`, []string{`back\slash.txt`}},
		{"0%", []string{"100% real.mp4"}},
		{"plain", []string{"plain.txt"}},
	} {
		hits, total, _, _, err := s.SearchShareCache(ctx, 1000, "VO1", "", tc.query, 50)
		if err != nil {
			t.Fatalf("query %q: %v", tc.query, err)
		}
		got := []string{}
		for _, h := range hits {
			got = append(got, h.Name)
		}
		if total != len(tc.want) || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("query %q = %v total=%d, want %v", tc.query, got, total, tc.want)
		}
	}
}

func TestSearchShareCacheAndOrGroups(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if _, err := s.AddShareFavorite(ctx, 1000, "VO1", "Share", ""); err != nil {
		t.Fatalf("add favorite: %v", err)
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", ParentID: "", Name: "Foo Bar.mp4", Kind: "drive#file"},
		{ID: "f2", ParentID: "", Name: "BAZ song.mp3", Kind: "drive#file"},
		{ID: "f3", ParentID: "", Name: "foo only.txt", Kind: "drive#file"},
		{ID: "f4", ParentID: "", Name: "bar only.txt", Kind: "drive#file"},
		{ID: "f5", ParentID: "", Name: "foo baz mix.txt", Kind: "drive#file"},
		{ID: "f6", ParentID: "", Name: "100% real.mp4", Kind: "drive#file"},
		{ID: "f7", ParentID: "", Name: "100x other.mp4", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	cases := []struct {
		query string
		want  []string
	}{
		// (foo AND bar) OR baz.
		{"foo&bar|baz", []string{"BAZ song.mp3", "Foo Bar.mp4", "foo baz mix.txt"}},
		{"foo&bar", []string{"Foo Bar.mp4"}},
		{"foo|baz", []string{"BAZ song.mp3", "Foo Bar.mp4", "foo baz mix.txt", "foo only.txt"}},
		// Whitespace around terms is ignored, and matching stays case-insensitive.
		{" FOO & bar ", []string{"Foo Bar.mp4"}},
		// Operators alone leave nothing to match.
		{"&| ", []string{}},
		{"||", []string{}},
		// LIKE metacharacters still match literally.
		{"100%", []string{"100% real.mp4"}},
	}
	for _, tc := range cases {
		hits, total, _, truncated, err := s.SearchShareCache(ctx, 1000, "VO1", "", tc.query, 50)
		if err != nil {
			t.Fatalf("query %q: %v", tc.query, err)
		}
		got := []string{}
		for _, h := range hits {
			got = append(got, h.Name)
		}
		if total != len(tc.want) || truncated || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("query %q = %v total=%d truncated=%v, want %v", tc.query, got, total, truncated, tc.want)
		}
	}
}

func TestShareCacheFolderPath(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	for _, st := range []struct {
		folder  string
		entries []ShareCacheEntry
	}{
		{"", []ShareCacheEntry{{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"}}},
		{"d1", []ShareCacheEntry{{ID: "d2", ParentID: "d1", Name: "Grand", Kind: "drive#folder"}}},
		{"d2", []ShareCacheEntry{{ID: "f1", ParentID: "d2", Name: "a.txt", Kind: "drive#file"}}},
	} {
		if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", st.folder, at, true, st.entries); err != nil {
			t.Fatalf("replace %q: %v", st.folder, err)
		}
	}

	path, err := s.FolderPath(ctx, 1000, "VO1", "d2")
	if err != nil {
		t.Fatalf("folder path: %v", err)
	}
	want := []ShareCachePathNode{{ID: "d1", Name: "Sub"}, {ID: "d2", Name: "Grand"}}
	if !reflect.DeepEqual(path, want) {
		t.Fatalf("path = %+v, want %+v", path, want)
	}
	if path, err := s.FolderPath(ctx, 1000, "VO1", ""); err != nil || len(path) != 0 {
		t.Fatalf("root path = %+v err=%v", path, err)
	}
	if path, err := s.FolderPath(ctx, 1000, "VO1", "ghost"); err != nil || len(path) != 0 {
		t.Fatalf("missing path = %+v err=%v", path, err)
	}
}

func TestShareCachePruneRemovesVanished(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	for _, uid := range []int{1000, 1001} {
		for _, st := range []struct {
			folder  string
			entries []ShareCacheEntry
		}{
			{"", []ShareCacheEntry{
				{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"},
				{ID: "f_root", ParentID: "", Name: "root.txt", Kind: "drive#file"},
			}},
			{"d1", []ShareCacheEntry{
				{ID: "d2", ParentID: "d1", Name: "Grand", Kind: "drive#folder"},
				{ID: "f_child", ParentID: "d1", Name: "child.txt", Kind: "drive#file"},
			}},
			{"d2", []ShareCacheEntry{
				{ID: "f_grand", ParentID: "d2", Name: "grand.txt", Kind: "drive#file"},
			}},
		} {
			if _, err := s.ReplaceShareCacheDir(ctx, uid, "VO1", st.folder, at, true, st.entries); err != nil {
				t.Fatalf("replace uid=%d %q: %v", uid, st.folder, err)
			}
		}
	}

	if err := s.PruneShareCache(ctx, 1000, "VO1", map[string]bool{"": true}); err != nil {
		t.Fatalf("prune: %v", err)
	}

	dirs, err := s.ListShareCacheDirs(ctx, 1000, "VO1")
	if err != nil || len(dirs) != 1 || dirs[0].FolderID != "" {
		t.Fatalf("dirs after prune = %+v err=%v", dirs, err)
	}
	_, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil || len(rows) != 1 || rows[0].ID != "f_root" {
		t.Fatalf("root rows after prune = %+v err=%v", rows, err)
	}
	for _, gone := range []string{"d1", "d2"} {
		if _, _, err := s.GetShareCacheDir(ctx, 1000, "VO1", gone); !errors.Is(err, ErrNotFound) {
			t.Fatalf("folder %s survived prune: %v", gone, err)
		}
	}

	// The other user's identical tree is untouched.
	if _, rows, err := s.GetShareCacheDir(ctx, 1001, "VO1", "d1"); err != nil || len(rows) != 2 {
		t.Fatalf("uid 1001 d1 after prune = %+v err=%v", rows, err)
	}
}

func TestShareCachePruneKeepsMultipleVisitedFolders(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for _, st := range []struct {
		folder  string
		entries []ShareCacheEntry
	}{
		{"", []ShareCacheEntry{
			{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"},
			{ID: "f_root", ParentID: "", Name: "root.txt", Kind: "drive#file"},
		}},
		{"d1", []ShareCacheEntry{
			{ID: "d2", ParentID: "d1", Name: "Grand", Kind: "drive#folder"},
			{ID: "f_child", ParentID: "d1", Name: "child.txt", Kind: "drive#file"},
		}},
		{"d2", []ShareCacheEntry{
			{ID: "f_grand", ParentID: "d2", Name: "grand.txt", Kind: "drive#file"},
		}},
	} {
		if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", st.folder, at, true, st.entries); err != nil {
			t.Fatalf("replace %q: %v", st.folder, err)
		}
	}

	// A visited set with more than one id must be inserted row by row.
	if err := s.PruneShareCache(ctx, 1000, "VO1", map[string]bool{"": true, "d1": true}); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if _, rows, err := s.GetShareCacheDir(ctx, 1000, "VO1", "d1"); err != nil || len(rows) != 1 || rows[0].ID != "f_child" {
		t.Fatalf("visited child rows = %+v err=%v", rows, err)
	}
	if _, _, err := s.GetShareCacheDir(ctx, 1000, "VO1", "d2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unvisited grandchild survived: %v", err)
	}
}

func TestShareCacheStateRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	first := ShareCacheState{
		ShareID:     "VO1",
		Title:       "分享一",
		Owner:       "owner",
		IndexedAt:   "2026-12-08T12:00:00.123456789Z",
		AttemptedAt: "2026-12-08T12:30:00.987654321Z",
		Dirs:        3,
		Entries:     10,
		Truncated:   true,
		Error:       "boom",
	}
	if err := s.PutShareCacheState(ctx, 1000, first); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := s.GetShareCacheState(ctx, 1000, "VO1")
	if err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("get = %+v err=%v", got, err)
	}

	updated := first
	updated.Dirs = 4
	updated.Truncated = false
	updated.Error = ""
	if err := s.PutShareCacheState(ctx, 1000, updated); err != nil {
		t.Fatalf("put update: %v", err)
	}
	if got, err := s.GetShareCacheState(ctx, 1000, "VO1"); err != nil || !reflect.DeepEqual(got, updated) {
		t.Fatalf("get updated = %+v err=%v", got, err)
	}

	if err := s.PutShareCacheState(ctx, 1000, ShareCacheState{ShareID: "VO2"}); err != nil {
		t.Fatalf("put second: %v", err)
	}
	states, err := s.ListShareCacheStates(ctx, 1000)
	if err != nil || len(states) != 2 || states[0].ShareID != "VO1" || states[1].ShareID != "VO2" {
		t.Fatalf("states = %+v err=%v", states, err)
	}

	if _, err := s.GetShareCacheState(ctx, 1001, "VO1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("uid 1001 get err = %v", err)
	}
	if states, err := s.ListShareCacheStates(ctx, 1001); err != nil || len(states) != 0 {
		t.Fatalf("uid 1001 states = %+v err=%v", states, err)
	}
}

func TestShareCacheListsAndCounts(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	// Counts are maintained on state rows; create the rows first so the
	// direct directory writes below can move them.
	for _, row := range []struct {
		uid     int
		shareID string
	}{{1000, "VO1"}, {1000, "VO2"}, {1001, "VO1"}} {
		if err := s.PutShareCacheState(ctx, row.uid, ShareCacheState{ShareID: row.shareID}); err != nil {
			t.Fatalf("seed state %d/%s: %v", row.uid, row.shareID, err)
		}
	}

	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "d1", ParentID: "", Name: "Sub", Kind: "drive#folder"},
	}); err != nil {
		t.Fatalf("replace VO1 root: %v", err)
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "d1", at, true, []ShareCacheEntry{
		{ID: "f1", ParentID: "d1", Name: "a.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace VO1 d1: %v", err)
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO2", "", at, false, []ShareCacheEntry{
		{ID: "f2", ParentID: "", Name: "b.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace VO2: %v", err)
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1001, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f3", ParentID: "", Name: "c.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace uid 1001: %v", err)
	}

	if ids, err := s.ListShareCacheShareIDs(ctx, 1000); err != nil || !reflect.DeepEqual(ids, []string{"VO1", "VO2"}) {
		t.Fatalf("share ids = %v err=%v", ids, err)
	}
	dirs, err := s.ListShareCacheDirs(ctx, 1000, "VO1")
	if err != nil || len(dirs) != 2 || dirs[0].FolderID != "" || dirs[1].FolderID != "d1" {
		t.Fatalf("dirs = %+v err=%v", dirs, err)
	}
	if !dirs[0].Complete || dirs[0].FetchedAt.IsZero() {
		t.Fatalf("root dir = %+v", dirs[0])
	}

	// VO1 finished a complete crawl; VO2 was only attempted. The totals count
	// indexed shares only, so the attempted-but-unindexed share is excluded
	// while its cached dirs and entries still count.
	stamp := "2026-12-08T12:00:00Z"
	if err := s.PutShareCacheState(ctx, 1000, ShareCacheState{ShareID: "VO1", IndexedAt: stamp, AttemptedAt: stamp}); err != nil {
		t.Fatalf("put state 1: %v", err)
	}
	if err := s.PutShareCacheState(ctx, 1000, ShareCacheState{ShareID: "VO2", AttemptedAt: stamp}); err != nil {
		t.Fatalf("put state 2: %v", err)
	}
	shares, dirCount, entryCount, err := s.CountShareCache(ctx, 1000)
	if err != nil || shares != 1 || dirCount != 3 || entryCount != 3 {
		t.Fatalf("counts = %d/%d/%d err=%v", shares, dirCount, entryCount, err)
	}
	shares, dirCount, entryCount, err = s.CountShareCache(ctx, 1001)
	if err != nil || shares != 0 || dirCount != 1 || entryCount != 1 {
		t.Fatalf("uid 1001 counts = %d/%d/%d err=%v", shares, dirCount, entryCount, err)
	}
}
