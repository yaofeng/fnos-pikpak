package store

import (
	"context"
	"database/sql"
	"os"
	"sort"
	"strings"
	"unicode/utf8"
)

// SearchMode says which index a cache search uses. FTS is a trigram index and
// needs every word to be at least three Unicode characters; LIKE is the
// bounded fallback for shorter words and for caches whose index is not built.
type SearchMode string

const (
	SearchModeFTS  SearchMode = "fts"
	SearchModeLike SearchMode = "like"
)

// ShareCacheSearchLikeCap bounds both search paths. A LIKE query stops at
// cap+1 rows; an FTS query counts and fetches in bounded MATCH order and sorts
// only the returned page. Either way total is a lower bound when the cap is
// reached, never a count over an unbounded match set.
const ShareCacheSearchLikeCap = 500

// cacheFTSEnv is the documented rollback switch: "off" forces every search
// through the LIKE path even when the trigram index is ready.
const cacheFTSEnv = "PIKPAK_CACHE_FTS"

func cacheFTSEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv(cacheFTSEnv)), "off")
}

// shareCacheSearchTerms splits a query into OR groups of AND terms. "a&b|c"
// becomes [["a","b"],["c"]]. Terms are trimmed and lowered; empty terms
// (including a query of only operators) produce no groups.
func shareCacheSearchTerms(query string) [][]string {
	groups := make([][]string, 0, 1)
	for _, group := range strings.Split(query, "|") {
		terms := make([]string, 0, 1)
		for _, term := range strings.Split(group, "&") {
			term = strings.ToLower(strings.TrimSpace(term))
			if term == "" {
				continue
			}
			terms = append(terms, term)
		}
		if len(terms) > 0 {
			groups = append(groups, terms)
		}
	}
	return groups
}

// prepareCacheSearch decides how a query is executed. Every term is at least
// three Unicode characters only then can the trigram index answer it: FTS
// returns a MATCH string with each term quoted (and internal quotes doubled),
// AND inside a group and OR between groups. Any shorter term sends the whole
// query to the bounded LIKE path and its terms are returned for that query.
func prepareCacheSearch(query string) (mode SearchMode, ftsQuery string, likeTerms []string, ok bool) {
	groups := shareCacheSearchTerms(query)
	if len(groups) == 0 {
		return "", "", nil, false
	}

	shortest := -1
	for _, terms := range groups {
		for _, term := range terms {
			if n := utf8.RuneCountInString(term); shortest < 0 || n < shortest {
				shortest = n
			}
		}
	}
	if shortest < 3 {
		for _, terms := range groups {
			likeTerms = append(likeTerms, terms...)
		}
		return SearchModeLike, "", likeTerms, true
	}

	ors := make([]string, 0, len(groups))
	for _, terms := range groups {
		ands := make([]string, 0, len(terms))
		for _, term := range terms {
			// Quoting the whole term keeps FTS operators and punctuation literal;
			// a quote inside the term is escaped by doubling it.
			ands = append(ands, `"`+strings.ReplaceAll(term, `"`, `""`)+`"`)
		}
		ors = append(ors, "("+strings.Join(ands, " AND ")+")")
	}
	return SearchModeFTS, strings.Join(ors, " OR "), nil, true
}

// ShareCacheFTSStatus is the observable state of the trigram index. Enabled is
// false when the cache split or FTS is switched off; Available is false when
// this build's SQLite cannot create the table; Ready is false until the
// background backfill has indexed every pre-existing row.
type ShareCacheFTSStatus struct {
	Enabled       bool
	Available     bool
	Ready         bool
	BackfillDone  int64
	BackfillTotal int64
	Error         string
}

// ShareCacheFTSStatus reads the index state from cache_meta. A disabled split
// or a legacy cache database reports a zero status without an error.
func (s *Store) ShareCacheFTSStatus() (ShareCacheFTSStatus, error) {
	if s.cache == nil {
		return ShareCacheFTSStatus{}, nil
	}
	db := s.cache.read
	st := ShareCacheFTSStatus{Enabled: cacheFTSEnabled()}
	available, err := cacheMetaValue(db, "fts_available")
	if err != nil {
		return st, err
	}
	ready, err := cacheMetaValue(db, "fts_ready")
	if err != nil {
		return st, err
	}
	st.Available = available == "1"
	st.Ready = ready == "1"
	st.BackfillDone = cacheMetaInt(db, "fts_backfill_done")
	st.BackfillTotal = cacheMetaInt(db, "fts_backfill_total")
	st.Error, err = cacheMetaValue(db, "fts_error")
	return st, err
}

// cacheFTSReady reports whether a query may use the trigram index right now.
func (s *Store) cacheFTSReady(ctx context.Context) bool {
	if s.cache == nil || !cacheFTSEnabled() {
		return false
	}
	var available, ready string
	err := s.cache.read.QueryRowContext(ctx, `SELECT
  COALESCE((SELECT value FROM cache_meta WHERE key = 'fts_available'), ''),
  COALESCE((SELECT value FROM cache_meta WHERE key = 'fts_ready'), '')`).Scan(&available, &ready)
	return err == nil && available == "1" && ready == "1"
}

// searchShareCacheFTS runs the same scoped search as the LIKE path through the
// trigram index. Matches are fetched in index order with a bounded LIMIT and
// the returned page is sorted afterwards. Sorting every match by name would
// mean reading tens of thousands of content rows per search on the 500k
// dataset (measured ~100ms+), while the UI only shows one page; the page order
// the user sees is unchanged. total is bounded the same way: a term matching
// more than ShareCacheSearchLikeCap rows reports a lower bound instead of
// paying an exact COUNT over every match.
//
// CROSS JOIN keeps the loop order at the FTS index. Without it SQLite can drive
// the query from the entries name index (the ORDER BY column) and probe FTS
// once per cached row, turning a 200-row search into a cache-wide scan.
func (s *Store) searchShareCacheFTS(ctx context.Context, uid int, shareID, folderID, ftsQuery string, limit int) (hits []ShareCacheHit, total, localTotal int, truncated bool, err error) {
	if limit > ShareCacheSearchLikeCap {
		limit = ShareCacheSearchLikeCap
	}
	db := s.cacheReader()
	favoriteJoin, favoriteLeftJoin, titleExpr := s.shareCacheSearchScope()
	hitColumns := shareCacheHitColumns(titleExpr)

	const ftsFrom = `
FROM share_cache_fts
CROSS JOIN share_cache_entries e ON e.rowid = share_cache_fts.rowid
`
	boundedCount := func(inner string, args ...any) (int, bool, error) {
		var n int
		args = append(args, ShareCacheSearchLikeCap+1)
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+inner+` LIMIT ?)`, args...).Scan(&n); err != nil {
			return 0, false, err
		}
		if n > ShareCacheSearchLikeCap {
			return ShareCacheSearchLikeCap, true, nil
		}
		return n, false, nil
	}

	var (
		rows   *sql.Rows
		capped bool
	)
	switch {
	case shareID == "":
		scope := ftsFrom + favoriteJoin + `
WHERE e.uid = ? AND share_cache_fts MATCH ?`
		if total, capped, err = boundedCount(`SELECT 1`+scope, uid, ftsQuery); err != nil {
			return nil, 0, 0, false, err
		}
		// A favourite-wide search has no "current folder", so every match is
		// local to the only scope it has.
		localTotal = total
		rows, err = db.QueryContext(ctx, `SELECT `+hitColumns+scope+` LIMIT ?`,
			uid, ftsQuery, limit+1)
	case folderID == "":
		// A whole-share search needs no subtree walk: every cached row of the
		// share is already in scope.
		scope := ftsFrom + favoriteLeftJoin + `
WHERE e.uid = ? AND e.share_id = ? AND share_cache_fts MATCH ?`
		if total, capped, err = boundedCount(`SELECT 1`+scope, uid, shareID, ftsQuery); err != nil {
			return nil, 0, 0, false, err
		}
		if localTotal, _, err = boundedCount(`SELECT 1`+ftsFrom+`
WHERE e.uid = ? AND e.share_id = ? AND e.parent_id = ? AND share_cache_fts MATCH ?`,
			uid, shareID, folderID, ftsQuery); err != nil {
			return nil, 0, 0, false, err
		}
		rows, err = db.QueryContext(ctx, `SELECT `+hitColumns+scope+` LIMIT ?`,
			uid, shareID, ftsQuery, limit+1)
	default:
		const cte = `WITH RECURSIVE sub(id) AS (
  SELECT ?
  UNION
  SELECT e.file_id FROM share_cache_entries e JOIN sub s ON e.parent_id = s.id
  WHERE e.uid = ? AND e.share_id = ? AND e.kind = 'drive#folder'
)`
		if total, capped, err = boundedCount(cte+`SELECT 1`+ftsFrom+`
JOIN sub s ON e.parent_id = s.id
WHERE e.uid = ? AND e.share_id = ? AND share_cache_fts MATCH ?`,
			folderID, uid, shareID, uid, shareID, ftsQuery); err != nil {
			return nil, 0, 0, false, err
		}
		if localTotal, _, err = boundedCount(cte+`SELECT 1`+ftsFrom+`
JOIN sub s ON e.parent_id = s.id
WHERE e.uid = ? AND e.share_id = ? AND e.parent_id = ? AND share_cache_fts MATCH ?`,
			folderID, uid, shareID, uid, shareID, folderID, ftsQuery); err != nil {
			return nil, 0, 0, false, err
		}
		rows, err = db.QueryContext(ctx, cte+`SELECT `+hitColumns+ftsFrom+favoriteLeftJoin+`
JOIN sub s ON e.parent_id = s.id
WHERE e.uid = ? AND e.share_id = ? AND share_cache_fts MATCH ?
LIMIT ?`,
			folderID, uid, shareID, uid, shareID, ftsQuery, limit+1)
	}
	if err != nil {
		return nil, 0, 0, false, err
	}

	hits, err = collectShareCacheHits(rows)
	if err != nil {
		return nil, 0, 0, false, err
	}
	// Sort the page here: name_lower is the lowered name stored by the writer.
	sort.SliceStable(hits, func(i, j int) bool {
		ni, nj := strings.ToLower(hits[i].Name), strings.ToLower(hits[j].Name)
		if ni != nj {
			return ni < nj
		}
		return hits[i].ID < hits[j].ID
	})
	truncated = capped || len(hits) > limit
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if err := s.attachShareCachePaths(ctx, uid, hits); err != nil {
		return nil, 0, 0, false, err
	}
	return hits, total, localTotal, truncated, nil
}

// BackfillShareCacheFTS indexes up to batch pre-existing entries, resuming
// from the rowid cursor stored in cache_meta. The FTS inserts and the cursor
// update share one transaction, so an interruption never leaves a half batch;
// re-indexing a row is harmless (an identical insert is idempotent), which is
// what makes a crash-and-rerun safe even against rows the triggers already
// indexed. The returned status describes the state after the batch.
func (s *Store) BackfillShareCacheFTS(ctx context.Context, batch int) (ShareCacheFTSStatus, error) {
	st, err := s.ShareCacheFTSStatus()
	if err != nil || s.cache == nil || !st.Enabled || !st.Available || st.Ready {
		return st, err
	}
	if batch <= 0 {
		batch = 1000
	}

	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return st, err
	}
	defer func() { _ = tx.Rollback() }()

	// A cache upgraded from PR-5 has no backfill baseline yet. Create the
	// missing rows lazily so a manual meta reset (or an interrupted first run)
	// still converges.
	var haveRotate, haveDone, haveTotal, haveMax int
	if err := tx.QueryRowContext(ctx, `SELECT
  (SELECT COUNT(*) FROM cache_meta WHERE key = 'fts_backfill_rowid'),
  (SELECT COUNT(*) FROM cache_meta WHERE key = 'fts_backfill_done'),
  (SELECT COUNT(*) FROM cache_meta WHERE key = 'fts_backfill_total'),
  (SELECT COUNT(*) FROM cache_meta WHERE key = 'fts_backfill_max_rowid')`).
		Scan(&haveRotate, &haveDone, &haveTotal, &haveMax); err != nil {
		return st, err
	}
	putMeta := func(key, value string) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO cache_meta(key, value) VALUES(?, ?)`, key, value)
		return err
	}
	if haveRotate == 0 {
		if err := putMeta("fts_backfill_rowid", "0"); err != nil {
			return st, err
		}
	}
	if haveDone == 0 {
		if err := putMeta("fts_backfill_done", "0"); err != nil {
			return st, err
		}
	}
	if haveTotal == 0 || haveMax == 0 {
		var entries, maxRowID int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(rowid), 0) FROM share_cache_entries`).
			Scan(&entries, &maxRowID); err != nil {
			return st, err
		}
		if haveTotal == 0 {
			if err := putMeta("fts_backfill_total", cacheIntText(entries)); err != nil {
				return st, err
			}
		}
		if haveMax == 0 {
			if err := putMeta("fts_backfill_max_rowid", cacheIntText(maxRowID)); err != nil {
				return st, err
			}
		}
	}

	var cursor, done, maxRowID int64
	if err := tx.QueryRowContext(ctx, `SELECT
  COALESCE((SELECT CAST(value AS INTEGER) FROM cache_meta WHERE key = 'fts_backfill_rowid'), 0),
  COALESCE((SELECT CAST(value AS INTEGER) FROM cache_meta WHERE key = 'fts_backfill_done'), 0),
  COALESCE((SELECT CAST(value AS INTEGER) FROM cache_meta WHERE key = 'fts_backfill_max_rowid'), 0)`).
		Scan(&cursor, &done, &maxRowID); err != nil {
		return st, err
	}

	type ftsRow struct {
		id   int64
		name string
	}
	rows, err := tx.QueryContext(ctx, `
SELECT rowid, name FROM share_cache_entries
WHERE rowid > ? ORDER BY rowid LIMIT ?`, cursor, batch)
	if err != nil {
		return st, err
	}
	pending := make([]ftsRow, 0, batch)
	for rows.Next() {
		var r ftsRow
		if err := rows.Scan(&r.id, &r.name); err != nil {
			_ = rows.Close()
			return st, err
		}
		pending = append(pending, r)
	}
	if err := rows.Close(); err != nil {
		return st, err
	}
	if err := rows.Err(); err != nil {
		return st, err
	}

	finished := len(pending) == 0 || cursor >= maxRowID
	if len(pending) > 0 {
		// One multi-row INSERT per chunk keeps the per-row FTS work inside
		// SQLite instead of paying a Go call (and a race-detector check) for
		// every one of 500k rows.
		const insertBatch = 500
		for start := 0; start < len(pending); start += insertBatch {
			end := start + insertBatch
			if end > len(pending) {
				end = len(pending)
			}
			chunk := pending[start:end]
			var sqlText strings.Builder
			sqlText.WriteString(`INSERT INTO share_cache_fts(rowid, name) VALUES `)
			args := make([]any, 0, len(chunk)*2)
			for i, r := range chunk {
				if i > 0 {
					sqlText.WriteByte(',')
				}
				sqlText.WriteString(`(?,?)`)
				args = append(args, r.id, r.name)
			}
			if _, err := tx.ExecContext(ctx, sqlText.String(), args...); err != nil {
				return st, err
			}
		}
		cursor = pending[len(pending)-1].id
		done += int64(len(pending))
		if cursor >= maxRowID {
			finished = true
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE cache_meta SET value = ? WHERE key = 'fts_backfill_rowid'`,
		cacheIntText(cursor)); err != nil {
		return st, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cache_meta SET value = ? WHERE key = 'fts_backfill_done'`,
		cacheIntText(done)); err != nil {
		return st, err
	}
	if finished {
		if _, err := tx.ExecContext(ctx, `UPDATE cache_meta SET value = '1' WHERE key = 'fts_ready'`); err != nil {
			return st, err
		}
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	return s.ShareCacheFTSStatus()
}

// cacheIntText formats a counter for a cache_meta row.
func cacheIntText(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// suspendShareCacheFTS turns the FTS triggers off for the one-time bulk legacy
// copy and switches searches to LIKE until the background backfill catches up.
// Indexing 500k copied rows through per-row triggers would dominate the
// upgrade; the resumable backfill does that work at P4 pace instead.
func (s *Store) suspendShareCacheFTS(ctx context.Context) error {
	if s.cache == nil {
		return nil
	}
	available, err := cacheMetaValue(s.cache.read, "fts_available")
	if err != nil || available != "1" {
		return err
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var entries, maxRowID int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(rowid), 0) FROM share_cache_entries`).
		Scan(&entries, &maxRowID); err != nil {
		return err
	}
	for key, value := range map[string]string{
		"fts_suspend":            "1",
		"fts_ready":              "0",
		"fts_backfill_rowid":     "0",
		"fts_backfill_done":      "0",
		"fts_backfill_total":     cacheIntText(entries),
		"fts_backfill_max_rowid": cacheIntText(maxRowID),
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cache_meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := s.dropShareCacheFTSTriggers(ctx); err != nil {
		return err
	}
	return nil
}

// resumeShareCacheFTS re-enables the triggers when the legacy copy ends and
// re-bases the backfill at rowid zero: every row written while the triggers
// were suspended still needs indexing, and the background loop walks them in
// durable batches without blocking startup or the copy.
func (s *Store) resumeShareCacheFTS(ctx context.Context) error {
	if s.cache == nil {
		return nil
	}
	available, err := cacheMetaValue(s.cache.read, "fts_available")
	if err != nil || available != "1" {
		return err
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Re-create the triggers before the baseline moves: a write that lands
	// between the two is then either indexed by the trigger or picked up by the
	// backfill, never lost.
	for _, stmt := range cacheFTSTriggerStatements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	var entries, maxRowID int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(rowid), 0) FROM share_cache_entries`).
		Scan(&entries, &maxRowID); err != nil {
		return err
	}
	for key, value := range map[string]string{
		"fts_ready":              "0",
		"fts_backfill_rowid":     "0",
		"fts_backfill_done":      "0",
		"fts_backfill_total":     cacheIntText(entries),
		"fts_backfill_max_rowid": cacheIntText(maxRowID),
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cache_meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cache_meta WHERE key = 'fts_suspend'`); err != nil {
		return err
	}
	return tx.Commit()
}

// dropShareCacheFTSTriggers removes the three sync triggers around a bulk
// copy. The suspension flag makes them no-ops anyway; dropping them removes
// even the per-row metadata probe, which matters for 500k rows under -race.
func (s *Store) dropShareCacheFTSTriggers(ctx context.Context) error {
	for _, stmt := range []string{
		`DROP TRIGGER IF EXISTS share_cache_fts_ai`,
		`DROP TRIGGER IF EXISTS share_cache_fts_ad`,
		`DROP TRIGGER IF EXISTS share_cache_fts_au`,
	} {
		if _, err := s.cache.write.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
