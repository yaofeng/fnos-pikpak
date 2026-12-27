package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"fnos-pikpak/internal/applog"
	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/probe"
	"fnos-pikpak/internal/store"
)

// maxShareFileIDs caps one restore request, matching the other batch routes.
const maxShareFileIDs = 200

// registerShareRoutes serves the share browser: open a link, walk its
// folders, mint signed stream/download URLs, restore files, and keep
// favourites. The upstream pass-code token stays in the server-side session;
// the client only ever names a share id.
func registerShareRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/share", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		if deps.ShareCache != nil {
			deps.ShareCache.NoteInteractive()
		}
		shareID, savedTitle, passCode, ok := resolveShareTarget(w, r, deps, id.UID)
		if !ok {
			return
		}
		// The share browser is a default-account surface: open, browse and
		// links all act as one identity, so the pass-code session they share
		// is keyed under that account's id.
		client, acct, ok := defaultAccountClient(w, r, deps)
		if !ok {
			return
		}
		// refresh=1 skips the cache. Otherwise a favourite whose root is indexed is
		// answered from SQLite; a session lost to a restart is seeded with one
		// GetShare so the rest of the browser keeps working. Protected favourites
		// take the same path: the saved pass code seeds the session, and a live
		// pass-code form only appears when there is no favourite.
		if strings.TrimSpace(r.URL.Query().Get("refresh")) != "1" {
			if fav, found := shareFavoriteTarget(r, deps, id.UID); found {
				if serveCachedShareRoot(r.Context(), w, deps, id.UID, client, acct, fav) {
					return
				}
			}
		}
		info, err := client.GetShare(r.Context(), shareID, passCode)
		switch {
		case errors.Is(err, pikpak.ErrPassCodeRequired):
			writeError(w, http.StatusBadRequest, "pass_code_required", "该分享需要访问密码")
			return
		case errors.Is(err, pikpak.ErrPassCodeWrong):
			writeError(w, http.StatusBadRequest, "pass_code_wrong", "访问密码不正确")
			return
		case errors.Is(err, pikpak.ErrShareUnavailable):
			writeError(w, http.StatusNotFound, "share_unavailable", "分享已失效或已被取消")
			return
		case err != nil:
			writeUpstreamError(w, err)
			return
		}
		// The code the request carried — typed into the query or sealed in the
		// favourite — is remembered in plaintext, so a later restore can
		// reopen the share as another account.
		deps.ShareSessions.put(id.UID, acct.ID, shareID, info.PassCodeToken, passCode, time.Now())

		// GetShare answers the root's first page only. Top it up to the same
		// three-page first screen a browse uses, then record it. A partial open
		// never downgrades a complete cached root: the crawler may already hold
		// the whole directory.
		_, favErr := deps.Store.ShareFavoriteByShareID(r.Context(), id.UID, shareID)
		isFav := favErr == nil
		entries, complete := syncShareRootAfterOpen(r.Context(), deps, client, id.UID, shareID,
			info.PassCodeToken, info, isFav)

		// 分享收藏夹 never walks a share on open; the background indexer does
		// it when the cached tree is missing or stale.
		if isFav {
			deps.ShareCache.Ensure(deps, id.UID, shareID, false)
			deps.ShareCache.EnsureChildren(deps, id.UID, shareID, entries, shareCachePriorityRecent)
		}

		title := info.Title
		if title == "" {
			title = savedTitle
		}
		if title == "" {
			title = shareID
		}
		payload := map[string]any{
			"share_id":  shareID,
			"title":     title,
			"owner":     info.Owner,
			"protected": passCode != "",
		}
		if dir, rows, next, total, partial, err := deps.Store.GetShareCacheDirPage(
			r.Context(), id.UID, shareID, "", "", shareCachePageSize); err == nil {
			now := time.Now()
			touchShareCacheDirAccess(r.Context(), deps, id.UID, shareID, "", now)
			for k, v := range shareDirPageFields(dir, shareCacheItems(r.Context(), deps, id.UID, shareID, rows), next, total,
				partial || shareCacheDirDue(dir, now),
				shareCacheDirRefreshing(r.Context(), deps, id.UID, shareID, "", now)) {
				payload[k] = v
			}
		} else {
			// Degraded: the cache write failed, but the open itself worked.
			items := shareCacheItems(r.Context(), deps, id.UID, shareID, entries)
			total := len(items)
			if len(items) > shareCachePageSize {
				items = items[:shareCachePageSize]
			}
			payload["items"] = items
			payload["next_page_token"] = ""
			payload["total"] = total
			payload["truncated"] = !complete || total > len(items)
			payload["stale"] = false
			payload["fetched_at"] = ""
			payload["checked_at"] = ""
			payload["error_kind"] = ""
			payload["generation"] = 0
			payload["refreshing"] = false
		}
		writeJSON(w, http.StatusOK, payload)
	})

	mux.HandleFunc("GET /api/share/files", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		shareID := strings.TrimSpace(r.URL.Query().Get("share_id"))
		client, acct, ok := defaultAccountClient(w, r, deps)
		if !ok {
			return
		}
		if deps.ShareCache != nil {
			deps.ShareCache.NoteInteractive()
		}
		if shareID == "" {
			writeError(w, http.StatusBadRequest, "bad_share_link", "缺少分享编号")
			return
		}
		refresh := strings.TrimSpace(r.URL.Query().Get("refresh")) == "1"
		folderID := strings.TrimSpace(r.URL.Query().Get("parent_id"))
		pageToken := strings.TrimSpace(r.URL.Query().Get("page_token"))
		now := time.Now()

		// Cache first: a complete fresh directory needs no pass-code token and
		// no upstream call. A stale favourite still shows its rows and queues
		// that directory's background task; a stale link is fetched again below.
		// A cache read failure is a miss, never an error: the live listing can
		// still be fetched.
		if !refresh {
			dir, entries, next, total, partial, err := deps.Store.GetShareCacheDirPage(
				r.Context(), id.UID, shareID, folderID, pageToken, shareCachePageSize)
			switch {
			case err == nil:
				isFav := shareCacheIsFavorite(r.Context(), deps, id.UID, shareID)
				stale := partial || shareCacheDirDue(dir, now)
				touchShareCacheDirAccess(r.Context(), deps, id.UID, shareID, folderID, now)
				// A favourite serves stale rows while it refreshes behind the
				// page. A link's stale snapshot is a miss on its first page, but
				// a walk already in flight keeps its cursor: the generation
				// guard stops it if the snapshot changes under it.
				if isFav || !stale || pageToken != "" {
					if stale || !dir.Complete {
						queueShareDirRefresh(deps, id.UID, shareID, folderID, isFav)
					}
					writeShareDirPage(w, dir, shareCacheItems(r.Context(), deps, id.UID, shareID, entries), next, total, stale,
						shareCacheDirRefreshing(r.Context(), deps, id.UID, shareID, folderID, now))
					return
				}
			case errors.Is(err, store.ErrShareCachePageStale):
				writeSharePageStale(w)
				return
			case errors.Is(err, store.ErrShareCachePageCursor):
				writeError(w, http.StatusBadRequest, "bad_page_token", "分页游标不合法")
				return
			case errors.Is(err, store.ErrNotFound):
				if pageToken != "" {
					writeSharePageStale(w)
					return
				}
			case err != nil:
				logShareCacheIssue(deps, "share cache: read directory page", err)
			}
		}

		if pageToken != "" {
			// A cursor with no snapshot behind it cannot be continued by a new
			// walk; the client must restart from the first page.
			writeSharePageStale(w)
			return
		}

		token, ok := shareToken(w, deps, id.UID, acct.ID, shareID)
		if !ok {
			return
		}
		items, complete, nextUpstream, pagesFetched, err := fetchShareDirFirst(
			r.Context(), client, shareID, folderID, token, "", shareDirPageBudget(deps))
		if err != nil {
			writeUpstreamError(w, err)
			return
		}
		entries := shareCacheEntriesFromFiles(r.Context(), deps, id.UID, shareID, folderID, items)
		if _, err := deps.Store.ReplaceShareCacheDir(r.Context(), id.UID, shareID, folderID, now, complete, entries); err != nil {
			// The listing was fetched; a broken cache must not fail it.
			logShareCacheIssue(deps, "share cache: record fetched directory", err)
		}
		isFav := shareCacheIsFavorite(r.Context(), deps, id.UID, shareID)
		if !complete {
			queueShareDirContinuation(deps, r.Context(), id.UID, shareID, folderID, isFav, entries,
				store.CacheJobCheckpoint{PageToken: nextUpstream, PagesDone: pagesFetched, EntriesDone: len(entries)})
		}
		if !refresh {
			ensureShareCacheForFavorite(r.Context(), deps, id.UID, shareID)
			deps.ShareCache.EnsureChildren(deps, id.UID, shareID, entries, shareCachePriorityRecent)
		}
		// Answer from the cache page so rows and cursor come from the same
		// snapshot; a failed cache write degrades to the in-memory rows.
		if dir, rows, next, total, partial, err := deps.Store.GetShareCacheDirPage(
			r.Context(), id.UID, shareID, folderID, "", shareCachePageSize); err == nil {
			touchShareCacheDirAccess(r.Context(), deps, id.UID, shareID, folderID, now)
			writeShareDirPage(w, dir, shareCacheItems(r.Context(), deps, id.UID, shareID, rows), next, total,
				partial || shareCacheDirDue(dir, now),
				shareCacheDirRefreshing(r.Context(), deps, id.UID, shareID, folderID, now))
			return
		}
		writeShareDirDegraded(w, r.Context(), deps, id.UID, shareID, entries, complete,
			shareCacheDirRefreshing(r.Context(), deps, id.UID, shareID, folderID, now))
	})

	mux.HandleFunc("GET /api/share/file", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		shareID := strings.TrimSpace(r.URL.Query().Get("share_id"))
		fileID := strings.TrimSpace(r.URL.Query().Get("file_id"))
		if fileID == "" {
			writeError(w, http.StatusBadRequest, "bad_ids", "缺少文件编号")
			return
		}
		client, acct, ok := defaultAccountClient(w, r, deps)
		if !ok {
			return
		}
		token, ok := shareToken(w, deps, id.UID, acct.ID, shareID)
		if !ok {
			return
		}
		link, err := client.GetShareFileLink(r.Context(), shareID, fileID, token)
		if err != nil {
			writeUpstreamError(w, err)
			return
		}
		now := time.Now()
		t, err := signShareStreamToken(r.Context(), deps, id.UID, acct.ID, shareID, fileID, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法签发播放链接")
			return
		}
		escShare, escFile := url.PathEscape(shareID), url.PathEscape(fileID)
		out := map[string]any{
			"file_id":      fileID,
			"name":         link.Name,
			"mime":         link.Mime,
			"size":         link.Size,
			"stream_url":   "/api/share/stream/" + escShare + "/" + escFile + "?t=" + t,
			"download_url": "/api/share/download/" + escShare + "/" + escFile + "?t=" + t,
		}
		// IINA plays the share's own link; the proxy URL cannot be handed to
		// an external player.
		if videoPlayer(r.Context(), deps, id.UID) == "iina" {
			out["direct_url"] = link.URL
		}
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("POST /api/share/restore", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ShareID string   `json:"share_id"`
			FileIDs []string `json:"file_ids"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		shareID := strings.TrimSpace(body.ShareID)
		if len(body.FileIDs) == 0 || len(body.FileIDs) > maxShareFileIDs {
			writeError(w, http.StatusBadRequest, "bad_ids", "一次需要选择 1 到 200 个文件")
			return
		}
		if shareID == "" {
			writeError(w, http.StatusBadRequest, "bad_share_link", "缺少分享编号")
			return
		}
		slog.InfoContext(r.Context(), "share_restore_start", "uid", id.UID,
			"share_id", shareID, "count", len(body.FileIDs))
		// The pass code lives in the default account's session — the one
		// opening the share seeded. Every account is reopened with it, because
		// each account needs its own pass-code token to restore.
		acct, err := deps.resolveAccount(r.Context(), id.UID, "")
		if err != nil {
			switch {
			case errors.Is(err, pikpak.ErrNotBound):
				writeError(w, http.StatusUnauthorized, "not_bound", "请先绑定 PikPak 账号")
			default:
				writeError(w, http.StatusInternalServerError, "internal", "无法读取账号")
			}
			return
		}
		_, passCode, ok := deps.ShareSessions.get(id.UID, acct.ID, shareID, time.Now())
		if !ok {
			writeError(w, http.StatusBadRequest, "share_session_missing", "分享会话已过期，请重新打开分享")
			return
		}
		clients, ok := restoreClients(w, r, deps, acct)
		if !ok {
			return
		}
		// The restore lands on the first account that takes it, tried in
		// random order so the load spreads. A failure that is the account's
		// own (quota, rate limit, outage) rotates to the next; a refusal that
		// travels with the share — a wrong pass code above all — would fail on
		// every account the same way, so it stops the loop with the answer
		// already written.
		aw := &answeredWriter{ResponseWriter: w}
		type refusal struct{ name, reason string }
		var refused []refusal
		for _, nc := range clients {
			token, _, err := openShareFor(aw, r, deps, id.UID, nc.Account, shareID, passCode)
			if err != nil {
				if aw.wrote {
					return
				}
				refused = append(refused, refusal{
					name:   accountLabel(nc.Account),
					reason: strings.TrimSpace(probe.Redact(err.Error())),
				})
				continue
			}
			// Snapshot before the restore so an empty task file_id still has
			// a diff to identify the new copies. The snapshot only covers the
			// account about to restore, and only when a restore really runs.
			before, snapErr := snapshotRestoreTargets(r.Context(), nc.C)
			if snapErr != nil {
				slog.WarnContext(r.Context(), "share_restore_snapshot_failed", "uid", id.UID,
					"share_id", shareID, "account_id", nc.Account.ID, "err", snapErr)
			}
			taskID, err := nc.C.RestoreShare(r.Context(), shareID, token, body.FileIDs)
			if err != nil {
				if !isAccountLevelErr(err) {
					writeUpstreamError(w, err)
					return
				}
				refused = append(refused, refusal{
					name:   accountLabel(nc.Account),
					reason: strings.TrimSpace(probe.Redact(err.Error())),
				})
				continue
			}
			slog.InfoContext(r.Context(), "share_restore_submitted", "uid", id.UID,
				"share_id", shareID, "account_id", nc.Account.ID,
				"task_id", taskID, "count", len(body.FileIDs))
			// Registration waits for the task in the background; the route
			// answers now. Failures there are logged and change nothing here.
			// Detach keeps identity and request_id so the background events
			// stay correlated with this HTTP request.
			bgCtx := applog.DetachForBackground(r.Context())
			go registerRestoredCopies(bgCtx, deps, id.UID, shareID,
				nc.Account.ID, nc.C, taskID, append([]string(nil), body.FileIDs...), before)
			resp := map[string]any{"ok": true}
			if nc.Account.ID != "" {
				resp["account_id"] = nc.Account.ID
				resp["account_name"] = accountLabel(nc.Account)
			}
			writeJSON(w, http.StatusOK, resp)
			return
		}
		parts := make([]string, len(refused))
		for i, rf := range refused {
			parts[i] = rf.name + "：" + rf.reason
		}
		slog.WarnContext(r.Context(), "share_restore_failed", "uid", id.UID,
			"share_id", shareID, "count", len(body.FileIDs), "reason", strings.Join(parts, "；"))
		writeError(w, http.StatusTooManyRequests, "all_accounts_failed", strings.Join(parts, "；"))
	})

	registerShareFavoriteRoutes(mux, deps)
}

// resolveShareTarget reads the share from a link (or a favourite), returning
// the id and the pass code the request carries.
func resolveShareTarget(w http.ResponseWriter, r *http.Request, deps Deps, uid int) (shareID, title, passCode string, ok bool) {
	if raw := strings.TrimSpace(r.URL.Query().Get("favorite_id")); raw != "" {
		favID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || favID <= 0 {
			writeError(w, http.StatusBadRequest, "bad_ids", "收藏编号不合法")
			return "", "", "", false
		}
		fav, err := deps.Store.GetShareFavorite(r.Context(), uid, favID)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "favorite_not_found", "收藏不存在")
			return "", "", "", false
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取收藏失败")
			return "", "", "", false
		}
		return fav.ShareID, fav.Title, fav.PassCode, true
	}

	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("share_id"))
	}
	if raw == "" {
		writeError(w, http.StatusBadRequest, "bad_share_link", "请提供分享链接")
		return "", "", "", false
	}
	shareID, fromLink, err := pikpak.ParseShareLink(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_share_link", "这不是 PikPak 分享链接")
		return "", "", "", false
	}
	passCode = strings.TrimSpace(r.URL.Query().Get("pass_code"))
	if passCode == "" {
		passCode = fromLink
	}
	return shareID, "", passCode, true
}

// shareDirFirstPages bounds the synchronous first-screen fill. Three upstream
// pages (100 entries each) are enough to paint the first screen; the rest of a
// large directory continues in a P0 directory task.
const shareDirFirstPages = 3

// shareDirSyncFallbackPages is the pre-PR-4 synchronous walk budget used when
// the durable queue is disabled (PIKPAK_CACHE_JOBS=off, or the split cache is
// off): no background task will fetch the rest, so the first request keeps the
// old 20-page bound instead of stopping at 300 rows forever.
const shareDirSyncFallbackPages = 20

// shareDirPageBudget is how many upstream pages one synchronous fill may read.
func shareDirPageBudget(deps Deps) int {
	if shareCacheJobsEnabled(deps) {
		return shareDirFirstPages
	}
	return shareDirSyncFallbackPages
}

// shareCachePageSize is the maximum rows one directory response carries.
const shareCachePageSize = store.ShareCachePageSize

// shareFavoriteTarget resolves the favourite named by ?favorite_id, when there
// is one. resolveShareTarget already validated and resolved it; this second
// read exists because the cache path needs the metadata the share id alone
// cannot carry (display title, protected flag).
func shareFavoriteTarget(r *http.Request, deps Deps, uid int) (store.ShareFavorite, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("favorite_id"))
	if raw == "" {
		return store.ShareFavorite{}, false
	}
	favID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || favID <= 0 {
		return store.ShareFavorite{}, false
	}
	fav, err := deps.Store.GetShareFavorite(r.Context(), uid, favID)
	if err != nil {
		return store.ShareFavorite{}, false
	}
	return fav, true
}

// shareOpenComplete reports whether an open's root listing can be trusted as
// the whole directory. A next page means it cannot; a listing with no files
// cannot prove the folder was read at all, because some PikPak responses omit
// the files array while still reporting no next page.
func shareOpenComplete(info pikpak.ShareInfo) bool {
	return info.NextPageToken == "" && len(info.Files) > 0
}

// shareCacheRootComplete reports whether a complete root row is already on
// record, so an open that only saw a partial first page does not downgrade it.
func shareCacheRootComplete(ctx context.Context, deps Deps, uid int, shareID string) bool {
	dir, err := deps.Store.GetShareCacheDirMeta(ctx, uid, shareID, "")
	return err == nil && dir.Complete
}

// logShareCacheIssue records a cache failure that the live listing survives.
// The cache is an accelerator: a read that fails is a miss, a write that fails
// leaves the previous rows in place, and neither should fail the request.
func logShareCacheIssue(deps Deps, msg string, err error) {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Warn(msg, "err", err)
}

// shareCacheTitle prefers the name the user gave the favourite, then the name
// the index recorded, then the raw share id.
func shareCacheTitle(fav store.ShareFavorite, state store.ShareCacheState, shareID string) string {
	if title := strings.TrimSpace(fav.DisplayTitle); title != "" {
		return title
	}
	if title := strings.TrimSpace(fav.Title); title != "" {
		return title
	}
	if title := strings.TrimSpace(state.Title); title != "" {
		return title
	}
	return shareID
}

// serveCachedShareRoot answers /api/share from the indexed root of an
// unprotected favourite. It reports whether it handled the request: a missing,
// stale or partial root falls back to the upstream open.
//
// A cache hit still has to leave a pass-code session behind. After a restart
// the token is gone even though the tree is fresh, so the share is opened once
// (exactly the call the old handler made) and its root cache refreshed.
func serveCachedShareRoot(ctx context.Context, w http.ResponseWriter, deps Deps, uid int, client *pikpak.Client, acct store.PikPakAccount, fav store.ShareFavorite) bool {
	now := time.Now()
	dir, entries, next, total, partial, err := deps.Store.GetShareCacheDirPage(
		ctx, uid, fav.ShareID, "", "", shareCachePageSize)
	if err != nil {
		return false
	}
	touchShareCacheDirAccess(ctx, deps, uid, fav.ShareID, "", now)
	fresh := !shareCacheDirDue(dir, now) && !partial
	state, _ := deps.Store.GetShareCacheState(ctx, uid, fav.ShareID)
	title := shareCacheTitle(fav, state, fav.ShareID)
	owner := strings.TrimSpace(state.Owner)
	if owner == "" {
		owner = strings.TrimSpace(fav.OwnerName)
	}
	write := func(owner string) {
		payload := shareDirPageFields(dir, shareCacheItems(ctx, deps, uid, fav.ShareID, entries), next, total, !fresh,
			shareCacheDirRefreshing(ctx, deps, uid, fav.ShareID, "", time.Now()))
		payload["share_id"] = fav.ShareID
		payload["title"] = title
		payload["owner"] = owner
		payload["protected"] = fav.Protected
		writeJSON(w, http.StatusOK, payload)
	}

	if _, _, ok := deps.ShareSessions.get(uid, acct.ID, fav.ShareID, now); ok {
		// Queue before writing the payload so `refreshing` describes what the
		// browser can actually poll for.
		if fresh {
			deps.ShareCache.Ensure(deps, uid, fav.ShareID, false)
		} else {
			// The old root is served immediately and only this directory is
			// queued; the browser never waits for the refresh.
			deps.ShareCache.EnsureDir(deps, uid, fav.ShareID, "", shareCachePriorityRoot)
		}
		write(owner)
		return true
	}

	// Seed the missing session with the one call the old handler always made.
	// A stale root still needs this before the browser can walk into it, so
	// the refresh hint is queued after the response either way.
	info, err := client.GetShare(ctx, fav.ShareID, fav.PassCode)
	switch {
	case errors.Is(err, pikpak.ErrPassCodeRequired):
		writeError(w, http.StatusBadRequest, "pass_code_required", "该分享需要访问密码")
		return true
	case errors.Is(err, pikpak.ErrPassCodeWrong):
		writeError(w, http.StatusBadRequest, "pass_code_wrong", "访问密码不正确")
		return true
	case errors.Is(err, pikpak.ErrShareUnavailable):
		writeError(w, http.StatusNotFound, "share_unavailable", "分享已失效或已被取消")
		return true
	case err != nil:
		// The upstream is unavailable, but the cached rows are still a usable
		// first screen; the queued refresh finishes when it recovers.
		logShareCacheIssue(deps, "share cache: seed session for cached root", err)
		deps.ShareCache.EnsureDir(deps, uid, fav.ShareID, "", shareCachePriorityRoot)
		write(owner)
		return true
	}
	deps.ShareSessions.put(uid, acct.ID, fav.ShareID, info.PassCodeToken, fav.PassCode, now)

	// GetShare was only needed to seed the session. Its listing replaces the
	// cached root only when it can be trusted; an empty or partial listing (a
	// response that omitted files) must not wipe the good rows loaded above or
	// shrink the response to nothing.
	if shareOpenComplete(info) {
		freshRows := shareCacheEntriesFromFiles(ctx, deps, uid, fav.ShareID, "", info.Files)
		if _, err := deps.Store.ReplaceShareCacheDir(ctx, uid, fav.ShareID, "", now, true, freshRows); err != nil {
			logShareCacheIssue(deps, "share cache: refresh root after session seed", err)
		} else if nextDir, rows, n, tot, part, err := deps.Store.GetShareCacheDirPage(
			ctx, uid, fav.ShareID, "", "", shareCachePageSize); err == nil {
			dir, entries, next, total, partial = nextDir, rows, n, tot, part
			fresh = !shareCacheDirDue(nextDir, now) && !part
		}
	}
	if strings.TrimSpace(owner) == "" {
		owner = strings.TrimSpace(info.Owner)
	}
	// Seeding the session says nothing about the rest of the directory (an
	// open only carries the first page), so the root is queued as a directory
	// task; the executor skips it when it is already complete and fresh.
	deps.ShareCache.EnsureDir(deps, uid, fav.ShareID, "", shareCachePriorityRoot)
	write(owner)
	return true
}

// shareCacheItems renders cached rows in the same JSON shape a live listing
// uses, so the browser cannot tell a cached listing from a live one.
func shareCacheItems(ctx context.Context, deps Deps, uid int, shareID string, entries []store.ShareCacheEntry) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		raw, _ := json.Marshal(pikpak.File{
			ID:           e.ID,
			ParentID:     e.ParentID,
			Name:         e.Name,
			Kind:         e.Kind,
			Size:         e.Size,
			Phase:        e.Phase,
			Category:     e.Category,
			MimeType:     e.MimeType,
			ModifiedTime: e.ModifiedTime,
		})
		var item map[string]any
		_ = json.Unmarshal(raw, &item)
		item["restored"] = false
		item["favorited"] = e.Favorited
		out = append(out, item)
	}
	markShareItems(ctx, deps, uid, shareID, out)
	return out
}

// fetchShareDirFirst reads up to maxPages of one directory, starting at
// startToken ("" for the first page). complete is true only when the last page
// carried no next token; nextToken is where a continuation job resumes.
func fetchShareDirFirst(ctx context.Context, client *pikpak.Client, shareID, folderID, token, startToken string, maxPages int) (items []pikpak.File, complete bool, nextToken string, pages int, err error) {
	if maxPages <= 0 {
		return nil, false, startToken, 0, nil
	}
	pageToken := startToken
	for ; pages < maxPages; pages++ {
		page, err := client.ListShareFiles(ctx, shareID, folderID, token, pageToken)
		if err != nil {
			return nil, false, pageToken, pages, err
		}
		items = append(items, page.Items...)
		if page.NextPageToken == "" {
			return items, true, "", pages + 1, nil
		}
		pageToken = page.NextPageToken
	}
	return items, false, pageToken, pages, nil
}

// shareCacheIsFavorite reports whether this share is in 分享收藏夹. It decides
// whether a directory hint may use the share queue or the link queue.
func shareCacheIsFavorite(ctx context.Context, deps Deps, uid int, shareID string) bool {
	_, err := deps.Store.ShareFavoriteByShareID(ctx, uid, shareID)
	return err == nil
}

// queueShareDirRefresh asks the background queue to refresh one directory. A
// favourite uses the normal directory task; a link uses the link task, which
// only finishes the directory on screen.
func queueShareDirRefresh(deps Deps, uid int, shareID, folderID string, isFav bool) {
	if deps.ShareCache == nil {
		return
	}
	if isFav {
		deps.ShareCache.EnsureDir(deps, uid, shareID, folderID, shareCachePriorityInteractive)
		return
	}
	deps.ShareCache.EnsureLinkDir(deps, uid, shareID, folderID)
}

// queueShareDirContinuation queues the rest of a directory whose first pages
// were just fetched synchronously. The pages and checkpoint are committed with
// the job in one transaction, so the first claim resumes after them instead of
// fetching them twice (or racing a claim that saw an empty staging table).
func queueShareDirContinuation(deps Deps, ctx context.Context, uid int, shareID, folderID string, isFav bool, entries []store.ShareCacheEntry, cp store.CacheJobCheckpoint) {
	if deps.ShareCache == nil {
		return
	}
	if isFav {
		deps.ShareCache.EnsureDirSeeded(deps, uid, shareID, folderID, shareCachePriorityInteractive, entries, cp)
		return
	}
	deps.ShareCache.EnsureLinkDirSeeded(deps, uid, shareID, folderID, entries, cp)
}

// shareDirPageFields is the directory payload every browse-shaped response
// shares. truncated says this response is not the whole directory: a cursor
// exists, or the cached snapshot itself is still filling. stale says the
// snapshot is past its calibration window or incomplete; error_kind names a
// failed refresh that left the previous snapshot in place; refreshing says a
// directory task is queued or running now, which is the only case the browser
// may poll for.
func shareDirPageFields(dir store.ShareCacheDir, items []map[string]any, next string, total int, stale, refreshing bool) map[string]any {
	fetchedAt := ""
	if !dir.FetchedAt.IsZero() {
		fetchedAt = dir.FetchedAt.UTC().Format(time.RFC3339Nano)
	}
	checkedAt := ""
	if !dir.CheckedAt.IsZero() {
		checkedAt = dir.CheckedAt.UTC().Format(time.RFC3339Nano)
	}
	return map[string]any{
		"items":           items,
		"next_page_token": next,
		"total":           total,
		"truncated":       next != "" || !dir.Complete,
		"stale":           stale,
		"fetched_at":      fetchedAt,
		"checked_at":      checkedAt,
		"error_kind":      dir.ErrorKind,
		"generation":      dir.Generation,
		"refreshing":      refreshing,
	}
}

// shareCacheDirRefreshing reports whether a directory task is queued and due,
// or already running. It is deliberately narrower than "stale": a directory
// merely past its TTL does not justify polling, and a task serving its backoff
// must not either. A disabled queue never refreshes, so it reports false.
func shareCacheDirRefreshing(ctx context.Context, deps Deps, uid int, shareID, folderID string, now time.Time) bool {
	if deps.Store == nil || deps.ShareCache == nil || !shareCacheJobsEnabled(deps) {
		return false
	}
	job, ok, err := deps.Store.ActiveCacheJob(ctx, uid, shareID, folderID)
	if err != nil || !ok {
		return false
	}
	if job.State == store.CacheJobRunning {
		return true
	}
	return job.NotBefore.IsZero() || !now.Before(job.NotBefore)
}

// writeShareDirPage answers one directory page.
func writeShareDirPage(w http.ResponseWriter, dir store.ShareCacheDir, items []map[string]any, next string, total int, stale, refreshing bool) {
	writeJSON(w, http.StatusOK, shareDirPageFields(dir, items, next, total, stale, refreshing))
}

// writeShareDirDegraded answers a browse whose cache write failed: the live
// rows are still a valid first page, they just carry no useful cursor.
func writeShareDirDegraded(w http.ResponseWriter, ctx context.Context, deps Deps, uid int, shareID string, entries []store.ShareCacheEntry, complete, refreshing bool) {
	items := shareCacheItems(ctx, deps, uid, shareID, entries)
	total := len(items)
	if len(items) > shareCachePageSize {
		items = items[:shareCachePageSize]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":           items,
		"next_page_token": "",
		"total":           total,
		"truncated":       !complete || total > len(items),
		"stale":           false,
		"fetched_at":      "",
		"checked_at":      "",
		"error_kind":      "",
		"generation":      0,
		"refreshing":      refreshing,
	})
}

// writeSharePageStale tells a client its cursor no longer belongs to the
// directory snapshot. The code is the retry signal: load page one again.
func writeSharePageStale(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "share_cache_page_stale", "目录已刷新，请从第一页重新加载")
}

// syncShareRootAfterOpen fills the root's first screen after a live open and
// records it. A partial open never downgrades an existing complete root; in
// that case the rows are left untouched and the cached snapshot answers.
func syncShareRootAfterOpen(ctx context.Context, deps Deps, client *pikpak.Client, uid int, shareID, passToken string, info pikpak.ShareInfo, isFav bool) ([]store.ShareCacheEntry, bool) {
	openEntries := shareCacheEntriesFromFiles(ctx, deps, uid, shareID, "", info.Files)
	trusted := shareOpenComplete(info)
	if !trusted && shareCacheRootComplete(ctx, deps, uid, shareID) {
		return openEntries, false
	}
	entries := openEntries
	complete := trusted
	nextToken := info.NextPageToken
	pages := 1
	budget := shareDirPageBudget(deps)
	switch {
	case len(info.Files) == 0 && info.NextPageToken == "":
		// Some PikPak responses omit the files array while still ending the
		// page; read the listing rather than trusting an empty root.
		entries = nil
		pages = 0
		if fetched, done, tok, n, err := fetchShareDirFirst(ctx, client, shareID, "", passToken, "", budget); err != nil {
			logShareCacheIssue(deps, "share cache: fetch opened root", err)
		} else {
			entries, complete, nextToken, pages = shareCacheEntriesFromFiles(ctx, deps, uid, shareID, "", fetched), done, tok, n
		}
	case !trusted:
		if extra, done, tok, n, err := fetchShareDirFirst(ctx, client, shareID, "", passToken, info.NextPageToken, budget-1); err != nil {
			// Keep the open's own rows and let the queued task continue.
			logShareCacheIssue(deps, "share cache: finish opened root", err)
		} else {
			entries = append(entries, shareCacheEntriesFromFiles(ctx, deps, uid, shareID, "", extra)...)
			complete, nextToken, pages = done, tok, pages+n
		}
	}
	if _, err := deps.Store.ReplaceShareCacheDir(ctx, uid, shareID, "", time.Now(), complete, entries); err != nil {
		logShareCacheIssue(deps, "share cache: record opened root", err)
	}
	if !complete {
		queueShareDirContinuation(deps, ctx, uid, shareID, "", isFav, entries,
			store.CacheJobCheckpoint{PageToken: nextToken, PagesDone: pages, EntriesDone: len(entries)})
	}
	return entries, complete
}

// ensureShareCacheForFavorite queues the background indexer only for shares the
// user saved: the crawler refuses an unfavourited share, and the queued job
// would hold the single crawl slot for nothing.
func ensureShareCacheForFavorite(ctx context.Context, deps Deps, uid int, shareID string) {
	if _, err := deps.Store.ShareFavoriteByShareID(ctx, uid, shareID); err == nil {
		deps.ShareCache.Ensure(deps, uid, shareID, false)
	}
}

// shareToken returns the cached pass-code token of a share opened under one
// account. Sessions are per account, so every reader must name the account
// the open wrote.
func shareToken(w http.ResponseWriter, deps Deps, uid int, accountID, shareID string) (string, bool) {
	if shareID == "" {
		writeError(w, http.StatusBadRequest, "bad_share_link", "缺少分享编号")
		return "", false
	}
	token, _, ok := deps.ShareSessions.get(uid, accountID, shareID, time.Now())
	if !ok {
		writeError(w, http.StatusBadRequest, "share_session_missing", "分享会话已过期，请重新打开分享")
		return "", false
	}
	return token, true
}

// answeredWriter records whether a rotation step already answered the client.
// openShareFor answers share-level refusals itself (no account can do better)
// and leaves account-level failures unwritten, so this is how the restore
// loop tells one from the other and decides between stopping and rotating.
type answeredWriter struct {
	http.ResponseWriter
	wrote bool
}

func (a *answeredWriter) WriteHeader(code int) {
	a.wrote = true
	a.ResponseWriter.WriteHeader(code)
}

func (a *answeredWriter) Write(p []byte) (int, error) {
	a.wrote = true
	return a.ResponseWriter.Write(p)
}

// restoreClients builds the restore rotation: every active account in random
// order, with its session loaded. A user bound before accounts existed owns
// exactly the legacy placeholder identity passed as fallback. Unloadable
// sessions are skipped; with nothing usable the structured refusal is written
// and ok is false.
func restoreClients(w http.ResponseWriter, r *http.Request, deps Deps, fallback store.PikPakAccount) ([]namedClient, bool) {
	id, _ := fnos.IdentityFrom(r.Context())
	accounts, err := deps.Store.ListAccounts(r.Context(), id.UID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "无法读取账号")
		return nil, false
	}
	rotation := shuffledActives(accounts)
	if len(accounts) == 0 {
		rotation = []store.PikPakAccount{fallback}
	}
	var out []namedClient
	for _, acct := range rotation {
		client, err := deps.Sessions.ClientForAccount(r.Context(), id.UID, acct.ID)
		if err != nil {
			continue
		}
		out = append(out, namedClient{Account: acct, C: client})
	}
	if len(out) == 0 {
		writeError(w, http.StatusUnauthorized, "no_active_account", "没有可用的 PikPak 账号，请重新授权或绑定")
		return nil, false
	}
	return out, true
}

// openShareAs opens a share as one account using the account's already
// loaded client and seeds that account's pass-code session with the code
// used. The error travels raw so the caller can classify it: the pass-code
// and share-gone refusals would fail on every account the same way, while
// anything else can be one account's own bad day.
func openShareAs(ctx context.Context, deps Deps, uid int, acct store.PikPakAccount, client *pikpak.Client, shareID, passCode string) (string, *pikpak.ShareInfo, error) {
	info, err := client.GetShare(ctx, shareID, passCode)
	if err != nil {
		return "", nil, err
	}
	deps.ShareSessions.put(uid, acct.ID, shareID, info.PassCodeToken, passCode, time.Now())
	return info.PassCodeToken, &info, nil
}

// openShareFor wraps openShareAs for the HTTP routes. Share-level refusals —
// wrong code, gone share, anything that would repeat on every account — are
// answered here; a non-account-level upstream error is written too; an
// account-level failure returns unwritten so a rotation loop can try the
// next account. The returned error doubles as the per-account reason the
// all_accounts_failed envelope lists.
func openShareFor(w http.ResponseWriter, r *http.Request, deps Deps, uid int, acct store.PikPakAccount, shareID, passCode string) (string, *pikpak.ShareInfo, error) {
	client, err := deps.Sessions.ClientForAccount(r.Context(), uid, acct.ID)
	if err != nil {
		return "", nil, err
	}
	token, info, err := openShareAs(r.Context(), deps, uid, acct, client, shareID, passCode)
	if err == nil {
		return token, info, nil
	}
	switch {
	case errors.Is(err, pikpak.ErrPassCodeRequired):
		writeError(w, http.StatusBadRequest, "pass_code_required", "该分享需要访问密码")
	case errors.Is(err, pikpak.ErrPassCodeWrong):
		writeError(w, http.StatusBadRequest, "pass_code_wrong", "访问密码不正确")
	case errors.Is(err, pikpak.ErrShareUnavailable):
		writeError(w, http.StatusNotFound, "share_unavailable", "分享已失效或已被取消")
	case !isAccountLevelErr(err):
		writeUpstreamError(w, err)
	}
	return "", nil, err
}

// migrateShareFavorites rewrites rows saved before links were parsed on add:
// a favorite stored under a pasted link becomes its share id, with the code
// re-sealed under the new key. The list is the only writer, so a read of
// 分享收藏夹 is where historical data is tidied.
func migrateShareFavorites(ctx context.Context, deps Deps, uid int, items []store.ShareFavorite) []store.ShareFavorite {
	out := make([]store.ShareFavorite, 0, len(items))
	for _, fav := range items {
		shareID, fromLink, err := pikpak.ParseShareLink(fav.ShareID)
		if err != nil || shareID == fav.ShareID {
			out = append(out, fav)
			continue
		}
		code := fromLink
		if full, err := deps.Store.GetShareFavorite(ctx, uid, fav.ID); err == nil && full.PassCode != "" {
			code = full.PassCode
		}
		title := fav.Title
		if title == "" || title == fav.ShareID {
			title = shareID
		}
		updated, err := deps.Store.MoveShareFavoriteShare(ctx, uid, fav.ID, shareID, title, code)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue // merged into a row that already had this share
			}
			out = append(out, fav)
			continue
		}
		updated.PassCode = ""
		out = append(out, updated)
	}
	return out
}

func registerShareFavoriteRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/share-favorites", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		// A read path: whatever the cache holds, with no PikPak round trip.
		items, err := deps.Store.ListShareFavorites(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取收藏失败")
			return
		}
		items = migrateShareFavorites(r.Context(), deps, id.UID, items)
		// The page itself stays a cache read; shares whose index is missing
		// or stale are queued without blocking this response.
		deps.ShareCache.EnsureDue(deps, id.UID)
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	registerShareFavoriteAvatar(mux, deps)

	mux.HandleFunc("POST /api/share-favorites", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL      string `json:"url"`
			ShareID  string `json:"share_id"`
			Title    string `json:"title"`
			PassCode string `json:"pass_code"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		raw := strings.TrimSpace(body.URL)
		if raw == "" {
			raw = strings.TrimSpace(body.ShareID)
		}
		shareID, fromLink, err := pikpak.ParseShareLink(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_share_link", "这不是 PikPak 分享链接")
			return
		}
		passCode := strings.TrimSpace(body.PassCode)
		if passCode == "" {
			passCode = fromLink
		}
		title := strings.TrimSpace(body.Title)
		if title == "" {
			title = shareID
		}
		fav, err := deps.Store.AddShareFavorite(r.Context(), id.UID, shareID, title, passCode)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "保存收藏失败")
			return
		}
		// Best effort: remember who shared it while the share is at hand. The
		// tree and totals are indexed in the background.
		if client, err := deps.Sessions.ClientForAccount(r.Context(), id.UID, ""); err == nil {
			metaCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			fav = refreshShareFavoriteStats(metaCtx, deps, id.UID, fav, client)
			cancel()
		}
		deps.ShareCache.Ensure(deps, id.UID, shareID, false)
		writeJSON(w, http.StatusCreated, fav)
	})

	mux.HandleFunc("PATCH /api/share-favorites/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		favID, ok := pathID(w, r, "id")
		if !ok {
			return
		}
		var body struct {
			Title string `json:"title"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return
		}
		title := strings.TrimSpace(body.Title)
		if utf8.RuneCountInString(title) > 100 {
			writeError(w, http.StatusBadRequest, "bad_title", "显示名太长")
			return
		}
		fav, err := deps.Store.RenameShareFavorite(r.Context(), id.UID, favID, title)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "favorite_not_found", "收藏不存在")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", "重命名失败")
			return
		}
		writeJSON(w, http.StatusOK, fav)
	})

	mux.HandleFunc("DELETE /api/share-favorites/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		favID, ok := pathID(w, r, "id")
		if !ok {
			return
		}
		// Resolving the row first is what names the cache to drop: the delete
		// itself only returns an error, not the share id.
		fav, err := deps.Store.GetShareFavorite(r.Context(), id.UID, favID)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "favorite_not_found", "收藏不存在")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取收藏失败")
			return
		}
		if err := deps.Store.DeleteShareFavorite(r.Context(), id.UID, favID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "favorite_not_found", "收藏不存在")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", "删除收藏失败")
			return
		}
		// Cancel before purging: an in-flight crawl must not write rows back
		// after the purge. Removing the favourite makes the crawler abandon its
		// next write too, but the cancel stops it immediately. Re-adding the
		// share starts from an empty cache and crawls afresh.
		if deps.ShareCache != nil {
			deps.ShareCache.CancelShare(id.UID, fav.ShareID)
		}
		if err := deps.Store.PurgeShareCache(r.Context(), id.UID, fav.ShareID); err != nil {
			logShareCacheIssue(deps, "share cache: purge deleted favorite", err)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}

// accountLabel names an account in user-facing messages: the display name
// when the row carries one, else the raw id — a dangling "账号：" would
// explain nothing.
func accountLabel(acct store.PikPakAccount) string {
	if acct.DisplayName != "" {
		return acct.DisplayName
	}
	return acct.ID
}

// shareVideoKey finds a saved video by name and size when PikPak reissues its
// share file id.
type shareVideoKey struct {
	name string
	size int64
}

// shareAnnotations resolves the two badges the share browser shows on a video:
// restored when any account's Pack From Shared already holds a copy with its
// name and size (the copy 完整播放 would reuse), favorited when it is in
// 视频收藏夹. The listing writes them, and the crawler stores them, from the
// same snapshot: one pass listing and one video-favourite read per share.
type shareAnnotations struct {
	favorited       map[string]bool
	favoritedByName map[shareVideoKey]bool
}

func loadShareAnnotations(ctx context.Context, deps Deps, uid int, shareID string) shareAnnotations {
	ann := shareAnnotations{
		favorited:       map[string]bool{},
		favoritedByName: map[shareVideoKey]bool{},
	}
	if deps.Store != nil {
		if favs, err := deps.Store.VideoFavoritesInShare(ctx, uid, shareID); err == nil {
			for _, fav := range favs {
				ann.favorited[fav.FileID] = true
				ann.favoritedByName[shareVideoKey{fav.Name, fav.Size}] = true
			}
		}
	}
	return ann
}

func (a shareAnnotations) favoritedFor(f pikpak.File) bool {
	if a.favorited[f.ID] {
		return true
	}
	if f.Kind == "drive#folder" {
		return false
	}
	return a.favoritedByName[shareVideoKey{f.Name, f.Size}]
}
