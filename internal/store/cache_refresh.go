package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ShareCacheDirRef identifies one cached directory selected for refresh work.
type ShareCacheDirRef struct {
	ShareID       string
	FolderID      string
	Layer         ShareCacheLayer
	NextRefreshAt time.Time
}

// TouchShareCacheDirAccess records a person-facing read of one cached
// directory. It moves the directory into the interactive layer and recomputes
// its next calibration from the last successful check, not from now: opening a
// directory that has not been checked for a week leaves it due immediately.
// A directory outside the split cache (or one that is not cached at all) is a
// silent no-op; the read path must never fail because this hint did.
func (s *Store) TouchShareCacheDirAccess(ctx context.Context, uid int, shareID, folderID string, now time.Time) error {
	if s.cache == nil {
		return nil
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var fetched, checked string
	var noChange int64
	err = tx.QueryRowContext(ctx, `
SELECT fetched_at, checked_at, no_change_count FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`, uid, shareID, folderID).
		Scan(&fetched, &checked, &noChange)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Rows written before the layered policy have no checked_at yet; fetched_at
	// is the closest thing they have to a successful check.
	checkedAt := parseCacheTime(checked)
	if checkedAt.IsZero() {
		checkedAt = parseCacheTime(fetched)
	}
	layer := ShareCacheLayerFor(now, now)
	next := ShareCacheNextRefreshAt(checkedAt, layer, int(noChange))
	_, err = tx.ExecContext(ctx, `
UPDATE share_cache_dirs SET last_accessed_at = ?, layer = ?, next_refresh_at = ?
WHERE uid = ? AND share_id = ? AND folder_id = ?`,
		cacheTimeText(now), string(layer), cacheTimeText(next), uid, shareID, folderID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ListDueShareCacheDirs returns the favourited directories whose next
// calibration has come due. Directories that have never been checked under the
// layered policy come first. limit <= 0 means no bound.
func (s *Store) ListDueShareCacheDirs(ctx context.Context, uid int, now time.Time, limit int) ([]ShareCacheDirRef, error) {
	if s.cache == nil {
		return []ShareCacheDirRef{}, nil
	}
	nowText := cacheTimeText(now)
	query := `
SELECT d.share_id, d.folder_id, d.layer, d.next_refresh_at
FROM share_cache_dirs d
JOIN cache_favorites cf ON cf.uid = d.uid AND cf.share_id = d.share_id
  AND cf.favorited = 1 AND cf.active = 1
WHERE d.uid = ?
  AND (d.next_refresh_at = '' OR d.next_refresh_at <= ?)
  AND (d.next_attempt_at = '' OR d.next_attempt_at <= ?)
ORDER BY CASE WHEN d.next_refresh_at = '' THEN 0 ELSE 1 END,
  d.next_refresh_at, d.share_id, d.folder_id`
	args := []any{uid, nowText, nowText}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.cache.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareCacheDirRef{}
	for rows.Next() {
		var (
			ref    ShareCacheDirRef
			layer  string
			nextAt string
		)
		if err := rows.Scan(&ref.ShareID, &ref.FolderID, &layer, &nextAt); err != nil {
			return nil, err
		}
		ref.Layer = ShareCacheLayer(layer)
		ref.NextRefreshAt = parseCacheTime(nextAt)
		out = append(out, ref)
	}
	return out, rows.Err()
}

// EnqueueDueAuditCacheJobs queues one audit task for every favourited
// directory whose next calibration has come due. The partial unique index is
// not enough on its own because it includes the job kind, so a directory with a
// pending refresh would otherwise also get an audit row; the NOT EXISTS clause
// makes one active task per directory regardless of kind. Returns the number of
// new rows.
func (s *Store) EnqueueDueAuditCacheJobs(ctx context.Context, now time.Time, priority int) (int64, error) {
	if s.cache == nil {
		return 0, ErrCacheDisabled
	}
	if priority < 0 {
		priority = 0
	}
	if priority > 4 {
		priority = 4
	}
	nowText := cacheTimeText(now)
	res, err := s.cache.write.ExecContext(ctx, `
INSERT INTO cache_jobs(uid, share_id, folder_id, kind, priority, state, attempts,
  not_before, lease_until, checkpoint, last_error, last_error_kind, created_at, updated_at)
SELECT d.uid, d.share_id, d.folder_id, ?, ?, 'pending', 0,
  '', '', '', '', '', ?, ?
FROM share_cache_dirs d
JOIN cache_favorites cf ON cf.uid = d.uid AND cf.share_id = d.share_id
  AND cf.favorited = 1 AND cf.active = 1
WHERE (d.next_refresh_at = '' OR d.next_refresh_at <= ?)
  AND (d.next_attempt_at = '' OR d.next_attempt_at <= ?)
  AND NOT EXISTS (
    SELECT 1 FROM cache_jobs j
    WHERE j.uid = d.uid AND j.share_id = d.share_id AND j.folder_id = d.folder_id
      AND j.state IN ('pending', 'running')
  )`,
		CacheJobKindAudit, priority, nowText, nowText, nowText, nowText)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListShareCacheRootDirs returns every cached share root of one user, keyed by
// share id. The share status page uses it to show the root's layer and
// calibration stamps without walking every directory. The legacy database has
// no policy columns, so the rollback path reports nothing.
func (s *Store) ListShareCacheRootDirs(ctx context.Context, uid int) (map[string]ShareCacheDir, error) {
	out := map[string]ShareCacheDir{}
	if s.cache == nil {
		return out, nil
	}
	rows, err := s.cache.read.QueryContext(ctx, `
SELECT share_id, folder_id, fetched_at, complete, item_count, checked_at,
  last_accessed_at, next_refresh_at, layer, content_hash, no_change_count, generation
FROM share_cache_dirs
WHERE uid = ? AND folder_id = ''`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			shareID                          string
			dir                              ShareCacheDir
			fetched, checked, accessed, next string
			layer, hash                      string
			complete, noChange               int64
		)
		if err := rows.Scan(&shareID, &dir.FolderID, &fetched, &complete, &dir.ItemCount,
			&checked, &accessed, &next, &layer, &hash, &noChange, &dir.Generation); err != nil {
			return nil, err
		}
		dir.FetchedAt = parseCacheTime(fetched)
		dir.CheckedAt = parseCacheTime(checked)
		dir.LastAccessedAt = parseCacheTime(accessed)
		dir.NextRefreshAt = parseCacheTime(next)
		dir.Layer = ShareCacheLayer(layer)
		dir.ContentHash = hash
		dir.NoChangeCount = int(noChange)
		dir.Complete = complete != 0
		out[shareID] = dir
	}
	return out, rows.Err()
}
