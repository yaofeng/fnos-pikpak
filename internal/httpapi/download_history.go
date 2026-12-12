package httpapi

import (
	"context"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

// markFilesDownloaded fills the two per-response fields of a drive listing:
// ShareOrigin says a file is the copy of a share file the relation table
// knows, Downloaded says that share file was downloaded at least once. Both
// are computed from the two tables on every response; nothing is written into
// the share cache. A failed read leaves the flags off rather than guessing.
func markFilesDownloaded(ctx context.Context, deps Deps, uid int, items []pikpak.File) {
	if deps.Store == nil || len(items) == 0 {
		return
	}
	ids := make([]string, 0, len(items))
	for _, f := range items {
		if f.Kind != "drive#folder" && f.ID != "" {
			ids = append(ids, f.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	if copies, err := deps.Store.ShareFileCopiesByCopyIDs(ctx, uid, ids); err == nil {
		for i := range items {
			if _, ok := copies[items[i].ID]; ok {
				items[i].ShareOrigin = true
			}
		}
	}
	if downloaded, err := deps.Store.DownloadedCopyIDs(ctx, uid, ids); err == nil {
		for i := range items {
			if downloaded[items[i].ID] {
				items[i].Downloaded = true
			}
		}
	}
}

// markShareItems writes restored/downloaded onto one share directory's wire
// rows. Both come from the two tables for this request only: the cached
// `restored` column is stale by design and is overwritten here.
func markShareItems(ctx context.Context, deps Deps, uid int, shareID string, items []map[string]any) {
	if deps.Store == nil || len(items) == 0 {
		return
	}
	refs := make([]store.ShareDownloadRef, 0, len(items))
	at := make(map[int]store.ShareDownloadRef, len(items))
	for i, item := range items {
		if item["kind"] == "drive#folder" {
			continue
		}
		id, _ := item["id"].(string)
		if id == "" {
			continue
		}
		ref := store.ShareDownloadRef{ShareID: shareID, FileID: id}
		refs = append(refs, ref)
		at[i] = ref
	}
	if len(refs) == 0 {
		return
	}
	if copies, err := deps.Store.ShareFileCopies(ctx, uid, refs); err == nil {
		for i, ref := range at {
			items[i]["restored"] = copies[ref].CopyID != ""
		}
	}
	if downloaded, err := deps.Store.ShareDownloadsSet(ctx, uid, refs); err == nil {
		for i, ref := range at {
			items[i]["downloaded"] = downloaded[ref]
		}
	}
}

// shareHitStates resolves the two flags for search hits, which may span
// several shares.
func shareHitStates(ctx context.Context, deps Deps, uid int, hits []store.ShareCacheHit) (restored, downloaded map[store.ShareDownloadRef]bool) {
	restored = make(map[store.ShareDownloadRef]bool, len(hits))
	downloaded = make(map[store.ShareDownloadRef]bool, len(hits))
	if deps.Store == nil || len(hits) == 0 {
		return restored, downloaded
	}
	refs := make([]store.ShareDownloadRef, 0, len(hits))
	for _, hit := range hits {
		if hit.Kind == "drive#folder" || hit.ID == "" {
			continue
		}
		refs = append(refs, store.ShareDownloadRef{ShareID: hit.ShareID, FileID: hit.ID})
	}
	if len(refs) == 0 {
		return restored, downloaded
	}
	if copies, err := deps.Store.ShareFileCopies(ctx, uid, refs); err == nil {
		for _, ref := range refs {
			restored[ref] = copies[ref].CopyID != ""
		}
	}
	if set, err := deps.Store.ShareDownloadsSet(ctx, uid, refs); err == nil {
		for _, ref := range refs {
			downloaded[ref] = set[ref]
		}
	}
	return restored, downloaded
}