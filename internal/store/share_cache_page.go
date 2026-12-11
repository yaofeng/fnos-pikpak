package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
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

// shareCachePageCursor is the decoded keyset position: the last row of the
// previous page plus the directory generation that row belongs to. Generation
// makes a concurrent refresh invalidate the cursor instead of mixing snapshots.
type shareCachePageCursor struct {
	NameLower  string
	FileID     string
	Generation int64
}

// encodeShareCachePageCursor is the opaque next_page_token. base64url keeps it
// safe in a URL query without escaping.
func encodeShareCachePageCursor(nameLower, fileID string, generation int64) string {
	raw := nameLower + "\x1f" + fileID + "\x1f" + strconv.FormatInt(generation, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeShareCachePageCursor(cursor string) (shareCachePageCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return shareCachePageCursor{}, ErrShareCachePageCursor
	}
	parts := strings.Split(string(raw), "\x1f")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return shareCachePageCursor{}, ErrShareCachePageCursor
	}
	generation, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return shareCachePageCursor{}, ErrShareCachePageCursor
	}
	return shareCachePageCursor{NameLower: parts[0], FileID: parts[1], Generation: generation}, nil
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
	if hasCursor && cur.Generation != dir.Generation {
		return ShareCacheDir{}, nil, "", 0, false, ErrShareCachePageStale
	}

	query := `SELECT file_id, parent_id, name, kind, size, category,
  mime_type, modified_time, phase, restored, favorited
FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ?`
	args := []any{uid, shareID, folderID}
	if hasCursor {
		query += ` AND (name_lower > ? OR (name_lower = ? AND file_id > ?))`
		args = append(args, cur.NameLower, cur.NameLower, cur.FileID)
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
			next = encodeShareCachePageCursor(out[len(out)-1].pageNameLower(), out[len(out)-1].ID, dir.Generation)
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

// pageNameLower recomputes the stored name_lower key for a returned entry.
// The cursor must name the exact indexed key; entries are written with
// strings.ToLower, so this is the same value the query ordered by.
func (e ShareCacheEntry) pageNameLower() string { return strings.ToLower(e.Name) }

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
		err = q.QueryRowContext(ctx, `
SELECT folder_id, fetched_at, complete, item_count, generation FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`, uid, shareID, folderID).
			Scan(&dir.FolderID, &fetched, &complete, &dir.ItemCount, &dir.Generation)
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
