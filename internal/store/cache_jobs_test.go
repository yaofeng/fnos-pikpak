package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func mustEnqueueJob(t *testing.T, s *Store, job CacheJob) CacheJob {
	t.Helper()
	out, err := s.EnqueueCacheJob(context.Background(), job)
	if err != nil {
		t.Fatalf("enqueue %+v: %v", job, err)
	}
	return out
}

func TestCacheJobsEnqueueDeduplicatesAndUpgrades(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	first := mustEnqueueJob(t, s, CacheJob{
		UID: 1000, ShareID: "S1", FolderID: "", Kind: CacheJobKindRefresh, Priority: 3,
	})
	second := mustEnqueueJob(t, s, CacheJob{
		UID: 1000, ShareID: "S1", FolderID: "", Kind: CacheJobKindRebuild, Priority: 0,
	})
	if second.ID != first.ID {
		t.Fatalf("a repeated trigger created a second job: %d vs %d", first.ID, second.ID)
	}
	if second.Kind != CacheJobKindRebuild {
		t.Fatalf("kind = %q, want rebuild", second.Kind)
	}
	if second.Priority != 0 {
		t.Fatalf("priority = %d, want 0", second.Priority)
	}
	var n int
	if err := s.cache.read.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM cache_jobs WHERE state IN ('pending','running')`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("active jobs = %d, want 1", n)
	}

	// A weaker repeat must not downgrade the queued rebuild.
	third := mustEnqueueJob(t, s, CacheJob{
		UID: 1000, ShareID: "S1", FolderID: "", Kind: CacheJobKindRefresh, Priority: 4,
	})
	if third.Kind != CacheJobKindRebuild || third.Priority != 0 {
		t.Fatalf("downgraded job = %+v", third)
	}

	// A different directory is a different task.
	other := mustEnqueueJob(t, s, CacheJob{
		UID: 1000, ShareID: "S1", FolderID: "A", Kind: CacheJobKindRefresh, Priority: 2,
	})
	if other.ID == first.ID {
		t.Fatal("a different folder was merged into the root job")
	}
}

func TestCacheJobsClaimRotatesUsers(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	for _, job := range []CacheJob{
		{UID: 1000, ShareID: "S1", FolderID: "a", Priority: 3},
		{UID: 1000, ShareID: "S1", FolderID: "b", Priority: 1},
		{UID: 1001, ShareID: "S2", FolderID: "", Priority: 3},
		{UID: 1002, ShareID: "S3", FolderID: "", Priority: 3},
	} {
		mustEnqueueJob(t, s, job)
	}
	cursor := 0
	var order []int
	var firstFolder string
	for i := 0; i < 4; i++ {
		job, ok, err := s.ClaimCacheJob(ctx, cursor, now, time.Minute)
		if err != nil || !ok {
			t.Fatalf("claim %d: ok=%v err=%v", i, ok, err)
		}
		if i == 0 {
			firstFolder = job.FolderID
		}
		order = append(order, job.UID)
		cursor = job.UID
	}
	if want := []int{1000, 1001, 1002, 1000}; !equalInts(order, want) {
		t.Fatalf("claim order = %v, want %v", order, want)
	}
	// Within the first user's turn, the P1 folder must beat the P3 folder.
	if firstFolder != "b" {
		t.Fatalf("first claim folder = %q, want the P1 folder b", firstFolder)
	}
	if _, ok, err := s.ClaimCacheJob(ctx, cursor, now, time.Minute); err != nil || ok {
		t.Fatalf("claim past the queue = ok=%v err=%v, want none", ok, err)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestCacheJobsLeaseRecoveryKeepsCheckpoint(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	job := mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "", Priority: 1})
	claimed, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok || claimed.ID != job.ID {
		t.Fatalf("claim: ok=%v err=%v job=%+v", ok, err, claimed)
	}
	cp := CacheJobCheckpoint{PageToken: "p2", PagesDone: 1, EntriesDone: 7}
	if err := s.StageCacheJobPage(ctx, claimed, []ShareCacheEntry{
		{ID: "f1", Name: "a.bin", Kind: "drive#file"},
	}, cp); err != nil {
		t.Fatalf("stage: %v", err)
	}

	// Inside the lease the job is not requeued.
	if n, err := s.RequeueExpiredCacheJobs(ctx, now.Add(30*time.Second)); err != nil || n != 0 {
		t.Fatalf("early requeue = %d err=%v, want 0", n, err)
	}
	if n, err := s.RequeueExpiredCacheJobs(ctx, now.Add(2*time.Minute)); err != nil || n != 1 {
		t.Fatalf("expired requeue = %d err=%v, want 1", n, err)
	}
	reclaimed, ok, err := s.ClaimCacheJob(ctx, 0, now.Add(2*time.Minute), time.Minute)
	if err != nil || !ok {
		t.Fatalf("reclaim: ok=%v err=%v", ok, err)
	}
	if reclaimed.Checkpoint.PageToken != "p2" || reclaimed.Checkpoint.PagesDone != 1 {
		t.Fatalf("checkpoint after recovery = %+v", reclaimed.Checkpoint)
	}
	if staged, err := s.CacheJobStageCount(ctx, job.ID); err != nil || staged != 1 {
		t.Fatalf("staged rows after recovery = %d err=%v, want 1", staged, err)
	}
}

func TestCacheJobStageCompleteSwapsAndMaintainsCounts(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "", Kind: CacheJobKindRefresh, Priority: 1})
	job, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	cp := CacheJobCheckpoint{PageToken: "p2", PagesDone: 1, EntriesDone: 2}
	if err := s.StageCacheJobPage(ctx, job, []ShareCacheEntry{
		{ID: "a", Name: "a.bin", Kind: "drive#file", Size: 1},
		{ID: "d", Name: "Dir", Kind: "drive#folder"},
	}, cp); err != nil {
		t.Fatalf("stage page 1: %v", err)
	}

	// A second claim after a lease loss must continue from p2, not page one.
	if err := s.ReleaseCacheJob(ctx, job, cp, now, 1, 2, "yielded"); err != nil {
		t.Fatalf("release: %v", err)
	}
	job2, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("reclaim: ok=%v err=%v", ok, err)
	}
	if job2.Checkpoint.PageToken != "p2" {
		t.Fatalf("checkpoint = %+v, want p2", job2.Checkpoint)
	}
	cp2 := CacheJobCheckpoint{PagesDone: 2, EntriesDone: 3}
	if err := s.StageCacheJobPage(ctx, job2, []ShareCacheEntry{
		{ID: "b", Name: "b.bin", Kind: "drive#file", Size: 2},
	}, cp2); err != nil {
		t.Fatalf("stage page 2: %v", err)
	}
	swap, err := s.CompleteCacheDirJob(ctx, job2, now, "", true, "标题", "张三", now, 2)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if swap.FolderExisted || swap.NewEntries != 3 {
		t.Fatalf("swap = %+v", swap)
	}

	dir, rows, err := s.GetShareCacheDir(ctx, 1000, "S1", "")
	if err != nil {
		t.Fatalf("get dir: %v", err)
	}
	if !dir.Complete || len(rows) != 3 {
		t.Fatalf("dir = %+v rows=%d", dir, len(rows))
	}
	if n, err := s.CacheJobStageCount(ctx, job.ID); err != nil || n != 0 {
		t.Fatalf("stage rows after swap = %d err=%v", n, err)
	}
	done, err := s.CacheJobByID(ctx, job.ID)
	if err != nil || done.State != CacheJobDone {
		t.Fatalf("job after swap = %+v err=%v", done, err)
	}
	shares, dirs, entries, err := s.CountShareCache(ctx, 1000)
	if err != nil || shares != 1 || dirs != 1 || entries != 3 {
		t.Fatalf("counts = %d/%d/%d err=%v, want 1/1/3", shares, dirs, entries, err)
	}

	// A second refresh replacing the directory adjusts entries by the delta
	// and leaves dirs at one.
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "", Kind: CacheJobKindRefresh, Priority: 1})
	job3, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim 3: ok=%v err=%v", ok, err)
	}
	if err := s.StageCacheJobPage(ctx, job3, []ShareCacheEntry{
		{ID: "a", Name: "a.bin", Kind: "drive#file", Size: 1},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage refresh: %v", err)
	}
	if _, err := s.CompleteCacheDirJob(ctx, job3, now, "", true, "", "", now, 1); err != nil {
		t.Fatalf("complete refresh: %v", err)
	}
	shares, dirs, entries, err = s.CountShareCache(ctx, 1000)
	if err != nil || shares != 1 || dirs != 1 || entries != 1 {
		t.Fatalf("counts after refresh = %d/%d/%d err=%v, want 1/1/1", shares, dirs, entries, err)
	}
}

// A synchronous first browse writes the directory row before any job runs.
// The job's swap then finds the directory existing but the share-state row
// missing; the new state row must still count that directory.
func TestCacheJobSwapStartsCountsWhenDirPredatesState(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "", now.Add(-time.Hour), true,
		[]ShareCacheEntry{{ID: "old", Name: "old.bin", Kind: "drive#file"}}); err != nil {
		t.Fatalf("seed browse: %v", err)
	}
	if _, _, _, err := s.CountShareCache(ctx, 1000); err != nil {
		t.Fatalf("count before: %v", err)
	}
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "", Kind: CacheJobKindRefresh, Priority: 0})
	job, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := s.StageCacheJobPage(ctx, job, []ShareCacheEntry{
		{ID: "new", Name: "new.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if _, err := s.CompleteCacheDirJob(ctx, job, now, "", true, "", "", now, 1); err != nil {
		t.Fatalf("complete: %v", err)
	}
	_, dirs, entries, err := s.CountShareCache(ctx, 1000)
	if err != nil || dirs != 1 || entries != 1 {
		t.Fatalf("counts = dirs %d entries %d err=%v, want 1/1", dirs, entries, err)
	}
}

func TestCacheJobsCancelDeletesStagedPages(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "", Priority: 0})
	job, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := s.StageCacheJobPage(ctx, job, []ShareCacheEntry{
		{ID: "f", Name: "f.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if err := s.ReleaseCacheJob(ctx, job, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}, now, 1, 1, "yielded"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if n, err := s.CancelCacheJobs(ctx, 1000, "S1"); err != nil || n != 1 {
		t.Fatalf("cancel = %d err=%v, want 1", n, err)
	}
	if n, err := s.CacheJobStageCount(ctx, job.ID); err != nil || n != 0 {
		t.Fatalf("stage after cancel = %d err=%v, want 0", n, err)
	}
	canceled, err := s.CacheJobByID(ctx, job.ID)
	if err != nil || canceled.State != CacheJobCanceled {
		t.Fatalf("job after cancel = %+v err=%v", canceled, err)
	}
}

func TestCacheJobFailureIsIsolatedAndKeepsOldSnapshot(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	// Seed A's old snapshot through the same path synchronous routes use.
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "A", now.Add(-time.Hour), true,
		[]ShareCacheEntry{{ID: "old", ParentID: "A", Name: "old.bin", Kind: "drive#file"}}); err != nil {
		t.Fatalf("seed A: %v", err)
	}
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "A", Priority: 0})
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "B", Priority: 2})
	jobA, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim A: %v %v", ok, err)
	}
	if jobA.FolderID != "A" {
		t.Fatalf("first claim = %q, want A", jobA.FolderID)
	}
	if err := s.StageCacheJobPage(ctx, jobA, []ShareCacheEntry{
		{ID: "partial", Name: "partial.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage A: %v", err)
	}
	next := now.Add(30 * time.Minute)
	if err := s.FailCacheDirJob(ctx, jobA, "server", "boom", next, now, 1, 1); err != nil {
		t.Fatalf("fail A: %v", err)
	}
	if n, err := s.CacheJobStageCount(ctx, jobA.ID); err != nil || n != 0 {
		t.Fatalf("stage after failure = %d err=%v", n, err)
	}
	dirA, rowsA, err := s.GetShareCacheDir(ctx, 1000, "S1", "A")
	if err != nil || !dirA.Complete || len(rowsA) != 1 || rowsA[0].ID != "old" {
		t.Fatalf("old snapshot A = %+v rows=%+v err=%v", dirA, rowsA, err)
	}
	state, err := s.GetShareCacheState(ctx, 1000, "S1")
	if err != nil || state.ErrorKind != "server" || state.Error == "" {
		t.Fatalf("state after failure = %+v err=%v", state, err)
	}

	// A is backed off, so the next claim is B and its completion is unaffected.
	jobB, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok || jobB.FolderID != "B" {
		t.Fatalf("claim B = %+v ok=%v err=%v", jobB, ok, err)
	}
	if err := s.StageCacheJobPage(ctx, jobB, []ShareCacheEntry{
		{ID: "b1", Name: "b.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage B: %v", err)
	}
	if _, err := s.CompleteCacheDirJob(ctx, jobB, now, "", false, "", "", now, 1); err != nil {
		t.Fatalf("complete B: %v", err)
	}
	dirB, rowsB, err := s.GetShareCacheDir(ctx, 1000, "S1", "B")
	if err != nil || !dirB.Complete || len(rowsB) != 1 {
		t.Fatalf("B = %+v rows=%+v err=%v", dirB, rowsB, err)
	}
	// A failure is not due again before its backoff.
	if job, ok, _ := s.ClaimCacheJob(ctx, 0, now.Add(time.Minute), time.Minute); ok && job.FolderID == "A" {
		t.Fatalf("A was retried before its backoff: %+v", job)
	}
	// Counts: A's old snapshot + B's fresh rows, and A's swap never happened.
	shares, dirs, entries, err := s.CountShareCache(ctx, 1000)
	if err != nil || shares != 0 || dirs != 2 || entries != 2 {
		t.Fatalf("counts = %d/%d/%d err=%v, want 0/2/2", shares, dirs, entries, err)
	}
}

// A sibling directory's success must not clear the share-level failure; only
// the failed directory's own successful retry does.
func TestShareCacheFailureSurvivesSiblingSuccessAndClearsOnRecovery(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "A", Priority: 0})
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "B", Priority: 1})

	failA := func() {
		job, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
		if err != nil || !ok || job.FolderID != "A" {
			t.Fatalf("claim A: %+v ok=%v err=%v", job, ok, err)
		}
		if err := s.StageCacheJobPage(ctx, job, []ShareCacheEntry{
			{ID: "a-part", ParentID: "A", Name: "a.bin", Kind: "drive#file"},
		}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
			t.Fatalf("stage A: %v", err)
		}
		if err := s.FailCacheDirJob(ctx, job, "server", "boom", now.Add(time.Hour), now, 1, 1); err != nil {
			t.Fatalf("fail A: %v", err)
		}
	}
	failA()

	// B completes while A is still failing: the share still has a failure.
	jobB, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok || jobB.FolderID != "B" {
		t.Fatalf("claim B: %+v ok=%v err=%v", jobB, ok, err)
	}
	if err := s.StageCacheJobPage(ctx, jobB, []ShareCacheEntry{
		{ID: "b1", ParentID: "B", Name: "b.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage B: %v", err)
	}
	if _, err := s.CompleteCacheDirJob(ctx, jobB, now, "", false, "", "", now, 1); err != nil {
		t.Fatalf("complete B: %v", err)
	}
	state, err := s.GetShareCacheState(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.Error != "boom" || state.ErrorKind != "server" {
		t.Fatalf("state after sibling success = %q/%q, want the failure kept", state.ErrorKind, state.Error)
	}

	// A's retry succeeds: now the share has no failed directory left.
	jobA2, ok, err := s.ClaimCacheJob(ctx, 0, now.Add(2*time.Hour), time.Minute)
	if err != nil || !ok || jobA2.FolderID != "A" {
		t.Fatalf("reclaim A: %+v ok=%v err=%v", jobA2, ok, err)
	}
	if err := s.StageCacheJobPage(ctx, jobA2, []ShareCacheEntry{
		{ID: "a1", ParentID: "A", Name: "a.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("restage A: %v", err)
	}
	if _, err := s.CompleteCacheDirJob(ctx, jobA2, now, "", false, "", "", now, 1); err != nil {
		t.Fatalf("complete A: %v", err)
	}
	state, err = s.GetShareCacheState(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("state after recovery: %v", err)
	}
	if state.Error != "" || state.ErrorKind != "" {
		t.Fatalf("state after recovery = %q/%q, want cleared", state.ErrorKind, state.Error)
	}
}

// One recovered directory is not enough: the share-level error must survive
// until the last failed directory recovers.
func TestShareCacheFailureKeepsErrorWhileAnotherDirStillFailing(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "A", Priority: 0})
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "B", Priority: 1})

	fail := func(folder string) {
		job, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
		if err != nil || !ok || job.FolderID != folder {
			t.Fatalf("claim %s: %+v ok=%v err=%v", folder, job, ok, err)
		}
		if err := s.StageCacheJobPage(ctx, job, []ShareCacheEntry{
			{ID: folder + "-part", ParentID: folder, Name: folder + ".bin", Kind: "drive#file"},
		}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
			t.Fatalf("stage %s: %v", folder, err)
		}
		if err := s.FailCacheDirJob(ctx, job, "server", "boom", now.Add(time.Hour), now, 1, 1); err != nil {
			t.Fatalf("fail %s: %v", folder, err)
		}
	}
	fail("A")
	fail("B")

	complete := func(folder string, at time.Time) {
		job, ok, err := s.ClaimCacheJob(ctx, 0, at, time.Minute)
		if err != nil || !ok || job.FolderID != folder {
			t.Fatalf("reclaim %s: %+v ok=%v err=%v", folder, job, ok, err)
		}
		if err := s.StageCacheJobPage(ctx, job, []ShareCacheEntry{
			{ID: folder + "1", ParentID: folder, Name: folder + ".bin", Kind: "drive#file"},
		}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
			t.Fatalf("restage %s: %v", folder, err)
		}
		if _, err := s.CompleteCacheDirJob(ctx, job, at, "", false, "", "", at, 1); err != nil {
			t.Fatalf("complete %s: %v", folder, err)
		}
	}

	at := now.Add(2 * time.Hour)
	complete("A", at)
	state, err := s.GetShareCacheState(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.Error == "" || state.ErrorKind == "" {
		t.Fatalf("state after one recovery = clean, want B's failure kept")
	}

	complete("B", at.Add(time.Minute))
	state, err = s.GetShareCacheState(ctx, 1000, "S1")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if state.Error != "" || state.ErrorKind != "" {
		t.Fatalf("state after last recovery = %q/%q, want cleared", state.ErrorKind, state.Error)
	}
}

// The persisted failure run id counts failures only and moves forward on each
// new failed attempt; a success never creates an entry.
func TestLatestFailedCacheRunIDsTracksOnlyFailures(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()

	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "A", Priority: 0})
	job, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim A: ok=%v err=%v", ok, err)
	}
	if err := s.StageCacheJobPage(ctx, job, []ShareCacheEntry{
		{ID: "a-part", ParentID: "A", Name: "a.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage A: %v", err)
	}
	if err := s.FailCacheDirJob(ctx, job, "server", "boom", now.Add(time.Hour), now, 1, 1); err != nil {
		t.Fatalf("fail A: %v", err)
	}
	runs, err := s.LatestFailedCacheRunIDs(ctx, 1000)
	if err != nil {
		t.Fatalf("latest failed runs: %v", err)
	}
	first := runs["S1"]
	if first == 0 {
		t.Fatalf("failed run ids = %v, want an entry for S1", runs)
	}

	// A succeeded directory never appears in the map.
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S2", FolderID: "", Priority: 0})
	jobS2, ok, err := s.ClaimCacheJob(ctx, 0, now, time.Minute)
	if err != nil || !ok || jobS2.ShareID != "S2" {
		t.Fatalf("claim S2: %+v ok=%v err=%v", jobS2, ok, err)
	}
	if err := s.StageCacheJobPage(ctx, jobS2, []ShareCacheEntry{
		{ID: "s2", Name: "s2.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage S2: %v", err)
	}
	if _, err := s.CompleteCacheDirJob(ctx, jobS2, now, "", true, "", "", now, 1); err != nil {
		t.Fatalf("complete S2: %v", err)
	}
	runs, err = s.LatestFailedCacheRunIDs(ctx, 1000)
	if err != nil {
		t.Fatalf("latest failed runs: %v", err)
	}
	if len(runs) != 1 || runs["S1"] != first {
		t.Fatalf("failed run ids = %v, want only S1=%d", runs, first)
	}

	// A second failed attempt moves the id forward.
	jobA2, ok, err := s.ClaimCacheJob(ctx, 0, now.Add(2*time.Hour), time.Minute)
	if err != nil || !ok || jobA2.ID != job.ID {
		t.Fatalf("reclaim A: %+v ok=%v err=%v", jobA2, ok, err)
	}
	if err := s.StageCacheJobPage(ctx, jobA2, []ShareCacheEntry{
		{ID: "a-part", ParentID: "A", Name: "a.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("restage A: %v", err)
	}
	if err := s.FailCacheDirJob(ctx, jobA2, "server", "boom again", now.Add(2*time.Hour), now, 1, 1); err != nil {
		t.Fatalf("fail A again: %v", err)
	}
	runs, err = s.LatestFailedCacheRunIDs(ctx, 1000)
	if err != nil {
		t.Fatalf("latest failed runs: %v", err)
	}
	if runs["S1"] <= first {
		t.Fatalf("failed run id = %d, want greater than %d", runs["S1"], first)
	}
}

func TestCacheJobCancelDiscardsStage(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	mustEnqueueJob(t, s, CacheJob{UID: 1000, ShareID: "S1", FolderID: "", Priority: 0})
	job, ok, err := s.ClaimCacheJob(ctx, 0, time.Now(), time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := s.StageCacheJobPage(ctx, job, []ShareCacheEntry{
		{ID: "f", Name: "f.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PageToken: "p2", PagesDone: 1, EntriesDone: 1}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if err := s.CancelCacheJob(ctx, job.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if n, err := s.CacheJobStageCount(ctx, job.ID); err != nil || n != 0 {
		t.Fatalf("stage after cancel = %d err=%v", n, err)
	}
	canceled, err := s.CacheJobByID(ctx, job.ID)
	if err != nil || canceled.State != CacheJobCanceled {
		t.Fatalf("job after cancel = %+v err=%v", canceled, err)
	}
	if _, _, err := s.GetShareCacheDir(ctx, 1000, "S1", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a canceled job wrote a directory: %v", err)
	}
}

// The status totals must read the maintained aggregate, not walk the cache.
// A row inserted behind the store's back proves the difference: COUNT(*) would
// see three, the aggregate still reports the one the swap recorded.
func TestCountShareCacheReadsMaintainedAggregate(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	old := now.Add(-time.Hour)
	if err := s.PutShareCacheState(ctx, 1000, ShareCacheState{ShareID: "S1"}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	if _, err := s.ReplaceShareCacheDir(ctx, 1000, "S1", "", old, true,
		[]ShareCacheEntry{{ID: "f1", Name: "a.bin", Kind: "drive#file"}}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := s.cache.write.ExecContext(ctx, `
INSERT INTO share_cache_entries(uid, share_id, file_id, parent_id, name, name_lower, kind)
VALUES(1000, 'S1', 'ghost', '', 'ghost.bin', 'ghost.bin', 'drive#file')`); err != nil {
		t.Fatalf("insert ghost: %v", err)
	}
	_, dirs, entries, err := s.CountShareCache(ctx, 1000)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if dirs != 1 || entries != 1 {
		t.Fatalf("aggregate = dirs %d entries %d, want 1/1 (not a table scan)", dirs, entries)
	}
}

// EnqueueCacheJobWithPages gives a brand-new job the pages a synchronous
// first screen already fetched; the first claim resumes after them.
func TestCacheJobsEnqueueWithPagesResumesFromCheckpoint(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	entries := []ShareCacheEntry{
		{ID: "a", ParentID: "dir", Name: "a.bin", Kind: "drive#file", Size: 1},
		{ID: "b", ParentID: "dir", Name: "b.bin", Kind: "drive#file", Size: 2},
	}
	cp := CacheJobCheckpoint{PageToken: "p2", PagesDone: 1, EntriesDone: 2}
	job, err := s.EnqueueCacheJobWithPages(ctx, CacheJob{
		UID: 1000, ShareID: "VOseed", FolderID: "dir",
		Kind: CacheJobKindLink, Priority: 0,
	}, entries, cp)
	if err != nil || job.State != CacheJobPending {
		t.Fatalf("enqueue: job=%+v err=%v", job, err)
	}
	if !job.Started() || job.Checkpoint.PageToken != "p2" || job.Checkpoint.PagesDone != 1 {
		t.Fatalf("enqueued checkpoint = %+v", job.Checkpoint)
	}
	staged, err := s.CacheJobStageEntries(ctx, job.ID)
	if err != nil || len(staged) != 2 {
		t.Fatalf("staged = %d err=%v", len(staged), err)
	}

	// Once claimed, a repeated trigger must not mutate the running task's
	// staging or checkpoint.
	claimed, ok, err := s.ClaimCacheJob(ctx, 0, time.Now(), time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if _, err := s.EnqueueCacheJobWithPages(ctx, CacheJob{
		UID: 1000, ShareID: "VOseed", FolderID: "dir",
		Kind: CacheJobKindLink, Priority: 0,
	}, []ShareCacheEntry{
		{ID: "late", ParentID: "dir", Name: "late.bin", Kind: "drive#file"},
	}, CacheJobCheckpoint{PageToken: "late", PagesDone: 9}); err != nil {
		t.Fatalf("repeat enqueue: %v", err)
	}
	staged, _ = s.CacheJobStageEntries(ctx, job.ID)
	if len(staged) != 2 {
		t.Fatalf("repeat enqueue changed staging: %d rows", len(staged))
	}
	after, _ := s.CacheJobByID(ctx, claimed.ID)
	if after.Checkpoint.PageToken != "p2" || after.Checkpoint.PagesDone != 1 {
		t.Fatalf("repeat enqueue changed checkpoint: %+v", after.Checkpoint)
	}
}
