package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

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

		hits, total, truncated, err := deps.Store.SearchShareCache(r.Context(), id.UID,
			strings.TrimSpace(r.URL.Query().Get("share_id")),
			strings.TrimSpace(r.URL.Query().Get("folder_id")),
			query, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "搜索分享缓存失败")
			return
		}
		items := make([]map[string]any, 0, len(hits))
		for _, hit := range hits {
			items = append(items, shareCacheSearchItem(hit))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":     items,
			"total":     total,
			"truncated": truncated,
		})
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

		items := make([]map[string]any, 0, len(favs))
		for _, fav := range favs {
			var progress shareCacheProgress
			if deps.ShareCache != nil {
				progress, _ = deps.ShareCache.Progress(id.UID, fav.ShareID)
			}
			items = append(items, shareCacheStatusItem(fav, byShare[fav.ShareID], progress))
		}

		shares, dirs, entries, err := deps.Store.CountShareCache(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取分享缓存统计")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items": items,
			"totals": map[string]any{
				"shares":  shares,
				"dirs":    dirs,
				"entries": entries,
			},
		})
	})

	mux.HandleFunc("POST /api/share-cache/rebuild", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSONBody(w, r) {
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		shareID := strings.TrimSpace(r.URL.Query().Get("share_id"))
		if shareID == "" {
			var payload struct {
				ShareID string `json:"share_id"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
				writeError(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
				return
			}
			shareID = strings.TrimSpace(payload.ShareID)
		}
		if shareID != "" {
			if deps.ShareCache != nil {
				deps.ShareCache.Ensure(deps, id.UID, shareID, true)
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}

		favs, err := deps.Store.ListShareFavorites(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取分享收藏")
			return
		}
		if deps.ShareCache != nil {
			for _, fav := range favs {
				deps.ShareCache.Ensure(deps, id.UID, fav.ShareID, true)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("DELETE /api/share-cache", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		// Cancel first: advancing the generation makes an in-flight crawl
		// abandon its next write, so it cannot repopulate the rows cleared
		// below.
		if deps.ShareCache != nil {
			deps.ShareCache.CancelUser(id.UID)
		}
		if err := deps.Store.ClearShareCache(r.Context(), id.UID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "清空分享缓存失败")
			return
		}
		if err := deps.Store.ResetShareFavoriteStats(r.Context(), id.UID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "重置分享统计失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}

// shareCacheSearchItem maps one store hit to the snake_case wire shape. The
// store structs deliberately carry no JSON tags, so every field is named here.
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
// zero progress.
func shareCacheStatusItem(fav store.ShareFavorite, st store.ShareCacheState, progress shareCacheProgress) map[string]any {
	title := strings.TrimSpace(fav.DisplayTitle)
	if title == "" {
		title = strings.TrimSpace(fav.Title)
	}
	if title == "" {
		title = fav.ShareID
	}
	return map[string]any{
		"share_id":     fav.ShareID,
		"share_title":  title,
		"owner":        st.Owner,
		"indexed_at":   st.IndexedAt,
		"attempted_at": st.AttemptedAt,
		"dirs":         st.Dirs,
		"entries":      st.Entries,
		"truncated":    st.Truncated,
		"error":        st.Error,
		"crawling":     progress.Crawling,
		"folders_done": progress.FoldersDone,
		"entries_done": progress.EntriesDone,
	}
}
