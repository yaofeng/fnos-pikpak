package store

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The maintenance switch is the documented rollback: PIKPAK_CACHE_MAINTENANCE=off
// stops the automatic retention/vacuum loop. Manual retention (the management
// page's button) still runs because it is an explicit user action.
const (
	cacheMaintenanceEnv      = "PIKPAK_CACHE_MAINTENANCE"
	cacheMaxBytesEnv         = "PIKPAK_CACHE_MAX_BYTES"
	shareCacheArchiveDirName = "cache-archives"

	defaultShareCacheMaxBytes int64 = 2 << 30 // 2 GiB
	defaultShareCacheColdAge        = 90 * 24 * time.Hour

	// Per-row storage overhead beyond the text columns themselves. It turns the
	// payload estimate into a usable capacity signal without reading dbstat.
	cacheEntryOverheadBytes = 96
	cacheDirOverheadBytes   = 192
)

var (
	// ErrCacheRetentionRunning means another retention or maintenance pass owns
	// the cache database.
	ErrCacheRetentionRunning = errors.New("store: cache retention is already running")
	// ErrCacheMaintenanceRunning is the maintenance-only variant.
	ErrCacheMaintenanceRunning = errors.New("store: cache maintenance is already running")
)

// ShareCacheMaintenanceEnabled reports whether the automatic maintenance loop
// may run. PIKPAK_CACHE_MAINTENANCE=off disables it; the manual endpoint keeps
// working because it requires a person's explicit click.
func ShareCacheMaintenanceEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv(cacheMaintenanceEnv)), "off")
}

// RetentionOptions configures RunRetention. The zero value performs the
// standard pass: archive-before-delete, a 2 GiB cap and 90 days of cold age.
type RetentionOptions struct {
	// Now pins the clock in tests. Zero uses the real clock.
	Now time.Time
	// Archive saves a gzipped v1 JSON document before deleting a share. The
	// maintenance loop always sets it; a manual caller may turn it off.
	Archive bool
	// ArchiveDir overrides the default <cache db dir>/cache-archives.
	ArchiveDir string
	// MaxBytes overrides the configured cap. Zero uses PIKPAK_CACHE_MAX_BYTES
	// or 2 GiB.
	MaxBytes int64
	// ColdAge overrides the age after which an unfavourited share is archived
	// and removed.
	ColdAge time.Duration
	// DryRun reports what would be removed without touching the cache.
	DryRun bool
}

// RetentionResult is both the store API result and the management page's
// "last cleanup" summary.
type RetentionResult struct {
	DeletedShares    int       `json:"deleted_shares"`
	DeletedDirs      int64     `json:"deleted_dirs"`
	DeletedEntries   int64     `json:"deleted_entries"`
	FreedBytes       int64     `json:"freed_bytes"`
	Archived         []string  `json:"archived"`
	EvictedShares    []string  `json:"evicted_shares"`
	ColdShares       int       `json:"cold_shares"`
	ColdBytes        int64     `json:"cold_bytes"`
	CacheBytesBefore int64     `json:"cache_bytes_before"`
	CacheBytesAfter  int64     `json:"cache_bytes_after"`
	MaxBytes         int64     `json:"max_bytes"`
	Errors           []string  `json:"errors,omitempty"`
	RanAt            time.Time `json:"ran_at"`
}

// RetentionShareStats is one share's footprint. It is exported only through
// the status helpers; the fields are estimates meant for LRU ordering.
type RetentionShareStats struct {
	ShareID      string `json:"share_id"`
	Dirs         int64  `json:"dirs"`
	Entries      int64  `json:"entries"`
	Bytes        int64  `json:"bytes"`
	LastActivity string `json:"last_activity"`
	Protected    bool   `json:"protected"`
}

// CacheMaintenanceStatus is the status endpoint's usage block.
type CacheMaintenanceStatus struct {
	Enabled         bool             `json:"enabled"`
	Bytes           int64            `json:"bytes"`
	LimitBytes      int64            `json:"limit_bytes"`
	ColdBytes       int64            `json:"cold_bytes"`
	ColdShares      int              `json:"cold_shares"`
	LastRetentionAt string           `json:"last_retention_at"`
	LastResult      *RetentionResult `json:"last_result,omitempty"`
}

// CacheMaintenanceOptions configures one maintenance pass.
type CacheMaintenanceOptions struct {
	Now    time.Time
	Vacuum bool
}

// CacheMaintenanceResult reports what changed. Sizes are file bytes; WAL is
// counted separately so a truncation is visible even before VACUUM.
type CacheMaintenanceResult struct {
	CacheBytesBefore int64     `json:"cache_bytes_before"`
	CacheBytesAfter  int64     `json:"cache_bytes_after"`
	WALBytesBefore   int64     `json:"wal_bytes_before"`
	WALBytesAfter    int64     `json:"wal_bytes_after"`
	Vacuumed         bool      `json:"vacuumed"`
	FTSRebuilt       bool      `json:"fts_rebuilt"`
	RanAt            time.Time `json:"ran_at"`
}

// ListCacheUIDs returns the users that have any cache row, for the maintenance
// loop's per-user retention pass.
func (s *Store) ListCacheUIDs(ctx context.Context) ([]int, error) {
	if s.cache == nil {
		return nil, ErrCacheDisabled
	}
	rows, err := s.cache.read.QueryContext(ctx, `
SELECT uid FROM share_cache_dirs
UNION SELECT uid FROM share_cache_state
UNION SELECT uid FROM cache_favorites
ORDER BY uid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int{}
	for rows.Next() {
		var uid int
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

// CacheDiskBytes is the cache database's on-disk footprint, WAL included.
func (s *Store) CacheDiskBytes() int64 {
	if s.cache == nil {
		return 0
	}
	return fileBytes(s.cache.path) + fileBytes(s.cache.path+"-wal")
}

// CacheMaintenanceStatus reports usage and the last retention result from
// cache_meta. The bool is false when the split cache is disabled.
func (s *Store) CacheMaintenanceStatus(ctx context.Context) (CacheMaintenanceStatus, bool) {
	if s.cache == nil {
		return CacheMaintenanceStatus{}, false
	}
	st := CacheMaintenanceStatus{
		Enabled:    true,
		Bytes:      s.CacheDiskBytes(),
		LimitBytes: shareCacheMaxBytes(),
		ColdShares: int(cacheMetaInt(s.cache.read, "cold_shares")),
		ColdBytes:  cacheMetaInt(s.cache.read, "cold_bytes"),
	}
	st.LastRetentionAt, _ = cacheMetaValue(s.cache.read, "last_retention_at")
	if raw, err := cacheMetaValue(s.cache.read, "retention_result"); err == nil && raw != "" {
		var res RetentionResult
		if json.Unmarshal([]byte(raw), &res) == nil {
			st.LastResult = &res
		}
	}
	return st, true
}

// RunRetention archives and removes cold unfavourited cache, then evicts the
// least-recently-used unfavourited shares while the cache is over its cap.
// Favourited shares and shares with an active directory task are never
// touched. Each deletion is one transaction, so a cancelled request leaves a
// consistent cache and the next run continues from the survivors.
func (s *Store) RunRetention(ctx context.Context, uid int, opts RetentionOptions) (RetentionResult, error) {
	res := RetentionResult{
		Archived:      []string{},
		EvictedShares: []string{},
		RanAt:         opts.now(),
	}
	if s.cache == nil {
		return res, ErrCacheDisabled
	}
	if !s.cache.beginMaintenance() {
		return res, ErrCacheRetentionRunning
	}
	defer s.cache.endMaintenance()

	now := opts.now()
	cutoff := now.Add(-opts.coldAge())
	limit := opts.maxBytes()
	res.MaxBytes = limit
	res.CacheBytesBefore = s.CacheDiskBytes()

	protected, err := s.retentionProtectedShares(ctx, uid)
	if err != nil {
		return res, err
	}
	ids, err := s.cacheShareIDsForRetention(ctx, uid)
	if err != nil {
		return res, err
	}
	stats := make([]retentionShareStats, 0, len(ids))
	for _, shareID := range ids {
		st, err := s.retentionShareStats(ctx, uid, shareID, protected[shareID])
		if err != nil {
			return res, err
		}
		stats = append(stats, st)
	}

	// Age-based cleanup first: only shares nobody favourited and nobody has
	// touched for ColdAge are eligible.
	removed := make(map[string]bool, len(stats))
	if !opts.DryRun {
		for _, st := range stats {
			if st.protected || st.activeJobs > 0 || !st.lastActivity.Before(cutoff) {
				continue
			}
			if opts.Archive {
				path, err := s.archiveShareCache(ctx, uid, st.shareID, opts.ArchiveDir)
				if err != nil {
					res.Errors = append(res.Errors, fmt.Sprintf("archive %s: %v", st.shareID, err))
					continue
				}
				res.Archived = append(res.Archived, path)
			}
			deleted, dirs, entries, err := s.deleteCacheShare(ctx, uid, st.shareID)
			if err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("delete %s: %v", st.shareID, err))
				continue
			}
			if !deleted {
				continue
			}
			removed[st.shareID] = true
			res.DeletedShares++
			res.DeletedDirs += dirs
			res.DeletedEntries += entries
			res.FreedBytes += st.bytes
		}
	}

	// Capacity pass: LRU across every unfavourited share, oldest first. The
	// estimate is payload bytes; VACUUM during the idle maintenance pass turns
	// the deletions into real disk space.
	if !opts.DryRun && limit > 0 {
		// The age pass already freed payload; SQLite keeps those pages in the
		// file until VACUUM, so subtract the estimate instead of evicting a
		// second share just to offset free pages.
		remaining := s.CacheDiskBytes() - res.FreedBytes
		if remaining < 0 {
			remaining = 0
		}
		if remaining > limit {
			candidates := make([]retentionShareStats, 0, len(stats))
			for _, st := range stats {
				if st.protected || st.activeJobs > 0 || removed[st.shareID] {
					continue
				}
				candidates = append(candidates, st)
			}
			sort.SliceStable(candidates, func(i, j int) bool {
				return candidates[i].lastActivity.Before(candidates[j].lastActivity)
			})
			for _, st := range candidates {
				if remaining <= limit {
					break
				}
				if opts.Archive {
					path, err := s.archiveShareCache(ctx, uid, st.shareID, opts.ArchiveDir)
					if err != nil {
						res.Errors = append(res.Errors, fmt.Sprintf("archive %s: %v", st.shareID, err))
						continue
					}
					res.Archived = append(res.Archived, path)
				}
				deleted, dirs, entries, err := s.deleteCacheShare(ctx, uid, st.shareID)
				if err != nil {
					res.Errors = append(res.Errors, fmt.Sprintf("evict %s: %v", st.shareID, err))
					continue
				}
				if !deleted {
					continue
				}
				removed[st.shareID] = true
				res.DeletedShares++
				res.DeletedDirs += dirs
				res.DeletedEntries += entries
				res.FreedBytes += st.bytes
				res.EvictedShares = append(res.EvictedShares, st.shareID)
				remaining -= st.bytes
			}
		}
	}

	// Cold figures describe what is left, so the management page can show the
	// next cleanup's size rather than the rows this pass just removed.
	for _, st := range stats {
		if st.protected || removed[st.shareID] || !st.lastActivity.Before(cutoff) {
			continue
		}
		res.ColdShares++
		res.ColdBytes += st.bytes
	}

	// A checkpoint keeps the reported size honest and prevents the WAL from
	// growing for every deleted row. VACUUM is left to the idle pass.
	_, _ = s.cache.write.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	res.CacheBytesAfter = s.CacheDiskBytes()

	if !opts.DryRun {
		s.writeRetentionMeta(ctx, res)
	}
	return res, nil
}

// ArchiveShareCache writes one share as a gzipped v1 export document and
// returns its path. The file imports through ImportShareCacheJSON unchanged.
func (s *Store) ArchiveShareCache(ctx context.Context, uid int, shareID string) (string, error) {
	if s.cache == nil {
		return "", ErrCacheDisabled
	}
	return s.archiveShareCache(ctx, uid, shareID, "")
}

func (s *Store) archiveShareCache(ctx context.Context, uid int, shareID, archiveDir string) (string, error) {
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return "", errors.New("store: archive needs a share id")
	}
	if s.cache == nil {
		return "", ErrCacheDisabled
	}
	if archiveDir == "" {
		archiveDir = filepath.Join(filepath.Dir(s.cache.path), shareCacheArchiveDirName)
	}
	if err := os.MkdirAll(archiveDir, 0o700); err != nil {
		return "", err
	}

	at := cacheNow().UTC()
	name := fmt.Sprintf("share-cache-%d-%s-%s.json.gz",
		uid, shareCacheSafeFileName(shareID), at.Format("20060102T150405.000000000Z"))
	path := filepath.Join(archiveDir, name)

	tmp, err := os.CreateTemp(archiveDir, ".share-cache-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	closed := false
	cleanup := func() {
		if !closed {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpPath)
	}

	zw := gzip.NewWriter(tmp)
	if err := s.writeShareCacheExportShares(ctx, uid, zw, at, []string{shareID}); err != nil {
		_ = zw.Close()
		cleanup()
		return "", err
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		closed = true
		_ = os.Remove(tmpPath)
		return "", err
	}
	closed = true
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return path, nil
}

// RunCacheMaintenance runs the idle-window database upkeep: PRAGMA optimize,
// a WAL truncation, and (when allowed) VACUUM. VACUUM rewrites rowids, so the
// external-content trigram index is rebuilt immediately afterwards; otherwise
// search would silently point at the wrong rows.
func (s *Store) RunCacheMaintenance(ctx context.Context, opts CacheMaintenanceOptions) (CacheMaintenanceResult, error) {
	res := CacheMaintenanceResult{}
	if s.cache == nil {
		return res, ErrCacheDisabled
	}
	if !s.cache.beginMaintenance() {
		return res, ErrCacheMaintenanceRunning
	}
	defer s.cache.endMaintenance()

	if opts.Now.IsZero() {
		res.RanAt = cacheNow().UTC()
	} else {
		res.RanAt = opts.Now.UTC()
	}
	res.CacheBytesBefore = s.CacheDiskBytes()
	res.WALBytesBefore = fileBytes(s.cache.path + "-wal")

	if _, err := s.cache.write.ExecContext(ctx, `PRAGMA optimize`); err != nil {
		return res, err
	}
	if _, err := s.cache.write.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return res, err
	}

	if opts.Vacuum {
		if _, err := s.cache.write.ExecContext(ctx, `VACUUM`); err != nil {
			return res, err
		}
		res.Vacuumed = true
		rebuilt, err := s.rebuildShareCacheFTS(ctx)
		if err != nil {
			return res, err
		}
		res.FTSRebuilt = rebuilt
		if _, err := s.cache.write.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return res, err
		}
	}

	res.CacheBytesAfter = s.CacheDiskBytes()
	res.WALBytesAfter = fileBytes(s.cache.path + "-wal")
	_ = setCacheMetaValue(s.cache.write, "cache_bytes", strconv.FormatInt(res.CacheBytesAfter, 10))
	return res, nil
}

// rebuildShareCacheFTS re-indexes every entry after a VACUUM moved rowids. A
// successful rebuild also completes any pending backfill, so the scheduler
// stops doing redundant work.
func (s *Store) rebuildShareCacheFTS(ctx context.Context) (bool, error) {
	st, err := s.ShareCacheFTSStatus()
	if err != nil || !st.Enabled || !st.Available {
		return false, err
	}
	// A suspended index means the legacy copy is still writing rows that the
	// rebuild would have to index again; leave it to the backfill.
	if suspended, _ := cacheMetaValue(s.cache.read, "fts_suspend"); suspended == "1" {
		return false, nil
	}
	if _, err := s.cache.write.ExecContext(ctx,
		`INSERT INTO share_cache_fts(share_cache_fts) VALUES('rebuild')`); err != nil {
		return false, err
	}
	var entries, maxRowID int64
	if err := s.cache.read.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(rowid), 0) FROM share_cache_entries`).
		Scan(&entries, &maxRowID); err != nil {
		return false, err
	}
	for key, value := range map[string]string{
		"fts_ready":              "1",
		"fts_backfill_rowid":     strconv.FormatInt(maxRowID, 10),
		"fts_backfill_done":      strconv.FormatInt(entries, 10),
		"fts_backfill_total":     strconv.FormatInt(entries, 10),
		"fts_backfill_max_rowid": strconv.FormatInt(maxRowID, 10),
	} {
		if err := setCacheMetaValue(s.cache.write, key, value); err != nil {
			return false, err
		}
	}
	return true, nil
}

type retentionShareStats struct {
	shareID      string
	dirs         int64
	entries      int64
	bytes        int64
	lastActivity time.Time
	protected    bool
	activeJobs   int
}

func (o RetentionOptions) now() time.Time {
	if o.Now.IsZero() {
		return cacheNow().UTC()
	}
	return o.Now.UTC()
}

func (o RetentionOptions) coldAge() time.Duration {
	if o.ColdAge <= 0 {
		return defaultShareCacheColdAge
	}
	return o.ColdAge
}

func (o RetentionOptions) maxBytes() int64 {
	if o.MaxBytes > 0 {
		return o.MaxBytes
	}
	return shareCacheMaxBytes()
}

func shareCacheMaxBytes() int64 {
	raw := strings.TrimSpace(os.Getenv(cacheMaxBytesEnv))
	if n, ok := parseCacheByteSize(raw); ok {
		return n
	}
	return defaultShareCacheMaxBytes
}

// parseCacheByteSize accepts plain bytes and the common K/M/G suffixes so a NAS
// operator can write PIKPAK_CACHE_MAX_BYTES=2GB.
func parseCacheByteSize(raw string) (int64, bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return 0, false
	}
	mult := int64(1)
	switch {
	case strings.HasSuffix(raw, "gb"):
		mult = 1 << 30
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "gb"))
	case strings.HasSuffix(raw, "mb"):
		mult = 1 << 20
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "mb"))
	case strings.HasSuffix(raw, "kb"):
		mult = 1 << 10
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "kb"))
	case strings.HasSuffix(raw, "g"):
		mult = 1 << 30
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "g"))
	case strings.HasSuffix(raw, "m"):
		mult = 1 << 20
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "m"))
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n * mult, true
}

func (s *Store) retentionProtectedShares(ctx context.Context, uid int) (map[string]bool, error) {
	protected := map[string]bool{}
	favs, err := s.ListShareFavorites(ctx, uid)
	if err != nil {
		return nil, err
	}
	for _, fav := range favs {
		protected[fav.ShareID] = true
	}
	// The mirror and the denormalised state flags catch drift between the two
	// databases in the other direction: a favourite deleted behind the mirror's
	// back must not keep its cache forever, but a mirror row still marked
	// favourited must protect the cache.
	rows, err := s.cache.read.QueryContext(ctx, `
SELECT share_id FROM cache_favorites WHERE uid = ? AND (favorited <> 0 OR active <> 0)
UNION
SELECT share_id FROM share_cache_state WHERE uid = ? AND (favorited <> 0 OR active <> 0)`,
		uid, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var shareID string
		if err := rows.Scan(&shareID); err != nil {
			return nil, err
		}
		protected[shareID] = true
	}
	return protected, rows.Err()
}

func (s *Store) cacheShareIDsForRetention(ctx context.Context, uid int) ([]string, error) {
	rows, err := s.cache.read.QueryContext(ctx, `
SELECT share_id FROM share_cache_dirs WHERE uid = ?
UNION
SELECT share_id FROM share_cache_state WHERE uid = ?
UNION
SELECT share_id FROM cache_favorites WHERE uid = ?`,
		uid, uid, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var shareID string
		if err := rows.Scan(&shareID); err != nil {
			return nil, err
		}
		out = append(out, shareID)
	}
	sort.Strings(out)
	return out, rows.Err()
}

func (s *Store) retentionShareStats(ctx context.Context, uid int, shareID string, protected bool) (retentionShareStats, error) {
	st := retentionShareStats{shareID: shareID, protected: protected}
	var lastAccess, checked, fetched, indexedAt, attemptedAt, favUpdated string
	if err := s.cache.read.QueryRowContext(ctx, `
SELECT COUNT(*),
  COALESCE(MAX(last_accessed_at), ''), COALESCE(MAX(checked_at), ''),
  COALESCE(MAX(fetched_at), '')
FROM share_cache_dirs WHERE uid = ? AND share_id = ?`, uid, shareID).
		Scan(&st.dirs, &lastAccess, &checked, &fetched); err != nil {
		return st, err
	}
	var entryBytes int64
	if err := s.cache.read.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(SUM(
  LENGTH(name) + LENGTH(file_id) + LENGTH(parent_id) + LENGTH(category) +
  LENGTH(mime_type) + LENGTH(modified_time) + LENGTH(phase) + ?
), 0)
FROM share_cache_entries WHERE uid = ? AND share_id = ?`,
		cacheEntryOverheadBytes, uid, shareID).Scan(&st.entries, &entryBytes); err != nil {
		return st, err
	}
	st.bytes = entryBytes + st.dirs*cacheDirOverheadBytes

	switch err := s.cache.read.QueryRowContext(ctx, `
SELECT indexed_at, attempted_at FROM share_cache_state WHERE uid = ? AND share_id = ?`,
		uid, shareID).Scan(&indexedAt, &attemptedAt); {
	case err == nil, errors.Is(err, sql.ErrNoRows):
	default:
		return st, err
	}
	switch err := s.cache.read.QueryRowContext(ctx, `
SELECT updated_at FROM cache_favorites WHERE uid = ? AND share_id = ?`,
		uid, shareID).Scan(&favUpdated); {
	case err == nil, errors.Is(err, sql.ErrNoRows):
	default:
		return st, err
	}
	for _, raw := range []string{lastAccess, checked, fetched, indexedAt, attemptedAt, favUpdated} {
		if at := parseCacheTime(raw); at.After(st.lastActivity) {
			st.lastActivity = at
		}
	}
	if err := s.cache.read.QueryRowContext(ctx, `
SELECT COUNT(*) FROM cache_jobs
WHERE uid = ? AND share_id = ? AND state IN ('pending', 'running')`,
		uid, shareID).Scan(&st.activeJobs); err != nil {
		return st, err
	}
	return st, nil
}

// deleteCacheShare removes one share's cached rows in a single transaction. It
// refuses while a directory task is active, so a running crawl's snapshot
// cannot be torn apart halfway through. The bool reports whether rows were
// actually removed.
func (s *Store) deleteCacheShare(ctx context.Context, uid int, shareID string) (bool, int64, int64, error) {
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var active int
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*) FROM cache_jobs
WHERE uid = ? AND share_id = ? AND state IN ('pending', 'running')`,
		uid, shareID).Scan(&active); err != nil {
		return false, 0, 0, err
	}
	if active > 0 {
		return false, 0, 0, nil
	}

	var dirs, entries int64
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*) FROM share_cache_dirs WHERE uid = ? AND share_id = ?`,
		uid, shareID).Scan(&dirs); err != nil {
		return false, 0, 0, err
	}
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*) FROM share_cache_entries WHERE uid = ? AND share_id = ?`,
		uid, shareID).Scan(&entries); err != nil {
		return false, 0, 0, err
	}
	for _, stmt := range []string{
		`DELETE FROM share_cache_stage WHERE uid = ? AND share_id = ?`,
		`DELETE FROM share_cache_entries WHERE uid = ? AND share_id = ?`,
		`DELETE FROM share_cache_dirs WHERE uid = ? AND share_id = ?`,
		`DELETE FROM share_cache_state WHERE uid = ? AND share_id = ?`,
		`DELETE FROM cache_favorites WHERE uid = ? AND share_id = ? AND favorited = 0 AND active = 0`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, uid, shareID); err != nil {
			return false, 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, 0, 0, err
	}
	return true, dirs, entries, nil
}

func (s *Store) writeRetentionMeta(ctx context.Context, res RetentionResult) {
	_ = setCacheMetaValue(s.cache.write, "last_retention_at", res.RanAt.UTC().Format(time.RFC3339Nano))
	_ = setCacheMetaValue(s.cache.write, "cache_bytes", strconv.FormatInt(res.CacheBytesAfter, 10))
	_ = setCacheMetaValue(s.cache.write, "cold_shares", strconv.Itoa(res.ColdShares))
	_ = setCacheMetaValue(s.cache.write, "cold_bytes", strconv.FormatInt(res.ColdBytes, 10))
	if raw, err := json.Marshal(res); err == nil {
		_ = setCacheMetaValue(s.cache.write, "retention_result", string(raw))
	}
}

func shareCacheSafeFileName(shareID string) string {
	var b strings.Builder
	for _, r := range shareID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	if out == "" {
		out = "share"
	}
	return out
}

// beginMaintenance serialises retention and database upkeep. They both may
// write heavily, and VACUUM needs an otherwise idle writer.
func (c *cacheStore) beginMaintenance() bool {
	c.maintenanceMu.Lock()
	defer c.maintenanceMu.Unlock()
	if c.maintenanceRunning {
		return false
	}
	c.maintenanceRunning = true
	return true
}

func (c *cacheStore) endMaintenance() {
	c.maintenanceMu.Lock()
	c.maintenanceRunning = false
	c.maintenanceMu.Unlock()
}
