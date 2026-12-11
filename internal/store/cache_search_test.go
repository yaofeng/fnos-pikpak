package store

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// addSearchFavorite makes the share visible to favourite-wide searches.
func addSearchFavorite(t *testing.T, s *Store, uid int, shareID string) {
	t.Helper()
	if _, err := s.AddShareFavorite(context.Background(), uid, shareID, shareID, ""); err != nil {
		t.Fatalf("add favorite %s: %v", shareID, err)
	}
}

func searchNames(t *testing.T, s *Store, uid int, shareID, folderID, query string, limit int) ([]string, int, int, bool) {
	t.Helper()
	hits, total, local, truncated, err := s.SearchShareCache(context.Background(), uid, shareID, folderID, query, limit)
	if err != nil {
		t.Fatalf("search %q: %v", query, err)
	}
	names := make([]string, 0, len(hits))
	for _, h := range hits {
		names = append(names, h.Name)
	}
	return names, total, local, truncated
}

func TestPrepareCacheSearch(t *testing.T) {
	cases := []struct {
		query    string
		mode     SearchMode
		ftsQuery string
		like     []string
		ok       bool
	}{
		{query: "", ok: false},
		{query: "   ", ok: false},
		{query: "&|", ok: false},
		{query: "||", ok: false},
		{query: "abc", mode: SearchModeFTS, ftsQuery: `("abc")`, ok: true},
		{query: "ab", mode: SearchModeLike, like: []string{"ab"}, ok: true},
		{query: "a", mode: SearchModeLike, like: []string{"a"}, ok: true},
		{query: "复仇者", mode: SearchModeFTS, ftsQuery: `("复仇者")`, ok: true},
		{query: "流浪地球", mode: SearchModeFTS, ftsQuery: `("流浪地球")`, ok: true},
		{query: "Foo", mode: SearchModeFTS, ftsQuery: `("foo")`, ok: true},
		{query: "foo&bar|baz", mode: SearchModeFTS, ftsQuery: `("foo" AND "bar") OR ("baz")`, ok: true},
		{query: " FOO & Bar ", mode: SearchModeFTS, ftsQuery: `("foo" AND "bar")`, ok: true},
		{query: `say "hi"`, mode: SearchModeFTS, ftsQuery: `("say ""hi""")`, ok: true},
		{query: "100%", mode: SearchModeFTS, ftsQuery: `("100%")`, ok: true},
		{query: "a_b", mode: SearchModeFTS, ftsQuery: `("a_b")`, ok: true},
		{query: "ab&复仇者", mode: SearchModeLike, like: []string{"ab", "复仇者"}, ok: true},
		{query: "复仇者|ab", mode: SearchModeLike, like: []string{"复仇者", "ab"}, ok: true},
		{query: "abc&", mode: SearchModeFTS, ftsQuery: `("abc")`, ok: true},
	}
	for _, tc := range cases {
		mode, ftsQuery, like, ok := prepareCacheSearch(tc.query)
		if ok != tc.ok || mode != tc.mode || ftsQuery != tc.ftsQuery || !reflect.DeepEqual(like, tc.like) {
			t.Fatalf("prepareCacheSearch(%q) = (%q,%q,%v,%v), want (%q,%q,%v,%v)",
				tc.query, mode, ftsQuery, like, ok, tc.mode, tc.ftsQuery, tc.like, tc.ok)
		}
	}
}

func TestFTSStatusFreshCacheIsReady(t *testing.T) {
	s, _ := newStore(t)
	st, err := s.ShareCacheFTSStatus()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !st.Available || !st.Ready {
		t.Fatalf("fresh cache fts status = %+v, want available+ready", st)
	}
}

func TestFTSIndexFollowsEntryWrites(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	addSearchFavorite(t, s, 1000, "VO1")

	write := func(stamp time.Time, entries []ShareCacheEntry) {
		t.Helper()
		if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", stamp, true, entries); err != nil {
			t.Fatalf("replace: %v", err)
		}
	}
	write(at, []ShareCacheEntry{
		{ID: "f1", Name: "复仇者联盟.mkv", Kind: "drive#file"},
		{ID: "f2", Name: "阿凡达.mkv", Kind: "drive#file"},
	})

	if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", "复仇者", 50); total != 1 || !reflect.DeepEqual(names, []string{"复仇者联盟.mkv"}) {
		t.Fatalf("after insert: names=%v total=%d", names, total)
	}

	// Rename f1: the update trigger must drop the old tokens.
	write(at.Add(time.Minute), []ShareCacheEntry{
		{ID: "f1", Name: "复仇者联盟4终局之战.mkv", Kind: "drive#file"},
		{ID: "f2", Name: "阿凡达.mkv", Kind: "drive#file"},
	})
	if names, _, _, _ := searchNames(t, s, 1000, "VO1", "", "终局", 50); !reflect.DeepEqual(names, []string{"复仇者联盟4终局之战.mkv"}) {
		t.Fatalf("after rename, 终局 = %v", names)
	}

	// Delete everything: the delete trigger must empty the index.
	write(at.Add(2*time.Minute), nil)
	for _, q := range []string{"复仇者", "阿凡达", "终局"} {
		if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", q, 50); total != 0 || len(names) != 0 {
			t.Fatalf("after delete, %q = %v total=%d", q, names, total)
		}
	}
}

func TestSearchShareCacheGoldenCases(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	addSearchFavorite(t, s, 1000, "VO1")
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f01", Name: "流浪地球.mkv", Kind: "drive#file"},
		{ID: "f02", Name: "三体.mp4", Kind: "drive#file"},
		{ID: "f03", Name: "复仇者联盟.mkv", Kind: "drive#file"},
		{ID: "f04", Name: "复仇者联盟3.mkv", Kind: "drive#file"},
		{ID: "f05", Name: "复仇者联盟4终局之战.mkv", Kind: "drive#file"},
		{ID: "f06", Name: "Foo Bar.mp4", Kind: "drive#file"},
		{ID: "f07", Name: "foobar.txt", Kind: "drive#file"},
		{ID: "f08", Name: "100% real.mkv", Kind: "drive#file"},
		{ID: "f09", Name: "a_b.txt", Kind: "drive#file"},
		{ID: "f10", Name: `back\slash.txt`, Kind: "drive#file"},
		{ID: "f11", Name: `say "hi".mp4`, Kind: "drive#file"},
		{ID: "f12", Name: "foo baz mix.txt", Kind: "drive#file"},
		{ID: "f13", Name: "BAZ song.mp3", Kind: "drive#file"},
		{ID: "f14", Name: "foo only.txt", Kind: "drive#file"},
		{ID: "f15", Name: "bar only.txt", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	cases := []struct {
		query string
		want  []string
	}{
		// A one- or two-character term always uses the bounded LIKE path.
		{"流浪", []string{"流浪地球.mkv"}},
		{"三体", []string{"三体.mp4"}},
		{`\`, []string{`back\slash.txt`}},
		// Three or more characters match through FTS.
		{"复仇者", []string{"复仇者联盟.mkv", "复仇者联盟3.mkv", "复仇者联盟4终局之战.mkv"}},
		{"复仇者联盟", []string{"复仇者联盟.mkv", "复仇者联盟3.mkv", "复仇者联盟4终局之战.mkv"}},
		{"FOO", []string{"Foo Bar.mp4", "foo baz mix.txt", "foo only.txt", "foobar.txt"}},
		{"foo&bar", []string{"Foo Bar.mp4", "foobar.txt"}},
		{"foo&bar|baz", []string{"BAZ song.mp3", "Foo Bar.mp4", "foo baz mix.txt", "foobar.txt"}},
		{`say "hi"`, []string{`say "hi".mp4`}},
		{"100%", []string{"100% real.mkv"}},
		{"a_b", []string{"a_b.txt"}},
		// A mixed query is only as strong as its shortest term.
		{"地球&流浪", []string{"流浪地球.mkv"}},
		{"100%&real", []string{"100% real.mkv"}},
		// Nothing to search for, and a term that matches nothing.
		{"&|", nil},
		{"zzz", nil},
	}
	for _, tc := range cases {
		names, _, _, _ := searchNames(t, s, 1000, "VO1", "", tc.query, 50)
		if len(tc.want) == 0 {
			if len(names) != 0 {
				t.Fatalf("query %q = %v, want none", tc.query, names)
			}
			continue
		}
		if !reflect.DeepEqual(names, tc.want) {
			t.Fatalf("query %q = %v, want %v", tc.query, names, tc.want)
		}
	}

	// Search results and the directory listing describe the same rows.
	_, listing, err := s.GetShareCacheDir(ctx, 1000, "VO1", "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	listed := map[string]bool{}
	for _, e := range listing {
		listed[e.Name] = true
	}
	for _, q := range []string{"复仇者", "流浪", "FOO", "100%"} {
		names, _, _, _ := searchNames(t, s, 1000, "VO1", "", q, 50)
		for _, name := range names {
			if !listed[name] {
				t.Fatalf("search %q returned %q which is not in the directory listing", q, name)
			}
		}
	}
}

func TestSearchShareCacheShortQueryBoundsTotal(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	addSearchFavorite(t, s, 1000, "VO1")
	entries := make([]ShareCacheEntry, 0, 601)
	for i := 0; i < 600; i++ {
		entries = append(entries, ShareCacheEntry{
			ID: fmt.Sprintf("bulk-%d", i), Name: fmt.Sprintf("流浪 %d.mkv", i), Kind: "drive#file",
		})
	}
	entries = append(entries, ShareCacheEntry{ID: "unique", Name: "唯一甲.mkv", Kind: "drive#file"})
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, entries); err != nil {
		t.Fatalf("replace: %v", err)
	}

	names, total, _, truncated := searchNames(t, s, 1000, "VO1", "", "流浪", 200)
	if len(names) != 200 || total != ShareCacheSearchLikeCap || !truncated {
		t.Fatalf("limit 200: len=%d total=%d truncated=%v, want 200/%d/true", len(names), total, truncated, ShareCacheSearchLikeCap)
	}
	names, total, _, truncated = searchNames(t, s, 1000, "VO1", "", "流浪", 500)
	if len(names) != 500 || total != ShareCacheSearchLikeCap || !truncated {
		t.Fatalf("limit 500: len=%d total=%d truncated=%v, want 500/%d/true", len(names), total, truncated, ShareCacheSearchLikeCap)
	}

	// A short query that fits under the cap still reports its exact count.
	names, total, _, truncated = searchNames(t, s, 1000, "VO1", "", "唯一", 500)
	if len(names) != 1 || total != 1 || truncated {
		t.Fatalf("exact short query: names=%v total=%d truncated=%v", names, total, truncated)
	}
}

func TestSearchShareCacheFallsBackWhenFTSUnreadyOrOff(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	addSearchFavorite(t, s, 1000, "VO1")
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", Name: "复仇者联盟.mkv", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	db := cacheWriteDBForTest(t, s)
	if _, err := db.Exec(`UPDATE cache_meta SET value = '0' WHERE key = 'fts_ready'`); err != nil {
		t.Fatalf("mark unready: %v", err)
	}
	if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", "复仇者", 50); total != 1 || len(names) != 1 {
		t.Fatalf("unready fallback: names=%v total=%d", names, total)
	}

	if _, err := db.Exec(`UPDATE cache_meta SET value = '1' WHERE key = 'fts_ready'`); err != nil {
		t.Fatalf("mark ready: %v", err)
	}
	if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", "复仇者", 50); total != 1 || len(names) != 1 {
		t.Fatalf("ready fts: names=%v total=%d", names, total)
	}

	// A broken/missing FTS index must degrade to LIKE, never error or empty.
	if _, err := db.Exec(`DROP TABLE share_cache_fts`); err != nil {
		t.Fatalf("drop fts: %v", err)
	}
	if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", "复仇者", 50); total != 1 || len(names) != 1 {
		t.Fatalf("missing fts fallback: names=%v total=%d", names, total)
	}

	t.Setenv("PIKPAK_CACHE_FTS", "off")
	if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", "复仇者", 50); total != 1 || len(names) != 1 {
		t.Fatalf("fts off fallback: names=%v total=%d", names, total)
	}
}

func TestLegacyMigrationDefersFTSBackfill(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	insertLegacyCacheDir(t, s, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", Name: "复仇者联盟.mkv", Kind: "drive#file"},
		{ID: "f2", Name: "阿凡达.mkv", Kind: "drive#file"},
	})
	insertLegacyCacheState(t, s, 1000, "VO1", "Legacy")
	if err := s.migrateLegacyCache(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// The one-time copy must not pay trigram indexing per row: the index stays
	// unready and the search still works through the bounded LIKE path.
	st, err := s.ShareCacheFTSStatus()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !st.Available || st.Ready {
		t.Fatalf("after legacy copy: %+v, want available and not ready", st)
	}
	if st.BackfillTotal != 2 {
		t.Fatalf("backfill total = %d, want 2", st.BackfillTotal)
	}
	if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", "复仇者", 50); total != 1 || len(names) != 1 {
		t.Fatalf("backfill-period search: names=%v total=%d", names, total)
	}

	for i := 0; i < 5; i++ {
		st, err = s.BackfillShareCacheFTS(ctx, 1)
		if err != nil {
			t.Fatalf("backfill %d: %v", i, err)
		}
		if st.Ready {
			break
		}
	}
	if !st.Ready {
		t.Fatalf("backfill never finished: %+v", st)
	}
	if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", "复仇者", 50); total != 1 || len(names) != 1 {
		t.Fatalf("post-backfill search: names=%v total=%d", names, total)
	}

	// The copy must have cleared fts_suspend: a later write is indexed by the
	// triggers without another backfill pass.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at.Add(time.Hour), true, []ShareCacheEntry{
		{ID: "f3", Name: "星际穿越.mkv", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if names, total, _, _ := searchNames(t, s, 1000, "VO1", "", "星际穿越", 50); total != 1 || !reflect.DeepEqual(names, []string{"星际穿越.mkv"}) {
		t.Fatalf("trigger after migration: names=%v total=%d", names, total)
	}
}

func TestSuspendedFTSRecoversAfterRestart(t *testing.T) {
	s, dir := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, []ShareCacheEntry{
		{ID: "f1", Name: "复仇者联盟.mkv", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if err := s.suspendShareCacheFTS(ctx); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	// A write while the triggers are dropped: it must be picked up by the
	// backfill after the restart repairs the index.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "d1", at.Add(time.Hour), true, []ShareCacheEntry{
		{ID: "f2", ParentID: "d1", Name: "阿凡达.mkv", Kind: "drive#file"},
	}); err != nil {
		t.Fatalf("replace while suspended: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	st, err := reopened.ShareCacheFTSStatus()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.Ready || st.BackfillTotal != 2 {
		t.Fatalf("recovered status = %+v, want not ready with 2 rows", st)
	}
	for i := 0; i < 5; i++ {
		st, err = reopened.BackfillShareCacheFTS(ctx, 1)
		if err != nil {
			t.Fatalf("backfill %d: %v", i, err)
		}
		if st.Ready {
			break
		}
	}
	if !st.Ready {
		t.Fatalf("backfill never finished: %+v", st)
	}
	for _, tc := range []struct {
		query string
		want  string
	}{{"复仇者", "复仇者联盟.mkv"}, {"阿凡达", "阿凡达.mkv"}} {
		names, total, _, _ := searchNames(t, reopened, 1000, "VO1", "", tc.query, 50)
		if total != 1 || !reflect.DeepEqual(names, []string{tc.want}) {
			t.Fatalf("search %q after recovery = %v total=%d", tc.query, names, total)
		}
	}
}

func TestBackfillShareCacheFTSIsResumable(t *testing.T) {
	s, dir := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	addSearchFavorite(t, s, 1000, "VO1")
	entries := []ShareCacheEntry{
		{ID: "f1", Name: "复仇者联盟.mkv", Kind: "drive#file"},
		{ID: "f2", Name: "阿凡达.mkv", Kind: "drive#file"},
		{ID: "f3", Name: "流浪地球.mkv", Kind: "drive#file"},
		{ID: "f4", Name: "星际穿越.mkv", Kind: "drive#file"},
		{ID: "f5", Name: "让子弹飞.mkv", Kind: "drive#file"},
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "VO1", "", at, true, entries); err != nil {
		t.Fatalf("replace: %v", err)
	}

	// Simulate an upgraded cache whose FTS index is empty and not ready.
	db := cacheWriteDBForTest(t, s)
	for _, stmt := range []string{
		`INSERT INTO share_cache_fts(share_cache_fts) VALUES('delete-all')`,
		`UPDATE cache_meta SET value = '0' WHERE key = 'fts_ready'`,
		`DELETE FROM cache_meta WHERE key LIKE 'fts_backfill_%'`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	st, err := s.ShareCacheFTSStatus()
	if err != nil || !st.Available || st.Ready {
		t.Fatalf("upgrade status = %+v err=%v, want available and not ready", st, err)
	}

	// Two rows per batch: the first two calls must leave the backfill unfinished.
	st, err = s.BackfillShareCacheFTS(ctx, 2)
	if err != nil || st.Ready || st.BackfillDone != 2 {
		t.Fatalf("batch 1 = %+v err=%v", st, err)
	}

	// A restart must resume from the persisted cursor instead of redoing rows.
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	reopened, err := Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	st, err = reopened.ShareCacheFTSStatus()
	if err != nil || st.BackfillDone != 2 || st.Ready {
		t.Fatalf("status after restart = %+v err=%v, want done=2 not ready", st, err)
	}

	for i := 0; i < 10; i++ {
		st, err = reopened.BackfillShareCacheFTS(ctx, 2)
		if err != nil {
			t.Fatalf("resume batch %d: %v", i, err)
		}
		if st.Ready {
			break
		}
	}
	if !st.Ready {
		t.Fatalf("backfill never finished: %+v", st)
	}
	if st.BackfillDone != 5 {
		t.Fatalf("backfill done = %d, want 5", st.BackfillDone)
	}

	// Once ready, the rebuilt index serves FTS searches.
	names, total, _, _ := searchNames(t, reopened, 1000, "VO1", "", "复仇者", 50)
	if total != 1 || !reflect.DeepEqual(names, []string{"复仇者联盟.mkv"}) {
		t.Fatalf("post-backfill search = %v total=%d", names, total)
	}
}
