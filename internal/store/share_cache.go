package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
)

// ShareCacheEntry is one row of a cached share directory. ParentID is the
// folder the entry hangs under ("" for the share root).
type ShareCacheEntry struct {
	ID           string
	ParentID     string
	Name         string
	Kind         string
	Size         int64
	Category     string
	MimeType     string
	ModifiedTime string
	Phase        string
	Restored     bool
	Favorited    bool
}

// ShareCacheDir records when a folder was last fetched, when it was last
// calibrated, and the layered refresh policy attached to it. The legacy table
// has no policy columns: it reports zero values and the split cache is off.
type ShareCacheDir struct {
	FolderID string
	// FetchedAt is when the current snapshot rows were written.
	FetchedAt time.Time
	// CheckedAt is when the directory was last verified against upstream,
	// including a calibration that found no change and wrote no rows.
	CheckedAt time.Time
	// LastAccessedAt follows the last person-facing read of this directory;
	// it decides the layer.
	LastAccessedAt time.Time
	// NextRefreshAt is when the directory should be calibrated again. Empty
	// means "due immediately": a row written before the layered policy existed
	// has not been checked under it yet.
	NextRefreshAt time.Time
	// Layer is the heat tier computed when the row was last accessed or
	// calibrated.
	Layer ShareCacheLayer
	// ContentHash is the canonical hash of the last complete listing.
	ContentHash string
	// NoChangeCount counts consecutive calibrations that found the same
	// content. Three of them double the base TTL.
	NoChangeCount int
	Complete      bool
	ItemCount     int64
	// Generation advances on every successful snapshot swap. A paging cursor
	// embeds it so a refresh invalidates the walk instead of mixing rows from
	// two snapshots. The legacy table has no such column and reports 0.
	Generation int64
	// ErrorKind is the category of the last failed refresh of this directory
	// (auth, unavailable, rate_limited, network, server, other). It is empty
	// when the last attempt succeeded; the previous snapshot stays readable
	// either way.
	ErrorKind string
	// NextAttemptAt is when the failed task may be tried again. It comes from
	// the persisted backoff on cache_jobs, so a restart does not retry early.
	NextAttemptAt time.Time
}

func cacheBool(v bool) int {
	if v {
		return 1
	}
	return 0
}

// parseCacheTime reads the RFC3339Nano stamps written by ReplaceShareCacheDir.
// RFC3339Nano is a superset of RFC3339, so older plain stamps parse too.
func parseCacheTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ReplaceShareCacheDir swaps one cached folder's entries in a short transaction.
// A newer timestamp already on record wins: an older crawl or import must not
// overwrite fresher data. Equal timestamps replace, so re-recording the same
// snapshot is idempotent. The bool reports whether the write happened.
func (s *Store) ReplaceShareCacheDir(ctx context.Context, uid int, shareID, folderID string, fetchedAt time.Time, complete bool, entries []ShareCacheEntry) (bool, error) {
	return s.replaceShareCacheDir(ctx, s.cacheWriter(), s.cache != nil, uid, shareID, folderID, fetchedAt, complete, entries)
}

func (s *Store) replaceShareCacheDir(ctx context.Context, db *sql.DB, v2 bool, uid int, shareID, folderID string, fetchedAt time.Time, complete bool, entries []ShareCacheEntry) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		stored     string
		oldCount   int64
		lastAccess time.Time
	)
	dirExisted := true
	query := `
SELECT fetched_at, item_count FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`
	if v2 {
		query = `
SELECT fetched_at, item_count, last_accessed_at FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`
	}
	scanArgs := []any{&stored, &oldCount}
	var lastAccessText string
	if v2 {
		scanArgs = append(scanArgs, &lastAccessText)
	}
	err = tx.QueryRowContext(ctx, query, uid, shareID, folderID).Scan(scanArgs...)
	switch {
	case err == nil:
		if parseCacheTime(stored).After(fetchedAt) {
			return false, nil
		}
		lastAccess = parseCacheTime(lastAccessText)
	case errors.Is(err, sql.ErrNoRows):
		dirExisted = false
	default:
		return false, err
	}

	if _, err := tx.ExecContext(ctx, `
DELETE FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ?`, uid, shareID, folderID); err != nil {
		return false, err
	}

	for _, e := range entries {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO share_cache_entries(uid, share_id, file_id, parent_id, name, name_lower, kind,
  size, category, mime_type, modified_time, phase, restored, favorited)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(uid, share_id, file_id) DO UPDATE SET
  parent_id=excluded.parent_id,
  name=excluded.name,
  name_lower=excluded.name_lower,
  kind=excluded.kind,
  size=excluded.size,
  category=excluded.category,
  mime_type=excluded.mime_type,
  modified_time=excluded.modified_time,
  phase=excluded.phase,
  restored=excluded.restored,
  favorited=excluded.favorited`,
			uid, shareID, e.ID, e.ParentID, e.Name, strings.ToLower(e.Name), e.Kind,
			e.Size, e.Category, e.MimeType, e.ModifiedTime, e.Phase,
			cacheBool(e.Restored), cacheBool(e.Favorited)); err != nil {
			return false, err
		}
	}

	if v2 {
		// generation increments on every successful snapshot swap; later PRs use
		// it to invalidate an in-flight paging cursor. checked_at records the
		// calibration time even when fetched_at is a duplicated snapshot. A
		// partial first screen has no canonical hash: the full listing that the
		// continuation job stages is what a later calibration compares against.
		now := fetchedAt.UTC()
		if now.IsZero() {
			now = cacheNow().UTC()
		}
		layer := ShareCacheLayerFor(lastAccess, now)
		contentHash := ""
		if complete {
			contentHash = CacheDirContentHash(entries)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO share_cache_dirs(uid, share_id, folder_id, fetched_at, complete, item_count,
  checked_at, next_refresh_at, layer, content_hash, no_change_count, generation)
VALUES(?,?,?,?,?,?,?,?,?,?,0,1)
ON CONFLICT(uid, share_id, folder_id) DO UPDATE SET
  fetched_at=excluded.fetched_at,
  complete=excluded.complete,
  item_count=excluded.item_count,
  checked_at=excluded.checked_at,
  next_refresh_at=excluded.next_refresh_at,
  layer=excluded.layer,
  content_hash=excluded.content_hash,
  no_change_count=0,
  -- A successful write is evidence the directory is healthy again; the last
  -- failure's category and retry moment must not outlive it.
  error_kind='',
  next_attempt_at='',
  generation=share_cache_dirs.generation+1`,
			uid, shareID, folderID, fetchedAt.UTC().Format(time.RFC3339Nano),
			cacheBool(complete), int64(len(entries)),
			now.Format(time.RFC3339Nano),
			cacheTimeText(ShareCacheNextRefreshAt(now, layer, 0)),
			string(layer), contentHash); err != nil {
			return false, err
		}
	} else if _, err := tx.ExecContext(ctx, `
INSERT INTO share_cache_dirs(uid, share_id, folder_id, fetched_at, complete, item_count)
VALUES(?,?,?,?,?,?)
ON CONFLICT(uid, share_id, folder_id) DO UPDATE SET
  fetched_at=excluded.fetched_at,
  complete=excluded.complete,
  item_count=excluded.item_count`,
		uid, shareID, folderID, fetchedAt.UTC().Format(time.RFC3339Nano),
		cacheBool(complete), int64(len(entries))); err != nil {
		return false, err
	}

	if v2 {
		// A direct refresh (a synchronous browse, an import, a rebuild) writes
		// the same rows a staged swap would, so an existing share row's totals
		// must move too. No state row is created here: only the queue knows
		// whether a share was actually attempted, and an empty partial browse
		// must not look like a fresh crawl.
		dirsDelta := int64(0)
		if !dirExisted {
			dirsDelta = 1
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE share_cache_state SET dirs = dirs + ?, entries = entries + ?
WHERE uid = ? AND share_id = ?`,
			dirsDelta, int64(len(entries))-oldCount, uid, shareID); err != nil {
			return false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// GetShareCacheDir returns a cached folder and its direct entries, ordered the
// way the share browser displays them. A missing directory row (not merely an
// empty folder) is ErrNotFound.
//
// With the split cache enabled, the private database is authoritative, but a
// directory the background copy has not reached yet is served from the legacy
// tables. One response always comes from one database: a directory is never
// assembled from a new directory row and old entries or vice versa.
func (s *Store) GetShareCacheDir(ctx context.Context, uid int, shareID, folderID string) (ShareCacheDir, []ShareCacheEntry, error) {
	if s.cache == nil {
		return s.getShareCacheDir(ctx, s.db, false, uid, shareID, folderID)
	}
	dir, rows, err := s.getShareCacheDir(ctx, s.cache.read, true, uid, shareID, folderID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return ShareCacheDir{}, nil, err
	}
	if err == nil && dir.Complete {
		return dir, rows, nil
	}
	legacyDir, legacyRows, legacyErr := s.getShareCacheDir(ctx, s.db, false, uid, shareID, folderID)
	if legacyErr != nil && !errors.Is(legacyErr, ErrNotFound) {
		return ShareCacheDir{}, nil, legacyErr
	}
	if legacyErr == nil && legacyDir.Complete {
		return legacyDir, legacyRows, nil
	}
	// Neither database has a complete snapshot. Prefer the private row (it is
	// the one new crawls write), then the legacy row, then not found.
	switch {
	case err == nil:
		return dir, rows, nil
	case legacyErr == nil:
		return legacyDir, legacyRows, nil
	default:
		return ShareCacheDir{}, nil, err
	}
}

func (s *Store) getShareCacheDir(ctx context.Context, db *sql.DB, v2 bool, uid int, shareID, folderID string) (ShareCacheDir, []ShareCacheEntry, error) {
	var (
		dir      ShareCacheDir
		fetched  string
		complete int64
	)
	query := `
SELECT folder_id, fetched_at, complete, item_count FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`
	scan := func(row *sql.Row) error {
		return row.Scan(&dir.FolderID, &fetched, &complete, &dir.ItemCount)
	}
	if v2 {
		var checked, accessed, next, layer, hash string
		var noChange int64
		query = `
SELECT folder_id, fetched_at, complete, item_count, checked_at, last_accessed_at,
  next_refresh_at, layer, content_hash, no_change_count, generation,
  next_attempt_at, error_kind
FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`
		var nextAttempt, errorKind string
		err := db.QueryRowContext(ctx, query, uid, shareID, folderID).Scan(
			&dir.FolderID, &fetched, &complete, &dir.ItemCount,
			&checked, &accessed, &next, &layer, &hash, &noChange, &dir.Generation,
			&nextAttempt, &errorKind)
		if errors.Is(err, sql.ErrNoRows) {
			return ShareCacheDir{}, nil, ErrNotFound
		}
		if err != nil {
			return ShareCacheDir{}, nil, err
		}
		dir.CheckedAt = parseCacheTime(checked)
		dir.LastAccessedAt = parseCacheTime(accessed)
		dir.NextRefreshAt = parseCacheTime(next)
		dir.Layer = ShareCacheLayer(layer)
		dir.ContentHash = hash
		dir.NoChangeCount = int(noChange)
		dir.NextAttemptAt = parseCacheTime(nextAttempt)
		dir.ErrorKind = errorKind
		dir.FetchedAt = parseCacheTime(fetched)
		dir.Complete = complete != 0
	} else {
		err := scan(db.QueryRowContext(ctx, query, uid, shareID, folderID))
		if errors.Is(err, sql.ErrNoRows) {
			return ShareCacheDir{}, nil, ErrNotFound
		}
		if err != nil {
			return ShareCacheDir{}, nil, err
		}
		dir.FetchedAt = parseCacheTime(fetched)
		dir.Complete = complete != 0
	}

	rows, err := db.QueryContext(ctx, `
SELECT file_id, parent_id, name, kind, size, category, mime_type, modified_time, phase, restored, favorited
FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ?
ORDER BY name_lower, file_id`, uid, shareID, folderID)
	if err != nil {
		return ShareCacheDir{}, nil, err
	}
	defer rows.Close()

	out := []ShareCacheEntry{}
	for rows.Next() {
		var (
			e                   ShareCacheEntry
			restored, favorited int64
		)
		if err := rows.Scan(&e.ID, &e.ParentID, &e.Name, &e.Kind, &e.Size, &e.Category,
			&e.MimeType, &e.ModifiedTime, &e.Phase, &restored, &favorited); err != nil {
			return ShareCacheDir{}, nil, err
		}
		e.Restored = restored != 0
		e.Favorited = favorited != 0
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return ShareCacheDir{}, nil, err
	}
	return dir, out, nil
}

// ListShareCacheFolderIDs returns the child folders of a cached directory.
func (s *Store) ListShareCacheFolderIDs(ctx context.Context, uid int, shareID, folderID string) ([]string, error) {
	rows, err := s.cacheReader().QueryContext(ctx, `
SELECT file_id FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ? AND kind = 'drive#folder'
ORDER BY name_lower, file_id`, uid, shareID, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// UpdateShareCacheBadges stores the restored / favorited marks for one cached
// entry. Only the non-nil pointers are written; an entry that is not cached is
// a silent no-op.
func (s *Store) UpdateShareCacheBadges(ctx context.Context, uid int, shareID, fileID string, restored, favorited *bool) error {
	sets := []string{}
	args := []any{}
	if restored != nil {
		sets = append(sets, "restored = ?")
		args = append(args, cacheBool(*restored))
	}
	if favorited != nil {
		sets = append(sets, "favorited = ?")
		args = append(args, cacheBool(*favorited))
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, uid, shareID, fileID)
	stmt := `
UPDATE share_cache_entries SET ` + strings.Join(sets, ", ") + `
WHERE uid = ? AND share_id = ? AND file_id = ?`
	res, err := s.cacheWriter().ExecContext(ctx, stmt, args...)
	if err != nil {
		return err
	}
	if s.cache == nil {
		return nil
	}
	// A directory still served from the legacy tables has no row in the private
	// database yet; update the old row so the badge survives the background copy.
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		_, err = s.db.ExecContext(ctx, stmt, args...)
	}
	return err
}

// PurgeShareCache drops every cached row of one share for one user. The legacy
// rows are dropped too: after the split they are a fallback read source, so
// leaving them behind would let a user-requested purge resurrect old entries.
func (s *Store) PurgeShareCache(ctx context.Context, uid int, shareID string) error {
	if s.cache != nil {
		if err := purgeShareCacheFrom(ctx, s.cache.write, uid, shareID, false); err != nil {
			return err
		}
	}
	return purgeShareCacheFrom(ctx, s.db, uid, shareID, false)
}

func purgeShareCacheFrom(ctx context.Context, db *sql.DB, uid int, shareID string, all bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	where := `uid = ? AND share_id = ?`
	args := []any{uid, shareID}
	if all {
		where = `uid = ?`
		args = []any{uid}
	}
	for _, table := range []string{"share_cache_dirs", "share_cache_entries", "share_cache_state"} {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE `+where, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearShareCache empties a user's share cache and puts their favourites back
// into the "not counted" state, so the list does not keep showing totals that
// describe data no longer cached.
func (s *Store) ClearShareCache(ctx context.Context, uid int) error {
	if s.cache != nil {
		if err := purgeShareCacheFrom(ctx, s.cache.write, uid, "", true); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, table := range []string{"share_cache_dirs", "share_cache_entries", "share_cache_state"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE uid = ?`, uid); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE share_favorites SET file_count = -1, total_size = 0, stats_at = ''
WHERE uid = ?`, uid); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearShareCacheShare removes one share's cached rows and marks its favourite
// uncounted. A share that is not (or no longer) a favourite has no favourite
// row to reset, which is not an error: imported cache can exist without one.
func (s *Store) ClearShareCacheShare(ctx context.Context, uid int, shareID string) error {
	if s.cache != nil {
		if err := purgeShareCacheFrom(ctx, s.cache.write, uid, shareID, false); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, table := range []string{"share_cache_dirs", "share_cache_entries", "share_cache_state"} {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE uid = ? AND share_id = ?`, uid, shareID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE share_favorites SET file_count = -1, total_size = 0, stats_at = ''
WHERE uid = ? AND share_id = ?`, uid, shareID); err != nil {
		return err
	}
	return tx.Commit()
}

// ResetShareFavoriteStats marks every favourite of the user as uncounted.
func (s *Store) ResetShareFavoriteStats(ctx context.Context, uid int) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE share_favorites SET file_count = -1, total_size = 0, stats_at = ''
WHERE uid = ?`, uid)
	return err
}

// ShareCachePathNode is one directory on the way down from a share root.
// The root itself has no row, so the first node is a root-level folder.
type ShareCachePathNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ShareCacheHit is one search result together with the share it belongs to and
// the directories from the share root down to its parent.
type ShareCacheHit struct {
	ShareCacheEntry
	ShareID    string               `json:"share_id"`
	ShareTitle string               `json:"share_title"`
	Path       []ShareCachePathNode `json:"path"`
}

// ShareCacheState is the outcome of the last indexing attempt for one share.
// Empty IndexedAt / AttemptedAt mean "never".
type ShareCacheState struct {
	ShareID     string
	Title       string
	Owner       string
	IndexedAt   string
	AttemptedAt string
	Dirs        int64
	Entries     int64
	Truncated   bool
	Error       string
	// ErrorKind is the failure's category (auth, unavailable, rate_limited,
	// network, server, other); empty when the last attempt did not fail. The
	// retry time is derived from it, so the two can never drift apart.
	ErrorKind string
}

// escapeShareCacheLike quotes the SQL LIKE metacharacters so a query searches
// for the literal text. Backslash is escaped first: it is the ESCAPE letter.
func escapeShareCacheLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	s = strings.ReplaceAll(s, "_", `\_`)
	return s
}

// shareCacheSearchClause turns a query into a name condition and its LIKE
// arguments. `|` separates OR groups and `&` separates the AND terms of one
// group, so "a&b|c" is "(a AND b) OR c". Terms are trimmed, lowered and
// LIKE-escaped; empty terms (including a query of only operators) produce no
// groups. The returned bool is false when there is nothing to search for.
func shareCacheSearchClause(query string) (string, []any, bool) {
	groups := shareCacheSearchTerms(query)
	if len(groups) == 0 {
		return "", nil, false
	}

	orSQL := make([]string, 0, len(groups))
	args := make([]any, 0, len(groups))
	for _, terms := range groups {
		andSQL := make([]string, 0, len(terms))
		for _, term := range terms {
			andSQL = append(andSQL, `e.name_lower LIKE ? ESCAPE '\'`)
			args = append(args, "%"+escapeShareCacheLike(term)+"%")
		}
		orSQL = append(orSQL, "("+strings.Join(andSQL, " AND ")+")")
	}
	return "(" + strings.Join(orSQL, " OR ") + ")", args, true
}

// shareCacheHitColumns reads a hit from share_cache_entries joined as e, with
// the favorite mirror joined as cf (or share_favorites as sf when the split is
// disabled). name_lower was normalised in Go, and the query word is lowered the
// same way before matching.
func shareCacheHitColumns(titleExpr string) string {
	return `e.file_id, e.parent_id, e.name, e.kind, e.size, e.category,
  e.mime_type, e.modified_time, e.phase, e.restored, e.favorited, e.share_id, ` + titleExpr
}

// shareCacheSearchScope names the favorite relation used by a search. With the
// separate cache database the mirror lives in cache_favorites, so the query
// never has to JOIN across two SQLite files.
func (s *Store) shareCacheSearchScope() (join, leftJoin, title string) {
	if s.cache == nil {
		const (
			joinSQL     = `JOIN share_favorites sf ON sf.uid = e.uid AND sf.share_id = e.share_id`
			leftJoinSQL = `LEFT JOIN share_favorites sf ON sf.uid = e.uid AND sf.share_id = e.share_id`
			titleSQL    = `CASE WHEN sf.display_title <> '' THEN sf.display_title ELSE COALESCE(sf.title, '') END`
		)
		return joinSQL, leftJoinSQL, titleSQL
	}
	return `JOIN cache_favorites cf ON cf.uid = e.uid AND cf.share_id = e.share_id AND cf.favorited = 1 AND cf.active = 1`,
		`LEFT JOIN cache_favorites cf ON cf.uid = e.uid AND cf.share_id = e.share_id`,
		`CASE WHEN cf.display_title <> '' THEN cf.display_title ELSE COALESCE(cf.title, '') END`
}

// SearchShareCache searches cached names under one share or across the user's
// favourited shares. With shareID set, folderID scopes the search to that
// folder and every descendant ("" is the share root). With shareID empty,
// folderID is ignored and only favourited shares are searched. localTotal
// counts the matches directly inside folderID (the whole result set when
// searching across shares); truncated reports that limit cut the hits short.
//
// A query whose every word is at least three Unicode characters uses the
// trigram index; any shorter word goes through the bounded LIKE fallback. Both
// paths stop their count at ShareCacheSearchLikeCap matches: total is a lower
// bound (at most ShareCacheSearchLikeCap) when more matches exist, and
// truncated says the result may hold more rows than total.
func (s *Store) SearchShareCache(ctx context.Context, uid int, shareID, folderID, query string, limit int) (hits []ShareCacheHit, total, localTotal int, truncated bool, err error) {
	if limit <= 0 {
		limit = 200
	}
	mode, ftsQuery, _, ok := prepareCacheSearch(query)
	if !ok {
		return []ShareCacheHit{}, 0, 0, false, nil
	}
	if mode == SearchModeFTS && s.cacheFTSReady(ctx) {
		hits, total, localTotal, truncated, err := s.searchShareCacheFTS(ctx, uid, shareID, folderID, ftsQuery, limit)
		if err == nil {
			return hits, total, localTotal, truncated, nil
		}
		// A damaged, dropped or half-built index must never fail a search: the
		// bounded LIKE path is the documented compatibility answer.
	}
	return s.searchShareCacheLike(ctx, uid, shareID, folderID, query, limit)
}

// searchShareCacheLike answers a query without the trigram index. It never
// runs an exact COUNT: the row fetch stops at ShareCacheSearchLikeCap+1, which
// keeps a one- or two-character query over 500k rows in bounded time.
func (s *Store) searchShareCacheLike(ctx context.Context, uid int, shareID, folderID, query string, limit int) (hits []ShareCacheHit, total, localTotal int, truncated bool, err error) {
	if limit > ShareCacheSearchLikeCap {
		limit = ShareCacheSearchLikeCap
	}
	nameSQL, nameArgs, ok := shareCacheSearchClause(query)
	if !ok {
		return []ShareCacheHit{}, 0, 0, false, nil
	}

	db := s.cacheReader()
	favoriteJoin, favoriteLeftJoin, titleExpr := s.shareCacheSearchScope()
	hitColumns := shareCacheHitColumns(titleExpr)
	fetchLimit := ShareCacheSearchLikeCap + 1

	var (
		rows           *sql.Rows
		localCheckSQL  string
		localCheckArgs []any
	)
	if shareID == "" {
		scope := `
FROM share_cache_entries e
` + favoriteJoin + `
WHERE e.uid = ? AND `
		rowArgs := make([]any, 0, 1+len(nameArgs)+1)
		rowArgs = append(rowArgs, uid)
		rowArgs = append(rowArgs, nameArgs...)
		rowArgs = append(rowArgs, fetchLimit)
		rows, err = db.QueryContext(ctx, `SELECT `+hitColumns+scope+nameSQL+`
ORDER BY e.name_lower, e.file_id
LIMIT ?`, rowArgs...)
	} else if folderID == "" {
		// A whole-share search covers every cached row of the share; only a
		// real subtree needs the recursive walk below. This is the same scope
		// the FTS path uses, so switching index modes never changes results.
		const where = `
WHERE e.uid = ? AND e.share_id = ? AND `
		rowArgs := make([]any, 0, 3+len(nameArgs))
		rowArgs = append(rowArgs, uid, shareID)
		rowArgs = append(rowArgs, nameArgs...)
		rowArgs = append(rowArgs, fetchLimit)
		rows, err = db.QueryContext(ctx, `SELECT `+hitColumns+`
FROM share_cache_entries e
`+favoriteLeftJoin+where+nameSQL+`
ORDER BY e.name_lower, e.file_id
LIMIT ?`, rowArgs...)
		localCheckSQL = `
SELECT 1 FROM share_cache_entries e
WHERE e.uid = ? AND e.share_id = ? AND e.parent_id = ? AND ` + nameSQL + `
LIMIT 1`
		localCheckArgs = make([]any, 0, 3+len(nameArgs))
		localCheckArgs = append(localCheckArgs, uid, shareID, folderID)
		localCheckArgs = append(localCheckArgs, nameArgs...)
	} else {
		const cte = `WITH RECURSIVE sub(id) AS (
  SELECT ?
  UNION
  SELECT e.file_id FROM share_cache_entries e JOIN sub s ON e.parent_id = s.id
  WHERE e.uid = ? AND e.share_id = ? AND e.kind = 'drive#folder'
)`
		const where = `
WHERE e.uid = ? AND e.share_id = ? AND `
		rowArgs := make([]any, 0, 6+len(nameArgs))
		rowArgs = append(rowArgs, folderID, uid, shareID, uid, shareID)
		rowArgs = append(rowArgs, nameArgs...)
		rowArgs = append(rowArgs, fetchLimit)
		rows, err = db.QueryContext(ctx, cte+`
SELECT `+hitColumns+`
FROM share_cache_entries e
`+favoriteLeftJoin+`
JOIN sub s ON e.parent_id = s.id`+where+nameSQL+`
ORDER BY e.name_lower, e.file_id
LIMIT ?`, rowArgs...)
		// If the cap hides every local match, one indexed probe still answers
		// "is this folder itself empty?" without a COUNT over the subtree.
		localCheckSQL = cte + `
SELECT 1 FROM share_cache_entries e JOIN sub s ON e.parent_id = s.id
WHERE e.uid = ? AND e.share_id = ? AND e.parent_id = ? AND ` + nameSQL + `
LIMIT 1`
		localCheckArgs = make([]any, 0, 6+len(nameArgs))
		localCheckArgs = append(localCheckArgs, folderID, uid, shareID, uid, shareID, folderID)
		localCheckArgs = append(localCheckArgs, nameArgs...)
	}
	if err != nil {
		return nil, 0, 0, false, err
	}

	all, err := collectShareCacheHits(rows)
	if err != nil {
		return nil, 0, 0, false, err
	}
	capped := len(all) > ShareCacheSearchLikeCap
	total = len(all)
	if capped {
		total = ShareCacheSearchLikeCap
	}
	truncated = len(all) > limit
	if shareID == "" {
		localTotal = total
	} else {
		for _, h := range all {
			if h.ParentID == folderID {
				localTotal++
			}
		}
		if localTotal > total {
			localTotal = total
		}
		if localTotal == 0 && total > 0 {
			var one int
			switch err := db.QueryRowContext(ctx, localCheckSQL, localCheckArgs...).Scan(&one); {
			case err == nil:
				localTotal = 1
			case !errors.Is(err, sql.ErrNoRows):
				return nil, 0, 0, false, err
			}
		}
	}
	hits = all
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if err := s.attachShareCachePaths(ctx, uid, hits); err != nil {
		return nil, 0, 0, false, err
	}
	return hits, total, localTotal, truncated, nil
}

func collectShareCacheHits(rows *sql.Rows) ([]ShareCacheHit, error) {
	defer rows.Close()
	out := []ShareCacheHit{}
	for rows.Next() {
		var (
			h                   ShareCacheHit
			restored, favorited int64
		)
		if err := rows.Scan(&h.ID, &h.ParentID, &h.Name, &h.Kind, &h.Size, &h.Category,
			&h.MimeType, &h.ModifiedTime, &h.Phase, &restored, &favorited,
			&h.ShareID, &h.ShareTitle); err != nil {
			return nil, err
		}
		h.Restored = restored != 0
		h.Favorited = favorited != 0
		h.Path = []ShareCachePathNode{}
		out = append(out, h)
	}
	return out, rows.Err()
}

// attachShareCachePaths fills each hit's path in one batch per share, so a
// search costs a handful of ancestor queries instead of one per result.
func (s *Store) attachShareCachePaths(ctx context.Context, uid int, hits []ShareCacheHit) error {
	byShare := map[string][]string{}
	for _, h := range hits {
		if h.ParentID != "" {
			byShare[h.ShareID] = append(byShare[h.ShareID], h.ParentID)
		}
	}
	paths := make(map[string]map[string][]ShareCachePathNode, len(byShare))
	for share, ids := range byShare {
		found, err := s.shareCachePaths(ctx, uid, share, ids)
		if err != nil {
			return err
		}
		paths[share] = found
	}
	for i := range hits {
		hits[i].Path = []ShareCachePathNode{}
		if hits[i].ParentID == "" {
			continue
		}
		if p := paths[hits[i].ShareID][hits[i].ParentID]; p != nil {
			hits[i].Path = p
		}
	}
	return nil
}

// shareCachePaths resolves the root-to-node paths of several folders at once,
// one BFS layer at a time. Missing ancestors simply end a path.
func (s *Store) shareCachePaths(ctx context.Context, uid int, shareID string, folderIDs []string) (map[string][]ShareCachePathNode, error) {
	type dirNode struct{ name, parent string }
	nodes := map[string]dirNode{}
	queued := map[string]bool{}
	frontier := []string{}
	for _, id := range folderIDs {
		if id == "" || queued[id] {
			continue
		}
		queued[id] = true
		frontier = append(frontier, id)
	}

	const layerBatch = 400
	for len(frontier) > 0 {
		next := []string{}
		for start := 0; start < len(frontier); start += layerBatch {
			end := start + layerBatch
			if end > len(frontier) {
				end = len(frontier)
			}
			chunk := frontier[start:end]
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
			args := make([]any, 0, len(chunk)+2)
			args = append(args, uid, shareID)
			for _, id := range chunk {
				args = append(args, id)
			}
			rows, err := s.cacheReader().QueryContext(ctx, `
SELECT file_id, name, parent_id FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND kind = 'drive#folder'
  AND file_id IN (`+placeholders+`)`, args...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var (
					id string
					n  dirNode
				)
				if err := rows.Scan(&id, &n.name, &n.parent); err != nil {
					rows.Close()
					return nil, err
				}
				nodes[id] = n
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
		for _, id := range frontier {
			n, ok := nodes[id]
			if !ok || n.parent == "" || queued[n.parent] {
				continue
			}
			queued[n.parent] = true
			next = append(next, n.parent)
		}
		frontier = next
	}

	out := make(map[string][]ShareCachePathNode, len(folderIDs))
	for _, id := range folderIDs {
		path := []ShareCachePathNode{}
		seen := map[string]bool{}
		for cur := id; cur != "" && !seen[cur]; {
			seen[cur] = true
			n, ok := nodes[cur]
			if !ok {
				break
			}
			path = append(path, ShareCachePathNode{ID: cur, Name: n.name})
			cur = n.parent
		}
		for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
			path[i], path[j] = path[j], path[i]
		}
		out[id] = path
	}
	return out, nil
}

// FolderPath returns the directories from a root-level folder down to folderID.
// An empty folderID (the share root) or an unknown folder yields an empty path.
func (s *Store) FolderPath(ctx context.Context, uid int, shareID, folderID string) ([]ShareCachePathNode, error) {
	paths, err := s.shareCachePaths(ctx, uid, shareID, []string{folderID})
	if err != nil {
		return nil, err
	}
	if p := paths[folderID]; p != nil {
		return p, nil
	}
	return []ShareCachePathNode{}, nil
}

// PutShareCacheState records the latest indexing outcome for a share.
func (s *Store) PutShareCacheState(ctx context.Context, uid int, st ShareCacheState) error {
	db := s.cacheWriter()
	_, err := db.ExecContext(ctx, `
INSERT INTO share_cache_state(uid, share_id, title, owner, indexed_at, attempted_at,
  dirs, entries, truncated, error, error_kind)
VALUES(?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(uid, share_id) DO UPDATE SET
  title=excluded.title,
  owner=excluded.owner,
  indexed_at=excluded.indexed_at,
  attempted_at=excluded.attempted_at,
  dirs=CASE WHEN excluded.dirs > 0 THEN excluded.dirs ELSE share_cache_state.dirs END,
  entries=CASE WHEN excluded.entries > 0 THEN excluded.entries ELSE share_cache_state.entries END,
  truncated=excluded.truncated,
  error=excluded.error,
  error_kind=excluded.error_kind`,
		uid, st.ShareID, st.Title, st.Owner, st.IndexedAt, st.AttemptedAt,
		st.Dirs, st.Entries, cacheBool(st.Truncated), st.Error, st.ErrorKind)
	if err != nil || s.cache == nil {
		return err
	}
	// A state row written after the favorite already exists must carry the
	// mirror's flags; the favorite sync updates existing rows, this fills in a
	// row created later.
	_, err = db.ExecContext(ctx, `
UPDATE share_cache_state SET
  favorited = COALESCE((SELECT favorited FROM cache_favorites WHERE uid = ? AND share_id = ?), 0),
  active    = COALESCE((SELECT active    FROM cache_favorites WHERE uid = ? AND share_id = ?), 0)
WHERE uid = ? AND share_id = ?`,
		uid, st.ShareID, uid, st.ShareID, uid, st.ShareID)
	return err
}

func scanShareCacheState(row rowScanner) (ShareCacheState, error) {
	var (
		st        ShareCacheState
		truncated int64
	)
	if err := row.Scan(&st.ShareID, &st.Title, &st.Owner, &st.IndexedAt, &st.AttemptedAt,
		&st.Dirs, &st.Entries, &truncated, &st.Error, &st.ErrorKind); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ShareCacheState{}, ErrNotFound
		}
		return ShareCacheState{}, err
	}
	st.Truncated = truncated != 0
	return st, nil
}

// GetShareCacheState returns one share's indexing state; ErrNotFound when the
// share has never been attempted.
func (s *Store) GetShareCacheState(ctx context.Context, uid int, shareID string) (ShareCacheState, error) {
	st, err := scanShareCacheState(s.cacheReader().QueryRowContext(ctx, `
SELECT share_id, title, owner, indexed_at, attempted_at, dirs, entries, truncated, error,
  error_kind
FROM share_cache_state WHERE uid = ? AND share_id = ?`, uid, shareID))
	if s.cache != nil && errors.Is(err, ErrNotFound) {
		// The background copy may not have reached this share yet.
		return scanShareCacheState(s.db.QueryRowContext(ctx, `
SELECT share_id, title, owner, indexed_at, attempted_at, dirs, entries, truncated, error,
  error_kind
FROM share_cache_state WHERE uid = ? AND share_id = ?`, uid, shareID))
	}
	return st, err
}

// ListShareCacheStates returns every indexed share of the user, by share id.
// With the split enabled the private rows win, and shares the background copy
// has not reached yet come from the legacy table.
func (s *Store) ListShareCacheStates(ctx context.Context, uid int) ([]ShareCacheState, error) {
	states, err := listShareCacheStatesFrom(ctx, s.cacheReader(), uid)
	if err != nil {
		return nil, err
	}
	if s.cache == nil {
		return states, nil
	}
	legacy, err := listShareCacheStatesFrom(ctx, s.db, uid)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(states))
	for _, st := range states {
		seen[st.ShareID] = true
	}
	for _, st := range legacy {
		if !seen[st.ShareID] {
			states = append(states, st)
		}
	}
	sort.Slice(states, func(i, j int) bool { return states[i].ShareID < states[j].ShareID })
	return states, nil
}

func listShareCacheStatesFrom(ctx context.Context, db *sql.DB, uid int) ([]ShareCacheState, error) {
	rows, err := db.QueryContext(ctx, `
SELECT share_id, title, owner, indexed_at, attempted_at, dirs, entries, truncated, error,
  error_kind
FROM share_cache_state WHERE uid = ? ORDER BY share_id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareCacheState{}
	for rows.Next() {
		st, err := scanShareCacheState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ListShareCacheShareIDs returns the shares that have cached directories.
func (s *Store) ListShareCacheShareIDs(ctx context.Context, uid int) ([]string, error) {
	ids, err := listShareCacheShareIDsFrom(ctx, s.cacheReader(), uid)
	if err != nil {
		return nil, err
	}
	if s.cache == nil {
		return ids, nil
	}
	legacy, err := listShareCacheShareIDsFrom(ctx, s.db, uid)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		seen[id] = true
	}
	for _, id := range legacy {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

func listShareCacheShareIDsFrom(ctx context.Context, db *sql.DB, uid int) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
SELECT DISTINCT share_id FROM share_cache_dirs WHERE uid = ? ORDER BY share_id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListShareCacheDirs returns every cached directory of one share, root first.
// While the background copy runs, a directory present in both databases is
// taken from the private one when its snapshot is complete, otherwise from the
// legacy table while that snapshot is the complete one.
func (s *Store) ListShareCacheDirs(ctx context.Context, uid int, shareID string) ([]ShareCacheDir, error) {
	dirs, err := listShareCacheDirsFrom(ctx, s.cacheReader(), s.cache != nil, uid, shareID)
	if err != nil {
		return nil, err
	}
	if s.cache == nil {
		return dirs, nil
	}
	legacy, err := listShareCacheDirsFrom(ctx, s.db, false, uid, shareID)
	if err != nil {
		return nil, err
	}
	byFolder := make(map[string]ShareCacheDir, len(dirs)+len(legacy))
	for _, dir := range legacy {
		byFolder[dir.FolderID] = dir
	}
	for _, dir := range dirs {
		old, ok := byFolder[dir.FolderID]
		if !ok || dir.Complete || !old.Complete {
			byFolder[dir.FolderID] = dir
		}
	}
	out := make([]ShareCacheDir, 0, len(byFolder))
	for _, dir := range byFolder {
		out = append(out, dir)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FolderID < out[j].FolderID })
	return out, nil
}

func listShareCacheDirsFrom(ctx context.Context, db *sql.DB, v2 bool, uid int, shareID string) ([]ShareCacheDir, error) {
	query := `
SELECT folder_id, fetched_at, complete, item_count FROM share_cache_dirs
WHERE uid = ? AND share_id = ? ORDER BY folder_id`
	if v2 {
		query = `
SELECT folder_id, fetched_at, complete, item_count, checked_at, last_accessed_at,
  next_refresh_at, layer, content_hash, no_change_count, generation,
  next_attempt_at, error_kind
FROM share_cache_dirs
WHERE uid = ? AND share_id = ? ORDER BY folder_id`
	}
	rows, err := db.QueryContext(ctx, query, uid, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareCacheDir{}
	for rows.Next() {
		var (
			dir      ShareCacheDir
			fetched  string
			complete int64
		)
		if v2 {
			var (
				checked, accessed, next, layer, hash string
				nextAttempt, errorKind               string
				noChange                             int64
			)
			if err := rows.Scan(&dir.FolderID, &fetched, &complete, &dir.ItemCount,
				&checked, &accessed, &next, &layer, &hash, &noChange, &dir.Generation,
				&nextAttempt, &errorKind); err != nil {
				return nil, err
			}
			dir.CheckedAt = parseCacheTime(checked)
			dir.LastAccessedAt = parseCacheTime(accessed)
			dir.NextRefreshAt = parseCacheTime(next)
			dir.Layer = ShareCacheLayer(layer)
			dir.ContentHash = hash
			dir.NoChangeCount = int(noChange)
			dir.NextAttemptAt = parseCacheTime(nextAttempt)
			dir.ErrorKind = errorKind
		} else if err := rows.Scan(&dir.FolderID, &fetched, &complete, &dir.ItemCount); err != nil {
			return nil, err
		}
		dir.FetchedAt = parseCacheTime(fetched)
		dir.Complete = complete != 0
		out = append(out, dir)
	}
	return out, rows.Err()
}

// PruneShareCache removes rows a complete crawl did not visit: directories,
// entries under unvisited parents, and folder entries whose id was not
// visited. visited must contain "" (the share root). The caller runs this only
// after a crawl that completed without truncation or failure.
func (s *Store) PruneShareCache(ctx context.Context, uid int, shareID string, visited map[string]bool) error {
	tx, err := s.cacheWriter().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// A temp table keeps NOT IN correct even when the visited set is larger
	// than SQLite's parameter limit.
	if _, err := tx.ExecContext(ctx,
		`CREATE TEMP TABLE IF NOT EXISTS share_cache_visited (id TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM share_cache_visited`); err != nil {
		return err
	}
	ids := make([]string, 0, len(visited))
	for id := range visited {
		ids = append(ids, id)
	}
	const insertBatch = 200
	for start := 0; start < len(ids); start += insertBatch {
		end := start + insertBatch
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		// One "(?)" per id: VALUES (?,?,?) would be a single row with N
		// columns, which the one-column temp table rejects.
		rows := strings.TrimSuffix(strings.Repeat("(?),", len(chunk)), ",")
		args := make([]any, 0, len(chunk))
		for _, id := range chunk {
			args = append(args, id)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO share_cache_visited(id) VALUES `+rows, args...); err != nil {
			return err
		}
	}

	for _, stmt := range []string{
		`DELETE FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id NOT IN (SELECT id FROM share_cache_visited)`,
		`DELETE FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id NOT IN (SELECT id FROM share_cache_visited)`,
		`DELETE FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND kind = 'drive#folder'
  AND file_id NOT IN (SELECT id FROM share_cache_visited)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, uid, shareID); err != nil {
			return err
		}
	}
	if s.cache != nil {
		// A prune is the one share-wide delete that can remove many rows at
		// once; recomputing this share's counters here keeps the status page
		// honest without paying for it on every poll.
		if _, err := tx.ExecContext(ctx, `
UPDATE share_cache_state SET
  dirs = (SELECT COUNT(*) FROM share_cache_dirs WHERE uid = ? AND share_id = ?),
  entries = (SELECT COUNT(*) FROM share_cache_entries WHERE uid = ? AND share_id = ?)
WHERE uid = ? AND share_id = ?`,
			uid, shareID, uid, shareID, uid, shareID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CountShareCache reports indexed shares, cached directories and cached
// entries for one user, for the settings totals. With the split cache the
// numbers come from the aggregates maintained by every directory swap, so a
// two-second status poll reads one row per share instead of walking the whole
// cache. The legacy rollback path keeps the original COUNT queries.
func (s *Store) CountShareCache(ctx context.Context, uid int) (shares, dirs, entries int64, err error) {
	if s.cache == nil {
		err = s.db.QueryRowContext(ctx, `
SELECT
  (SELECT COUNT(*) FROM share_cache_state WHERE uid = ? AND indexed_at <> ''),
  (SELECT COUNT(*) FROM share_cache_dirs WHERE uid = ?),
  (SELECT COUNT(*) FROM share_cache_entries WHERE uid = ?)`,
			uid, uid, uid).Scan(&shares, &dirs, &entries)
		return shares, dirs, entries, err
	}
	err = s.cache.read.QueryRowContext(ctx, `
SELECT
  (SELECT COUNT(*) FROM share_cache_state WHERE uid = ? AND indexed_at <> ''),
  COALESCE((SELECT SUM(dirs) FROM share_cache_state WHERE uid = ?), 0),
  COALESCE((SELECT SUM(entries) FROM share_cache_state WHERE uid = ?), 0)`,
		uid, uid, uid).Scan(&shares, &dirs, &entries)
	return shares, dirs, entries, err
}

// ShareCacheEntriesByIDs returns cached metadata for specific share file ids.
// Registration only needs the share names and sizes, so a missing row is
// simply absent: the caller skips what it cannot name. The private cache is
// authoritative, but a row the background copy has not reached yet still
// answers from the legacy tables.
func (s *Store) ShareCacheEntriesByIDs(ctx context.Context, uid int, shareID string, ids []string) (map[string]ShareCacheEntry, error) {
	out := make(map[string]ShareCacheEntry, len(ids))
	unique := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	read := func(db *sql.DB, wanted []string) error {
		for len(wanted) > 0 {
			n := 400
			if n > len(wanted) {
				n = len(wanted)
			}
			chunk := wanted[:n]
			wanted = wanted[n:]
			placeholders := make([]string, len(chunk))
			args := make([]any, 0, len(chunk)+2)
			args = append(args, uid, shareID)
			for i, id := range chunk {
				placeholders[i] = "?"
				args = append(args, id)
			}
			rows, err := db.QueryContext(ctx, `
SELECT file_id, parent_id, name, kind, size, category, mime_type, modified_time, phase
FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND file_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var e ShareCacheEntry
				if err := rows.Scan(&e.ID, &e.ParentID, &e.Name, &e.Kind, &e.Size,
					&e.Category, &e.MimeType, &e.ModifiedTime, &e.Phase); err != nil {
					rows.Close()
					return err
				}
				out[e.ID] = e
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	if s.cache != nil {
		if err := read(s.cache.read, unique); err != nil {
			return nil, err
		}
	}
	missing := make([]string, 0, len(unique))
	for _, id := range unique {
		if _, ok := out[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		if err := read(s.db, missing); err != nil {
			return nil, err
		}
	}
	return out, nil
}
