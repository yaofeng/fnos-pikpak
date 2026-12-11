package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strconv"
	"time"
)

// Errors that map onto the legacy-cleanup endpoint's 409 responses.
var (
	ErrCacheDisabled            = errors.New("store: cache split disabled")
	ErrCacheMigrationIncomplete = errors.New("store: legacy cache migration is not finished")
	ErrCacheCleanupRunning      = errors.New("store: legacy cache cleanup is already running")
)

const (
	legacyRowsKey         = "legacy_rows_total"
	legacyReclaimableKey  = "legacy_reclaimable_bytes"
	legacyCleanupDoneKey  = "legacy_cleanup_cleaned"
	legacyCleanupFreedKey = "legacy_cleanup_freed_bytes"
	legacyCleanupErrorKey = "legacy_cleanup_error"
	legacyCleanupAtKey    = "legacy_cleanup_at"
)

// LegacyCacheCleanupStatus is what the settings page shows about the one-time
// removal of the pre-split cache rows. Rows/ReclaimableBytes are sampled once
// (at migration completion or on first read) and then kept in cache_meta, so a
// status poll never scans the business database.
type LegacyCacheCleanupStatus struct {
	Cleaned          bool   `json:"cleaned"`
	Running          bool   `json:"running"`
	Rows             int64  `json:"rows"`
	ReclaimableBytes int64  `json:"reclaimable_bytes"`
	FreedBytes       int64  `json:"freed_bytes"`
	LastError        string `json:"last_error"`
}

// LegacyCacheCleanupStatus reports the cleanup state for the current user.
// The bool is false when the cache split is disabled, matching the status
// endpoint's other cache fields.
func (s *Store) LegacyCacheCleanupStatus(ctx context.Context) (LegacyCacheCleanupStatus, bool) {
	if s.cache == nil {
		return LegacyCacheCleanupStatus{}, false
	}
	st := LegacyCacheCleanupStatus{
		Running:    s.cache.cleanupIsRunning(),
		FreedBytes: cacheMetaInt(s.cache.read, legacyCleanupFreedKey),
	}
	st.LastError, _ = cacheMetaValue(s.cache.read, legacyCleanupErrorKey)

	// Before the copy finishes the legacy rows are still the source of truth;
	// their size is not a cleanup candidate yet, and a status poll must not
	// scan them.
	if cacheMetaInt(s.cache.read, "legacy_migration_finished") == 0 {
		return st, true
	}
	rows, reclaimable, err := s.legacyCacheFootprint(ctx)
	if err != nil {
		st.LastError = err.Error()
		return st, true
	}
	st.Rows = rows
	st.ReclaimableBytes = reclaimable
	st.Cleaned = rows == 0
	return st, true
}

// StartLegacyCacheCleanup deletes the legacy cache rows and vacuums the
// business database in the background. Deleting the rows is the cleanup; the
// vacuum only reclaims their disk space, so a failed vacuum still counts as a
// completed cleanup (and is reported in LastError).
func (s *Store) StartLegacyCacheCleanup() error {
	if s.cache == nil {
		return ErrCacheDisabled
	}
	if cacheMetaInt(s.cache.read, "legacy_migration_finished") == 0 {
		return ErrCacheMigrationIncomplete
	}
	rows, _, err := s.legacyCacheFootprint(context.Background())
	if err != nil {
		return err
	}
	if rows == 0 {
		// Idempotent: nothing left to remove.
		return nil
	}

	s.cache.cleanupMu.Lock()
	if s.cache.cleanupRunning {
		s.cache.cleanupMu.Unlock()
		return ErrCacheCleanupRunning
	}
	s.cache.cleanupRunning = true
	ctx, cancel := context.WithCancel(context.Background())
	s.cache.cleanupCancel = cancel
	s.cache.cleanupWg.Add(1)
	s.cache.cleanupMu.Unlock()

	go func() {
		defer s.cache.cleanupWg.Done()
		defer func() {
			s.cache.cleanupMu.Lock()
			s.cache.cleanupRunning = false
			s.cache.cleanupMu.Unlock()
		}()
		s.runLegacyCacheCleanup(ctx)
	}()
	return nil
}

func (c *cacheStore) cleanupIsRunning() bool {
	c.cleanupMu.Lock()
	defer c.cleanupMu.Unlock()
	return c.cleanupRunning
}

func (s *Store) runLegacyCacheCleanup(ctx context.Context) {
	before := fileBytes(s.path)

	// DELETE, never DROP: PIKPAK_CACHE_DB=off and the rollback read path query
	// these table names, so a missing table would turn a fallback into an
	// error. Empty tables keep that path clean.
	deleteErr := s.deleteLegacyCacheRows(ctx)

	var vacuumErr error
	if deleteErr == nil {
		// VACUUM cannot run inside a transaction. It briefly holds the single
		// business connection, so logins/transfers queue for its duration;
		// browsing and search use pikpak-cache.db and are unaffected.
		_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
		_, vacuumErr = s.db.ExecContext(ctx, `VACUUM`)
		if vacuumErr == nil {
			_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
		}
	}

	freed := before - fileBytes(s.path)
	if freed < 0 {
		freed = 0
	}

	lastError := ""
	switch {
	case deleteErr != nil && !errors.Is(deleteErr, context.Canceled) && !errors.Is(deleteErr, context.DeadlineExceeded):
		lastError = deleteErr.Error()
	case vacuumErr != nil && !errors.Is(vacuumErr, context.Canceled) && !errors.Is(vacuumErr, context.DeadlineExceeded):
		lastError = vacuumErr.Error()
	}

	if deleteErr == nil {
		_ = setCacheMetaValue(s.cache.write, legacyCleanupDoneKey, "1")
		_ = setCacheMetaValue(s.cache.write, legacyCleanupFreedKey, strconv.FormatInt(freed, 10))
		_ = setCacheMetaValue(s.cache.write, legacyCleanupAtKey, time.Now().UTC().Format(time.RFC3339Nano))
		_ = setCacheMetaValue(s.cache.write, legacyRowsKey, "0")
		_ = setCacheMetaValue(s.cache.write, legacyReclaimableKey, "0")
	}
	_ = setCacheMetaValue(s.cache.write, legacyCleanupErrorKey, lastError)
}

func (s *Store) deleteLegacyCacheRows(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range []string{"share_cache_dirs", "share_cache_entries", "share_cache_state"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// legacyCacheFootprint returns the legacy row count and the bytes those tables
// and their indexes occupy. The values are computed once and cached in
// cache_meta; fresh installs have nothing to compute.
func (s *Store) legacyCacheFootprint(ctx context.Context) (rows, reclaimable int64, err error) {
	if raw, metaErr := cacheMetaValue(s.cache.read, legacyRowsKey); metaErr == nil && raw != "" {
		rows, _ = strconv.ParseInt(raw, 10, 64)
		return rows, cacheMetaInt(s.cache.read, legacyReclaimableKey), nil
	}
	rows, err = countLegacyCacheRows(ctx, s.db)
	if err != nil {
		return 0, 0, err
	}
	reclaimable, err = legacyCacheDiskBytes(ctx, s.db)
	if err != nil {
		// dbstat is an optional SQLite module; a rough per-row estimate still
		// gives the user a usable figure.
		reclaimable = rows * 256
	}
	_ = setCacheMetaValue(s.cache.write, legacyRowsKey, strconv.FormatInt(rows, 10))
	_ = setCacheMetaValue(s.cache.write, legacyReclaimableKey, strconv.FormatInt(reclaimable, 10))
	return rows, reclaimable, nil
}

func countLegacyCacheRows(ctx context.Context, db *sql.DB) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, `
SELECT (SELECT COUNT(*) FROM share_cache_dirs)
     + (SELECT COUNT(*) FROM share_cache_entries)
     + (SELECT COUNT(*) FROM share_cache_state)`).Scan(&n)
	return n, err
}

// legacyCacheDiskBytes sums the pages dbstat attributes to the three legacy
// tables and their indexes. VACUUM is what actually returns them to the file
// system, so this is the "reclaimable" figure shown before cleanup.
func legacyCacheDiskBytes(ctx context.Context, db *sql.DB) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, `
SELECT COALESCE(SUM(d.pgsize), 0)
FROM dbstat d
JOIN sqlite_master m ON m.name = d.name
WHERE m.tbl_name IN ('share_cache_dirs', 'share_cache_entries', 'share_cache_state')`).Scan(&n)
	return n, err
}

func fileBytes(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
