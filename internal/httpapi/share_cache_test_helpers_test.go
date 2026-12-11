package httpapi

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// crawlShareCache is the test fixture for pre-PR-3 tests: it seeds a share
// root task and runs the durable directory queue inline until the share has no
// claimable task left. It exercises the production executor, so fixtures now
// follow the same staging/swap/checkpoint path a worker does.
func crawlShareCache(ctx context.Context, deps Deps, uid int, shareID string, force bool, report func(folders, entries int64)) error {
	c := deps.ShareCache
	if c == nil {
		c = newShareCacheCrawler()
		deps.ShareCache = c
	}
	// The helper claims jobs itself; stop a worker pool NewMux may have
	// started so two consumers cannot interleave.
	c.Stop()
	c.mu.Lock()
	c.store = deps.Store
	c.mu.Unlock()

	kind := store.CacheJobKindRefresh
	if force {
		kind = store.CacheJobKindRebuild
	}
	if _, err := deps.Store.EnqueueCacheJob(ctx, store.CacheJob{
		UID: uid, ShareID: shareID, FolderID: "", Kind: kind, Priority: 0,
	}); err != nil {
		return err
	}

	var firstErr error
	deadline := time.Now().Add(30 * time.Second)
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("crawl of %s did not settle", shareID)
		}
		jobs, err := deps.Store.ListActiveCacheJobs(ctx, uid, shareID)
		if err != nil {
			return err
		}
		if len(jobs) == 0 {
			break
		}
		claimable := false
		for _, job := range jobs {
			if job.State == store.CacheJobRunning || job.NotBefore.IsZero() || !job.NotBefore.After(time.Now()) {
				claimable = true
				break
			}
		}
		if !claimable {
			// Only backed-off failures remain; that is the settled state the
			// old crawler reported as an error.
			for _, job := range jobs {
				if job.LastError != "" {
					firstErr = errors.New(job.LastError)
					break
				}
			}
			break
		}
		job, ok, err := deps.Store.ClaimCacheJob(ctx, 0, time.Now(), shareCacheJobLease)
		if err != nil {
			return err
		}
		if !ok {
			time.Sleep(time.Millisecond)
			continue
		}
		c.executeJob(ctx, deps, job)
		if updated, err := deps.Store.CacheJobByID(ctx, job.ID); err == nil &&
			updated.State == store.CacheJobPending && updated.LastError != "" && firstErr == nil {
			firstErr = errors.New(updated.LastError)
		}
		if report != nil {
			p, _ := c.Progress(uid, shareID)
			report(p.FoldersDone, p.EntriesDone)
		}
	}
	return firstErr
}

// waitForCrawlerJobIdle waits until the share's durable queue has no pending or
// running task. Used by tests that drive the real worker pool.
func waitForCrawlerJobIdle(t *testing.T, deps Deps, uid int, shareID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		n, err := deps.Store.CountActiveCacheJobs(context.Background(), uid, shareID)
		if err == nil && n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("share %s queue never went idle (active=%d err=%v)", shareID, n, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
