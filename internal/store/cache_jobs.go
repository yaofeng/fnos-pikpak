package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Cache job states. A job is pending while it waits for a worker, running
// while one holds its lease, and done/canceled once it leaves the queue. Only
// pending and running rows block a duplicate task (see the partial unique
// index in cache_migrate.go).
const (
	CacheJobPending  = "pending"
	CacheJobRunning  = "running"
	CacheJobDone     = "done"
	CacheJobCanceled = "canceled"
)

// Cache job kinds. Kind records why a directory is queued; a stronger request
// can upgrade a weaker one without creating a second active task for the same
// directory.
const (
	CacheJobKindRefresh = "refresh"
	CacheJobKindResume  = "resume"
	CacheJobKindRebuild = "rebuild"
	CacheJobKindAudit   = "audit"
	// CacheJobKindLink finishes a directory the user opened through a share
	// link rather than a favourite. It indexes only that directory (no child
	// expansion), so browsing a public link does not crawl its whole tree.
	CacheJobKindLink = "link"
)

// ErrCacheJobCanceled means the task stopped being running while a write was
// being prepared, so the write must not commit.
var ErrCacheJobCanceled = errors.New("store: cache job is no longer running")

// CacheJobCheckpoint is the durable progress of one directory fetch. It is
// written in the same transaction as the staged page, so a process that dies
// after a page commit resumes from that page and never from a row the
// checkpoint does not describe.
type CacheJobCheckpoint struct {
	PageToken   string `json:"page_token,omitempty"`
	PagesDone   int    `json:"pages_done"`
	EntriesDone int    `json:"entries_done"`
	// Restarted records that an expired page token already cost this job one
	// restart from page zero, so a broken upstream cannot loop forever.
	Restarted bool `json:"restarted,omitempty"`
}

// CacheJob is one row of the durable directory refresh queue.
type CacheJob struct {
	ID            int64
	UID           int
	ShareID       string
	FolderID      string
	Kind          string
	Priority      int
	State         string
	Attempts      int
	NotBefore     time.Time
	LeaseUntil    time.Time
	Checkpoint    CacheJobCheckpoint
	LastError     string
	LastErrorKind string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Started reports whether the job carries staged pages a worker can resume.
func (j CacheJob) Started() bool {
	return j.Checkpoint.PagesDone > 0 || j.Checkpoint.PageToken != ""
}

// CacheDirSwap describes what one completed directory fetch changed, so the
// caller can report progress without re-counting the cache.
type CacheDirSwap struct {
	FolderExisted bool
	OldEntries    int64
	NewEntries    int64
	// Unchanged reports a calibration-only pass: the canonical hash matched,
	// so no entry row, snapshot timestamp or generation changed. Entries stay
	// zero and the caller skips favourite-total maintenance.
	Unchanged bool
	// File totals before and after the swap, so the executor can maintain the
	// favourite's remembered file count and size without rescanning the share.
	OldFiles int64
	NewFiles int64
	OldSize  int64
	NewSize  int64
}

// cacheJobKindRank orders kinds so a stronger request upgrades a weaker
// queued one: a rebuild beats a normal refresh, which beats a resume.
func cacheJobKindRank(kind string) int {
	switch kind {
	case CacheJobKindRebuild:
		return 3
	case CacheJobKindRefresh:
		return 2
	case CacheJobKindResume:
		return 1
	case CacheJobKindLink:
		// Lowest of the crawl kinds: once the share is favourited, a resume or
		// refresh must upgrade a pending link task so its subtree is expanded
		// and its rows count toward the favourite totals.
		return 0
	case CacheJobKindAudit:
		return 0
	}
	return 2
}

func strongerCacheJobKind(a, b string) string {
	if cacheJobKindRank(b) > cacheJobKindRank(a) {
		return b
	}
	return a
}

// earlierCacheJobTime returns the earlier of two optional times. An empty
// value means "due immediately", which is earlier than any concrete time.
func earlierCacheJobTime(a, b string) string {
	switch {
	case a == "":
		return a
	case b == "":
		return b
	}
	at, aErr := time.Parse(time.RFC3339Nano, a)
	bt, bErr := time.Parse(time.RFC3339Nano, b)
	switch {
	case aErr != nil:
		return b
	case bErr != nil:
		return a
	case bt.Before(at):
		return b
	}
	return a
}

func cacheTimeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func cacheCheckpointJSON(cp CacheJobCheckpoint) string {
	raw, err := json.Marshal(cp)
	if err != nil {
		return ""
	}
	return string(raw)
}

func parseCacheCheckpoint(raw string) CacheJobCheckpoint {
	var cp CacheJobCheckpoint
	if strings.TrimSpace(raw) == "" {
		return cp
	}
	_ = json.Unmarshal([]byte(raw), &cp)
	return cp
}

// EnqueueCacheJob inserts a directory task or upgrades the one active task
// already covering the same directory. Repeating a trigger never creates a
// second active row: priority only improves and not_before only moves earlier.
func (s *Store) EnqueueCacheJob(ctx context.Context, in CacheJob) (CacheJob, error) {
	return s.enqueueCacheJob(ctx, in, nil, CacheJobCheckpoint{})
}

// EnqueueCacheJobWithPages inserts or upgrades a job and, in the same
// transaction, seeds the staged pages and checkpoint a synchronous first
// screen already fetched. A worker can never observe the job without its
// checkpoint: the first claim either resumes after the seeded pages or, if the
// job was already running, leaves its staging alone.
func (s *Store) EnqueueCacheJobWithPages(ctx context.Context, in CacheJob, entries []ShareCacheEntry, cp CacheJobCheckpoint) (CacheJob, error) {
	if len(entries) == 0 {
		return s.EnqueueCacheJob(ctx, in)
	}
	return s.enqueueCacheJob(ctx, in, entries, cp)
}

func checkpointStarted(cp CacheJobCheckpoint) bool {
	return cp.PagesDone > 0 || cp.PageToken != ""
}

func (s *Store) enqueueCacheJob(ctx context.Context, in CacheJob, seedEntries []ShareCacheEntry, seedCheckpoint CacheJobCheckpoint) (CacheJob, error) {
	if s.cache == nil {
		return CacheJob{}, ErrCacheDisabled
	}
	uid := in.UID
	shareID := strings.TrimSpace(in.ShareID)
	folderID := strings.TrimSpace(in.FolderID)
	if uid <= 0 || shareID == "" {
		return CacheJob{}, errors.New("store: cache job needs uid and share id")
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = CacheJobKindRefresh
	}
	priority := in.Priority
	if priority < 0 {
		priority = 0
	}
	if priority > 4 {
		priority = 4
	}
	notBefore := cacheTimeText(in.NotBefore)
	if in.NotBefore.IsZero() {
		notBefore = ""
	}
	now := time.Now().UTC()
	created := cacheTimeText(in.CreatedAt)
	if created == "" {
		created = cacheTimeText(now)
	}

	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return CacheJob{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		id            int64
		curKind       string
		curPriority   int
		curNotFrom    string
		curState      string
		curLastErr    string
		curCheckpoint string
	)
	err = tx.QueryRowContext(ctx, `
SELECT id, kind, priority, not_before, state, last_error, checkpoint FROM cache_jobs
WHERE uid = ? AND share_id = ? AND folder_id = ? AND state IN ('pending', 'running')
ORDER BY id LIMIT 1`, uid, shareID, folderID).
		Scan(&id, &curKind, &curPriority, &curNotFrom, &curState, &curLastErr, &curCheckpoint)
	switch {
	case err == nil:
		mergedKind := strongerCacheJobKind(curKind, kind)
		if priority < curPriority {
			curPriority = priority
		}
		if curState == CacheJobPending {
			// A pending failure carries a deliberate backoff. A repeated visit
			// must not reset it, or a broken share would be retried on every
			// page load; only an explicit rebuild may pull it forward.
			backingOff := curLastErr != "" && kind != CacheJobKindRebuild &&
				curNotFrom != ""
			if !backingOff {
				curNotFrom = earlierCacheJobTime(curNotFrom, notBefore)
			}
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET kind = ?, priority = ?, not_before = ?, updated_at = ?
WHERE id = ?`, mergedKind, curPriority, curNotFrom, cacheTimeText(now), id); err != nil {
			return CacheJob{}, err
		}
		// Seed only a task that is still waiting and has no progress of its
		// own. A running task fetched by an earlier request may already be
		// staging pages; its own checkpoint wins.
		if len(seedEntries) > 0 && curState == CacheJobPending && !checkpointStarted(parseCacheCheckpoint(curCheckpoint)) {
			if err := stageCacheEntriesTx(ctx, tx, id, uid, shareID, folderID, seedEntries); err != nil {
				return CacheJob{}, err
			}
			if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET checkpoint = ?, updated_at = ? WHERE id = ?`,
				cacheCheckpointJSON(seedCheckpoint), cacheTimeText(now), id); err != nil {
				return CacheJob{}, err
			}
		}
	case errors.Is(err, sql.ErrNoRows):
		res, err := tx.ExecContext(ctx, `
INSERT INTO cache_jobs(uid, share_id, folder_id, kind, priority, state, attempts,
  not_before, lease_until, checkpoint, last_error, last_error_kind, created_at, updated_at)
VALUES(?,?,?,?,?,'pending',0,?,'',?, '', '', ?, ?)`,
			uid, shareID, folderID, kind, priority, notBefore,
			cacheCheckpointJSON(in.Checkpoint), created, cacheTimeText(now))
		if err != nil {
			return CacheJob{}, err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return CacheJob{}, err
		}
		if len(seedEntries) > 0 {
			if err := stageCacheEntriesTx(ctx, tx, id, uid, shareID, folderID, seedEntries); err != nil {
				return CacheJob{}, err
			}
			if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET checkpoint = ?, updated_at = ? WHERE id = ?`,
				cacheCheckpointJSON(seedCheckpoint), cacheTimeText(now), id); err != nil {
				return CacheJob{}, err
			}
		}
	default:
		return CacheJob{}, err
	}

	job, err := scanCacheJob(tx.QueryRowContext(ctx, cacheJobSelect+` WHERE id = ?`, id))
	if err != nil {
		return CacheJob{}, err
	}
	if err := tx.Commit(); err != nil {
		return CacheJob{}, err
	}
	return job, nil
}

const cacheJobSelect = `SELECT id, uid, share_id, folder_id, kind, priority, state,
  attempts, not_before, lease_until, checkpoint, last_error, last_error_kind,
  created_at, updated_at FROM cache_jobs`

type cacheJobScanner interface {
	Scan(dest ...any) error
}

func scanCacheJob(row cacheJobScanner) (CacheJob, error) {
	var (
		job                                             CacheJob
		notBefore, leaseUntil, checkpoint, created, upd string
		lastErr, lastErrKind                            string
	)
	if err := row.Scan(&job.ID, &job.UID, &job.ShareID, &job.FolderID, &job.Kind,
		&job.Priority, &job.State, &job.Attempts, &notBefore, &leaseUntil,
		&checkpoint, &lastErr, &lastErrKind, &created, &upd); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CacheJob{}, ErrNotFound
		}
		return CacheJob{}, err
	}
	job.NotBefore = parseCacheTime(notBefore)
	job.LeaseUntil = parseCacheTime(leaseUntil)
	job.Checkpoint = parseCacheCheckpoint(checkpoint)
	job.LastError = lastErr
	job.LastErrorKind = lastErrKind
	job.CreatedAt = parseCacheTime(created)
	job.UpdatedAt = parseCacheTime(upd)
	return job, nil
}

// ClaimCacheJob claims the next due directory task, rotating across users: it
// starts looking at the user after afterUID and wraps around, so one user with
// thousands of queued directories cannot starve the others. Within a user the
// order is priority, then due time, then insertion order.
func (s *Store) ClaimCacheJob(ctx context.Context, afterUID int, now time.Time, lease time.Duration) (CacheJob, bool, error) {
	if s.cache == nil {
		return CacheJob{}, false, ErrCacheDisabled
	}
	nowText := cacheTimeText(now)
	leaseUntil := cacheTimeText(now.Add(lease))

	for attempt := 0; attempt < 4; attempt++ {
		tx, err := s.cache.write.BeginTx(ctx, nil)
		if err != nil {
			return CacheJob{}, false, err
		}
		uid, err := nextCacheJobUID(ctx, tx, afterUID, nowText)
		if err != nil {
			_ = tx.Rollback()
			if errors.Is(err, sql.ErrNoRows) {
				return CacheJob{}, false, nil
			}
			return CacheJob{}, false, err
		}
		var id int64
		err = tx.QueryRowContext(ctx, `
SELECT id FROM cache_jobs
WHERE state = 'pending' AND (not_before = '' OR not_before <= ?) AND uid = ?
ORDER BY priority ASC, not_before ASC, id ASC
LIMIT 1`, nowText, uid).Scan(&id)
		if err != nil {
			_ = tx.Rollback()
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return CacheJob{}, false, err
		}
		res, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'running', lease_until = ?, attempts = attempts + 1, updated_at = ?
WHERE id = ? AND state = 'pending'`, leaseUntil, nowText, id)
		if err != nil {
			_ = tx.Rollback()
			return CacheJob{}, false, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			_ = tx.Rollback()
			return CacheJob{}, false, err
		}
		if n == 0 {
			_ = tx.Rollback()
			continue
		}
		job, err := scanCacheJob(tx.QueryRowContext(ctx, cacheJobSelect+` WHERE id = ?`, id))
		if err != nil {
			_ = tx.Rollback()
			return CacheJob{}, false, err
		}
		if err := tx.Commit(); err != nil {
			return CacheJob{}, false, err
		}
		return job, true, nil
	}
	return CacheJob{}, false, nil
}

// nextCacheJobUID picks the next user with a due task after afterUID, wrapping
// to the smallest uid when the cursor is at the end.
func nextCacheJobUID(ctx context.Context, tx *sql.Tx, afterUID int, nowText string) (int, error) {
	var uid int
	err := tx.QueryRowContext(ctx, `
SELECT uid FROM cache_jobs
WHERE state = 'pending' AND (not_before = '' OR not_before <= ?) AND uid > ?
ORDER BY uid LIMIT 1`, nowText, afterUID).Scan(&uid)
	if err == nil {
		return uid, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `
SELECT uid FROM cache_jobs
WHERE state = 'pending' AND (not_before = '' OR not_before <= ?)
ORDER BY uid LIMIT 1`, nowText).Scan(&uid)
	return uid, err
}

// RequeueExpiredCacheJobs returns tasks whose worker lease expired (a crash,
// a kill -9, or a machine restart) to the pending queue. Their checkpoint and
// staged pages are left untouched, which is what makes the next run a resume.
func (s *Store) RequeueExpiredCacheJobs(ctx context.Context, now time.Time) (int64, error) {
	if s.cache == nil {
		return 0, ErrCacheDisabled
	}
	res, err := s.cache.write.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'pending', lease_until = '', updated_at = ?
WHERE state = 'running' AND lease_until <> '' AND lease_until <= ?`,
		cacheTimeText(now), cacheTimeText(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ReleaseCacheJob yields a running task back to the queue with its checkpoint.
// A budget yield is not a failure: the task stays due immediately and the next
// claim continues at the saved page.
func (s *Store) ReleaseCacheJob(ctx context.Context, job CacheJob, cp CacheJobCheckpoint, startedAt time.Time, pages, entries int, outcome string) error {
	if s.cache == nil {
		return ErrCacheDisabled
	}
	if outcome == "" {
		outcome = "yielded"
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'pending', lease_until = '', checkpoint = ?, updated_at = ?
WHERE id = ? AND state = 'running'`,
		cacheCheckpointJSON(cp), cacheTimeText(time.Now()), job.ID); err != nil {
		return err
	}
	if err := insertCacheJobRun(ctx, tx, job, startedAt, time.Now(), pages, entries, outcome, "", ""); err != nil {
		return err
	}
	return tx.Commit()
}

// FinishCacheJobNoop retires a task that found its directory already fresh
// enough. No upstream call happened, so no checkpoint or counters change.
func (s *Store) FinishCacheJobNoop(ctx context.Context, job CacheJob, startedAt time.Time, outcome string) error {
	if s.cache == nil {
		return ErrCacheDisabled
	}
	if outcome == "" {
		outcome = "skipped"
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'done', lease_until = '', checkpoint = '', updated_at = ?
WHERE id = ? AND state = 'running'`, cacheTimeText(time.Now()), job.ID); err != nil {
		return err
	}
	if err := insertCacheJobRun(ctx, tx, job, startedAt, time.Now(), 0, 0, outcome, "", ""); err != nil {
		return err
	}
	return tx.Commit()
}

// FailCacheDirJob records a directory-level failure: the job backs off, its
// staging is discarded, and only this directory's error fields change. Other
// directories and the last complete snapshot of this one stay untouched.
func (s *Store) FailCacheDirJob(ctx context.Context, job CacheJob, kind, errText string, next, startedAt time.Time, pages, entries int) error {
	if s.cache == nil {
		return ErrCacheDisabled
	}
	now := time.Now().UTC()
	if errText = strings.TrimSpace(errText); len(errText) > 300 {
		errText = errText[:300]
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'pending', lease_until = '', checkpoint = '',
  last_error = ?, last_error_kind = ?, not_before = ?, updated_at = ?
WHERE id = ? AND state = 'running'`,
		errText, kind, cacheTimeText(next), cacheTimeText(now), job.ID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		// A clear/delete retired the task while the failure was being recorded.
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM share_cache_stage WHERE job_id = ?`, job.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE share_cache_dirs SET error_kind = ?, next_attempt_at = ?
WHERE uid = ? AND share_id = ? AND folder_id = ?`,
		kind, cacheTimeText(next), job.UID, job.ShareID, job.FolderID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE share_cache_state SET attempted_at = ?, error = ?, error_kind = ?
WHERE uid = ? AND share_id = ?`,
		cacheTimeText(now), errText, kind, job.UID, job.ShareID); err != nil {
		return err
	}
	// A share that has never completed a directory has no state row yet; the
	// failure still has to be visible so the next trigger backs off. Seed the
	// maintained totals from what is already cached, not from zero.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO share_cache_state(uid, share_id, attempted_at, error, error_kind, dirs, entries)
SELECT ?, ?, ?, ?, ?,
  (SELECT COUNT(*) FROM share_cache_dirs WHERE uid = ? AND share_id = ?),
  (SELECT COUNT(*) FROM share_cache_entries WHERE uid = ? AND share_id = ?)
WHERE NOT EXISTS (SELECT 1 FROM share_cache_state WHERE uid = ? AND share_id = ?)`,
		job.UID, job.ShareID, cacheTimeText(now), errText, kind,
		job.UID, job.ShareID, job.UID, job.ShareID, job.UID, job.ShareID); err != nil {
		return err
	}
	if err := insertCacheJobRun(ctx, tx, job, startedAt, now, pages, entries, "failed", kind, errText); err != nil {
		return err
	}
	return tx.Commit()
}

// CancelCacheJob discards a running task's staging and retires it. The caller
// uses this after a user delete/clear, where no late write may repopulate the
// cache.
func (s *Store) CancelCacheJob(ctx context.Context, id int64) error {
	if s.cache == nil {
		return ErrCacheDisabled
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM share_cache_stage WHERE job_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'canceled', lease_until = '', checkpoint = '', updated_at = ?
WHERE id = ? AND state IN ('pending', 'running')`, cacheTimeText(time.Now()), id); err != nil {
		return err
	}
	return tx.Commit()
}

// CancelCacheJobs retires every active task of one user, or of one share when
// shareID is set. The number of rows retired is returned so callers can log a
// clear that had nothing to do.
func (s *Store) CancelCacheJobs(ctx context.Context, uid int, shareID string) (int64, error) {
	if s.cache == nil {
		return 0, ErrCacheDisabled
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	where := `uid = ? AND state IN ('pending', 'running')`
	args := []any{uid}
	if shareID != "" {
		where += ` AND share_id = ?`
		args = append(args, shareID)
	}
	if _, err := tx.ExecContext(ctx, `
DELETE FROM share_cache_stage WHERE job_id IN (SELECT id FROM cache_jobs WHERE `+where+`)`, args...); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'canceled', lease_until = '', checkpoint = '', updated_at = ?
WHERE `+where, append([]any{cacheTimeText(time.Now())}, args...)...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// StageCacheJobPage appends one upstream page to the job's staging table and
// commits the matching checkpoint in the same transaction.
func (s *Store) StageCacheJobPage(ctx context.Context, job CacheJob, entries []ShareCacheEntry, cp CacheJobCheckpoint) error {
	if s.cache == nil {
		return ErrCacheDisabled
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// A page that arrives after a clear/delete must not resurrect the task's
	// staging. The state check and the insert share one transaction.
	var state string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM cache_jobs WHERE id = ?`, job.ID).Scan(&state); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCacheJobCanceled
		}
		return err
	}
	if state != CacheJobRunning {
		return ErrCacheJobCanceled
	}

	if err := stageCacheEntriesTx(ctx, tx, job.ID, job.UID, job.ShareID, job.FolderID, entries); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET checkpoint = ?, updated_at = ? WHERE id = ?`,
		cacheCheckpointJSON(cp), cacheTimeText(time.Now()), job.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// stageCacheEntriesTx writes a batch of rows to a job's staging table inside
// the caller's transaction. It is shared by the page writer (job running) and
// the enqueue path (job still pending with a prefetched first screen).
func stageCacheEntriesTx(ctx context.Context, tx *sql.Tx, jobID int64, uid int, shareID, folderID string, entries []ShareCacheEntry) error {
	if len(entries) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO share_cache_stage(job_id, uid, share_id, folder_id, file_id, parent_id, name,
  name_lower, kind, size, category, mime_type, modified_time, phase, restored, favorited)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(job_id, file_id) DO UPDATE SET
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
  favorited=excluded.favorited`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range entries {
		if _, err := stmt.ExecContext(ctx, jobID, uid, shareID, folderID,
			e.ID, folderID, e.Name, strings.ToLower(e.Name), e.Kind, e.Size,
			e.Category, e.MimeType, e.ModifiedTime, e.Phase,
			cacheBool(e.Restored), cacheBool(e.Favorited)); err != nil {
			return err
		}
	}
	return nil
}

// ResetCacheJobStage discards the staged pages of a job and installs a fresh
// checkpoint. It is used when an upstream page token expired and the
// directory has to be walked again from its first page.
func (s *Store) ResetCacheJobStage(ctx context.Context, jobID int64, cp CacheJobCheckpoint) error {
	if s.cache == nil {
		return ErrCacheDisabled
	}
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM share_cache_stage WHERE job_id = ?`, jobID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET checkpoint = ?, updated_at = ? WHERE id = ?`,
		cacheCheckpointJSON(cp), cacheTimeText(time.Now()), jobID); err != nil {
		return err
	}
	return tx.Commit()
}

// CompleteCacheDirJob atomically swaps a fully staged directory into the
// cache: old rows out, staged rows in, directory row and maintained totals
// updated, staging cleaned, and the job retired — one transaction, so readers
// never see a half directory.
func (s *Store) CompleteCacheDirJob(ctx context.Context, job CacheJob, fetchedAt time.Time, contentHash string, root bool, title, owner string, startedAt time.Time, pages int) (CacheDirSwap, error) {
	if s.cache == nil {
		return CacheDirSwap{}, ErrCacheDisabled
	}
	now := cacheNow().UTC()
	tx, err := s.cache.write.BeginTx(ctx, nil)
	if err != nil {
		return CacheDirSwap{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var jobState string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM cache_jobs WHERE id = ?`, job.ID).Scan(&jobState); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CacheDirSwap{}, ErrCacheJobCanceled
		}
		return CacheDirSwap{}, err
	}
	if jobState != CacheJobRunning {
		return CacheDirSwap{}, ErrCacheJobCanceled
	}

	var (
		swap           CacheDirSwap
		oldCnt         int64
		storedComplete int64
		storedNoChange int64
		storedHash     string
		lastAccessTxt  string
	)
	err = tx.QueryRowContext(ctx, `
SELECT item_count, complete, content_hash, no_change_count, last_accessed_at
FROM share_cache_dirs
WHERE uid = ? AND share_id = ? AND folder_id = ?`,
		job.UID, job.ShareID, job.FolderID).
		Scan(&oldCnt, &storedComplete, &storedHash, &storedNoChange, &lastAccessTxt)
	switch {
	case err == nil:
		swap.FolderExisted = true
		swap.OldEntries = oldCnt
	case !errors.Is(err, sql.ErrNoRows):
		return CacheDirSwap{}, err
	}
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*) FROM share_cache_stage WHERE job_id = ?`, job.ID).Scan(&swap.NewEntries); err != nil {
		return CacheDirSwap{}, err
	}

	// A complete snapshot whose canonical hash still matches needs no row
	// rewrite at all: only the calibration stamps move. This is what keeps a
	// nightly recheck of 500k unchanged entries from rewriting the cache.
	if contentHash != "" && storedComplete != 0 && storedHash == contentHash && oldCnt == swap.NewEntries {
		layer := ShareCacheLayerFor(parseCacheTime(lastAccessTxt), now)
		noChange := storedNoChange + 1
		if _, err := tx.ExecContext(ctx, `
UPDATE share_cache_dirs SET checked_at = ?, next_refresh_at = ?, layer = ?,
  no_change_count = ?, error_kind = '', next_attempt_at = ''
WHERE uid = ? AND share_id = ? AND folder_id = ?`,
			cacheTimeText(now), cacheTimeText(ShareCacheNextRefreshAt(now, layer, int(noChange))),
			string(layer), noChange, job.UID, job.ShareID, job.FolderID); err != nil {
			return CacheDirSwap{}, err
		}
		if err := updateShareCacheStateAfterCalibration(ctx, tx, job, root, oldCnt, now); err != nil {
			return CacheDirSwap{}, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM share_cache_stage WHERE job_id = ?`, job.ID); err != nil {
			return CacheDirSwap{}, err
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'done', lease_until = '', checkpoint = '', updated_at = ?
WHERE id = ?`, cacheTimeText(now), job.ID); err != nil {
			return CacheDirSwap{}, err
		}
		if err := insertCacheJobRun(ctx, tx, job, startedAt, now, pages, int(swap.NewEntries), "unchanged", "", ""); err != nil {
			return CacheDirSwap{}, err
		}
		if err := tx.Commit(); err != nil {
			return CacheDirSwap{}, err
		}
		swap.Unchanged = true
		return swap, nil
	}

	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(SUM(size), 0) FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ? AND kind = 'drive#file'`,
		job.UID, job.ShareID, job.FolderID).Scan(&swap.OldFiles, &swap.OldSize); err != nil {
		return CacheDirSwap{}, err
	}

	if _, err := tx.ExecContext(ctx, `
DELETE FROM share_cache_entries WHERE uid = ? AND share_id = ? AND parent_id = ?`,
		job.UID, job.ShareID, job.FolderID); err != nil {
		return CacheDirSwap{}, err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO share_cache_entries(uid, share_id, file_id, parent_id, name, name_lower, kind,
  size, category, mime_type, modified_time, phase, restored, favorited)
SELECT uid, share_id, file_id, parent_id, name, name_lower, kind,
  size, category, mime_type, modified_time, phase, restored, favorited
FROM share_cache_stage WHERE job_id = ?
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
  favorited=excluded.favorited`, job.ID); err != nil {
		return CacheDirSwap{}, err
	}
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(SUM(size), 0) FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ? AND kind = 'drive#file'`,
		job.UID, job.ShareID, job.FolderID).Scan(&swap.NewFiles, &swap.NewSize); err != nil {
		return CacheDirSwap{}, err
	}
	layer := ShareCacheLayerFor(parseCacheTime(lastAccessTxt), now)
	if _, err := tx.ExecContext(ctx, `
INSERT INTO share_cache_dirs(uid, share_id, folder_id, fetched_at, complete, item_count,
  checked_at, next_refresh_at, layer, content_hash, no_change_count, generation)
VALUES(?,?,?,?,1,?,?,?,?,?,0,1)
ON CONFLICT(uid, share_id, folder_id) DO UPDATE SET
  fetched_at=excluded.fetched_at,
  complete=1,
  item_count=excluded.item_count,
  checked_at=excluded.checked_at,
  next_refresh_at=excluded.next_refresh_at,
  layer=excluded.layer,
  content_hash=excluded.content_hash,
  no_change_count=0,
  generation=share_cache_dirs.generation+1,
  error_kind='',
  next_attempt_at=''`,
		job.UID, job.ShareID, job.FolderID, cacheTimeText(fetchedAt),
		swap.NewEntries, cacheTimeText(now),
		cacheTimeText(ShareCacheNextRefreshAt(now, layer, 0)), string(layer), contentHash); err != nil {
		return CacheDirSwap{}, err
	}

	if err := updateShareCacheStateAfterSwap(ctx, tx, job.ID, job.UID, job.ShareID, title, owner, root,
		swap.FolderExisted, swap.OldEntries, swap.NewEntries, now); err != nil {
		return CacheDirSwap{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM share_cache_stage WHERE job_id = ?`, job.ID); err != nil {
		return CacheDirSwap{}, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE cache_jobs SET state = 'done', lease_until = '', checkpoint = '', updated_at = ?
WHERE id = ?`, cacheTimeText(now), job.ID); err != nil {
		return CacheDirSwap{}, err
	}
	if err := insertCacheJobRun(ctx, tx, job, startedAt, now, pages, int(swap.NewEntries), "done", "", ""); err != nil {
		return CacheDirSwap{}, err
	}
	if err := tx.Commit(); err != nil {
		return CacheDirSwap{}, err
	}
	return swap, nil
}

// updateShareCacheStateAfterCalibration keeps the share-level row honest after
// a calibration-only pass. That pass changes no directory or entry totals, so
// the state row only needs a write when it carries a failure to clear or when
// the root's display timestamp moves. Skipping the common case keeps a
// no-change calibration down to a handful of SQLite pages.
func updateShareCacheStateAfterCalibration(ctx context.Context, tx *sql.Tx, job CacheJob, root bool, entries int64, now time.Time) error {
	var stateError string
	err := tx.QueryRowContext(ctx, `
SELECT error FROM share_cache_state WHERE uid = ? AND share_id = ?`,
		job.UID, job.ShareID).Scan(&stateError)
	switch {
	case err == nil:
		if !root && stateError == "" {
			return nil
		}
	case errors.Is(err, sql.ErrNoRows):
		if !root {
			return nil
		}
	default:
		return err
	}
	return updateShareCacheStateAfterSwap(ctx, tx, job.ID, job.UID, job.ShareID, "", "", root, true,
		entries, entries, now)
}

func insertCacheJobRun(ctx context.Context, tx *sql.Tx, job CacheJob, startedAt, finishedAt time.Time, pages, entries int, outcome, kind, errText string) error {
	_, err := tx.ExecContext(ctx, `
INSERT INTO cache_job_runs(job_id, uid, share_id, folder_id, kind, started_at,
  finished_at, pages, entries, outcome, error_kind, error)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		job.ID, job.UID, job.ShareID, job.FolderID, job.Kind,
		cacheTimeText(startedAt), cacheTimeText(finishedAt), pages, entries,
		outcome, kind, errText)
	return err
}

// updateShareCacheStateAfterSwap maintains the share-level aggregates in the
// same transaction as the directory swap. The status endpoint reads these
// counters directly, so a swap that forgot them would show a stale total until
// the next full recount.
//
// The share-level error invariant is "an error means a failed directory or task
// still exists". A successful swap clears it only when no other task or
// directory is still failed, in the same transaction and with the completing
// job excluded; a sibling's success therefore cannot hide a remaining failure.
func updateShareCacheStateAfterSwap(ctx context.Context, tx *sql.Tx, jobID int64, uid int, shareID, title, owner string,
	root, dirExisted bool, oldEntries, newEntries int64, now time.Time) error {
	// The INSERT values are only used when no state row exists yet. A directory
	// can already exist at that point (a synchronous first browse writes one),
	// so dirs must start at one for the new row even though the conflict path
	// adds zero for an existing directory.
	var marker int
	stateErr := tx.QueryRowContext(ctx,
		`SELECT 1 FROM share_cache_state WHERE uid = ? AND share_id = ?`, uid, shareID).Scan(&marker)
	stateExisted := stateErr == nil
	if stateErr != nil && !errors.Is(stateErr, sql.ErrNoRows) {
		return stateErr
	}
	dirsInsert, dirsDelta := int64(0), int64(0)
	entriesInsert := newEntries
	if !stateExisted {
		// First state row for this share: count what is already cached (a
		// synchronous first browse, a migrated row) so the aggregate starts
		// from the truth instead of only this swap's delta.
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM share_cache_dirs WHERE uid = ? AND share_id = ?`,
			uid, shareID).Scan(&dirsInsert); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM share_cache_entries WHERE uid = ? AND share_id = ?`,
			uid, shareID).Scan(&entriesInsert); err != nil {
			return err
		}
	}
	if !dirExisted {
		dirsDelta = 1
	}
	// The completing directory's row already dropped its own error_kind in the
	// swap above, so this counts what is still failed elsewhere in the share.
	var remainingFailures int
	if err := tx.QueryRowContext(ctx, `
SELECT
  (SELECT COUNT(*) FROM cache_jobs
    WHERE uid = ? AND share_id = ? AND state IN ('pending', 'running')
      AND last_error <> '' AND id <> ?) +
  (SELECT COUNT(*) FROM share_cache_dirs
    WHERE uid = ? AND share_id = ? AND error_kind <> '')`,
		uid, shareID, jobID, uid, shareID).Scan(&remainingFailures); err != nil {
		return err
	}
	clearFailure := remainingFailures == 0
	indexedInsert := ""
	if root {
		indexedInsert = cacheTimeText(now)
	}
	_, err := tx.ExecContext(ctx, `
INSERT INTO share_cache_state(uid, share_id, title, owner, indexed_at, attempted_at,
  dirs, entries, truncated, error, error_kind, favorited, active)
VALUES(?,?,?,?,?,?,?,?,0,'','',
  COALESCE((SELECT favorited FROM cache_favorites WHERE uid = ? AND share_id = ?), 0),
  COALESCE((SELECT active FROM cache_favorites WHERE uid = ? AND share_id = ?), 0))
ON CONFLICT(uid, share_id) DO UPDATE SET
  title = CASE WHEN excluded.title <> '' THEN excluded.title ELSE share_cache_state.title END,
  owner = CASE WHEN excluded.owner <> '' THEN excluded.owner ELSE share_cache_state.owner END,
  attempted_at = excluded.attempted_at,
  dirs = share_cache_state.dirs + ?,
  entries = share_cache_state.entries + ?,
  error = CASE WHEN ? THEN '' ELSE share_cache_state.error END,
  error_kind = CASE WHEN ? THEN '' ELSE share_cache_state.error_kind END,
  indexed_at = CASE WHEN ? THEN excluded.indexed_at ELSE share_cache_state.indexed_at END,
  truncated = CASE WHEN ? THEN 0 ELSE share_cache_state.truncated END,
  favorited = COALESCE((SELECT favorited FROM cache_favorites WHERE uid = ? AND share_id = ?), 0),
  active = COALESCE((SELECT active FROM cache_favorites WHERE uid = ? AND share_id = ?), 0)`,
		uid, shareID, title, owner, indexedInsert, cacheTimeText(now),
		dirsInsert, entriesInsert,
		uid, shareID, uid, shareID,
		dirsDelta, newEntries-oldEntries, clearFailure, clearFailure, root, root,
		uid, shareID, uid, shareID)
	return err
}

// ResetCacheJobBackoff makes failed tasks of one share due immediately. It is
// the "retry now" counterpart to the persisted backoff and keeps the state row
// and the queue from disagreeing after an operator decides to force a retry.
func (s *Store) ResetCacheJobBackoff(ctx context.Context, uid int, shareID string) (int64, error) {
	if s.cache == nil {
		return 0, ErrCacheDisabled
	}
	res, err := s.cache.write.ExecContext(ctx, `
UPDATE cache_jobs SET not_before = '', updated_at = ?
WHERE uid = ? AND share_id = ? AND state = 'pending' AND last_error <> ''`,
		cacheTimeText(time.Now()), uid, shareID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CacheJobByID reads one job regardless of state.
func (s *Store) CacheJobByID(ctx context.Context, id int64) (CacheJob, error) {
	if s.cache == nil {
		return CacheJob{}, ErrCacheDisabled
	}
	return scanCacheJob(s.cache.read.QueryRowContext(ctx, cacheJobSelect+` WHERE id = ?`, id))
}

// ActiveCacheJob returns the pending/running task covering one directory.
func (s *Store) ActiveCacheJob(ctx context.Context, uid int, shareID, folderID string) (CacheJob, bool, error) {
	if s.cache == nil {
		return CacheJob{}, false, ErrCacheDisabled
	}
	job, err := scanCacheJob(s.cache.read.QueryRowContext(ctx, cacheJobSelect+`
 WHERE uid = ? AND share_id = ? AND folder_id = ? AND state IN ('pending', 'running')
 ORDER BY id LIMIT 1`, uid, shareID, folderID))
	if errors.Is(err, ErrNotFound) {
		return CacheJob{}, false, nil
	}
	if err != nil {
		return CacheJob{}, false, err
	}
	return job, true, nil
}

// ListActiveCacheJobs returns every pending/running task of one share.
func (s *Store) ListActiveCacheJobs(ctx context.Context, uid int, shareID string) ([]CacheJob, error) {
	if s.cache == nil {
		return nil, ErrCacheDisabled
	}
	rows, err := s.cache.read.QueryContext(ctx, cacheJobSelect+`
 WHERE uid = ? AND share_id = ? AND state IN ('pending', 'running')
 ORDER BY priority, id`, uid, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CacheJob{}
	for rows.Next() {
		job, err := scanCacheJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// CountActiveCacheJobs reports how many pending/running tasks one share has.
func (s *Store) CountActiveCacheJobs(ctx context.Context, uid int, shareID string) (int, error) {
	if s.cache == nil {
		return 0, ErrCacheDisabled
	}
	var n int
	err := s.cache.read.QueryRowContext(ctx, `
SELECT COUNT(*) FROM cache_jobs
WHERE uid = ? AND share_id = ? AND state IN ('pending', 'running')`, uid, shareID).Scan(&n)
	return n, err
}

// CountAllActiveCacheJobs reports how many pending/running tasks exist across
// every user. The idle maintenance loop uses it to wait for a quiet window.
func (s *Store) CountAllActiveCacheJobs(ctx context.Context) (int, error) {
	if s.cache == nil {
		return 0, ErrCacheDisabled
	}
	var n int
	err := s.cache.read.QueryRowContext(ctx, `
SELECT COUNT(*) FROM cache_jobs WHERE state IN ('pending', 'running')`).Scan(&n)
	return n, err
}

// LatestFailedCacheRunIDs returns each share's newest failed run id. The id is
// a persistent failure event: it changes only when an attempt actually failed,
// unlike attempted_at, which every successful sibling moves. A cache database
// that is off has no runs, so the result is simply empty.
func (s *Store) LatestFailedCacheRunIDs(ctx context.Context, uid int) (map[string]int64, error) {
	out := map[string]int64{}
	if s.cache == nil {
		return out, nil
	}
	rows, err := s.cache.read.QueryContext(ctx, `
SELECT share_id, MAX(id) FROM cache_job_runs
WHERE uid = ? AND outcome = 'failed'
GROUP BY share_id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			shareID string
			runID   int64
		)
		if err := rows.Scan(&shareID, &runID); err != nil {
			return nil, err
		}
		out[shareID] = runID
	}
	return out, rows.Err()
}

// CacheJobStageCount is the number of staged rows a job still holds.
func (s *Store) CacheJobStageCount(ctx context.Context, jobID int64) (int64, error) {
	if s.cache == nil {
		return 0, ErrCacheDisabled
	}
	var n int64
	err := s.cache.read.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM share_cache_stage WHERE job_id = ?`, jobID).Scan(&n)
	return n, err
}

// CacheJobStageForTest exposes staged rows to store-level tests without
// teaching production code about test-only shapes.
func (s *Store) CacheJobStageEntries(ctx context.Context, jobID int64) ([]ShareCacheEntry, error) {
	if s.cache == nil {
		return nil, ErrCacheDisabled
	}
	rows, err := s.cache.read.QueryContext(ctx, `
SELECT file_id, parent_id, name, kind, size, category, mime_type, modified_time, phase,
  restored, favorited
FROM share_cache_stage WHERE job_id = ? ORDER BY name_lower, file_id`, jobID)
	if err != nil {
		return nil, err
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
			return nil, err
		}
		e.Restored = restored != 0
		e.Favorited = favorited != 0
		out = append(out, e)
	}
	return out, rows.Err()
}
