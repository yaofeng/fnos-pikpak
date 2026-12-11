package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ShareCachePageSize is the most rows one directory page ever returns. The
// browser asks for a page at a time instead of materialising a whole folder,
// so the cost of a 50,000-row directory is the same as a small one.
const ShareCachePageSize = 200

var (
	// ErrShareCachePageCursor marks a cursor this store did not issue (or one
	// that was tampered with). It is a bad request, not a cache miss.
	ErrShareCachePageCursor = errors.New("store: share cache page cursor is malformed")
	// ErrShareCachePageStale means the directory changed since the cursor was
	// issued. The caller must start again from the first page instead of
	// appending rows from a different snapshot.
	ErrShareCachePageStale = errors.New("store: share cache page cursor no longer matches the directory snapshot")
)

const shareCachePageCursorVersion = 1

// shareCachePageCursor is the decoded keyset position: the last row of the
// previous page plus the snapshot it belongs to. The uid/share/folder binding
// stops a token from one directory being replayed against another; generation
// (v2) and fetched_at (legacy too) invalidate the walk when the snapshot
// changes.
type shareCachePageCursor struct {
	Version    int       `json:"v"`
	UID        int       `json:"u"`
	ShareID    string    `json:"s"`
	FolderID   string    `json:"f"`
	NameLower  string    `json:"n"`
	FileID     string    `json:"i"`
	Generation int64     `json:"g"`
	FetchedAt  time.Time `json:"t"`
}

// encodeShareCachePageCursor is the opaque next_page_token. JSON keeps names
// with control characters (including the old \x1f delimiter) safe; base64url
// keeps the result safe in a URL query without escaping.
func encodeShareCachePageCursor(cur shareCachePageCursor) string {
	cur.Version = shareCachePageCursorVersion
	raw, err := json.Marshal(cur)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeShareCachePageCursor(cursor string) (shareCachePageCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return shareCachePageCursor{}, ErrShareCachePageCursor
	}
	var cur shareCachePageCursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return shareCachePageCursor{}, ErrShareCachePageCursor
	}
	if cur.Version != shareCachePageCursorVersion || cur.NameLower == "" || cur.FileID == "" || cur.UID <= 0 || cur.ShareID == "" {
		return shareCachePageCursor{}, ErrShareCachePageCursor
	}
	return cur, nil
}

func normalizeShareCachePageLimit(limit int) int {
	if limit <= 0 || limit > ShareCachePageSize {
		return ShareCachePageSize
	}
	return limit
}

// GetShareCacheDirPage reads one keyset page of a cached directory. total is
// the directory row's item_count, so the caller never pays a COUNT(*) or a
// full materialisation. stale reports that the snapshot itself is partial
// (complete=0); the HTTP layer adds its freshness policy on top.
//
// With the split cache enabled, the private database is authoritative, but a
// directory the background copy has not reached is served from the legacy
// tables exactly as GetShareCacheDir does. A non-empty cursor pins the source:
// a walk never switches databases midway.
func (s *Store) GetShareCacheDirPage(ctx context.Context, uid int, shareID, folderID, cursor string, limit int) (ShareCacheDir, []ShareCacheEntry, string, int, bool, error) {
	limit = normalizeShareCachePageLimit(limit)
	hasCursor := strings.TrimSpace(cursor) != ""
	var cur shareCachePageCursor
	if hasCursor {
		decoded, err := decodeShareCachePageCursor(cursor)
		if err != nil {
			return ShareCacheDir{}, nil, "", 0, false, err
		}
		if decoded.UID != uid || decoded.ShareID != shareID || decoded.FolderID != folderID {
			return ShareCacheDir{}, nil, "", 0, false, ErrShareCachePageCursor
		}
		cur = decoded
	}

	if s.cache == nil {
		if hasCursor && cur.Generation > 0 {
			// A cursor issued by the private database cannot be answered while
			// the split cache is switched off.
			return ShareCacheDir{}, nil, "", 0, false, ErrShareCachePageStale
		}
		return s.getShareCacheDirPage(ctx, s.db, false, uid, shareID, folderID, cur, hasCursor, limit)
	}

	// Generation 0 belongs to the legacy table; keep reading it so a page
	// sequence stays inside one database.
	if hasCursor && cur.Generation == 0 {
		return s.getShareCacheDirPage(ctx, s.db, false, uid, shareID, folderID, cur, hasCursor, limit)
	}

	dir, rows, next, total, stale, err := s.getShareCacheDirPage(ctx, s.cache.read, true, uid, shareID, folderID, cur, hasCursor, limit)
	if err == nil && (dir.Complete || hasCursor) {
		return dir, rows, next, total, stale, nil
	}
	if hasCursor {
		if errors.Is(err, ErrNotFound) {
			return ShareCacheDir{}, nil, "", 0, false, ErrShareCachePageStale
		}
		return ShareCacheDir{}, nil, "", 0, false, err
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return ShareCacheDir{}, nil, "", 0, false, err
	}

	// No cursor and no complete private snapshot: mirror GetShareCacheDir's
	// preference for a complete legacy row, then fall back to the private row.
	legacyDir, legacyRows, legacyNext, legacyTotal, legacyStale, legacyErr :=
		s.getShareCacheDirPage(ctx, s.db, false, uid, shareID, folderID, cur, false, limit)
	if legacyErr != nil && !errors.Is(legacyErr, ErrNotFound) {
		return ShareCacheDir{}, nil, "", 0, false, legacyErr
	}
	switch {
	case legacyErr == nil && legacyDir.Complete:
		return legacyDir, legacyRows, legacyNext, legacyTotal, legacyStale, nil
	case err == nil:
		return dir, rows, next, total, stale, nil
	case legacyErr == nil:
		return legacyDir, legacyRows, legacyNext, legacyTotal, legacyStale, nil
	default:
		return ShareCacheDir{}, nil, "", 0, false, err
	}
}

func (s *Store) getShareCacheDirPage(ctx context.Context, db *sql.DB, v2 bool, uid int, shareID, folderID string, cur shareCachePageCursor, hasCursor bool, limit int) (ShareCacheDir, []ShareCacheEntry, string, int, bool, error) {
	// One read transaction holds the directory row and the entry page in the
	// same WAL snapshot: a concurrent swap cannot put a new generation's rows
	// behind an old generation's cursor.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ShareCacheDir{}, nil, "", 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	dir, err := shareCacheDirMeta(ctx, tx, v2, uid, shareID, folderID)
	if err != nil {
		return ShareCacheDir{}, nil, "", 0, false, err
	}
	if hasCursor && (cur.Generation != dir.Generation || !cur.FetchedAt.Equal(dir.FetchedAt)) {
		return ShareCacheDir{}, nil, "", 0, false, ErrShareCachePageStale
	}

	// Row-value comparison is a real range seek on
	// (uid, share_id, parent_id, name_lower, file_id); the OR form degrades to
	// a scan of the directory from its first row on every page.
	query := `SELECT file_id, parent_id, name, kind, size, category,
  mime_type, modified_time, phase, restored, favorited
FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ?`
	args := []any{uid, shareID, folderID}
	if hasCursor {
		query += ` AND (name_lower, file_id) > (?, ?)`
		args = append(args, cur.NameLower, cur.FileID)
	}
	query += ` ORDER BY name_lower, file_id LIMIT ?`
	args = append(args, limit+1)

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return ShareCacheDir{}, nil, "", 0, false, err
	}
	defer rows.Close()

	out := make([]ShareCacheEntry, 0, limit)
	next := ""
	for rows.Next() {
		var (
			e                   ShareCacheEntry
			restored, favorited int64
		)
		if err := rows.Scan(&e.ID, &e.ParentID, &e.Name, &e.Kind, &e.Size,
			&e.Category, &e.MimeType, &e.ModifiedTime, &e.Phase, &restored, &favorited); err != nil {
			return ShareCacheDir{}, nil, "", 0, false, err
		}
		e.Restored = restored != 0
		e.Favorited = favorited != 0
		if len(out) == limit {
			// The limit+1 row proves there is another page; the cursor names
			// the last row actually returned, so the next page starts there.
			last := out[len(out)-1]
			next = encodeShareCachePageCursor(shareCachePageCursor{
				UID: uid, ShareID: shareID, FolderID: folderID,
				NameLower: strings.ToLower(last.Name), FileID: last.ID,
				Generation: dir.Generation, FetchedAt: dir.FetchedAt,
			})
			break
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return ShareCacheDir{}, nil, "", 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return ShareCacheDir{}, nil, "", 0, false, err
	}
	return dir, out, next, int(dir.ItemCount), !dir.Complete, nil
}

// shareCacheDirMeta reads the directory row only. It never touches entries,
// so a caller that just needs to know whether a complete snapshot exists does
// not materialise a large folder.
func (s *Store) GetShareCacheDirMeta(ctx context.Context, uid int, shareID, folderID string) (ShareCacheDir, error) {
	if s.cache == nil {
		return shareCacheDirMeta(ctx, s.db, false, uid, shareID, folderID)
	}
	dir, err := shareCacheDirMeta(ctx, s.cache.read, true, uid, shareID, folderID)
	if err == nil && dir.Complete {
		return dir, nil
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return ShareCacheDir{}, err
	}
	legacyDir, legacyErr := shareCacheDirMeta(ctx, s.db, false, uid, shareID, folderID)
	if legacyErr != nil && !errors.Is(legacyErr, ErrNotFound) {
		return ShareCacheDir{}, legacyErr
	}
	switch {
	case legacyErr == nil && legacyDir.Complete:
		return legacyDir, nil
	case err == nil:
		return dir, nil
	case legacyErr == nil:
		return legacyDir, nil
	default:
		return ShareCacheDir{}, err
	}
}

type cacheRowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func shareCacheDirMeta(ctx context.Context, q cacheRowQueryer, v2 bool, uid int, shareID, folderID string) (ShareCacheDir, error) {
	var (
		dir      ShareCacheDir
		fetched  string
		complete int64
	)
	var err error
	if v2 {
		var checked, accessed, next, layer, hash string
		var nextAttempt, errorKind string
		var noChange int64
		err = q.QueryRowContext(ctx, `
SELECT folder_id, fetched_at, complete, item_count, checked_at, last_accessed_at,
  next_refresh_at, layer, content_hash, no_change_count, generation,
  next_attempt_at, error_kind
FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`, uid, shareID, folderID).
			Scan(&dir.FolderID, &fetched, &complete, &dir.ItemCount,
				&checked, &accessed, &next, &layer, &hash, &noChange, &dir.Generation,
				&nextAttempt, &errorKind)
		if err == nil {
			dir.CheckedAt = parseCacheTime(checked)
			dir.LastAccessedAt = parseCacheTime(accessed)
			dir.NextRefreshAt = parseCacheTime(next)
			dir.Layer = ShareCacheLayer(layer)
			dir.ContentHash = hash
			dir.NoChangeCount = int(noChange)
			dir.NextAttemptAt = parseCacheTime(nextAttempt)
			dir.ErrorKind = errorKind
		}
	} else {
		// The legacy table has no generation column; 0 is its fixed generation.
		err = q.QueryRowContext(ctx, `
SELECT folder_id, fetched_at, complete, item_count FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`, uid, shareID, folderID).
			Scan(&dir.FolderID, &fetched, &complete, &dir.ItemCount)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ShareCacheDir{}, ErrNotFound
	}
	if err != nil {
		return ShareCacheDir{}, err
	}
	dir.FetchedAt = parseCacheTime(fetched)
	dir.Complete = complete != 0
	return dir, nil
}
