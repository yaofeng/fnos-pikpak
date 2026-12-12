package httpapi

import (
	"compress/gzip"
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
	shareCacheExportFormat  = store.ShareCacheExportFormat
	shareCacheExportVersion = store.ShareCacheExportVersion
	shareCacheImportLimit   = 256 << 20
)

// The v1 document lives in the store package so the HTTP export/import and the
// cold-data archive share one implementation. These aliases keep the routes and
// their tests on the same names.
type (
	shareCacheExportDoc   = store.ShareCacheExportDoc
	shareCacheExportShare = store.ShareCacheExportShare
	shareCacheExportDir   = store.ShareCacheExportDir
	shareCacheExportItem  = store.ShareCacheExportItem
)

var (
	errShareCacheMode = errors.New("unknown share cache refresh mode")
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
		restored, downloaded := shareHitStates(r.Context(), deps, id.UID, hits)
		for _, hit := range hits {
			ref := store.ShareDownloadRef{ShareID: hit.ShareID, FileID: hit.ID}
			items = append(items, shareCacheSearchItem(hit, restored[ref], downloaded[ref]))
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
		// Failure run ids are the persistent "new failure" signal for the client
		// alert diff. A read failure must not take the status page down.
		failureRuns, err := deps.Store.LatestFailedCacheRunIDs(r.Context(), id.UID)
		if err != nil {
			logShareCacheIssue(deps, "share cache: read latest failure runs", err)
			failureRuns = map[string]int64{}
		}

		items := make([]map[string]any, 0, len(favs))
		seen := make(map[string]bool, len(favs))
		for _, fav := range favs {
			seen[fav.ShareID] = true
			var progress shareCacheProgress
			if deps.ShareCache != nil {
				progress, _ = deps.ShareCache.Progress(id.UID, fav.ShareID)
			}
			items = append(items, shareCacheStatusItem(fav, byShare[fav.ShareID], progress, true,
				roots[fav.ShareID], failureRuns[fav.ShareID]))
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
					store.ShareFavorite{ShareID: st.ShareID}, st, progress, false,
					roots[st.ShareID], failureRuns[st.ShareID]))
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
			// Disk usage, the capacity cap, the remaining cold data and the last
			// retention result drive the cache management page's summary.
			if usage, ok := deps.Store.CacheMaintenanceStatus(r.Context()); ok {
				out["cache"].(map[string]any)["usage"] = usage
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

	mux.HandleFunc("POST /api/share-cache/retention", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSONBody(w, r) {
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		var payload struct {
			MaxBytes int64 `json:"max_bytes"`
			// Archive is a pointer so an omitted field keeps the safe default:
			// export the v1 JSON document before deleting anything.
			Archive *bool `json:"archive"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
			return
		}
		archive := true
		if payload.Archive != nil {
			archive = *payload.Archive
		}
		result, err := deps.Store.RunRetention(r.Context(), id.UID, store.RetentionOptions{
			Archive:  archive,
			MaxBytes: payload.MaxBytes,
		})
		if err != nil {
			switch {
			case errors.Is(err, store.ErrCacheDisabled):
				writeError(w, http.StatusConflict, "cache_disabled", "缓存拆分未启用")
			case errors.Is(err, store.ErrCacheRetentionRunning):
				writeError(w, http.StatusConflict, "retention_running", "缓存清理正在进行")
			default:
				writeError(w, http.StatusInternalServerError, "internal", "清理分享缓存失败")
			}
			return
		}
		writeJSON(w, http.StatusOK, result)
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
// The store writes the document one share at a time so a large index never has
// to be held in memory as a single document. A store failure mid-stream stops
// the response: headers are already sent, so no JSON error body can follow.
func exportShareCache(w http.ResponseWriter, r *http.Request, deps Deps, uid int) {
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
	_ = deps.Store.WriteShareCacheExport(r.Context(), uid, out)
}

// importShareCache replaces the current user's cache from a streamed v1 export
// file. The store owns the streaming decoder so the HTTP endpoint and the
// archive restore share one implementation; gzipped documents are accepted too.
func importShareCache(w http.ResponseWriter, r *http.Request, deps Deps, uid int) {
	if !requireJSONBody(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, shareCacheImportLimit)
	result, err := deps.Store.ImportShareCacheJSON(r.Context(), uid, body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "cache_too_large", "缓存文件超过 256 MiB")
		case errors.Is(err, store.ErrShareCacheStoreFailure):
			writeError(w, http.StatusInternalServerError, "internal", "导入分享缓存失败")
		default:
			writeError(w, http.StatusBadRequest, "bad_cache_format", "缓存文件格式不正确")
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// shareCacheSearchItem maps one store hit to the snake_case wire shape.
// ShareCacheEntry carries no JSON tags (though the fields ShareCacheHit adds
// do), so every field is named explicitly here.
func shareCacheSearchItem(hit store.ShareCacheHit, restored, downloaded bool) map[string]any {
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
		"restored":      restored,
		"downloaded":    downloaded,
		"favorited":     hit.Favorited,
		"path":          path,
	}
}

// shareCacheStatusItem maps one favourite and its indexing state. A share
// never attempted has zero-value state fields, and a share not crawling has
// zero progress. root carries the layered-TTL stamps of the share's root
// directory (empty when the share has no cached root yet).
func shareCacheStatusItem(fav store.ShareFavorite, st store.ShareCacheState, progress shareCacheProgress, favorited bool, root store.ShareCacheDir, failureRunID int64) map[string]any {
	return map[string]any{
		"share_id":      fav.ShareID,
		"favorited":     favorited,
		"share_title":   shareCacheTitle(fav, st, fav.ShareID),
		"owner":         st.Owner,
		"indexed_at":    st.IndexedAt,
		"attempted_at":  st.AttemptedAt,
		"updated_at":    shareCacheUpdatedAt(st),
		"status":        shareCacheDisplayStatus(st, progress),
		"dirs":          st.Dirs,
		"entries":       st.Entries,
		"truncated":     st.Truncated,
		"error":         st.Error,
		"error_kind":    st.ErrorKind,
		"next_retry_at": shareCacheNextRetryAt(st),
		// last_failure_run_id is the newest failed audit run for this share, or
		// 0 when none. It changes only on a real new failure, so the client can
		// alert once per failed attempt without reacting to attempted_at.
		"last_failure_run_id": failureRunID,
		"layer":               string(root.Layer),
		"checked_at":          shareCacheWireTime(root.CheckedAt),
		"next_refresh_at":     shareCacheWireTime(root.NextRefreshAt),
		"last_accessed_at":    shareCacheWireTime(root.LastAccessedAt),
		"crawling":            progress.Crawling,
		"folders_done":        progress.FoldersDone,
		"entries_done":        progress.EntriesDone,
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
