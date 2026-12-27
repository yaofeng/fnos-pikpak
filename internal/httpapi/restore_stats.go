package httpapi

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"

	"fnos-pikpak/internal/pikpak"
)

// Restore tasks should report the id of the copy they created; the
// before/after directory diff is only the fallback for when they do not.
// These counters measure how often that happens, so the fallback can be
// removed on data instead of on a guess.
var (
	restoreTaskTotal         atomic.Int64
	restoreTaskMissingFileID atomic.Int64
)

// noteRestoreTask samples every settled restore task. The warn line is the
// observation the rollout is watched through; every 20th task also logs the
// running ratio.
func noteRestoreTask(task pikpak.Task, shareID, accountID string) {
	noteRestoreTaskContext(context.Background(), 0, task, shareID, accountID)
}

func noteRestoreTaskContext(ctx context.Context, uid int, task pikpak.Task, shareID, accountID string) {
	total := restoreTaskTotal.Add(1)
	empty := restoreTaskMissingFileID.Load()
	if strings.TrimSpace(task.FileID) == "" {
		empty = restoreTaskMissingFileID.Add(1)
		slog.WarnContext(ctx, "share_restore_task_missing_file_id",
			"uid", uid, "share_id", shareID, "account_id", accountID, "task_id", task.ID)
	}
	if total%20 == 0 {
		slog.InfoContext(ctx, "share_restore_file_id_coverage",
			"total", total, "empty", empty, "empty_ratio", float64(empty)/float64(total))
	}
}

// resetRestoreStats is for tests that assert on the counters.
func resetRestoreStats() {
	restoreTaskTotal.Store(0)
	restoreTaskMissingFileID.Store(0)
}
