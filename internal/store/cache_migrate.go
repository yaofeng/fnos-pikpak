package store

import (
	"database/sql"
	"errors"
	"fmt"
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
		"layout_version": "2",
		"schema_version": cacheSchemaVersion,
	} {
		if _, err := tx.Exec(`INSERT INTO cache_meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO NOTHING`, key, value); err != nil {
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
