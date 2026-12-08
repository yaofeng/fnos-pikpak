package store

import (
	"context"
	"database/sql"
	"errors"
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

// ShareCacheDir records when a folder was last fetched and whether the fetch
// saw every page.
type ShareCacheDir struct {
	FolderID  string
	FetchedAt time.Time
	Complete  bool
	ItemCount int64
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var stored string
	err = tx.QueryRowContext(ctx, `
SELECT fetched_at FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`, uid, shareID, folderID).Scan(&stored)
	switch {
	case err == nil:
		if parseCacheTime(stored).After(fetchedAt) {
			return false, nil
		}
	case !errors.Is(err, sql.ErrNoRows):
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

	if _, err := tx.ExecContext(ctx, `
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

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// GetShareCacheDir returns a cached folder and its direct entries, ordered the
// way the share browser displays them. A missing directory row (not merely an
// empty folder) is ErrNotFound.
func (s *Store) GetShareCacheDir(ctx context.Context, uid int, shareID, folderID string) (ShareCacheDir, []ShareCacheEntry, error) {
	var (
		dir      ShareCacheDir
		fetched  string
		complete int64
	)
	err := s.db.QueryRowContext(ctx, `
SELECT folder_id, fetched_at, complete, item_count FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`, uid, shareID, folderID).
		Scan(&dir.FolderID, &fetched, &complete, &dir.ItemCount)
	if errors.Is(err, sql.ErrNoRows) {
		return ShareCacheDir{}, nil, ErrNotFound
	}
	if err != nil {
		return ShareCacheDir{}, nil, err
	}
	dir.FetchedAt = parseCacheTime(fetched)
	dir.Complete = complete != 0

	rows, err := s.db.QueryContext(ctx, `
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
	rows, err := s.db.QueryContext(ctx, `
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
	_, err := s.db.ExecContext(ctx, `
UPDATE share_cache_entries SET `+strings.Join(sets, ", ")+`
WHERE uid = ? AND share_id = ? AND file_id = ?`, args...)
	return err
}

// PurgeShareCache drops every cached row of one share for one user.
func (s *Store) PurgeShareCache(ctx context.Context, uid int, shareID string) error {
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
	return tx.Commit()
}

// ClearShareCache empties a user's share cache and puts their favourites back
// into the "not counted" state, so the list does not keep showing totals that
// describe data no longer cached.
func (s *Store) ClearShareCache(ctx context.Context, uid int) error {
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

// ResetShareFavoriteStats marks every favourite of the user as uncounted.
func (s *Store) ResetShareFavoriteStats(ctx context.Context, uid int) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE share_favorites SET file_count = -1, total_size = 0, stats_at = ''
WHERE uid = ?`, uid)
	return err
}
