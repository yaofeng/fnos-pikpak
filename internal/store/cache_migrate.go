package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

// cacheSchemaVersion is the layout of pikpak-cache.db. It is independent of the
// business database's schema_migrations: the cache can always be deleted and
// rebuilt, while the business database cannot.
const cacheSchemaVersion = "2"

// cacheSchemaStatements create the cache v2 tables. Every statement is
// idempotent so a partially applied creation or a repeated startup converges.
var cacheSchemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS cache_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
)`,
	`CREATE TABLE IF NOT EXISTS share_cache_dirs (
  uid              INTEGER NOT NULL,
  share_id         TEXT NOT NULL,
  folder_id        TEXT NOT NULL DEFAULT '',
  fetched_at       TEXT NOT NULL,
  checked_at       TEXT NOT NULL DEFAULT '',
  last_accessed_at TEXT NOT NULL DEFAULT '',
  next_refresh_at  TEXT NOT NULL DEFAULT '',
  layer            TEXT NOT NULL DEFAULT '',
  content_hash     TEXT NOT NULL DEFAULT '',
  no_change_count  INTEGER NOT NULL DEFAULT 0,
  next_attempt_at  TEXT NOT NULL DEFAULT '',
  error_kind       TEXT NOT NULL DEFAULT '',
  generation       INTEGER NOT NULL DEFAULT 0,
  complete         INTEGER NOT NULL DEFAULT 0,
  item_count       INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (uid, share_id, folder_id)
)`,
	`CREATE TABLE IF NOT EXISTS share_cache_entries (
  uid           INTEGER NOT NULL,
  share_id      TEXT NOT NULL,
  file_id       TEXT NOT NULL,
  parent_id     TEXT NOT NULL,
  name          TEXT NOT NULL,
  name_lower    TEXT NOT NULL,
  kind          TEXT NOT NULL,
  size          INTEGER NOT NULL DEFAULT 0,
  category      TEXT NOT NULL DEFAULT '',
  mime_type     TEXT NOT NULL DEFAULT '',
  modified_time TEXT NOT NULL DEFAULT '',
  phase         TEXT NOT NULL DEFAULT '',
  restored      INTEGER NOT NULL DEFAULT 0,
  favorited     INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (uid, share_id, file_id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_cache_entries_parent
  ON share_cache_entries(uid, share_id, parent_id, name_lower, file_id)`,
	`CREATE INDEX IF NOT EXISTS idx_cache_entries_name
  ON share_cache_entries(uid, name_lower)`,
	// The layered TTL turns next_refresh_at into the browse path's staleness
	// test and the audit sweep's work queue.
	`CREATE INDEX IF NOT EXISTS idx_cache_dirs_refresh_user
  ON share_cache_dirs(uid, next_refresh_at)`,
	`CREATE INDEX IF NOT EXISTS idx_cache_dirs_refresh
  ON share_cache_dirs(next_refresh_at)`,
	`CREATE TABLE IF NOT EXISTS share_cache_state (
  uid              INTEGER NOT NULL,
  share_id         TEXT NOT NULL,
  title            TEXT NOT NULL DEFAULT '',
  owner            TEXT NOT NULL DEFAULT '',
  indexed_at       TEXT NOT NULL DEFAULT '',
  attempted_at     TEXT NOT NULL DEFAULT '',
  dirs             INTEGER NOT NULL DEFAULT 0,
  entries          INTEGER NOT NULL DEFAULT 0,
  truncated        INTEGER NOT NULL DEFAULT 0,
  error            TEXT NOT NULL DEFAULT '',
  error_kind       TEXT NOT NULL DEFAULT '',
  favorited        INTEGER NOT NULL DEFAULT 0,
  active           INTEGER NOT NULL DEFAULT 0,
  last_accessed_at TEXT NOT NULL DEFAULT '',
  generation       INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (uid, share_id)
)`,
	`CREATE TABLE IF NOT EXISTS cache_favorites (
  uid              INTEGER NOT NULL,
  share_id         TEXT NOT NULL,
  title            TEXT NOT NULL DEFAULT '',
  display_title    TEXT NOT NULL DEFAULT '',
  favorited        INTEGER NOT NULL DEFAULT 0,
  active           INTEGER NOT NULL DEFAULT 0,
  last_accessed_at TEXT NOT NULL DEFAULT '',
  generation       INTEGER NOT NULL DEFAULT 0,
  updated_at       TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (uid, share_id)
)`,
	// cache_jobs is the durable directory refresh queue. One row is one
	// directory; the partial unique index is what turns concurrent triggers
	// into a single active task instead of one crawl per request.
	`CREATE TABLE IF NOT EXISTS cache_jobs (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  uid             INTEGER NOT NULL,
  share_id        TEXT NOT NULL,
  folder_id       TEXT NOT NULL DEFAULT '',
  kind            TEXT NOT NULL DEFAULT 'refresh',
  priority        INTEGER NOT NULL DEFAULT 3,
  state           TEXT NOT NULL DEFAULT 'pending',
  attempts        INTEGER NOT NULL DEFAULT 0,
  not_before      TEXT NOT NULL DEFAULT '',
  lease_until     TEXT NOT NULL DEFAULT '',
  checkpoint      TEXT NOT NULL DEFAULT '',
  last_error      TEXT NOT NULL DEFAULT '',
  last_error_kind TEXT NOT NULL DEFAULT '',
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL
)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_cache_jobs_active
  ON cache_jobs(uid, share_id, folder_id, kind)
  WHERE state IN ('pending', 'running')`,
	`CREATE INDEX IF NOT EXISTS idx_cache_jobs_due
  ON cache_jobs(state, not_before, uid, priority)`,
	`CREATE INDEX IF NOT EXISTS idx_cache_jobs_share
  ON cache_jobs(uid, share_id, state)`,
	// cache_job_runs is the audit trail: one row per claim that ended, so a
	// directory's retries and yields are explainable after the fact.
	`CREATE TABLE IF NOT EXISTS cache_job_runs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  job_id      INTEGER NOT NULL,
  uid         INTEGER NOT NULL,
  share_id    TEXT NOT NULL,
  folder_id   TEXT NOT NULL DEFAULT '',
  kind        TEXT NOT NULL DEFAULT '',
  started_at  TEXT NOT NULL DEFAULT '',
  finished_at TEXT NOT NULL DEFAULT '',
  pages       INTEGER NOT NULL DEFAULT 0,
  entries     INTEGER NOT NULL DEFAULT 0,
  outcome     TEXT NOT NULL DEFAULT '',
  error_kind  TEXT NOT NULL DEFAULT '',
  error       TEXT NOT NULL DEFAULT ''
)`,
	`CREATE INDEX IF NOT EXISTS idx_cache_job_runs_job
  ON cache_job_runs(job_id, id)`,
	`CREATE INDEX IF NOT EXISTS idx_cache_job_runs_share
  ON cache_job_runs(uid, share_id, id)`,
	// Failure lookups only ever scan failed rows: the status endpoint's
	// last-failure run id and the share-state invariant ("an error means a
	// failed directory or task still exists") both read through these.
	`CREATE INDEX IF NOT EXISTS idx_cache_job_runs_failed
  ON cache_job_runs(uid, share_id, id) WHERE outcome = 'failed'`,
	`CREATE INDEX IF NOT EXISTS idx_cache_dirs_failed
  ON share_cache_dirs(uid, share_id) WHERE error_kind <> ''`,
	// share_cache_stage holds every page a directory fetch has seen since its
	// last completed swap. A page and its checkpoint are committed together,
	// so a restart resumes exactly where the last page ended.
	`CREATE TABLE IF NOT EXISTS share_cache_stage (
  job_id        INTEGER NOT NULL,
  uid           INTEGER NOT NULL,
  share_id      TEXT NOT NULL,
  folder_id     TEXT NOT NULL DEFAULT '',
  file_id       TEXT NOT NULL,
  parent_id     TEXT NOT NULL,
  name          TEXT NOT NULL,
  name_lower    TEXT NOT NULL,
  kind          TEXT NOT NULL,
  size          INTEGER NOT NULL DEFAULT 0,
  category      TEXT NOT NULL DEFAULT '',
  mime_type     TEXT NOT NULL DEFAULT '',
  modified_time TEXT NOT NULL DEFAULT '',
  phase         TEXT NOT NULL DEFAULT '',
  restored      INTEGER NOT NULL DEFAULT 0,
  favorited     INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (job_id, file_id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_cache_stage_folder
  ON share_cache_stage(job_id, parent_id, file_id)`,
}

// cacheFTSStatements create the trigram search index and the triggers that
// keep it in step with share_cache_entries. They are applied separately from
// the relational schema: a build whose SQLite lacks FTS5 or the trigram
// tokenizer must still be able to use the cache through the LIKE fallback.
//
// An external-content FTS table stores no copy of the names; the triggers are
// what make it usable after the legacy migration and every staging swap. The
// WHEN guard lets the one-time legacy copy suspend indexing: copying 500k rows
// through the trigram index would otherwise dominate the upgrade, so those rows
// are left to the resumable background backfill instead.
var cacheFTSStatements = []string{
	`CREATE VIRTUAL TABLE IF NOT EXISTS share_cache_fts USING fts5(
  name,
  content='share_cache_entries',
  content_rowid='rowid',
  tokenize='trigram'
)`,
	`CREATE TRIGGER IF NOT EXISTS share_cache_fts_ai AFTER INSERT ON share_cache_entries
WHEN COALESCE((SELECT value FROM cache_meta WHERE key = 'fts_suspend'), '0') <> '1'
BEGIN
  INSERT INTO share_cache_fts(rowid, name) VALUES (new.rowid, new.name);
END`,
	`CREATE TRIGGER IF NOT EXISTS share_cache_fts_ad AFTER DELETE ON share_cache_entries
WHEN COALESCE((SELECT value FROM cache_meta WHERE key = 'fts_suspend'), '0') <> '1'
BEGIN
  INSERT INTO share_cache_fts(share_cache_fts, rowid, name) VALUES ('delete', old.rowid, old.name);
END`,
	`CREATE TRIGGER IF NOT EXISTS share_cache_fts_au AFTER UPDATE ON share_cache_entries
WHEN COALESCE((SELECT value FROM cache_meta WHERE key = 'fts_suspend'), '0') <> '1'
BEGIN
  INSERT INTO share_cache_fts(share_cache_fts, rowid, name) VALUES ('delete', old.rowid, old.name);
  INSERT INTO share_cache_fts(rowid, name) VALUES (new.rowid, new.name);
END`,
}

// cacheFTSTriggerStatements is the subset re-created after a suspended bulk
// copy. migrateCacheFTS also re-creates any trigger a crash left missing.
var cacheFTSTriggerStatements = cacheFTSStatements[1:]

// migrateCacheSchema creates or verifies the cache database. It only reads a
// single cache_meta row and executes idempotent DDL, so startup stays fast even
// when the legacy cache holds hundreds of thousands of rows; the bulk copy is a
// separate background task (see cache_legacy_migrate.go).
func migrateCacheSchema(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS cache_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
)`); err != nil {
		return err
	}

	var version string
	err := db.QueryRow(`SELECT value FROM cache_meta WHERE key = 'schema_version'`).Scan(&version)
	switch {
	case err == nil:
		if version != cacheSchemaVersion {
			return fmt.Errorf("store: cache database schema_version is %q, this binary understands %q; delete pikpak-cache.db to rebuild it", version, cacheSchemaVersion)
		}
	case errors.Is(err, sql.ErrNoRows):
		// Fresh cache database: create everything below.
	default:
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range cacheSchemaStatements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("store: cache schema: %w", err)
		}
	}
	for key, value := range map[string]string{
		"layout_version":    "2",
		"schema_version":    cacheSchemaVersion,
		"last_retention_at": "",
		"cache_bytes":       "0",
	} {
		if _, err := tx.Exec(`INSERT INTO cache_meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO NOTHING`, key, value); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return migrateCacheFTS(db)
}

// migrateCacheFTS creates the trigram index on a build that supports it. A
// failure (no FTS5, no trigram tokenizer) is recorded in cache_meta and is not
// fatal: every search falls back to LIKE. The first creation marks the index
// unready and stores the backfill baseline; the scheduler fills it in the
// background so a 500k-row upgrade does not block startup.
func migrateCacheFTS(db *sql.DB) error {
	if !cacheFTSEnabled() {
		return nil
	}
	var existed int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'share_cache_fts'`).Scan(&existed); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range cacheFTSStatements {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			// Record the cause and keep the cache usable through LIKE.
			_ = setCacheMetaValue(db, "fts_available", "0")
			_ = setCacheMetaValue(db, "fts_error", err.Error())
			return nil
		}
	}
	if _, err := tx.Exec(`INSERT INTO cache_meta(key, value) VALUES('fts_available', '1')
ON CONFLICT(key) DO UPDATE SET value = excluded.value`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM cache_meta WHERE key = 'fts_error'`); err != nil {
		return err
	}

	// Initialize the backfill baseline when the index is new, or when an older
	// database has the table but no progress row at all.
	var hasProgress int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM cache_meta WHERE key = 'fts_ready'`).Scan(&hasProgress); err != nil {
		return err
	}
	if existed == 0 || hasProgress == 0 {
		var entries, maxRowID int64
		if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(MAX(rowid), 0) FROM share_cache_entries`).
			Scan(&entries, &maxRowID); err != nil {
			return err
		}
		for key, value := range map[string]string{
			"fts_ready":              "0",
			"fts_backfill_rowid":     "0",
			"fts_backfill_done":      "0",
			"fts_backfill_total":     strconv.FormatInt(entries, 10),
			"fts_backfill_max_rowid": strconv.FormatInt(maxRowID, 10),
		} {
			if _, err := tx.Exec(`INSERT INTO cache_meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
				return err
			}
		}
		// An empty cache needs no backfill at all.
		if entries == 0 {
			if _, err := tx.Exec(`UPDATE cache_meta SET value = '1' WHERE key = 'fts_ready'`); err != nil {
				return err
			}
		}
	}

	// A crash during the bulk legacy copy leaves fts_suspend set and whatever
	// rows it wrote unindexed. Restart the backfill from zero so none of them is
	// missed; a normal restart (no suspension) keeps its persisted progress.
	var suspended string
	if err := tx.QueryRow(`SELECT COALESCE((SELECT value FROM cache_meta WHERE key = 'fts_suspend'), '')`).
		Scan(&suspended); err != nil {
		return err
	}
	if suspended == "1" {
		var entries, maxRowID int64
		if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(MAX(rowid), 0) FROM share_cache_entries`).
			Scan(&entries, &maxRowID); err != nil {
			return err
		}
		for key, value := range map[string]string{
			"fts_ready":              "0",
			"fts_backfill_rowid":     "0",
			"fts_backfill_done":      "0",
			"fts_backfill_total":     strconv.FormatInt(entries, 10),
			"fts_backfill_max_rowid": strconv.FormatInt(maxRowID, 10),
		} {
			if _, err := tx.Exec(`INSERT INTO cache_meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM cache_meta WHERE key = 'fts_suspend'`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// cacheMetaValue reads one cache_meta row. A missing key returns "".
func cacheMetaValue(db *sql.DB, key string) (string, error) {
	var v string
	err := db.QueryRow(`SELECT value FROM cache_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// setCacheMetaValue writes one cache_meta row.
func setCacheMetaValue(db *sql.DB, key, value string) error {
	_, err := db.Exec(`INSERT INTO cache_meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
