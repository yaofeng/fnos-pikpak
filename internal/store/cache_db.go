package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// cacheDBEnv overrides the cache database path. "off" keeps the pre-v2
// behaviour: every cache read and write goes to the legacy tables inside
// pikpak.db, which is also the documented rollback switch.
const cacheDBEnv = "PIKPAK_CACHE_DB"

const (
	cachePathBackup  = "pikpak-cache.db"
	cacheReadConns   = 4
	cacheMaintenance = 24 * time.Hour
)

// cacheStore owns the separate cache database. write is the single writer
// connection; read is a small pool of query_only connections so a search or a
// status poll never queues behind a crawl's write. Legacy tables stay in the
// business database and are only read (plus user-requested deletes) after the
// split.
type cacheStore struct {
	write *sql.DB
	read  *sql.DB
	path  string

	// favoriteMu serialises favorite mirror writes against the idempotent
	// reconcile pass, so a reconcile that read its snapshot before a new
	// favorite cannot clear that favorite's mirror row afterwards.
	favoriteMu sync.Mutex

	mu             sync.Mutex
	started        bool
	cancel         context.CancelFunc
	wg             sync.WaitGroup
	migrating      bool
	currentUID     int
	currentShareID string

	// Legacy-cache cleanup runs in the background after the one-time copy.
	cleanupMu      sync.Mutex
	cleanupRunning bool
	cleanupCancel  context.CancelFunc
	cleanupWg      sync.WaitGroup

	migrationHook func(done int64) error

	// Retention and database upkeep share one exclusive slot: both write
	// heavily and VACUUM must not race a retention transaction.
	maintenanceMu      sync.Mutex
	maintenanceRunning bool
}

// openCacheStore opens pikpak-cache.db. An empty PIKPAK_CACHE_DB uses the
// sibling of the business database; "off" disables the split.
func openCacheStore(dbPath string) (*cacheStore, error) {
	raw := strings.TrimSpace(os.Getenv(cacheDBEnv))
	if strings.EqualFold(raw, "off") {
		return nil, nil
	}
	path := raw
	if path == "" {
		path = filepath.Join(filepath.Dir(dbPath), cachePathBackup)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}

	write, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(0)")
	if err != nil {
		return nil, err
	}
	write.SetMaxOpenConns(1)

	// query_only makes an accidental write on a read connection fail instead of
	// waiting for the writer; WAL lets the four readers run while a crawl writes.
	read, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		_ = write.Close()
		return nil, err
	}
	read.SetMaxOpenConns(cacheReadConns)

	if err := migrateCacheSchema(write); err != nil {
		_ = read.Close()
		_ = write.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = read.Close()
		_ = write.Close()
		return nil, err
	}

	return &cacheStore{write: write, read: read, path: path}, nil
}

func (c *cacheStore) close() error {
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	c.wg.Wait()

	// A cleanup started from the settings page outlives its HTTP request;
	// shutdown cancels it and waits before the database handles close.
	c.cleanupMu.Lock()
	if c.cleanupCancel != nil {
		c.cleanupCancel()
	}
	c.cleanupMu.Unlock()
	c.cleanupWg.Wait()

	return errors.Join(c.read.Close(), c.write.Close())
}

// CacheDBPath returns the private cache database path, or "" when the split is
// disabled with PIKPAK_CACHE_DB=off.
func (s *Store) CacheDBPath() string {
	if s.cache == nil {
		return ""
	}
	return s.cache.path
}

// CacheEnabled reports whether cache reads and writes use pikpak-cache.db.
func (s *Store) CacheEnabled() bool { return s.cache != nil }

// cacheWriter is the connection cache writes go to: the private database when
// enabled, otherwise the legacy tables in the business database.
func (s *Store) cacheWriter() *sql.DB {
	if s.cache != nil {
		return s.cache.write
	}
	return s.db
}

// cacheReader is the connection cache reads go to. The read pool never blocks
// on the single writer.
func (s *Store) cacheReader() *sql.DB {
	if s.cache != nil {
		return s.cache.read
	}
	return s.db
}

// StartCacheMaintenance starts the background cache work for this store: one
// favorite-mirror reconcile and the resumable legacy copy now, then a daily
// reconcile. It is safe to call more than once; only the first call starts a
// goroutine. Close stops it.
func (s *Store) StartCacheMaintenance(ctx context.Context) {
	if s.cache == nil {
		return
	}
	s.cache.mu.Lock()
	if s.cache.started {
		s.cache.mu.Unlock()
		return
	}
	s.cache.started = true
	runCtx, cancel := context.WithCancel(ctx)
	s.cache.cancel = cancel
	s.cache.wg.Add(1)
	s.cache.mu.Unlock()

	go func() {
		defer s.cache.wg.Done()
		// The mirror must exist before the copy: the copy reads it to fill
		// share_cache_state.favorited/active, and search relies on it.
		_ = s.ReconcileCacheFavorites(runCtx)
		_ = s.migrateLegacyCache(runCtx)

		ticker := time.NewTicker(cacheMaintenance)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				_ = s.ReconcileCacheFavorites(runCtx)
			}
		}
	}()
}

// CacheMigrationStatus reports the legacy-cache copy's progress. The bool is
// false when the cache split is disabled.
func (s *Store) CacheMigrationStatus() (CacheMigrationStatus, bool) {
	if s.cache == nil {
		return CacheMigrationStatus{}, false
	}
	st := CacheMigrationStatus{Enabled: true}
	st.Done = cacheMetaInt(s.cache.read, "legacy_migration_done")
	st.Total = cacheMetaInt(s.cache.read, "legacy_migration_total")
	st.StartedAt, _ = cacheMetaValue(s.cache.read, "legacy_migration_started_at")
	st.UpdatedAt, _ = cacheMetaValue(s.cache.read, "legacy_migration_updated_at")
	st.Error, _ = cacheMetaValue(s.cache.read, "legacy_migration_error")
	st.Finished = cacheMetaInt(s.cache.read, "legacy_migration_finished") != 0

	s.cache.mu.Lock()
	st.Running = s.cache.migrating
	st.CurrentUID = s.cache.currentUID
	st.CurrentShareID = s.cache.currentShareID
	s.cache.mu.Unlock()
	return st, true
}

// CacheMigrationStatus is the observable progress of the one-time copy of the
// legacy cache tables into pikpak-cache.db.
type CacheMigrationStatus struct {
	Enabled        bool   `json:"enabled"`
	Running        bool   `json:"running"`
	Finished       bool   `json:"finished"`
	Done           int64  `json:"done"`
	Total          int64  `json:"total"`
	CurrentUID     int    `json:"current_uid,omitempty"`
	CurrentShareID string `json:"current_share_id,omitempty"`
	StartedAt      string `json:"started_at,omitempty"`
	UpdatedAt      string `json:"updated_at,omitempty"`
	Error          string `json:"error,omitempty"`
}

// cacheMetaInt reads an integer cache_meta row, treating a missing or
// unparsable value as zero.
func cacheMetaInt(db *sql.DB, key string) int64 {
	var n int64
	if err := db.QueryRow(`SELECT CAST(value AS INTEGER) FROM cache_meta WHERE key = ?`, key).Scan(&n); err != nil {
		return 0
	}
	return n
}
