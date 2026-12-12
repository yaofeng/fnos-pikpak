package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

// executeJob runs one claimed directory task to completion, a budget yield, a
// failure or a cancellation. It never panics the worker: every outcome is
// recorded on the job itself.
func (c *shareCacheCrawler) executeJob(ctx context.Context, deps Deps, job store.CacheJob) {
	startedAt := time.Now()
	key := shareCacheKey(job.UID, job.ShareID)

	c.mu.Lock()
	c.shareActive[key]++
	if p, ok := c.progress[key]; ok {
		p.Crawling = true
		c.progress[key] = p
	} else {
		c.progress[key] = shareCacheProgress{Crawling: true}
	}
	c.mu.Unlock()
	defer c.releaseShare(job.UID, job.ShareID)

	shareCtx := c.shareContext(ctx, job.UID, job.ShareID)
	runCtx, cancel := context.WithCancel(shareCtx)
	defer cancel()
	gen := c.currentGeneration(job.UID)
	runCtx = context.WithValue(runCtx, shareCacheGenerationKey{}, func() bool {
		return c.generationChanged(job.UID, gen)
	})

	if err := c.runJob(runCtx, shareCtx, deps, job, startedAt); err != nil {
		logShareCacheIssue(deps, "share cache: execute "+cacheJobLogName(job), err)
	}

	// A rebuild that arrived while this task was running gets one fresh run.
	c.mu.Lock()
	rerun, ok := c.reruns[job.ID]
	delete(c.reruns, job.ID)
	c.mu.Unlock()
	if ok && shareCtx.Err() == nil {
		c.enqueue(deps, store.CacheJob{
			UID: job.UID, ShareID: job.ShareID, FolderID: job.FolderID,
			Kind: rerun, Priority: shareCachePriorityInteractive,
		})
	}
}

func cacheJobLogName(job store.CacheJob) string {
	return fmt.Sprintf("job %d (%s/%s/%s)", job.ID, job.ShareID, job.FolderID, job.Kind)
}

// shareCacheStagePage writes one page and its checkpoint. It is a variable so
// tests can inject a shutdown in the middle of that write; production always
// calls the store.
var shareCacheStagePage = func(ctx context.Context, deps Deps, job store.CacheJob, entries []store.ShareCacheEntry, cp store.CacheJobCheckpoint) error {
	return deps.Store.StageCacheJobPage(ctx, job, entries, cp)
}

// runJob is the directory executor. Its durable contract: a page is staged
// and its checkpoint committed together; the directory is replaced in one
// transaction only after the last page; failures and cancellations remove the
// staged copy and leave the previous snapshot readable.
func (c *shareCacheCrawler) runJob(ctx context.Context, shareCtx context.Context, deps Deps, job store.CacheJob, startedAt time.Time) error {
	if err := shareCacheCheck(ctx); err != nil {
		c.abortJob(ctx, deps, job, job.Checkpoint, startedAt, 0, shareCtx)
		return nil
	}

	linkJob := job.Kind == store.CacheJobKindLink
	var (
		fav store.ShareFavorite
		err error
	)
	if !linkJob {
		fav, err = deps.Store.ShareFavoriteByShareID(ctx, job.UID, job.ShareID)
		if errors.Is(err, store.ErrNotFound) {
			// The favourite was deleted while the task waited; no late write may
			// repopulate its cache.
			c.cancelJob(deps, job)
			return nil
		}
		if err != nil {
			return c.failJob(ctx, shareCtx, deps, job, err, startedAt, job.Checkpoint, 0)
		}
	}

	client, err := deps.Sessions.ClientForAccount(ctx, job.UID, "")
	if err != nil {
		return c.failJob(ctx, shareCtx, deps, job, err, startedAt, job.Checkpoint, 0)
	}
	acctID := defaultAccountID(ctx, deps, job.UID)

	token, cached := "", false
	if deps.ShareSessions != nil {
		token, _, cached = deps.ShareSessions.get(job.UID, acctID, job.ShareID, time.Now())
	}
	var opened *pikpak.ShareInfo
	if !cached {
		code := fav.PassCode
		if code == "" && fav.ID != 0 {
			if saved, err := deps.Store.SharePassCode(ctx, job.UID, job.ShareID); err == nil {
				code = saved
			}
		}
		info, openErr := client.GetShare(ctx, job.ShareID, code)
		if openErr != nil {
			return c.failJob(ctx, shareCtx, deps, job, openErr, startedAt, job.Checkpoint, 0)
		}
		token = info.PassCodeToken
		if deps.ShareSessions != nil {
			deps.ShareSessions.put(job.UID, acctID, job.ShareID, token, code, time.Now())
		}
		opened = &info
		// A link job has no favourite row to carry the share's metadata; the
		// next open of the share refreshes it in place.
		if !linkJob {
			if info.Title != "" {
				fav.Title = info.Title
			}
			if info.Owner != "" {
				fav.OwnerName = info.Owner
			}
			_ = deps.Store.UpdateShareFavoriteMeta(ctx, job.UID, fav.ID, store.ShareFavoriteMeta{
				OwnerName:      info.Owner,
				OwnerAvatar:    info.Avatar,
				ShareCreatedAt: info.CreatedAt,
				ExpireAt:       info.ExpireAt,
				// -1 means "leave the remembered totals alone": opening a share
				// must not reset a previous crawl's count to zero.
				FileCount: -1,
				TotalSize: -1,
			})
		}
	}

	// A complete directory whose own next_refresh_at is still in the future
	// needs no upstream call. Resume and refresh both honour this; a rebuild
	// does not.
	if job.Kind != store.CacheJobKindRebuild && !job.Started() {
		dir, entries, dirErr := deps.Store.GetShareCacheDir(ctx, job.UID, job.ShareID, job.FolderID)
		if dirErr == nil && dir.Complete && !shareCacheDirDue(dir, time.Now()) {
			if err := deps.Store.FinishCacheJobNoop(ctx, job, startedAt, "skipped"); err != nil {
				return err
			}
			// A first browse can complete the root before the favourite has
			// ever been counted, and a remembered total is only trusted for a
			// day. Count before expanding children so their swaps cannot race
			// this recount.
			if !linkJob && job.FolderID == "" && !shareFavoriteStatsFresh(fav.StatsAt, time.Now()) {
				if err := deps.Store.RecalculateShareFavoriteStats(ctx, job.UID, job.ShareID); err != nil {
					logShareCacheIssue(deps, "share cache: count totals after root skip", err)
				}
			}
			if job.Kind != store.CacheJobKindLink {
				c.expandChildren(deps, job, entries)
			}
			return nil
		}
	}

	cp := job.Checkpoint
	// committed is the last checkpoint a store write actually committed. The
	// working cp advances before the staging write, so a shutdown that rolls
	// that write back must release committed, never cp: otherwise the resume
	// would start after a page whose rows never landed.
	committed := cp
	if cp.PagesDone == 0 && cp.PageToken == "" {
		// Staging without a checkpoint must never happen (they commit
		// together); if it does, trust the checkpoint and clear the orphans.
		if n, err := deps.Store.CacheJobStageCount(ctx, job.ID); err == nil && n > 0 {
			if err := deps.Store.ResetCacheJobStage(ctx, job.ID, store.CacheJobCheckpoint{}); err != nil {
				return c.failJob(ctx, shareCtx, deps, job, err, startedAt, cp, 0)
			}
		}
	}

	annotations := c.annotationFor(ctx, deps, job.UID, job.ShareID)
	claimPages := 0
	claimStart := time.Now()

	// The open response is the root's first page when it can be trusted; using
	// it saves a listing call and seeds title/owner at the same time.
	if opened != nil && job.FolderID == "" && cp.PagesDone == 0 && cp.PageToken == "" && shareOpenComplete(*opened) {
		entries := shareAnnotationEntries(job.FolderID, opened.Files, annotations)
		cp.PageToken = opened.NextPageToken
		cp.PagesDone = 1
		cp.EntriesDone = len(entries)
		claimPages++
		if err := shareCacheStagePage(ctx, deps, job, entries, cp); err != nil {
			if errors.Is(err, store.ErrCacheJobCanceled) {
				c.cancelJob(deps, job)
				return nil
			}
			return c.failJob(ctx, shareCtx, deps, job, fmt.Errorf("stage open page: %w", err), startedAt, committed, claimPages)
		}
		committed = cp
		c.reportProgress(job, cp)
		if opened.NextPageToken == "" {
			return c.completeJob(ctx, shareCtx, deps, job, fav, cp, startedAt, claimPages)
		}
	}

	for {
		if err := shareCacheCheck(ctx); err != nil {
			c.abortJob(ctx, deps, job, cp, startedAt, claimPages, shareCtx)
			return nil
		}
		if claimPages >= shareCacheClaimPages || time.Since(claimStart) >= shareCacheClaimBudget {
			return c.yieldJob(deps, job, cp, startedAt, claimPages)
		}
		if err := c.waitForInteractive(ctx, job.Priority); err != nil {
			c.abortJob(ctx, deps, job, cp, startedAt, claimPages, shareCtx)
			return nil
		}
		if c.rate != nil {
			if err := c.rate.wait(ctx); err != nil {
				c.abortJob(ctx, deps, job, cp, startedAt, claimPages, shareCtx)
				return nil
			}
		}
		release, err := c.acquirePageSlot(ctx, acctID)
		if err != nil {
			c.abortJob(ctx, deps, job, cp, startedAt, claimPages, shareCtx)
			return nil
		}
		page, listErr := client.ListShareFiles(ctx, job.ShareID, job.FolderID, token, cp.PageToken)
		release()
		if listErr != nil {
			// A clear/delete cancels the request context; that must retire the
			// task, not record an upstream failure.
			if err := shareCacheCheck(ctx); err != nil {
				c.abortJob(ctx, deps, job, cp, startedAt, claimPages, shareCtx)
				return nil
			}
			if cp.PageToken != "" && !cp.Restarted && isStalePageTokenError(listErr) {
				// The upstream forgot the cursor; the directory has to be
				// walked again from its first page. Once per task.
				cp = store.CacheJobCheckpoint{Restarted: true}
				if err := deps.Store.ResetCacheJobStage(ctx, job.ID, cp); err != nil {
					return c.failJob(ctx, shareCtx, deps, job, err, startedAt, committed, claimPages)
				}
				committed = cp
				claimPages = 0
				continue
			}
			return c.failJob(ctx, shareCtx, deps, job, listErr, startedAt, cp, claimPages)
		}

		entries := shareAnnotationEntries(job.FolderID, page.Items, annotations)
		cp.PageToken = page.NextPageToken
		cp.PagesDone++
		cp.EntriesDone += len(entries)
		claimPages++
		if err := shareCacheStagePage(ctx, deps, job, entries, cp); err != nil {
			if errors.Is(err, store.ErrCacheJobCanceled) {
				c.cancelJob(deps, job)
				return nil
			}
			return c.failJob(ctx, shareCtx, deps, job, fmt.Errorf("stage page: %w", err), startedAt, committed, claimPages)
		}
		committed = cp
		c.reportProgress(job, cp)
		if page.NextPageToken == "" {
			return c.completeJob(ctx, shareCtx, deps, job, fav, cp, startedAt, claimPages)
		}
	}
}

func (c *shareCacheCrawler) completeJob(ctx context.Context, shareCtx context.Context, deps Deps, job store.CacheJob, fav store.ShareFavorite, cp store.CacheJobCheckpoint, startedAt time.Time, pages int) error {
	if err := shareCacheCheck(ctx); err != nil {
		c.abortJob(ctx, deps, job, cp, startedAt, pages, shareCtx)
		return nil
	}
	// The canonical hash of the staged listing is what turns a re-crawl that
	// found nothing new into a stamps-only calibration instead of a full row
	// rewrite. An empty listing hashes like any other snapshot.
	staged, err := deps.Store.CacheJobStageEntries(ctx, job.ID)
	if err != nil {
		return c.failJob(ctx, shareCtx, deps, job, fmt.Errorf("read staged directory: %w", err), startedAt, cp, pages)
	}
	swap, err := deps.Store.CompleteCacheDirJob(ctx, job, time.Now(), dirContentHash(staged),
		job.FolderID == "", fav.Title, fav.OwnerName, startedAt, pages)
	if err != nil {
		if errors.Is(err, store.ErrCacheJobCanceled) {
			c.cancelJob(deps, job)
			return nil
		}
		return c.failJob(ctx, shareCtx, deps, job, err, startedAt, cp, pages)
	}
	c.setProgress(job.UID, job.ShareID, func(p *shareCacheProgress) {
		p.FoldersDone++
		p.EntriesDone = int64(cp.EntriesDone)
	})
	if job.Kind == store.CacheJobKindLink {
		// A link-opened directory is indexed for browsing, not as the root of a
		// whole-share crawl: expanding children would cache a share the user
		// never saved.
		return nil
	}
	if swap.Unchanged {
		// Nothing under this directory changed, so its child list, favourite
		// totals and version are all still correct. The audit trail already
		// records the calibration pass.
		return nil
	}
	// Settle the favourite totals before expanding children: a child swap that
	// lands first would be counted twice if the root then recounted the cache.
	if job.FolderID == "" {
		// The root is where a crawl starts, so its completion is the point to
		// rebuild the remembered total from the cache rather than trust a
		// delta against an older snapshot.
		if err := deps.Store.RecalculateShareFavoriteStats(context.Background(), job.UID, job.ShareID); err != nil {
			logShareCacheIssue(deps, "share cache: recalculate favourite totals", err)
		}
	} else if err := deps.Store.AddShareFavoriteStats(context.Background(), job.UID, job.ShareID,
		swap.NewFiles-swap.OldFiles, swap.NewSize-swap.OldSize); err != nil {
		logShareCacheIssue(deps, "share cache: update favourite totals", err)
	}
	// Read the just-swapped rows from the store rather than only the current
	// page: after a resume this job never saw the pages staged before it.
	if _, entries, err := deps.Store.GetShareCacheDir(context.Background(), job.UID, job.ShareID, job.FolderID); err == nil {
		c.expandChildren(deps, job, entries)
	}
	return nil
}

// expandChildren queues the folder entries of a completed (or freshly skipped)
// directory. Each child is its own directory task, which is what removes the
// whole-share BFS: a depth-first crawl becomes a durable frontier.
func (c *shareCacheCrawler) expandChildren(deps Deps, parent store.CacheJob, entries []store.ShareCacheEntry) {
	kind := parent.Kind
	if kind != store.CacheJobKindRebuild {
		kind = store.CacheJobKindRefresh
	}
	if parent.Kind == store.CacheJobKindResume {
		kind = store.CacheJobKindResume
	}
	priority := shareCacheChildPriority(parent.Priority)
	for _, entry := range entries {
		if entry.Kind != "drive#folder" || entry.ID == "" || entry.ID == parent.FolderID {
			continue
		}
		// A resume must walk through fresh directories to discover missing
		// descendants; each skipped directory expands its own children. A
		// normal refresh stops at fresh subtrees to avoid a job flood.
		if kind == store.CacheJobKindRefresh {
			dir, _, err := deps.Store.GetShareCacheDir(context.Background(), parent.UID, parent.ShareID, entry.ID)
			if err == nil && dir.Complete && !shareCacheDirDue(dir, time.Now()) {
				continue
			}
		}
		c.enqueue(deps, store.CacheJob{
			UID: parent.UID, ShareID: parent.ShareID, FolderID: entry.ID,
			Kind: kind, Priority: priority,
		})
	}
}

func shareCacheChildPriority(parent int) int {
	switch {
	case parent <= shareCachePriorityInteractive:
		return shareCachePriorityRoot
	case parent >= shareCachePriorityTTL:
		return shareCachePriorityTTL
	default:
		return parent + 1
	}
}

func (c *shareCacheCrawler) reportProgress(job store.CacheJob, cp store.CacheJobCheckpoint) {
	c.setProgress(job.UID, job.ShareID, func(p *shareCacheProgress) {
		if int64(cp.EntriesDone) > p.EntriesDone {
			p.EntriesDone = int64(cp.EntriesDone)
		}
	})
}

// cacheStopKind is why a task stopped before finishing. It decides whether the
// stop is a cancellation to retire, a shutdown to resume, or a real failure.
type cacheStopKind int

const (
	cacheStopNone cacheStopKind = iota
	cacheStopUser
	cacheStopShutdown
	cacheStopDeadline
)

// cacheStopReason reads the cancellation causes the scheduler attached, then
// the execution context and its generation guard. A share context canceled for
// an unknown reason is treated as a user cancellation: never record a late
// failure once the share's lifecycle has moved on.
func cacheStopReason(ctx context.Context, shareCtx context.Context) cacheStopKind {
	switch context.Cause(shareCtx) {
	case errShareCacheUserCanceled, errShareCacheShareReleased:
		return cacheStopUser
	case errShareCacheStopped:
		return cacheStopShutdown
	}
	if shareCtx.Err() != nil {
		return cacheStopUser
	}
	if ctx.Err() == context.DeadlineExceeded {
		return cacheStopDeadline
	}
	if ctx.Err() != nil {
		return cacheStopUser
	}
	if changed, ok := ctx.Value(shareCacheGenerationKey{}).(func() bool); ok && changed() {
		return cacheStopUser
	}
	return cacheStopNone
}

// abortJob decides between a user cancellation (retire the task, discard the
// staging) and a worker shutdown (return it to the queue with its checkpoint
// so the next process resumes it).
func (c *shareCacheCrawler) abortJob(ctx context.Context, deps Deps, job store.CacheJob, cp store.CacheJobCheckpoint, startedAt time.Time, pages int, shareCtx context.Context) {
	if cacheStopReason(ctx, shareCtx) == cacheStopUser {
		c.cancelJob(deps, job)
		return
	}
	if err := c.releaseJob(deps, job, cp, startedAt, pages, "stopped"); err != nil {
		logShareCacheIssue(deps, "share cache: release interrupted job", err)
	}
}

func (c *shareCacheCrawler) yieldJob(deps Deps, job store.CacheJob, cp store.CacheJobCheckpoint, startedAt time.Time, pages int) error {
	return c.releaseJob(deps, job, cp, startedAt, pages, "yielded")
}

func (c *shareCacheCrawler) releaseJob(deps Deps, job store.CacheJob, cp store.CacheJobCheckpoint, startedAt time.Time, pages int, outcome string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return deps.Store.ReleaseCacheJob(ctx, job, cp, startedAt, pages, cp.EntriesDone, outcome)
}

// failJob records a task's terminal state. A cancellation or shutdown is not a
// failure: the task is retired (user clear) or returned to the queue with its
// checkpoint (shutdown). Only a live context reaches the failure policy.
func (c *shareCacheCrawler) failJob(ctx context.Context, shareCtx context.Context, deps Deps, job store.CacheJob, cause error, startedAt time.Time, cp store.CacheJobCheckpoint, pages int) error {
	switch cacheStopReason(ctx, shareCtx) {
	case cacheStopUser:
		c.cancelJob(deps, job)
		return nil
	case cacheStopShutdown, cacheStopDeadline:
		return c.releaseJob(deps, job, cp, startedAt, pages, "stopped")
	}
	kind, wait := shareCacheFailurePolicy(cause)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := deps.Store.FailCacheDirJob(ctx, job, string(kind), shareCacheErrText(cause),
		time.Now().Add(wait), startedAt, pages, cp.EntriesDone); err != nil {
		return fmt.Errorf("record failure: %w", err)
	}
	logShareCacheFailure(deps, job, string(kind), cause)
	return nil
}

// logShareCacheFailure leaves one structured line per recorded failure. The
// database state is still authoritative; this is what makes a failure
// explainable from the process log alone.
func logShareCacheFailure(deps Deps, job store.CacheJob, kind string, cause error) {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Warn("share cache: directory job failed",
		"job_id", job.ID,
		"share_id", job.ShareID,
		"folder_id", job.FolderID,
		"kind", job.Kind,
		"error_kind", kind,
		"error", shareCacheErrText(cause),
	)
}

func (c *shareCacheCrawler) cancelJob(deps Deps, job store.CacheJob) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = deps.Store.CancelCacheJob(ctx, job.ID)
}

// isStalePageTokenError recognises an expired continuation cursor. Any 400 or
// 404 on a page beyond the first is treated as one: the safe response is to
// restart that directory once, which the caller bounds with Restarted.
func isStalePageTokenError(err error) bool {
	var apiErr *pikpak.APIError
	if errors.As(err, &apiErr) {
		if apiErr.HTTPStatus() == 400 || apiErr.HTTPStatus() == 404 {
			return true
		}
	}
	return strings.Contains(strings.ToLower(err.Error()), "page_token")
}
