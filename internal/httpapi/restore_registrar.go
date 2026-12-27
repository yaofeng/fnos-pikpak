package httpapi

import (
	"context"
	"log/slog"
	"strings"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

// restoreTargets is the pre-restore snapshot of the two places a restore can
// land in: the drive root and Pack From Shared. It is taken on the one account
// that is actually about to restore, never on every account.
type restoreTargets struct {
	Root map[string]bool
	Pack map[string]bool
}

// snapshotRestoreTargets lists the root and Pack From Shared once, before a
// restore runs. It only runs when a restore is really about to happen, so the
// cost is paid on the rare path that needs the fallback.
func snapshotRestoreTargets(ctx context.Context, client *pikpak.Client) (restoreTargets, error) {
	root, err := client.ListAllFiles(ctx, "")
	if err != nil {
		return restoreTargets{}, err
	}
	out := restoreTargets{Root: fileIDs(root), Pack: map[string]bool{}}
	if pack, ok := findFolder(root, packFromSharedName); ok {
		files, err := client.ListAllFiles(ctx, pack.ID)
		if err != nil {
			return restoreTargets{}, err
		}
		out.Pack = fileIDs(files)
	}
	return out, nil
}

// registerRestoredCopies records where a share restore left its copies. It
// runs after the route has answered.
//
//  1. One requested file and the task reports its file_id: that id IS the
//     copy — no directory listing, no name matching.
//  2. Otherwise (file_id empty, or a batch where one id cannot be attributed):
//     compare the post-restore listing with the pre-restore snapshot and match
//     the requested files by name. Only a unique name+size match is
//     registered; ambiguity, folders and unknown names are skipped.
//
// Any failure is logged: registration is bookkeeping and must never affect a
// restore that already succeeded.
func registerRestoredCopies(ctx context.Context, deps Deps, uid int, shareID, accountID string,
	client *pikpak.Client, taskID string, requested []string, before restoreTargets) {
	if taskID == "" || len(requested) == 0 {
		return
	}
	slog.InfoContext(ctx, "share_restore_register_start", "uid", uid,
		"share_id", shareID, "account_id", accountID, "task_id", taskID, "count", len(requested))
	task, done, err := client.WaitTaskSettled(ctx, taskID, videoTaskTimeout, videoTaskInterval)
	if err != nil || !done {
		slog.WarnContext(ctx, "share_restore_register_task_unsettled", "uid", uid,
			"share_id", shareID, "account_id", accountID, "task_id", taskID, "err", err)
		return
	}
	noteRestoreTaskContext(ctx, uid, task, shareID, accountID)

	entries, err := deps.Store.ShareCacheEntriesByIDs(ctx, uid, shareID, requested)
	if err != nil {
		slog.WarnContext(ctx, "share_restore_register_cache_metadata", "uid", uid,
			"share_id", shareID, "account_id", accountID, "task_id", taskID, "err", err)
		entries = map[string]store.ShareCacheEntry{}
	}
	owner := ""
	if state, err := deps.Store.GetShareCacheState(ctx, uid, shareID); err == nil {
		owner = strings.TrimSpace(state.Owner)
	}

	if len(requested) == 1 && strings.TrimSpace(task.FileID) != "" {
		id := requested[0]
		recordShareFileCopy(ctx, deps, uid, shareID, id, accountID, task.FileID,
			entries[id].Name, owner)
		slog.InfoContext(ctx, "share_restore_registered", "uid", uid,
			"share_id", shareID, "share_file_id", id, "account_id", accountID,
			"task_id", taskID, "file_id", task.FileID, "stage", "file_id")
		return
	}

	afterRoot, err := client.ListAllFiles(ctx, "")
	if err != nil {
		slog.WarnContext(ctx, "share_restore_register_list_root", "uid", uid,
			"share_id", shareID, "account_id", accountID, "task_id", taskID, "err", err)
		return
	}
	newFiles := make([]pikpak.File, 0, len(afterRoot))
	for _, f := range afterRoot {
		if !before.Root[f.ID] {
			newFiles = append(newFiles, f)
		}
	}
	if pack, ok := findFolder(afterRoot, packFromSharedName); ok {
		if packFiles, err := client.ListAllFiles(ctx, pack.ID); err == nil {
			for _, f := range packFiles {
				if !before.Pack[f.ID] {
					newFiles = append(newFiles, f)
				}
			}
		} else {
			slog.WarnContext(ctx, "share_restore_register_list_pack", "uid", uid,
				"share_id", shareID, "account_id", accountID, "task_id", taskID, "err", err)
		}
	}

	for _, id := range requested {
		entry := entries[id]
		if entry.Name == "" {
			continue // cannot name it, so cannot safely attribute a new file
		}
		var matches []pikpak.File
		for _, f := range newFiles {
			if f.Kind != "drive#file" || f.Name != entry.Name {
				continue
			}
			if entry.Size == 0 || f.Size == entry.Size {
				matches = append(matches, f)
			}
		}
		if len(matches) != 1 {
			continue // zero: nothing new; several: ambiguous
		}
		recordShareFileCopy(ctx, deps, uid, shareID, id, accountID, matches[0].ID, entry.Name, owner)
		slog.InfoContext(ctx, "share_restore_registered", "uid", uid,
			"share_id", shareID, "share_file_id", id, "account_id", accountID,
			"task_id", taskID, "file_id", matches[0].ID, "stage", "diff")
	}
}
