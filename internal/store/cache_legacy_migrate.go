package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// The legacy copy moves the pre-v2 cache rows from pikpak.db into
// pikpak-cache.db one (uid, share_id) at a time. A transaction per share and a
// cursor persisted in cache_meta make the copy resumable: a crash costs at most
// the share that was in flight, and the old tables are never modified.

const cacheMigrationBatch = 20

// legacyCacheShares is the set of shares that have any legacy cache row.
const legacyCacheShares = `
SELECT uid, share_id FROM share_cache_dirs
UNION
SELECT uid, share_id FROM share_cache_state
UNION
SELECT uid, share_id FROM share_cache_entries`

// migrateLegacyCache copies every legacy cache share into the private cache
// database. It returns nil when the copy is already finished or there is
// nothing to copy; a cancelled context stops it without recording an error, so
// the next start resumes from the persisted cursor.
func (s *Store) migrateLegacyCache(ctx context.Context) error {
	if s.cache == nil {
		return nil
	}
	if cacheMetaInt(s.cache.read, "legacy_migration_finished") != 0 {
		return nil
	}

	// A dedicated read-only connection keeps the background copy off the
	// business connection pool: the app's login/task/transfer queries must not
	// queue behind a long legacy scan.
	legacy, err := sql.Open("sqlite", s.path+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return err
	}
	legacy.SetMaxOpenConns(1)
	defer legacy.Close()

	totalRaw, err := cacheMetaValue(s.cache.read, "legacy_migration_total")
	if err != nil {
		return err
	}
	var total int64
	if totalRaw == "" {
		if err := legacy.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+legacyCacheShares+`)`).Scan(&total); err != nil {
			return err
		}
		if err := setCacheMetaValue(s.cache.write, "legacy_migration_total", strconv.FormatInt(total, 10)); err != nil {
			return err
		}
	} else {
		total, _ = strconv.ParseInt(totalRaw, 10, 64)
	}

	done := cacheMetaInt(s.cache.read, "legacy_migration_done")
	cursorUID := -1
	if raw, err := cacheMetaValue(s.cache.read, "legacy_migration_cursor_uid"); err != nil {
		return err
	} else if raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			cursorUID = parsed
		}
	}
	cursorShare, _ := cacheMetaValue(s.cache.read, "legacy_migration_cursor_share")

	if started, _ := cacheMetaValue(s.cache.read, "legacy_migration_started_at"); started == "" {
		_ = setCacheMetaValue(s.cache.write, "legacy_migration_started_at", time.Now().UTC().Format(time.RFC3339Nano))
	}
	_ = setCacheMetaValue(s.cache.write, "legacy_migration_error", "")

	s.cache.mu.Lock()
	s.cache.migrating = true
	s.cache.mu.Unlock()
	defer func() {
		s.cache.mu.Lock()
		s.cache.migrating = false
		s.cache.currentUID = 0
		s.cache.currentShareID = ""
		s.cache.mu.Unlock()
	}()

	// The one-time copy can write hundreds of thousands of rows. Indexing each
	// one through the trigram triggers would dominate the upgrade, so suspend
	// them and let the resumable P4 backfill index the result afterwards.
	// Searches use the bounded LIKE path while fts_ready is 0.
	ftsSuspended := false
	if total > 0 {
		if st, err := s.ShareCacheFTSStatus(); err == nil && st.Available {
			if err := s.suspendShareCacheFTS(ctx); err != nil {
				return err
			}
			ftsSuspended = true
		}
	}
	defer func() {
		if ftsSuspended {
			// An interrupted copy must not leave indexing suspended for the rest
			// of this process: re-enable the triggers. A crash is repaired by
			// migrateCacheFTS on the next start.
			_ = s.resumeShareCacheFTS(context.Background())
		}
	}()

	finish := func() error {
		if ftsSuspended {
			if err := s.resumeShareCacheFTS(ctx); err != nil {
				return err
			}
			ftsSuspended = false
		}
		if err := setCacheMetaValue(s.cache.write, "legacy_migration_finished", "1"); err != nil {
			return err
		}
		if err := setCacheMetaValue(s.cache.write, "legacy_migration_updated_at", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
		// Snapshot what the legacy tables still occupy so the settings page can
		// offer a cleanup without polling a COUNT/dbstat over the business
		// database. Best effort: a failure only means the figure is computed on
		// the first status read instead.
		_, _, _ = s.legacyCacheFootprint(ctx)
		return nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		shares, err := readLegacyShareBatch(ctx, legacy, cursorUID, cursorShare, cacheMigrationBatch)
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				s.recordCacheMigrationError(err)
			}
			return err
		}
		if len(shares) == 0 {
			return finish()
		}
		for _, key := range shares {
			if err := ctx.Err(); err != nil {
				return err
			}
			s.cache.mu.Lock()
			s.cache.currentUID = key.uid
			s.cache.currentShareID = key.shareID
			s.cache.mu.Unlock()

			if err := s.copyLegacyShare(ctx, legacy, key, done+1); err != nil {
				if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
					s.recordCacheMigrationError(err)
				}
				return err
			}
			done++
			cursorUID, cursorShare = key.uid, key.shareID
			if hook := s.cache.migrationHook; hook != nil {
				if err := hook(done); err != nil {
					return err
				}
			}
		}
	}
}

func (s *Store) recordCacheMigrationError(err error) {
	if s.cache == nil {
		return
	}
	_ = setCacheMetaValue(s.cache.write, "legacy_migration_error", err.Error())
	_ = setCacheMetaValue(s.cache.write, "legacy_migration_updated_at", time.Now().UTC().Format(time.RFC3339Nano))
}

func readLegacyShareBatch(ctx context.Context, db *sql.DB, afterUID int, afterShare string, limit int) ([]cacheKey, error) {
	rows, err := db.QueryContext(ctx, `
SELECT uid, share_id FROM (`+legacyCacheShares+`)
WHERE uid > ? OR (uid = ? AND share_id > ?)
ORDER BY uid, share_id
LIMIT ?`, afterUID, afterUID, afterShare, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cacheKey{}
	for rows.Next() {
		var key cacheKey
		if err := rows.Scan(&key.uid, &key.shareID); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

// copyLegacyShare copies one share in a single cache transaction, including the
// resume cursor and progress. INSERT OR IGNORE keeps any row a new crawl wrote
// while the copy was running: new writes always win over migrated data.
func (s *Store) copyLegacyShare(ctx context.Context, legacy *sql.DB, key cacheKey, done int64) error {
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// A folder the private cache has already written is owned by that snapshot.
	// Copying its legacy entries anyway would resurrect files the new crawl saw
	// removed, and the complete new directory would then report extra rows.
	existing := map[string]bool{}
	existingRows, err := tx.QueryContext(ctx, `
SELECT folder_id FROM share_cache_dirs WHERE uid = ? AND share_id = ?`, key.uid, key.shareID)
	if err != nil {
		return err
	}
	for existingRows.Next() {
		var folderID string
		if err := existingRows.Scan(&folderID); err != nil {
			existingRows.Close()
			return err
		}
		existing[folderID] = true
	}
	err = existingRows.Err()
	existingRows.Close()
	if err != nil {
		return err
	}

	dirStmt, err := tx.PrepareContext(ctx, `
INSERT OR IGNORE INTO share_cache_dirs
  (uid, share_id, folder_id, fetched_at, checked_at, complete, item_count, generation)
VALUES(?,?,?,?,?,?,?,1)`)
	if err != nil {
		return err
	}
	defer dirStmt.Close()
	dirRows, err := legacy.QueryContext(ctx, `
SELECT folder_id, fetched_at, complete, item_count FROM share_cache_dirs
WHERE uid = ? AND share_id = ?`, key.uid, key.shareID)
	if err != nil {
		return err
	}
	for dirRows.Next() {
		var (
			folderID string
			fetched  string
			complete int64
			items    int64
		)
		if err := dirRows.Scan(&folderID, &fetched, &complete, &items); err != nil {
			dirRows.Close()
			return err
		}
		if existing[folderID] {
			continue
		}
		if _, err := dirStmt.ExecContext(ctx, key.uid, key.shareID, folderID, fetched, fetched, complete, items); err != nil {
			dirRows.Close()
			return err
		}
	}
	err = dirRows.Err()
	dirRows.Close()
	if err != nil {
		return err
	}

	var (
		fav, active int64
	)
	err = tx.QueryRowContext(ctx, `
SELECT favorited, active FROM cache_favorites WHERE uid = ? AND share_id = ?`, key.uid, key.shareID).
		Scan(&fav, &active)
	if errors.Is(err, sql.ErrNoRows) {
		fav, active = 0, 0
	} else if err != nil {
		return err
	}

	var (
		title, owner, indexedAt, attemptedAt, errText, errorKind string
		dirs, entries, truncated                                 int64
	)
	err = legacy.QueryRowContext(ctx, `
SELECT title, owner, indexed_at, attempted_at, dirs, entries, truncated, error, error_kind
FROM share_cache_state WHERE uid = ? AND share_id = ?`, key.uid, key.shareID).
		Scan(&title, &owner, &indexedAt, &attemptedAt, &dirs, &entries, &truncated, &errText, &errorKind)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Entries can exist without a state row after an interrupted first
		// crawl; only copy what is there.
	case err != nil:
		return err
	default:
		if _, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO share_cache_state
  (uid, share_id, title, owner, indexed_at, attempted_at, dirs, entries, truncated, error, error_kind, favorited, active)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			key.uid, key.shareID, title, owner, indexedAt, attemptedAt, dirs, entries, truncated,
			errText, errorKind, fav, active); err != nil {
			return err
		}
	}

	// Copy the rows in multi-row INSERTs. With the FTS triggers attached (see
	// cache_migrate.go), every inserted row also indexes a name; one statement
	// per row makes that a Go-call per row, and the race detector alone turns a
	// 500k-row upgrade into minutes. Batching keeps the trigger work in SQLite
	// while cutting the statement overhead by two orders of magnitude.
	const entryInsertBatch = 200
	type legacyEntryRow struct {
		fileID, parentID, name, nameLower, kind, category, mimeType, modifiedTime, phase string
		size, restored, favorited                                                        int64
	}
	batch := make([]legacyEntryRow, 0, entryInsertBatch)
	flushEntries := func() error {
		if len(batch) == 0 {
			return nil
		}
		var sqlText strings.Builder
		sqlText.WriteString(`INSERT OR IGNORE INTO share_cache_entries
  (uid, share_id, file_id, parent_id, name, name_lower, kind, size, category, mime_type,
   modified_time, phase, restored, favorited) VALUES `)
		args := make([]any, 0, len(batch)*14)
		for i, e := range batch {
			if i > 0 {
				sqlText.WriteByte(',')
			}
			sqlText.WriteString(`(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
			args = append(args, key.uid, key.shareID, e.fileID, e.parentID, e.name, e.nameLower,
				e.kind, e.size, e.category, e.mimeType, e.modifiedTime, e.phase, e.restored, e.favorited)
		}
		if _, err := tx.ExecContext(ctx, sqlText.String(), args...); err != nil {
			return err
		}
		batch = batch[:0]
		return nil
	}

	entryRows, err := legacy.QueryContext(ctx, `
SELECT file_id, parent_id, name, name_lower, kind, size, category, mime_type,
       modified_time, phase, restored, favorited
FROM share_cache_entries WHERE uid = ? AND share_id = ?`, key.uid, key.shareID)
	if err != nil {
		return err
	}
	for entryRows.Next() {
		var e legacyEntryRow
		if err := entryRows.Scan(&e.fileID, &e.parentID, &e.name, &e.nameLower, &e.kind, &e.size,
			&e.category, &e.mimeType, &e.modifiedTime, &e.phase, &e.restored, &e.favorited); err != nil {
			entryRows.Close()
			return err
		}
		if existing[e.parentID] {
			continue
		}
		batch = append(batch, e)
		if len(batch) == entryInsertBatch {
			if err := flushEntries(); err != nil {
				entryRows.Close()
				return err
			}
		}
	}
	err = entryRows.Err()
	entryRows.Close()
	if err != nil {
		return err
	}
	if err := flushEntries(); err != nil {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	for metaKey, metaValue := range map[string]string{
		"legacy_migration_done":         strconv.FormatInt(done, 10),
		"legacy_migration_cursor_uid":   strconv.Itoa(key.uid),
		"legacy_migration_cursor_share": key.shareID,
		"legacy_migration_updated_at":   now,
	} {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO cache_meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, metaKey, metaValue); err != nil {
			return err
		}
	}
	return tx.Commit()
}
