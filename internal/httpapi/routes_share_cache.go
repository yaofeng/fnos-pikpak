package httpapi

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

const (
	shareCacheExportFormat  = "fnos-pikpak-share-cache"
	shareCacheExportVersion = 1
	shareCacheImportLimit   = 256 << 20
)

// shareCacheExportDoc is the whole export file. Format and Version identify the
// snapshot; Shares is written one element at a time so a large index streams.
type shareCacheExportDoc struct {
	Format     string                  `json:"format"`
	Version    int                     `json:"version"`
	ExportedAt string                  `json:"exported_at"`
	Shares     []shareCacheExportShare `json:"shares"`
}

// shareCacheExportShare is one cached share. Only cache data is exported: no
// pass code, token, account id, or key ever reaches the file.
type shareCacheExportShare struct {
	ShareID   string                `json:"share_id"`
	Title     string                `json:"title"`
	Owner     string                `json:"owner"`
	IndexedAt string                `json:"indexed_at"`
	Dirs      []shareCacheExportDir `json:"dirs"`
}

// shareCacheExportDir is one cached folder and the entries directly under it.
type shareCacheExportDir struct {
	FolderID  string                 `json:"folder_id"`
	FetchedAt string                 `json:"fetched_at"`
	Complete  bool                   `json:"complete"`
	ItemCount int                    `json:"item_count"`
	Items     []shareCacheExportItem `json:"items"`
}

// shareCacheExportItem mirrors store.ShareCacheEntry, which has no JSON tags.
type shareCacheExportItem struct {
	ID           string `json:"id"`
	ParentID     string `json:"parent_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Size         int64  `json:"size"`
	Category     string `json:"category"`
	MimeType     string `json:"mime_type"`
	ModifiedTime string `json:"modified_time"`
	Phase        string `json:"phase"`
	Restored     bool   `json:"restored"`
	Favorited    bool   `json:"favorited"`
}

var (
	errBadShareCacheFormat = errors.New("bad share cache format")
	errShareCacheStore     = errors.New("share cache store")
	errShareCacheMode      = errors.New("unknown share cache refresh mode")
)

// shareCacheRebuildMode maps the wire's refresh mode onto the crawler's two
// behaviours. "full" (and an omitted mode, for older clients) refetches every
// directory; "resume" continues an interrupted crawl by fetching only what was
// never cached. Anything else is a client bug and is refused rather than
// silently treated as a full rebuild.
func shareCacheRebuildMode(raw string) (resume bool, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "full":
		return false, nil
	case "resume":
		return true, nil
	}
	return false, errShareCacheMode
}

// registerShareCacheRoutes serves the share index directly: search across the
// cached names, report per-favourite indexing state, force a rebuild, and
// clear the user's cache. The background crawler owns all upstream traffic;
// these handlers only read or queue.
func registerShareCacheRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/share-cache/search", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		if query == "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"items":     []any{},
				"total":     0,
				"truncated": false,
			})
			return
		}

		limit := 200
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil {
				limit = n
			}
		}
		if limit < 1 {
			limit = 1
		}
		if limit > 500 {
			limit = 500
		}

		shareID := strings.TrimSpace(r.URL.Query().Get("share_id"))
		folderID := strings.TrimSpace(r.URL.Query().Get("folder_id"))
		hits, total, localTotal, truncated, err := deps.Store.SearchShareCache(r.Context(), id.UID,
			shareID, folderID, query, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "搜索分享缓存失败")
			return
		}
		items := make([]map[string]any, 0, len(hits))
		for _, hit := range hits {
			items = append(items, shareCacheSearchItem(hit))
		}
		out := map[string]any{
			"items":     items,
			"total":     total,
			"truncated": truncated,
		}
		// A bounded LIKE search reports a lower bound, not a count: the UI
		// renders "500+". An FTS search keeps an exact total, so it never sets
		// this flag.
		if truncated && total == store.ShareCacheSearchLikeCap {
			out["total_at_least"] = true
		}
		// Only a single-share search has a "current folder" to be local to.
		// local_total counts the matches directly in it, so the browser can
		// tell "nothing here" from "nothing here or below".
		if shareID != "" {
			out["local_total"] = localTotal
		}
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("GET /api/share-cache/status", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		favs, err := deps.Store.ListShareFavorites(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取分享收藏")
			return
		}
		states, err := deps.Store.ListShareCacheStates(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取分享索引状态")
			return
		}
		byShare := make(map[string]store.ShareCacheState, len(states))
		for _, st := range states {
			byShare[st.ShareID] = st
		}
		// The share status also carries the root directory's heat layer and
		// calibration stamps, which is where the layered TTL is observable.
		roots, _ := deps.Store.ListShareCacheRootDirs(r.Context(), id.UID)

		items := make([]map[string]any, 0, len(favs))
		seen := make(map[string]bool, len(favs))
		for _, fav := range favs {
			seen[fav.ShareID] = true
			var progress shareCacheProgress
			if deps.ShareCache != nil {
				progress, _ = deps.ShareCache.Progress(id.UID, fav.ShareID)
			}
			items = append(items, shareCacheStatusItem(fav, byShare[fav.ShareID], progress, true, roots[fav.ShareID]))
		}
		// The cache management page also lists shares that were imported but
		// never favourited: their rows are real, even though a favourite-wide
		// search ignores them until the share is added. Only shares with an
		// index record qualify. Rows left in share_cache_dirs by a crawl that
		// was cancelled, interrupted by a restart, or lost its favourite have
		// no state row: they carry no title and no totals, so listing them
		// would show bare share IDs with zeros and no way to refresh them.
		if r.URL.Query().Get("all") == "1" {
			for _, st := range states {
				if seen[st.ShareID] {
					continue
				}
				if st.IndexedAt == "" && st.Dirs == 0 && st.Entries == 0 {
					continue
				}
				seen[st.ShareID] = true
				var progress shareCacheProgress
				if deps.ShareCache != nil {
					progress, _ = deps.ShareCache.Progress(id.UID, st.ShareID)
				}
				items = append(items, shareCacheStatusItem(
					store.ShareFavorite{ShareID: st.ShareID}, st, progress, false, roots[st.ShareID]))
			}
		}

		shares, dirs, entries, err := deps.Store.CountShareCache(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取分享缓存统计")
			return
		}
		cacheStatus, cacheEnabled := deps.Store.CacheMigrationStatus()
		out := map[string]any{
			"items": items,
			"totals": map[string]any{
				"shares":  shares,
				"dirs":    dirs,
				"entries": entries,
			},
			"cache": map[string]any{"enabled": cacheEnabled},
		}
		if cacheEnabled {
			out["cache"].(map[string]any)["migration"] = cacheStatus
			if legacy, ok := deps.Store.LegacyCacheCleanupStatus(r.Context()); ok {
				out["cache"].(map[string]any)["legacy"] = legacy
			}
			// The settings poll runs every two seconds; this is four meta reads
			// plus the maintained aggregates above, never a cache-table COUNT.
			if fts, err := deps.Store.ShareCacheFTSStatus(); err == nil {
				ftsOut := map[string]any{
					"enabled":        fts.Enabled,
					"available":      fts.Available,
					"ready":          fts.Ready,
					"backfill_done":  fts.BackfillDone,
					"backfill_total": fts.BackfillTotal,
				}
				if fts.Error != "" {
					ftsOut["error"] = fts.Error
				}
				out["cache"].(map[string]any)["fts"] = ftsOut
			}
		}
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("POST /api/share-cache/rebuild", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSONBody(w, r) {
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		// share_id and mode may come from the query or the body; the query
		// wins, which is where share_id has always been read from.
		var payload struct {
			ShareID string `json:"share_id"`
			Mode    string `json:"mode"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
			return
		}
		shareID := strings.TrimSpace(r.URL.Query().Get("share_id"))
		if shareID == "" {
			shareID = strings.TrimSpace(payload.ShareID)
		}
		rawMode := strings.TrimSpace(r.URL.Query().Get("mode"))
		if rawMode == "" {
			rawMode = strings.TrimSpace(payload.Mode)
		}
		resume, err := shareCacheRebuildMode(rawMode)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_mode", "未知的刷新方式")
			return
		}
		// queue maps the wire mode onto the crawler: a full rebuild refetches
		// every directory, a resume keeps the complete, fresh ones and fetches
		// only what a previous pass never got.
		queue := func(shareID string) {
			if deps.ShareCache == nil {
				return
			}
			if resume {
				deps.ShareCache.Resume(deps, id.UID, shareID)
				return
			}
			deps.ShareCache.Ensure(deps, id.UID, shareID, true)
		}
		if shareID != "" {
			queue(shareID)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}

		favs, err := deps.Store.ListShareFavorites(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取分享收藏")
			return
		}
		for _, fav := range favs {
			queue(fav.ShareID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/share-cache/legacy-cleanup", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSONBody(w, r) {
			return
		}
		// The cleanup is global (the legacy tables have no user scope), but the
		// request still has to come through the authenticated gateway.
		status, enabled := deps.Store.LegacyCacheCleanupStatus(r.Context())
		if !enabled {
			writeError(w, http.StatusConflict, "cache_disabled", "缓存拆分未启用")
			return
		}
		migration, _ := deps.Store.CacheMigrationStatus()
		if !migration.Finished {
			writeError(w, http.StatusConflict, "migration_incomplete", "旧缓存迁移尚未完成")
			return
		}
		if status.Running {
			writeError(w, http.StatusConflict, "cleanup_running", "旧缓存清理正在进行")
			return
		}
		if err := deps.Store.StartLegacyCacheCleanup(); err != nil {
			switch {
			case errors.Is(err, store.ErrCacheCleanupRunning):
				writeError(w, http.StatusConflict, "cleanup_running", "旧缓存清理正在进行")
			case errors.Is(err, store.ErrCacheDisabled):
				writeError(w, http.StatusConflict, "cache_disabled", "缓存拆分未启用")
			case errors.Is(err, store.ErrCacheMigrationIncomplete):
				writeError(w, http.StatusConflict, "migration_incomplete", "旧缓存迁移尚未完成")
			default:
				writeError(w, http.StatusInternalServerError, "internal", "无法启动旧缓存清理")
			}
			return
		}
		// rows == 0 is an idempotent success: there is nothing left to remove.
		if status.Rows == 0 {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":          true,
				"started":     false,
				"cleaned":     true,
				"rows":        0,
				"freed_bytes": status.FreedBytes,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"started":           true,
			"reclaimable_bytes": status.ReclaimableBytes,
		})
	})

	mux.HandleFunc("GET /api/share-cache/export", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		exportShareCache(w, r, deps, id.UID)
	})

	mux.HandleFunc("POST /api/share-cache/import", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		importShareCache(w, r, deps, id.UID)
	})

	mux.HandleFunc("DELETE /api/share-cache", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		shareID := strings.TrimSpace(r.URL.Query().Get("share_id"))
		// Cancel first: advancing the generation makes an in-flight crawl
		// abandon its next write, so it cannot repopulate the rows cleared
		// below. A single-share clear stops only that share's crawl.
		if shareID != "" {
			if deps.ShareCache != nil {
				deps.ShareCache.CancelShare(id.UID, shareID)
			}
			if err := deps.Store.ClearShareCacheShare(r.Context(), id.UID, shareID); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "清空分享缓存失败")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if deps.ShareCache != nil {
			deps.ShareCache.CancelUser(id.UID)
		}
		if err := deps.Store.ClearShareCache(r.Context(), id.UID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "清空分享缓存失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}

// exportShareCache streams every cached share of the user as one JSON file.
// Shares are marshaled and written one by one so a large index never has to be
// held in memory as a single document. A store failure mid-stream stops the
// response: headers are already sent, so no JSON error body can follow.
func exportShareCache(w http.ResponseWriter, r *http.Request, deps Deps, uid int) {
	ctx := r.Context()
	shareIDs, err := deps.Store.ListShareCacheShareIDs(ctx, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "导出分享缓存失败")
		return
	}

	now := time.Now().UTC()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="share-cache-%s.json"`, now.Format("20060102")))

	// A cache this size is mostly repeated keys and empty fields, so gzip cuts
	// the download by an order of magnitude at almost no CPU cost.
	var out io.Writer = w
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Vary", "Accept-Encoding")
		gz := gzip.NewWriter(w)
		defer gz.Close()
		out = gz
	}

	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(out, fmt.Sprintf(`{"format":"%s","version":%d,"exported_at":"%s"`,
		shareCacheExportFormat, shareCacheExportVersion, now.Format(time.RFC3339Nano)))
	_, _ = io.WriteString(out, `,"shares":[`)

	for i, shareID := range shareIDs {
		share, err := shareCacheExportShareOf(ctx, deps, uid, shareID)
		if err != nil {
			return
		}
		payload, err := json.Marshal(share)
		if err != nil {
			return
		}
		if i > 0 {
			_, _ = io.WriteString(out, ",")
		}
		_, _ = out.Write(payload)
	}
	_, _ = io.WriteString(out, `]}`)
}

// shareCacheExportShareOf reads one share's state, dirs and entries. A share
// whose state row is missing exports empty title/owner/indexed_at but keeps
// every cached directory, so an unloved-then-cleared favourite can be restored.
func shareCacheExportShareOf(ctx context.Context, deps Deps, uid int, shareID string) (shareCacheExportShare, error) {
	share := shareCacheExportShare{ShareID: shareID, Dirs: []shareCacheExportDir{}}
	st, err := deps.Store.GetShareCacheState(ctx, uid, shareID)
	switch {
	case err == nil:
		share.Title = st.Title
		share.Owner = st.Owner
		share.IndexedAt = st.IndexedAt
	case errors.Is(err, store.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		// Never attempted: leave the heading fields empty.
	default:
		return share, err
	}

	dirs, err := deps.Store.ListShareCacheDirs(ctx, uid, shareID)
	if err != nil {
		return share, err
	}
	for _, dir := range dirs {
		_, entries, err := deps.Store.GetShareCacheDir(ctx, uid, shareID, dir.FolderID)
		if err != nil {
			return share, err
		}
		fetchedAt := ""
		if !dir.FetchedAt.IsZero() {
			fetchedAt = dir.FetchedAt.UTC().Format(time.RFC3339Nano)
		}
		out := shareCacheExportDir{
			FolderID:  dir.FolderID,
			FetchedAt: fetchedAt,
			Complete:  dir.Complete,
			ItemCount: int(dir.ItemCount),
			Items:     make([]shareCacheExportItem, 0, len(entries)),
		}
		for _, e := range entries {
			out.Items = append(out.Items, shareCacheExportItem{
				ID:           e.ID,
				ParentID:     e.ParentID,
				Name:         e.Name,
				Kind:         e.Kind,
				Size:         e.Size,
				Category:     e.Category,
				MimeType:     e.MimeType,
				ModifiedTime: e.ModifiedTime,
				Phase:        e.Phase,
				Restored:     e.Restored,
				Favorited:    e.Favorited,
			})
		}
		share.Dirs = append(share.Dirs, out)
	}
	return share, nil
}

// importShareCache replaces the current user's cache from a streamed export
// file. It only touches the cache tables: no favourite is created and no crawl
// is scheduled, so an unknown share stays invisible to favourite-wide search
// until the user adds it.
func importShareCache(w http.ResponseWriter, r *http.Request, deps Deps, uid int) {
	if !requireJSONBody(w, r) {
		return
	}
	ctx := r.Context()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, shareCacheImportLimit))

	fail := func(err error) {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "cache_too_large", "缓存文件超过 256 MiB")
		case errors.Is(err, errShareCacheStore):
			writeError(w, http.StatusInternalServerError, "internal", "导入分享缓存失败")
		default:
			writeError(w, http.StatusBadRequest, "bad_cache_format", "缓存文件格式不正确")
		}
	}

	tok, err := dec.Token()
	if err != nil {
		fail(err)
		return
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		fail(errBadShareCacheFormat)
		return
	}

	var (
		format                              string
		version                             int
		sawShares                           bool
		shares, dirs, entries, skippedCount int
	)

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			fail(err)
			return
		}
		key, _ := keyTok.(string)
		switch key {
		case "format":
			if err := dec.Decode(&format); err != nil {
				fail(err)
				return
			}
		case "version":
			if err := dec.Decode(&version); err != nil {
				fail(err)
				return
			}
		case "exported_at":
			var exportedAt string
			if err := dec.Decode(&exportedAt); err != nil {
				fail(err)
				return
			}
		case "shares":
			if format != shareCacheExportFormat || version != shareCacheExportVersion {
				fail(errBadShareCacheFormat)
				return
			}
			sawShares = true
			if err := importShareCacheShares(ctx, dec, deps, uid, &shares, &dirs, &entries, &skippedCount); err != nil {
				fail(err)
				return
			}
		default:
			var discard json.RawMessage
			if err := dec.Decode(&discard); err != nil {
				fail(err)
				return
			}
		}
	}

	if _, err := dec.Token(); err != nil {
		fail(err)
		return
	}
	if !sawShares || format != shareCacheExportFormat || version != shareCacheExportVersion {
		fail(errBadShareCacheFormat)
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		fail(errBadShareCacheFormat)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"shares":  shares,
		"dirs":    dirs,
		"entries": entries,
		"skipped": skippedCount,
	})
}

// importShareCacheShares consumes the "shares" array one block at a time and
// writes each block before reading the next.
func importShareCacheShares(ctx context.Context, dec *json.Decoder, deps Deps, uid int, shares, dirs, entries, skippedCount *int) error {
	open, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := open.(json.Delim); !ok || d != '[' {
		return errBadShareCacheFormat
	}
	for dec.More() {
		var share shareCacheExportShare
		if err := dec.Decode(&share); err != nil {
			return err
		}
		*shares++
		if err := importShareCacheBlock(ctx, deps, uid, share, dirs, entries, skippedCount); err != nil {
			return err
		}
	}
	closeTok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := closeTok.(json.Delim); !ok || d != ']' {
		return errBadShareCacheFormat
	}
	return nil
}

// importShareCacheBlock imports one share's directories and its state. A
// directory whose timestamp is empty or unparsable is skipped, as is one whose
// timestamp is not strictly newer than the stored row: import merges, so equal
// or older snapshots keep the data already cached. State is rewritten only when
// the imported indexed_at is strictly newer than the stored one, and its
// dirs/entries counts are recomputed from the surviving rows.
func importShareCacheBlock(ctx context.Context, deps Deps, uid int, share shareCacheExportShare, dirs, entries, skippedCount *int) error {
	storedDirs, err := deps.Store.ListShareCacheDirs(ctx, uid, share.ShareID)
	if err != nil {
		return fmt.Errorf("%w: %v", errShareCacheStore, err)
	}
	storedFetched := make(map[string]time.Time, len(storedDirs))
	for _, dir := range storedDirs {
		storedFetched[dir.FolderID] = dir.FetchedAt
	}

	for _, dir := range share.Dirs {
		fetchedAt, err := time.Parse(time.RFC3339Nano, dir.FetchedAt)
		if err != nil {
			*skippedCount++
			continue
		}
		// ReplaceShareCacheDir treats equal timestamps as replaceable for crawl
		// idempotency; the import contract is strict-newer, so decide here.
		if prev, ok := storedFetched[dir.FolderID]; ok && !fetchedAt.After(prev) {
			*skippedCount++
			continue
		}
		cacheEntries := make([]store.ShareCacheEntry, 0, len(dir.Items))
		for _, item := range dir.Items {
			cacheEntries = append(cacheEntries, store.ShareCacheEntry{
				ID: item.ID,
				// The row belongs to the directory being imported, exactly as
				// the crawler forces it. Trusting the file's parent_id would let
				// a hand-edited export create cross-parent rows and corrupt
				// subtree search and path building.
				ParentID:     dir.FolderID,
				Name:         item.Name,
				Kind:         item.Kind,
				Size:         item.Size,
				Category:     item.Category,
				MimeType:     item.MimeType,
				ModifiedTime: item.ModifiedTime,
				Phase:        item.Phase,
				Restored:     item.Restored,
				Favorited:    item.Favorited,
			})
		}
		replaced, err := deps.Store.ReplaceShareCacheDir(ctx, uid, share.ShareID,
			dir.FolderID, fetchedAt, dir.Complete, cacheEntries)
		if err != nil {
			return fmt.Errorf("%w: %v", errShareCacheStore, err)
		}
		if !replaced {
			*skippedCount++
			continue
		}
		storedFetched[dir.FolderID] = fetchedAt
		*dirs++
		*entries += len(cacheEntries)
	}

	importedAt, err := time.Parse(time.RFC3339Nano, share.IndexedAt)
	if err != nil {
		return nil
	}
	existing, err := deps.Store.GetShareCacheState(ctx, uid, share.ShareID)
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %v", errShareCacheStore, err)
	}
	existingAt, _ := time.Parse(time.RFC3339Nano, existing.IndexedAt)
	if !importedAt.After(existingAt) {
		return nil
	}
	// Count what is actually cached after the merge, not what the file claimed:
	// skipped directories leave the previous rows in place and must be counted.
	surviving, err := deps.Store.ListShareCacheDirs(ctx, uid, share.ShareID)
	if err != nil {
		return fmt.Errorf("%w: %v", errShareCacheStore, err)
	}
	var survivingEntries int64
	for _, dir := range surviving {
		survivingEntries += dir.ItemCount
	}
	state := store.ShareCacheState{
		ShareID:     share.ShareID,
		Title:       share.Title,
		Owner:       share.Owner,
		IndexedAt:   share.IndexedAt,
		AttemptedAt: share.IndexedAt,
		Dirs:        int64(len(surviving)),
		Entries:     survivingEntries,
	}
	if err := deps.Store.PutShareCacheState(ctx, uid, state); err != nil {
		return fmt.Errorf("%w: %v", errShareCacheStore, err)
	}
	return nil
}

// shareCacheSearchItem maps one store hit to the snake_case wire shape.
// ShareCacheEntry carries no JSON tags (though the fields ShareCacheHit adds
// do), so every field is named explicitly here.
func shareCacheSearchItem(hit store.ShareCacheHit) map[string]any {
	path := make([]map[string]any, 0, len(hit.Path))
	for _, node := range hit.Path {
		path = append(path, map[string]any{"id": node.ID, "name": node.Name})
	}
	return map[string]any{
		"share_id":      hit.ShareID,
		"share_title":   hit.ShareTitle,
		"file_id":       hit.ID,
		"parent_id":     hit.ParentID,
		"name":          hit.Name,
		"kind":          hit.Kind,
		"size":          hit.Size,
		"category":      hit.Category,
		"mime_type":     hit.MimeType,
		"modified_time": hit.ModifiedTime,
		"restored":      hit.Restored,
		"favorited":     hit.Favorited,
		"path":          path,
	}
}

// shareCacheStatusItem maps one favourite and its indexing state. A share
// never attempted has zero-value state fields, and a share not crawling has
// zero progress. root carries the layered-TTL stamps of the share's root
// directory (empty when the share has no cached root yet).
func shareCacheStatusItem(fav store.ShareFavorite, st store.ShareCacheState, progress shareCacheProgress, favorited bool, root store.ShareCacheDir) map[string]any {
	return map[string]any{
		"share_id":         fav.ShareID,
		"favorited":        favorited,
		"share_title":      shareCacheTitle(fav, st, fav.ShareID),
		"owner":            st.Owner,
		"indexed_at":       st.IndexedAt,
		"attempted_at":     st.AttemptedAt,
		"updated_at":       shareCacheUpdatedAt(st),
		"status":           shareCacheDisplayStatus(st, progress),
		"dirs":             st.Dirs,
		"entries":          st.Entries,
		"truncated":        st.Truncated,
		"error":            st.Error,
		"error_kind":       st.ErrorKind,
		"next_retry_at":    shareCacheNextRetryAt(st),
		"layer":            string(root.Layer),
		"checked_at":       shareCacheWireTime(root.CheckedAt),
		"next_refresh_at":  shareCacheWireTime(root.NextRefreshAt),
		"last_accessed_at": shareCacheWireTime(root.LastAccessedAt),
		"crawling":         progress.Crawling,
		"folders_done":     progress.FoldersDone,
		"entries_done":     progress.EntriesDone,
	}
}

// shareCacheWireTime renders an optional cache timestamp the way the rest of
// the API does: empty for "never".
func shareCacheWireTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// shareCacheDisplayStatus is the one-line answer the manager shows. A partial
// pass outranks a failure: rows were written and the user can continue them.
func shareCacheDisplayStatus(st store.ShareCacheState, progress shareCacheProgress) string {
	switch {
	case progress.Crawling:
		return "crawling"
	case st.Truncated:
		return "partial"
	case st.Error != "":
		return "failed"
	case st.IndexedAt != "":
		return "indexed"
	}
	return "never"
}

// shareCacheNextRetryAt is when the crawler will try a failed share again,
// derived from the failure's cause. Empty when the last attempt succeeded.
func shareCacheNextRetryAt(st store.ShareCacheState) string {
	if st.Error == "" {
		return ""
	}
	at, ok := shareCacheRetryAt(st)
	if !ok {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}

// shareCacheUpdatedAt is when the cached rows were last touched. A truncated
// walk did write rows up to the moment it stopped, so its attempted_at is the
// update time; a complete walk is stamped by indexed_at. A failed or never-run
// share keeps the last complete index, if any.
func shareCacheUpdatedAt(st store.ShareCacheState) string {
	if st.Truncated && st.AttemptedAt != "" {
		return st.AttemptedAt
	}
	if st.IndexedAt != "" {
		return st.IndexedAt
	}
	// A failed pass that wrote rows before giving up has data of its own, so
	// the interruption time is the honest answer; one that wrote nothing has
	// never been indexed and keeps the empty stamp.
	if st.Error != "" && st.Dirs > 0 && st.AttemptedAt != "" {
		return st.AttemptedAt
	}
	return ""
}
