package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fnos-pikpak/internal/store"
)

// PIKPAK_CACHE_JOBS=off stops the background queue while leaving the
// synchronous browse path intact; it is the documented rollback switch.
const shareCacheJobsEnv = "PIKPAK_CACHE_JOBS"

// Directory task priorities. Lower runs first.
const (
	// P0: an explicit refresh or the directory the user is looking at.
	shareCachePriorityInteractive = 0
	// P1: favourite root, first screen, breadcrumb path.
	shareCachePriorityRoot = 1
	// P2: recently browsed directories and short-term retries.
	shareCachePriorityRecent = 2
	// P3: regular TTL revalidation.
	shareCachePriorityTTL = 3
	// P4: audits, cold resumes and background backfills.
	shareCachePriorityAudit = 4
)

// The worker pool and per-claim budget are variables so tests can run the
// same machinery with a tiny budget instead of waiting minutes.
var (
	shareCacheWorkers            = 2
	shareCacheClaimPages         = 100
	shareCacheClaimBudget        = 2 * time.Minute
	shareCacheJobLease           = 5 * time.Minute
	shareCacheWorkerIdle         = 250 * time.Millisecond
	shareCacheBackgroundRate     = 6.0
	shareCacheBackgroundBurst    = 6.0
	shareCacheInteractiveQuiet   = 250 * time.Millisecond
	shareCacheInteractiveMaxHold = 1500 * time.Millisecond
	shareCacheAnnotationTTL      = 2 * time.Minute
	// The audit sweep turns the directory-level TTL into a guarantee even when
	// nobody opens the app: every directory whose next_refresh_at has passed is
	// queued in the background band. The first sweep waits for startup to settle
	// and for the favourites page to seed a first crawl.
	shareCacheAuditInterval     = time.Hour
	shareCacheAuditInitialDelay = 2 * time.Minute
	// shareCacheEnsureDueLimit bounds how many due directories one favourites
	// page load may queue; the audit sweep picks up the remainder.
	shareCacheEnsureDueLimit = 128
	// Cache upkeep runs on its own daily cadence. It waits for a quiet window
	// before deleting or vacuuming: an open share page must never compete with
	// retention, and VACUUM needs an otherwise idle writer.
	shareCacheMaintenanceInterval     = 24 * time.Hour
	shareCacheMaintenanceInitialDelay = 10 * time.Minute
	shareCacheMaintenanceIdle         = 30 * time.Second
	shareCacheMaintenancePoll         = time.Minute
	shareCacheMaintenanceRetry        = 30 * time.Minute
	shareCacheMaintenanceMaxWait      = 10 * time.Minute
)

var errShareCacheMaintenanceBusy = errors.New("share cache: no idle window for maintenance")

// shareCacheRateLimiter is a small token bucket for background page requests.
// The per-client PikPak limiter still enforces the account's own 10 req/s;
// this leaves roughly 4 req/s of that budget for interactive browsing.
type shareCacheRateLimiter struct {
	mu     sync.Mutex
	tokens float64
	burst  float64
	rate   float64
	last   time.Time
}

func newShareCacheRateLimiter(rate, burst float64) *shareCacheRateLimiter {
	if rate <= 0 {
		return nil
	}
	if burst < 1 {
		burst = 1
	}
	return &shareCacheRateLimiter{tokens: burst, burst: burst, rate: rate, last: time.Now()}
}

func (l *shareCacheRateLimiter) wait(ctx context.Context) error {
	if l == nil {
		return nil
	}
	for {
		l.mu.Lock()
		now := time.Now()
		l.tokens += now.Sub(l.last).Seconds() * l.rate
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.last = now
		if l.tokens >= 1 {
			l.tokens--
			l.mu.Unlock()
			return nil
		}
		need := time.Duration((1 - l.tokens) / l.rate * float64(time.Second))
		l.mu.Unlock()
		if need < time.Millisecond {
			need = time.Millisecond
		}
		select {
		case <-time.After(need):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type cachedShareAnnotations struct {
	at  time.Time
	ann shareAnnotations
}

// shareCacheCrawler is the process-side of the durable directory queue: it
// owns the worker pool, fairness cursor, per-share cancellation, progress and
// the background budget. All durable state lives in cache_jobs, so a restart
// resumes where the queue stopped instead of losing work.
type shareCacheCrawler struct {
	mu          sync.Mutex
	store       *store.Store
	progress    map[string]shareCacheProgress
	generations map[int]int64
	// shareCtxs holds one cancellable context per share. A clear or a delete
	// cancels it, and every executor working on that share stops at its next
	// checkpoint. cancels mirrors the cancel half for the tests that observe
	// cancellation directly.
	shareCtxs map[string]context.Context
	cancels   map[string]context.CancelCauseFunc
	// shareActive counts the executors currently running for a share, so the
	// share context and progress row are only dropped when the last one ends.
	shareActive map[string]int
	// reruns remembers a stronger request that arrived while a job was
	// running; it is honoured once the current claim ends.
	reruns map[int64]string

	started bool
	root    context.Context
	stop    context.CancelCauseFunc
	wg      sync.WaitGroup
	notify  chan struct{}

	claimMu   sync.Mutex
	cursorUID int

	rate      *shareCacheRateLimiter
	slotsMu   sync.Mutex
	pageSlots map[string]chan struct{}

	interactive atomic.Int64

	annMu       sync.Mutex
	annotations map[string]cachedShareAnnotations
}

func newShareCacheCrawler() *shareCacheCrawler {
	return &shareCacheCrawler{
		progress:    map[string]shareCacheProgress{},
		generations: map[int]int64{},
		shareCtxs:   map[string]context.Context{},
		cancels:     map[string]context.CancelCauseFunc{},
		shareActive: map[string]int{},
		reruns:      map[int64]string{},
		root:        context.Background(),
		notify:      make(chan struct{}, 1),
		pageSlots:   map[string]chan struct{}{},
		annotations: map[string]cachedShareAnnotations{},
	}
}

// NewShareCacheCrawler creates a scheduler for a caller that wants to own its
// lifecycle (main builds one so shutdown can stop it before the store closes).
func NewShareCacheCrawler() *shareCacheCrawler { return newShareCacheCrawler() }

// shareCacheJobsEnabled reports whether the durable queue may run. It needs the
// split cache database because cache_jobs lives there, and it honours the
// rollback switch.
func shareCacheJobsEnabled(deps Deps) bool {
	if deps.Store == nil || !deps.Store.CacheEnabled() {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(os.Getenv(shareCacheJobsEnv)), "off")
}

// Start launches the worker pool and the FTS backfill. It is idempotent and
// safe to call through every Ensure path, which is what lets tests drive the
// queue without an HTTP server.
func (c *shareCacheCrawler) Start(deps Deps) {
	if deps.Store == nil {
		return
	}
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.store = deps.Store
	ctx, cancel := context.WithCancelCause(context.Background())
	c.root = ctx
	c.stop = cancel
	workers := shareCacheWorkers
	if workers < 1 {
		workers = 1
	}
	if c.rate == nil {
		c.rate = newShareCacheRateLimiter(shareCacheBackgroundRate, shareCacheBackgroundBurst)
	}
	jobsEnabled := shareCacheJobsEnabled(deps)
	c.mu.Unlock()

	// The trigram backfill is cache maintenance, not a directory task: it runs
	// even when PIKPAK_CACHE_JOBS=off so an upgraded cache becomes fast to
	// search. It exits immediately when the index is ready or unavailable.
	c.wg.Add(1)
	go c.ftsBackfillLoop(ctx, deps)

	// Retention, the idle WAL/optimize pass and the controlled VACUUM also run
	// independently of the crawl queue; PIKPAK_CACHE_MAINTENANCE=off is their
	// rollback switch.
	if store.ShareCacheMaintenanceEnabled() && deps.Store.CacheEnabled() {
		c.wg.Add(1)
		go c.maintenanceLoop(ctx, deps)
	}

	if !jobsEnabled {
		return
	}
	if _, err := deps.Store.RequeueExpiredCacheJobs(ctx, time.Now()); err != nil {
		logShareCacheIssue(deps, "share cache: recover expired jobs", err)
	}
	for i := 0; i < workers; i++ {
		c.wg.Add(1)
		go c.worker(ctx, deps)
	}
	if shareCacheAuditInterval > 0 {
		c.wg.Add(1)
		go c.auditLoop(ctx, deps)
	}
}

// The FTS backfill indexes a batch of pre-existing rows per transaction and
// then yields the writer connection, so a 500k-row upgrade stays responsive.
const (
	shareCacheFTSBackfillBatch        = 2000
	shareCacheFTSBackfillPause        = 25 * time.Millisecond
	shareCacheFTSBackfillInitialDelay = 2 * time.Second
)

// ftsBackfillLoop drains the trigram index in the background. Progress lives
// in cache_meta, so a restart resumes from the last committed rowid instead of
// rebuilding from scratch.
func (c *shareCacheCrawler) ftsBackfillLoop(ctx context.Context, deps Deps) {
	defer c.wg.Done()
	if delay := shareCacheFTSBackfillInitialDelay; delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	for {
		// The one-time legacy copy suspends FTS indexing on purpose and re-bases
		// the backfill when it ends; wait for it instead of indexing a half
		// copy. A migration that recorded an error is not retried in this
		// process, so the backfill may index what was copied.
		if migration, ok := deps.Store.CacheMigrationStatus(); ok && !migration.Finished && migration.Error == "" {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		// P4 pace: a freshly upgraded cache indexes in the background and must
		// never compete with the page a person just opened.
		if err := c.waitForInteractive(ctx, shareCachePriorityAudit); err != nil {
			return
		}
		st, err := deps.Store.BackfillShareCacheFTS(ctx, shareCacheFTSBackfillBatch)
		if err != nil {
			// A closed store is a test or shutdown ending the loop, not a
			// retryable failure.
			if ctx.Err() != nil || isCacheStoreClosed(err) {
				return
			}
			logShareCacheIssue(deps, "share cache: FTS backfill", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		if !st.Enabled || !st.Available || st.Ready {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(shareCacheFTSBackfillPause):
		}
	}
}

// maintenanceLoop runs retention and database upkeep in the quietest window it
// can find. A busy cache skips this cycle rather than competing with a person's
// browse; the retry is short because the initial delay already waited for
// startup.
func (c *shareCacheCrawler) maintenanceLoop(ctx context.Context, deps Deps) {
	defer c.wg.Done()
	if delay := shareCacheMaintenanceInitialDelay; delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	for {
		delay := shareCacheMaintenanceInterval
		if !c.runMaintenanceCycle(ctx, deps) {
			delay = shareCacheMaintenanceRetry
		}
		if delay <= 0 {
			return
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// runMaintenanceCycle reports whether it found an idle window and ran.
func (c *shareCacheCrawler) runMaintenanceCycle(ctx context.Context, deps Deps) bool {
	if deps.Store == nil || !deps.Store.CacheEnabled() {
		return false
	}
	// The one-time legacy copy owns the writer while it runs; VACUUM or
	// retention must not interleave with the rows it is still producing.
	if migration, ok := deps.Store.CacheMigrationStatus(); ok && !migration.Finished && migration.Error == "" {
		return false
	}
	if err := c.waitForMaintenanceIdle(ctx, deps); err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, errShareCacheMaintenanceBusy) {
			logShareCacheIssue(deps, "share cache: wait for maintenance", err)
		}
		return false
	}
	uids, err := deps.Store.ListCacheUIDs(ctx)
	if err != nil {
		logShareCacheIssue(deps, "share cache: list cache users", err)
		return false
	}
	for _, uid := range uids {
		if ctx.Err() != nil {
			return false
		}
		if _, err := deps.Store.RunRetention(ctx, uid, store.RetentionOptions{Archive: true}); err != nil &&
			!errors.Is(err, store.ErrCacheRetentionRunning) && !errors.Is(err, context.Canceled) {
			logShareCacheIssue(deps, "share cache: retention", err)
		}
	}
	if _, err := deps.Store.RunCacheMaintenance(ctx, store.CacheMaintenanceOptions{Vacuum: true}); err != nil {
		if !errors.Is(err, store.ErrCacheMaintenanceRunning) && !errors.Is(err, context.Canceled) {
			logShareCacheIssue(deps, "share cache: maintenance", err)
		}
		// A busy writer or a failed VACUUM is worth another try soon; the next
		// daily slot may be too far away.
		return false
	}
	return true
}

// waitForMaintenanceIdle waits for no interactive request during the quiet
// window and no pending directory task. After MaxWait it gives up so a
// perpetually busy cache does not hold the goroutine forever.
func (c *shareCacheCrawler) waitForMaintenanceIdle(ctx context.Context, deps Deps) error {
	deadline := time.Now().Add(shareCacheMaintenanceMaxWait)
	for {
		if c.interactiveQuietFor(shareCacheMaintenanceIdle) {
			if n, err := deps.Store.CountAllActiveCacheJobs(ctx); err == nil && n == 0 {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errShareCacheMaintenanceBusy
		}
		poll := shareCacheMaintenancePoll
		if poll <= 0 {
			poll = time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

func (c *shareCacheCrawler) interactiveQuietFor(d time.Duration) bool {
	if d <= 0 {
		return true
	}
	last := time.Unix(0, c.interactive.Load())
	return time.Since(last) >= d
}

// auditLoop is the rolling seven-day audit: it periodically queues every cached
// directory whose own TTL has expired. It runs in the P4 band, so interactive
// browsing and hot refreshes always win the workers and the request budget.
func (c *shareCacheCrawler) auditLoop(ctx context.Context, deps Deps) {
	defer c.wg.Done()
	delay := shareCacheAuditInitialDelay
	if delay <= 0 {
		delay = time.Millisecond
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if _, err := c.auditDueDirs(ctx, deps, time.Now()); err != nil && !errors.Is(err, context.Canceled) {
			logShareCacheIssue(deps, "share cache: audit sweep", err)
		}
		if shareCacheAuditInterval <= 0 {
			return
		}
		timer.Reset(shareCacheAuditInterval)
	}
}

// auditDueDirs queues one audit task for every favourited directory whose
// next_refresh_at is at or before now. The cap of seven days on the adaptive
// TTL is what makes this a freshness promise rather than best effort.
func (c *shareCacheCrawler) auditDueDirs(ctx context.Context, deps Deps, now time.Time) (int64, error) {
	if !shareCacheJobsEnabled(deps) {
		return 0, nil
	}
	queued, err := deps.Store.EnqueueDueAuditCacheJobs(ctx, now, shareCachePriorityAudit)
	if err != nil {
		return 0, err
	}
	if queued > 0 {
		c.wake()
	}
	return queued, nil
}

// Stop cancels every worker and waits for in-flight executor writes to end.
// main calls it before closing the store.
func (c *shareCacheCrawler) Stop() {
	c.mu.Lock()
	if c.stop != nil {
		c.stop(errShareCacheStopped)
	}
	for key, cancel := range c.cancels {
		cancel(errShareCacheStopped)
		delete(c.cancels, key)
		delete(c.shareCtxs, key)
	}
	c.started = false
	c.stop = nil
	c.mu.Unlock()
	c.wg.Wait()
}

func (c *shareCacheCrawler) worker(ctx context.Context, deps Deps) {
	defer c.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		job, ok, err := c.claim(ctx, deps)
		if err != nil {
			// The store closing under a test (or during shutdown) must stop the
			// worker instead of logging a claim failure every idle tick.
			if isCacheStoreClosed(err) {
				return
			}
			if !errors.Is(err, context.Canceled) {
				logShareCacheIssue(deps, "share cache: claim job", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(shareCacheWorkerIdle):
			}
			continue
		}
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-c.notify:
			case <-time.After(shareCacheWorkerIdle):
			}
			continue
		}
		c.executeJob(ctx, deps, job)
	}
}

func (c *shareCacheCrawler) claim(ctx context.Context, deps Deps) (store.CacheJob, bool, error) {
	c.claimMu.Lock()
	defer c.claimMu.Unlock()
	job, ok, err := deps.Store.ClaimCacheJob(ctx, c.cursorUID, time.Now(), shareCacheJobLease)
	if err != nil || !ok {
		return job, ok, err
	}
	c.cursorUID = job.UID
	return job, true, nil
}

func isCacheStoreClosed(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return errors.Is(err, sql.ErrConnDone) || strings.Contains(text, "database is closed")
}

func (c *shareCacheCrawler) wake() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

// NoteInteractive records that a user-facing request happened. P2 and lower
// tasks yield at the next page boundary while the interaction is fresh, so a
// background crawl does not compete with the page the person just opened.
func (c *shareCacheCrawler) NoteInteractive() {
	c.interactive.Store(time.Now().UnixNano())
}

func (c *shareCacheCrawler) waitForInteractive(ctx context.Context, priority int) error {
	if priority < shareCachePriorityRecent || shareCacheInteractiveQuiet <= 0 {
		return nil
	}
	deadline := time.Now().Add(shareCacheInteractiveMaxHold)
	for {
		last := time.Unix(0, c.interactive.Load())
		quietFor := time.Since(last)
		if quietFor >= shareCacheInteractiveQuiet || time.Now().After(deadline) {
			return nil
		}
		wait := shareCacheInteractiveQuiet - quietFor
		if wait > 50*time.Millisecond {
			wait = 50 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (c *shareCacheCrawler) acquirePageSlot(ctx context.Context, accountID string) (func(), error) {
	c.slotsMu.Lock()
	slot := c.pageSlots[accountID]
	if slot == nil {
		slot = make(chan struct{}, 2)
		c.pageSlots[accountID] = slot
	}
	c.slotsMu.Unlock()
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *shareCacheCrawler) shareContext(parent context.Context, uid int, shareID string) context.Context {
	key := shareCacheKey(uid, shareID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx, ok := c.shareCtxs[key]; ok {
		select {
		case <-ctx.Done():
			// A previous clear canceled this share; the new task deserves a
			// fresh context or it would abort immediately.
		default:
			return ctx
		}
	}
	ctx, cancel := context.WithCancelCause(parent)
	c.shareCtxs[key] = ctx
	c.cancels[key] = cancel
	return ctx
}

// shareCacheReleaseAfterCount is a test probe invoked after the durable queue
// count reports no active work and before the final arbitration lock. It is
// nil in production.
var shareCacheReleaseAfterCount func()

func (c *shareCacheCrawler) releaseShare(uid int, shareID string) {
	key := shareCacheKey(uid, shareID)
	c.mu.Lock()
	if c.shareActive[key] > 0 {
		c.shareActive[key]--
	}
	remaining := c.shareActive[key]
	store := c.store
	c.mu.Unlock()
	if remaining > 0 || store == nil {
		return
	}
	// Whether anything is still queued is a durable question (cache_jobs), not
	// this map's. The count is taken outside the lock, so a new executor may
	// take over before the final arbitration below; that is what the second
	// shareActive check exists for.
	queued := 0
	if n, err := store.CountActiveCacheJobs(context.Background(), uid, shareID); err == nil && n > 0 {
		queued = n
	}
	if queued == 0 && shareCacheReleaseAfterCount != nil {
		shareCacheReleaseAfterCount()
	}
	// Final arbitration under the same lock every executor takes before it
	// reads the share context: a new task counted here means it already owns
	// the context and its progress, and the last executor out performs the
	// cleanup instead.
	c.mu.Lock()
	if c.shareActive[key] > 0 {
		c.mu.Unlock()
		return
	}
	// Progress is about work happening now: between two directory tasks the
	// entry disappears until the next claim, even when the queue still holds a
	// task backing off. A takeover is excluded by the check above.
	delete(c.progress, key)
	if queued > 0 {
		c.mu.Unlock()
		return
	}
	if cancel, ok := c.cancels[key]; ok {
		cancel(errShareCacheShareReleased)
		delete(c.cancels, key)
	}
	delete(c.shareCtxs, key)
	delete(c.shareActive, key)
	c.mu.Unlock()
}

// Ensure queues the share root for a normal (or forced) refresh. It never
// blocks on upstream work. A normal hint is directory-level now: the root is
// queued only when it is missing, partial or past its own next_refresh_at;
// share_cache_state.indexed_at no longer drives refresh.
func (c *shareCacheCrawler) Ensure(deps Deps, uid int, shareID string, force bool) {
	if !shareCacheJobsEnabled(deps) {
		return
	}
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return
	}
	fav, err := deps.Store.ShareFavoriteByShareID(context.Background(), uid, shareID)
	if err != nil {
		return
	}
	c.Start(deps)
	kind := store.CacheJobKindRefresh
	priority := shareCachePriorityTTL
	if force {
		kind = store.CacheJobKindRebuild
		priority = shareCachePriorityInteractive
	} else {
		// A share that was never indexed needs its root queued so the durable
		// frontier can start, even if a synchronous open already wrote the
		// first screen. After that, only the directory's own window matters.
		st, stErr := deps.Store.GetShareCacheState(context.Background(), uid, shareID)
		switch {
		case errors.Is(stErr, store.ErrNotFound), stErr == nil && st.IndexedAt == "":
			priority = shareCachePriorityRoot
		case stErr != nil:
			return
		default:
			dir, err := deps.Store.GetShareCacheDirMeta(context.Background(), uid, shareID, "")
			switch {
			case errors.Is(err, store.ErrNotFound):
				priority = shareCachePriorityRoot
			case err != nil:
				return
			case !dir.Complete || shareCacheDirDue(dir, time.Now()):
				priority = shareCachePriorityRoot
			case !shareFavoriteStatsFresh(fav.StatsAt, time.Now()):
				// The remembered totals have their own one-day window; the job
				// will skip the upstream listing and recount from the cache.
				priority = shareCachePriorityRoot
			default:
				return
			}
		}
		// A share that failed before it ever indexed anything backs off as a
		// whole; a repeated visit must not reset that window. An explicit
		// rebuild bypasses the backoff.
		if !force && !c.dirMayRun(deps, uid, shareID) {
			return
		}
	}
	c.enqueue(deps, store.CacheJob{UID: uid, ShareID: shareID, Kind: kind, Priority: priority})
}

// EnsureStale keeps the old share-level entry point: it queues the root even
// when the share-level index looks fresh, because a directory's own timestamp
// is the sharper staleness signal.
func (c *shareCacheCrawler) EnsureStale(deps Deps, uid int, shareID string) {
	if !shareCacheJobsEnabled(deps) {
		return
	}
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return
	}
	if _, err := deps.Store.ShareFavoriteByShareID(context.Background(), uid, shareID); err != nil {
		return
	}
	c.Start(deps)
	c.enqueue(deps, store.CacheJob{
		UID: uid, ShareID: shareID, Kind: store.CacheJobKindRefresh,
		Priority: shareCachePriorityRoot,
	})
}

// EnsureDir queues exactly one directory. This is the browse path's entry
// point: the page has already been served from cache, so this only hints the
// background queue. The returned job lets a caller that just fetched the
// first pages seed them into the task, so the worker resumes after them.
func (c *shareCacheCrawler) EnsureDir(deps Deps, uid int, shareID, folderID string, priority int) (job store.CacheJob, ok bool) {
	return c.ensureDir(deps, uid, shareID, folderID, priority, nil, store.CacheJobCheckpoint{})
}

// EnsureDirSeeded is EnsureDir with the first pages a synchronous fetch
// already paid for; the worker resumes after them. The seed and the job are
// committed together, so there is no window where a claim skips the staging.
func (c *shareCacheCrawler) EnsureDirSeeded(deps Deps, uid int, shareID, folderID string, priority int, entries []store.ShareCacheEntry, cp store.CacheJobCheckpoint) (job store.CacheJob, ok bool) {
	return c.ensureDir(deps, uid, shareID, folderID, priority, entries, cp)
}

func (c *shareCacheCrawler) ensureDir(deps Deps, uid int, shareID, folderID string, priority int, entries []store.ShareCacheEntry, cp store.CacheJobCheckpoint) (job store.CacheJob, ok bool) {
	if !shareCacheJobsEnabled(deps) {
		return store.CacheJob{}, false
	}
	shareID = strings.TrimSpace(shareID)
	folderID = strings.TrimSpace(folderID)
	if shareID == "" {
		return store.CacheJob{}, false
	}
	if _, err := deps.Store.ShareFavoriteByShareID(context.Background(), uid, shareID); err != nil {
		return store.CacheJob{}, false
	}
	c.Start(deps)
	if !c.dirMayRun(deps, uid, shareID) {
		return store.CacheJob{}, false
	}
	if priority < 0 {
		priority = 0
	}
	if priority > 4 {
		priority = 4
	}
	return c.enqueueSeeded(deps, store.CacheJob{
		UID: uid, ShareID: shareID, FolderID: folderID,
		Kind: store.CacheJobKindRefresh, Priority: priority,
	}, entries, cp)
}

// EnsureLinkDir queues one directory of a share opened through a link (not a
// favourite). Only the directory on screen is finished; the rest of the share
// stays out of the cache, so browsing a public link does not become a crawl.
func (c *shareCacheCrawler) EnsureLinkDir(deps Deps, uid int, shareID, folderID string) (job store.CacheJob, ok bool) {
	return c.ensureLinkDir(deps, uid, shareID, folderID, nil, store.CacheJobCheckpoint{})
}

// EnsureLinkDirSeeded is EnsureLinkDir with the prefetched first pages.
func (c *shareCacheCrawler) EnsureLinkDirSeeded(deps Deps, uid int, shareID, folderID string, entries []store.ShareCacheEntry, cp store.CacheJobCheckpoint) (job store.CacheJob, ok bool) {
	return c.ensureLinkDir(deps, uid, shareID, folderID, entries, cp)
}

func (c *shareCacheCrawler) ensureLinkDir(deps Deps, uid int, shareID, folderID string, entries []store.ShareCacheEntry, cp store.CacheJobCheckpoint) (job store.CacheJob, ok bool) {
	if !shareCacheJobsEnabled(deps) {
		return store.CacheJob{}, false
	}
	shareID = strings.TrimSpace(shareID)
	folderID = strings.TrimSpace(folderID)
	if shareID == "" {
		return store.CacheJob{}, false
	}
	c.Start(deps)
	if !c.dirMayRun(deps, uid, shareID) {
		return store.CacheJob{}, false
	}
	return c.enqueueSeeded(deps, store.CacheJob{
		UID: uid, ShareID: shareID, FolderID: folderID,
		Kind: store.CacheJobKindLink, Priority: shareCachePriorityInteractive,
	}, entries, cp)
}

// EnsureChildren queues the immediate folder children of a directory that was
// just fetched synchronously. The synchronous request only proves that one
// directory; its subfolders still need their own durable tasks.
func (c *shareCacheCrawler) EnsureChildren(deps Deps, uid int, shareID string, entries []store.ShareCacheEntry, priority int) {
	if !shareCacheJobsEnabled(deps) {
		return
	}
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return
	}
	if _, err := deps.Store.ShareFavoriteByShareID(context.Background(), uid, shareID); err != nil {
		return
	}
	c.Start(deps)
	// A queued directory task already expands its children once it settles (a
	// swap, or a skip after recounting totals). Queueing the same children here
	// would let their swaps land before that recount and double count the
	// share's files, so the active task owns expansion.
	if n, err := deps.Store.CountActiveCacheJobs(context.Background(), uid, shareID); err == nil && n > 0 {
		return
	}
	if priority < shareCachePriorityRecent {
		priority = shareCachePriorityRecent
	}
	for _, entry := range entries {
		if entry.Kind != "drive#folder" || entry.ID == "" {
			continue
		}
		c.enqueue(deps, store.CacheJob{
			UID: uid, ShareID: shareID, FolderID: entry.ID,
			Kind: store.CacheJobKindRefresh, Priority: priority,
		})
	}
}

// Resume queues the share for "continue what never finished": complete, fresh
// directories are skipped by the executor, and every skipped directory still
// expands its child folders so missing descendants are discovered.
func (c *shareCacheCrawler) Resume(deps Deps, uid int, shareID string) {
	if !shareCacheJobsEnabled(deps) {
		return
	}
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return
	}
	if _, err := deps.Store.ShareFavoriteByShareID(context.Background(), uid, shareID); err != nil {
		return
	}
	c.Start(deps)
	c.enqueue(deps, store.CacheJob{
		UID: uid, ShareID: shareID, Kind: store.CacheJobKindResume,
		Priority: shareCachePriorityRoot,
	})
}

// EnsureDue queues the directories whose own calibration window has expired.
// It is what the favourites page calls; the response is already written from
// the cache. A share that has never been indexed still gets its root queued so
// the durable frontier can start; everything else is directory-level.
func (c *shareCacheCrawler) EnsureDue(deps Deps, uid int) {
	if !shareCacheJobsEnabled(deps) {
		return
	}
	ctx := context.Background()
	favs, err := deps.Store.ListShareFavorites(ctx, uid)
	if err != nil {
		return
	}
	states := map[string]store.ShareCacheState{}
	if list, err := deps.Store.ListShareCacheStates(ctx, uid); err == nil {
		for _, st := range list {
			states[st.ShareID] = st
		}
	}
	now := time.Now()
	for _, fav := range favs {
		st, ok := states[fav.ShareID]
		if !ok || st.IndexedAt == "" {
			c.Ensure(deps, uid, fav.ShareID, false)
		}
	}

	due, err := deps.Store.ListDueShareCacheDirs(ctx, uid, now, shareCacheEnsureDueLimit)
	if err != nil {
		logShareCacheIssue(deps, "share cache: list due directories", err)
		return
	}
	for _, ref := range due {
		c.enqueue(deps, store.CacheJob{
			UID: uid, ShareID: ref.ShareID, FolderID: ref.FolderID,
			Kind:     store.CacheJobKindRefresh,
			Priority: shareCachePriorityForLayer(ref.Layer),
		})
	}
}

// dirMayRun applies a share-level failure backoff to a stale-directory hint.
// Only a share that has never indexed anything is gated this way: a failure
// that happened before any directory existed is usually an open/auth problem
// for the whole share. Once a share has an index, a failed directory keeps its
// own job backoff and must not stop hints for other directories.
func (c *shareCacheCrawler) dirMayRun(deps Deps, uid int, shareID string) bool {
	st, err := deps.Store.GetShareCacheState(context.Background(), uid, shareID)
	if err != nil {
		return errors.Is(err, store.ErrNotFound)
	}
	if st.Error == "" || st.IndexedAt != "" {
		return true
	}
	at, ok := shareCacheRetryAt(st)
	return !ok || !time.Now().Before(at)
}

func (c *shareCacheCrawler) enqueue(deps Deps, job store.CacheJob) (store.CacheJob, bool) {
	return c.enqueueSeeded(deps, job, nil, store.CacheJobCheckpoint{})
}

// enqueueSeeded queues a directory task and, when entries are given, seeds
// them with the job in one transaction so a worker can never claim the task
// before its checkpoint exists.
func (c *shareCacheCrawler) enqueueSeeded(deps Deps, job store.CacheJob, entries []store.ShareCacheEntry, cp store.CacheJobCheckpoint) (store.CacheJob, bool) {
	key := shareCacheKey(job.UID, job.ShareID)
	c.mu.Lock()
	if c.store == nil {
		c.store = deps.Store
	}
	if _, ok := c.cancels[key]; !ok {
		ctx, cancel := context.WithCancelCause(c.root)
		c.shareCtxs[key] = ctx
		c.cancels[key] = cancel
	}
	c.mu.Unlock()

	queued, err := deps.Store.EnqueueCacheJobWithPages(context.Background(), job, entries, cp)
	if err != nil {
		logShareCacheIssue(deps, "share cache: enqueue directory job", err)
		c.releaseShare(job.UID, job.ShareID)
		return store.CacheJob{}, false
	}
	// A running task upgraded by an explicit rebuild is re-run once with the
	// stronger mode so the rebuild is not lost behind an in-flight refresh.
	if queued.State == store.CacheJobRunning && job.Kind == store.CacheJobKindRebuild {
		c.mu.Lock()
		c.reruns[queued.ID] = job.Kind
		c.mu.Unlock()
	}
	c.wake()
	return queued, true
}

// CancelShare stops every running task of one share and retires its queued
// ones. Writes already staged are discarded by the executor.
func (c *shareCacheCrawler) CancelShare(uid int, shareID string) {
	key := shareCacheKey(uid, shareID)
	c.mu.Lock()
	if cancel, ok := c.cancels[key]; ok {
		cancel(errShareCacheUserCanceled)
	}
	store := c.store
	c.mu.Unlock()
	if store != nil {
		_, _ = store.CancelCacheJobs(context.Background(), uid, shareID)
	}
	c.mu.Lock()
	delete(c.progress, key)
	c.mu.Unlock()
}

// CancelUser stops every task of one user and advances the generation guard,
// so a task that already passed its cancellation check still refuses to write
// after a cache clear.
func (c *shareCacheCrawler) CancelUser(uid int) {
	c.mu.Lock()
	c.generations[uid]++
	prefix := shareCacheKey(uid, "")
	store := c.store
	for key, cancel := range c.cancels {
		if strings.HasPrefix(key, prefix) {
			cancel(errShareCacheUserCanceled)
			delete(c.cancels, key)
			delete(c.shareCtxs, key)
		}
	}
	for key := range c.progress {
		if strings.HasPrefix(key, prefix) {
			delete(c.progress, key)
		}
	}
	c.mu.Unlock()
	if store != nil {
		_, _ = store.CancelCacheJobs(context.Background(), uid, "")
	}
}

// Progress reports one share's live progress. The bool is false when no task
// is running or queued.
func (c *shareCacheCrawler) Progress(uid int, shareID string) (shareCacheProgress, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.progress[shareCacheKey(uid, shareID)]
	return p, ok
}

func (c *shareCacheCrawler) generationChanged(uid int, generation int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generations[uid] != generation
}

func (c *shareCacheCrawler) currentGeneration(uid int) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generations[uid]
}

func (c *shareCacheCrawler) setProgress(uid int, shareID string, fn func(*shareCacheProgress)) {
	key := shareCacheKey(uid, shareID)
	c.mu.Lock()
	p := c.progress[key]
	p.Crawling = true
	fn(&p)
	c.progress[key] = p
	c.mu.Unlock()
}

func (c *shareCacheCrawler) annotationFor(ctx context.Context, deps Deps, uid int, shareID string) shareAnnotations {
	key := shareCacheKey(uid, shareID)
	c.annMu.Lock()
	if cached, ok := c.annotations[key]; ok && time.Since(cached.at) < shareCacheAnnotationTTL {
		c.annMu.Unlock()
		return cached.ann
	}
	c.annMu.Unlock()
	ann := loadShareAnnotations(ctx, deps, uid, shareID)
	c.annMu.Lock()
	c.annotations[key] = cachedShareAnnotations{at: time.Now(), ann: ann}
	c.annMu.Unlock()
	return ann
}
