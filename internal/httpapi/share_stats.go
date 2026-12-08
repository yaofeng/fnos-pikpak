package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

// refreshShareFavoriteStats opens a share and records who shared it, when,
// and whether it expires. Only opening is done here: the totals and the
// directory tree belong to the background crawler, which the routes trigger
// separately. Metadata is kept even when the open fails.
func refreshShareFavoriteStats(ctx context.Context, deps Deps, uid int, fav store.ShareFavorite, client *pikpak.Client) store.ShareFavorite {
	now := time.Now()
	meta := store.ShareFavoriteMeta{FileCount: -1, TotalSize: -1}
	// The walk runs as the default account, so its pass-code session lives
	// under the default account's id — the key the share browser writes.
	acctID := defaultAccountID(ctx, deps, uid)
	token, _, cached := deps.ShareSessions.get(uid, acctID, fav.ShareID, now)
	needInfo := fav.OwnerName == "" || fav.ShareCreatedAt == ""
	if !cached || needInfo {
		code := fav.PassCode
		if code == "" {
			// List rows keep the code sealed; this is where it is needed.
			if saved, err := deps.Store.SharePassCode(ctx, uid, fav.ShareID); err == nil {
				code = saved
			}
		}
		info, err := client.GetShare(ctx, fav.ShareID, code)
		if err != nil {
			if !cached {
				// Nothing learned and no token to walk with.
				return fav
			}
			// The cached token still lets a later walk run.
		} else {
			meta.OwnerName = info.Owner
			meta.OwnerAvatar = info.Avatar
			meta.ShareCreatedAt = info.CreatedAt
			meta.ExpireAt = info.ExpireAt
			token = info.PassCodeToken
			deps.ShareSessions.put(uid, acctID, fav.ShareID, token, code, now)
		}
	}
	if err := deps.Store.UpdateShareFavoriteMeta(ctx, uid, fav.ID, meta); err != nil {
		return fav
	}
	fav.OwnerName = orString(meta.OwnerName, fav.OwnerName)
	fav.OwnerAvatar = orString(meta.OwnerAvatar, fav.OwnerAvatar)
	fav.ShareCreatedAt = orString(meta.ShareCreatedAt, fav.ShareCreatedAt)
	if meta.ExpireAt != 0 {
		fav.ExpireAt = meta.ExpireAt
	}
	return fav
}

// registerShareFavoriteAvatar proxies the sharing user's avatar. The CDN URL
// stays server-side, like thumbnails; the browser asks for the favourite.
func registerShareFavoriteAvatar(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/share-favorites/{id}/avatar", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		favID, ok := pathID(w, r, "id")
		if !ok {
			return
		}
		fav, err := deps.Store.GetShareFavorite(r.Context(), id.UID, favID)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "favorite_not_found", "收藏不存在")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取收藏失败")
			return
		}
		if fav.OwnerAvatar == "" {
			writeError(w, http.StatusNotFound, "no_avatar", "该分享没有头像")
			return
		}
		data, mime, err := fetchImage(r, fav.OwnerAvatar)
		if err != nil {
			writeError(w, http.StatusBadGateway, "avatar_failed", "头像加载失败")
			return
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})
}

func orString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
