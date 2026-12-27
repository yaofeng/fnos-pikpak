package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

// restoreLocateTimeout/Interval bound the read-only confirmation of a restore
// whose task id is absent or whose task reports no file id. The copy can
// appear in the directory a little after the POST returns, so polling is
// bounded instead of a single listing.
var (
	restoreLocateTimeout  = 15 * time.Second
	restoreLocateInterval = 500 * time.Millisecond
)

// errRestoreUnconfirmed is returned when a restore was submitted but its copy
// could not be confirmed within the budget. The pending attempt is retained;
// a retry continues checking it instead of submitting a duplicate.
var errRestoreUnconfirmed = errors.New("转存结果暂未确认，请稍后再试")

// pendingRestoreForRequest finds the pending attempt named by a prepare
// request without touching the share session or the drive. A favourite still
// has to belong to the caller so another user's request cannot reach it.
func pendingRestoreForRequest(ctx context.Context, deps Deps, uid int, req videoPrepareRequest) (store.RestoreAttempt, bool, error) {
	if deps.Store == nil {
		return store.RestoreAttempt{}, false, nil
	}
	shareID, fileID := req.ShareID, req.FileID
	if req.FavoriteID > 0 {
		fav, err := deps.Store.GetVideoFavorite(ctx, uid, req.FavoriteID)
		if errors.Is(err, store.ErrNotFound) {
			return store.RestoreAttempt{}, false, nil
		}
		if err != nil {
			return store.RestoreAttempt{}, false, err
		}
		shareID, fileID = fav.ShareID, fav.FileID
	}
	if shareID == "" || fileID == "" {
		return store.RestoreAttempt{}, false, nil
	}
	attempt, err := deps.Store.GetRestoreAttempt(ctx, uid, shareID, fileID)
	if errors.Is(err, store.ErrNotFound) {
		return store.RestoreAttempt{}, false, nil
	}
	if err != nil {
		return store.RestoreAttempt{}, false, err
	}
	return attempt, true, nil
}

// continueRestoreAttempt resumes a persisted restore attempt: it never
// snapshots again, runs makeRoom, rotates accounts or calls RestoreShare.
func continueRestoreAttempt(ctx context.Context, deps Deps, uid int, attempt store.RestoreAttempt) (videoPrepareResult, error) {
	client, err := deps.Sessions.ClientForAccount(ctx, uid, attempt.AccountID)
	if err != nil {
		if errors.Is(err, pikpak.ErrNotBound) {
			return videoPrepareResult{}, errNotBound
		}
		return videoPrepareResult{}, errSessionLoad
	}
	slog.InfoContext(ctx, "restore_attempt_resume", "uid", uid,
		"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
		"account_id", attempt.AccountID, "task_id", attempt.TaskID,
		"has_task_id", strings.TrimSpace(attempt.TaskID) != "",
		"before_root_count", len(attempt.BeforeRoot),
		"before_pack_count", len(attempt.BeforePack))
	return confirmRestoreAttempt(ctx, deps, uid, client, attempt)
}

// confirmRestoreAttempt locates the copy (preferring the task's file id and
// falling back to a bounded read-only directory diff against the attempt's
// original snapshot), records the relation and clears the attempt in one
// transaction, then renames and signs the result.
func confirmRestoreAttempt(ctx context.Context, deps Deps, uid int, client *pikpak.Client, attempt store.RestoreAttempt) (videoPrepareResult, error) {
	hasTaskID := strings.TrimSpace(attempt.TaskID) != ""
	restored, locateStage, rounds, candidates, err := locateRestoredCopy(ctx, uid, client, attempt)
	if err != nil {
		return videoPrepareResult{}, err
	}
	if restored.ID == "" {
		slog.WarnContext(ctx, "restore_locate_pending", "uid", uid,
			"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
			"account_id", attempt.AccountID, "task_id", attempt.TaskID,
			"has_task_id", hasTaskID, "stage", locateStage,
			"rounds", rounds, "candidates", candidates)
		return videoPrepareResult{}, errRestoreUnconfirmed
	}
	slog.InfoContext(ctx, "restore_located", "uid", uid,
		"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
		"account_id", attempt.AccountID, "task_id", attempt.TaskID,
		"has_task_id", hasTaskID, "file_id", restored.ID,
		"stage", locateStage, "rounds", rounds, "candidates", candidates)

	if deps.Store != nil {
		copy := store.ShareFileCopy{
			ShareID: attempt.ShareID, FileID: attempt.FileID,
			AccountID: attempt.AccountID, CopyID: restored.ID,
			Name: attempt.ShareFileName, Owner: attempt.Owner,
		}
		if err := deps.Store.ConfirmRestoreAttempt(ctx, uid, attempt.ShareID, attempt.FileID, copy); err != nil {
			slog.ErrorContext(ctx, "restore_copy_record_failed", "uid", uid,
				"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
				"account_id", attempt.AccountID, "task_id", attempt.TaskID,
				"file_id", restored.ID, "err", err)
			return videoPrepareResult{}, errors.New("保存转存结果失败，请稍后重试")
		}
	}
	slog.InfoContext(ctx, "restore_copy_recorded", "uid", uid,
		"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
		"account_id", attempt.AccountID, "task_id", attempt.TaskID,
		"has_task_id", hasTaskID, "file_id", restored.ID)

	if attempt.TargetName != "" && restored.Name != attempt.TargetName {
		if err := client.Rename(ctx, restored.ID, attempt.TargetName); err != nil {
			return videoPrepareResult{}, videoUpstreamMessage(err)
		}
		restored.Name = attempt.TargetName
	}
	return finishedVideoResult(ctx, deps, client, uid, attempt.AccountID, restored)
}

// locateRestoredCopy returns the confirmed copy, or an empty File when the
// copy was not visible within the bounded confirmation window. A task id
// present on the attempt is waited on first; an empty task id skips the task
// API entirely and only polls the folders.
func locateRestoredCopy(ctx context.Context, uid int, client *pikpak.Client, attempt store.RestoreAttempt) (pikpak.File, string, int, int, error) {
	hasTaskID := strings.TrimSpace(attempt.TaskID) != ""
	if hasTaskID {
		task, settled, err := client.WaitTaskSettled(ctx, attempt.TaskID, videoTaskTimeout, videoTaskInterval)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return pikpak.File{}, "task_wait", 0, 0, err
			}
			slog.WarnContext(ctx, "restore_task_wait_failed", "uid", uid,
				"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
				"account_id", attempt.AccountID, "task_id", attempt.TaskID,
				"has_task_id", true, "err", err)
			return pikpak.File{}, "task_wait", 0, 0, nil
		}
		if !settled {
			slog.WarnContext(ctx, "restore_task_unsettled", "uid", uid,
				"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
				"account_id", attempt.AccountID, "task_id", attempt.TaskID,
				"has_task_id", true, "phase", task.Phase)
			return pikpak.File{}, "task_wait", 0, 0, nil
		}
		if task.ID == "" {
			task.ID = attempt.TaskID
		}
		// Only a real settled task is sampled; a zero-value task from an empty
		// or missing task id must never look like a completed task with no
		// file_id.
		noteRestoreTaskContext(ctx, uid, task, attempt.ShareID, attempt.AccountID)
		if strings.TrimSpace(task.FileID) != "" {
			f, err := client.FileDetail(ctx, task.FileID)
			if err == nil {
				if f.ID == "" {
					f.ID = task.FileID
				}
				return f, "file_id", 0, 1, nil
			}
			slog.WarnContext(ctx, "restore_file_detail_failed", "uid", uid,
				"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
				"account_id", attempt.AccountID, "task_id", attempt.TaskID,
				"file_id", task.FileID, "err", err)
		}
	}

	knownRoot := stringSet(attempt.BeforeRoot)
	knownPack := stringSet(attempt.BeforePack)
	matchName := attempt.ShareFileName
	if matchName == "" {
		matchName = attempt.TargetName
	}
	interval := restoreLocateInterval
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	deadline := time.Now().Add(restoreLocateTimeout)
	rounds := 0
	candidates := 0
	var loggedListErr bool
	for {
		if err := ctx.Err(); err != nil {
			return pikpak.File{}, "diff", rounds, candidates, err
		}
		rounds++
		found, err := listRestoredCandidates(ctx, client, knownRoot, knownPack, matchName, attempt.Size)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return pikpak.File{}, "diff", rounds, candidates, err
			}
			if !loggedListErr {
				loggedListErr = true
				slog.WarnContext(ctx, "restore_locate_list_failed", "uid", uid,
					"share_id", attempt.ShareID, "share_file_id", attempt.FileID,
					"account_id", attempt.AccountID, "task_id", attempt.TaskID,
					"round", rounds, "err", err)
			}
		} else {
			candidates = len(found)
			if candidates == 1 {
				return found[0], "diff", rounds, candidates, nil
			}
		}
		if !time.Now().Before(deadline) {
			return pikpak.File{}, "diff", rounds, candidates, nil
		}
		select {
		case <-ctx.Done():
			return pikpak.File{}, "diff", rounds, candidates, ctx.Err()
		case <-time.After(interval):
		}
	}
}

// listRestoredCandidates returns every new live drive#file matching the
// original share name and size across the drive root and Pack From Shared.
// Callers accept only len==1; zero and multiple are both inconclusive.
func listRestoredCandidates(ctx context.Context, client *pikpak.Client, knownRoot, knownPack map[string]bool, name string, size int64) ([]pikpak.File, error) {
	afterRoot, err := client.ListAllFiles(ctx, "")
	if err != nil {
		return nil, err
	}
	var afterPack []pikpak.File
	if pack, ok := findFolder(afterRoot, packFromSharedName); ok {
		afterPack, err = client.ListAllFiles(ctx, pack.ID)
		if err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	var out []pikpak.File
	add := func(files []pikpak.File, known map[string]bool) {
		for _, f := range files {
			if known[f.ID] || f.Kind != "drive#file" || f.Trashed {
				continue
			}
			if name != "" && f.Name != name {
				continue
			}
			if size > 0 && f.Size != size {
				continue
			}
			if seen[f.ID] {
				continue
			}
			seen[f.ID] = true
			out = append(out, f)
		}
	}
	add(afterPack, knownPack)
	add(afterRoot, knownRoot)
	return out, nil
}

// restoreSubmitUncertain reports whether a RestoreShare error leaves the
// non-idempotent POST's outcome unknown. Definitive PikPak refusals and auth
// errors are false; transport, body-decode, cancellation and 5xx failures are
// uncertain and must keep the pending attempt instead of rotating.
func restoreSubmitUncertain(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pikpak.ErrNotBound) || errors.Is(err, pikpak.ErrReauthRequired) ||
		errors.Is(err, pikpak.ErrShareUnavailable) || errors.Is(err, pikpak.ErrPassCodeRequired) ||
		errors.Is(err, pikpak.ErrPassCodeWrong) {
		return false
	}
	var apiErr *pikpak.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status >= http.StatusInternalServerError
	}
	return true
}

func stringSet(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			out[id] = true
		}
	}
	return out
}

func sortedIDs(ids map[string]bool) []string {
	out := make([]string, 0, len(ids))
	for id := range ids {
		if id != "" {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
