package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

// desktopAuthInfo is what the CS middleware puts in the request context after
// a device token has been verified. Handlers use it to bind stream tokens to
// the device token that requested them.
type desktopAuthInfo struct {
	TokenID string
	UID     int
	Scope   string
}

type desktopAuthKey struct{}

func withDesktopAuth(ctx context.Context, info desktopAuthInfo) context.Context {
	return context.WithValue(ctx, desktopAuthKey{}, info)
}

func desktopAuthFrom(ctx context.Context) (desktopAuthInfo, bool) {
	info, ok := ctx.Value(desktopAuthKey{}).(desktopAuthInfo)
	return info, ok
}

// bearerToken extracts the token from the Authorization header only. Query
// parameters are never accepted so tokens cannot leak into URLs or logs.
func bearerToken(r *http.Request) string {
	raw := r.Header.Get("Authorization")
	if raw == "" {
		return ""
	}
	scheme, token, ok := strings.Cut(raw, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// withDesktopToken authenticates a CS request with a device token. The order
// is deliberate: token errors (401) come before version negotiation (426), and
// version errors come before user status, so a missing token never looks like
// a version problem.
func withDesktopToken(deps Deps, logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		uid := 0
		reject := func(status int, code, message string) {
			writeError(w, status, code, message)
			logRequest(logger, r, status, uid, time.Since(start), "")
		}

		token := bearerToken(r)
		if token == "" {
			reject(http.StatusUnauthorized, cscontract.CodeTokenRequired, "缺少设备令牌")
			return
		}
		if deps.Store == nil {
			reject(http.StatusServiceUnavailable, "not_configured", "存储未配置")
			return
		}
		now := time.Now().UTC()
		tok, err := deps.Store.FindDesktopTokenByHash(r.Context(), hashDesktopToken(token))
		if errors.Is(err, store.ErrNotFound) {
			reject(http.StatusUnauthorized, cscontract.CodeInvalidToken, "设备令牌无效")
			return
		}
		if err != nil {
			reject(http.StatusInternalServerError, "internal", "校验设备令牌失败")
			return
		}
		uid = tok.UID
		if !tok.RevokedAt.IsZero() {
			reject(http.StatusUnauthorized, cscontract.CodeTokenRevoked, "设备令牌已撤销")
			return
		}
		if !now.Before(tok.ExpiresAt) {
			reject(http.StatusUnauthorized, cscontract.CodeTokenExpired, "设备令牌已过期")
			return
		}
		if tok.Scope != "full" {
			reject(http.StatusForbidden, cscontract.CodeScopeForbidden, "设备令牌权限不足")
			return
		}

		clientVersion := strings.TrimSpace(r.Header.Get(cscontract.HeaderClientVersion))
		if clientVersion == "" {
			writeVersionError(w, cscontract.CodeClientVersionRequired, "缺少客户端版本", deps)
			logRequest(logger, r, http.StatusUpgradeRequired, uid, time.Since(start), "")
			return
		}
		if !cscontract.VersionAtLeast(clientVersion, cscontract.MinClientVersion) {
			writeVersionError(w, cscontract.CodeClientTooOld, "客户端版本过低，请升级桌面客户端", deps)
			logRequest(logger, r, http.StatusUpgradeRequired, uid, time.Since(start), "")
			return
		}

		active, err := deps.UserStatus.Active(r.Context(), tok.UID)
		if err != nil {
			slog.Warn("desktop user status check failed", "uid", tok.UID, "err", err)
			reject(http.StatusServiceUnavailable, cscontract.CodeUserStatusUnavailable, "无法确认飞牛用户状态，请稍后重试")
			return
		}
		if !active {
			reject(http.StatusForbidden, cscontract.CodeUserInactive, "飞牛用户不可用或已停用")
			return
		}

		ctx := fnos.WithIdentityContext(r.Context(), fnos.Identity{UID: tok.UID})
		ctx = withDesktopAuth(ctx, desktopAuthInfo{TokenID: tok.ID, UID: tok.UID, Scope: tok.Scope})
		r = r.WithContext(ctx)

		// Last-used is refreshed at most once a minute; revocation is still
		// checked on every request above.
		if tok.LastUsedAt.IsZero() || now.Sub(tok.LastUsedAt) >= time.Minute {
			if err := deps.Store.TouchDesktopToken(r.Context(), tok.ID, now, clientIP(r), truncateUA(r.UserAgent())); err != nil {
				slog.Warn("desktop token touch failed", "token_id", tok.ID, "err", err)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeVersionError(w http.ResponseWriter, code, message string, deps Deps) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusUpgradeRequired)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":              map[string]any{"code": code, "message": message},
		"min_client_version": cscontract.MinClientVersion,
		"api_version":        cscontract.APIVersion,
		"server_version":     deps.Version,
	})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

// truncateUA caps the user agent at 200 bytes without cutting a UTF-8 rune in
// half.
func truncateUA(ua string) string {
	if len(ua) <= 200 {
		return ua
	}
	s := ua[:200]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// desktopTokenSelf reports the metadata of the device token making the
// request plus the server's version contract. It never includes the token
// plaintext or hash.
func (deps Deps) desktopTokenSelf(w http.ResponseWriter, r *http.Request) {
	if deps.Store == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "存储未配置")
		return
	}
	auth, ok := desktopAuthFrom(r.Context())
	if !ok || auth.TokenID == "" {
		writeError(w, http.StatusUnauthorized, cscontract.CodeInvalidToken, "设备令牌无效")
		return
	}
	tok, err := deps.Store.GetDesktopToken(r.Context(), auth.UID, auth.TokenID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusUnauthorized, cscontract.CodeInvalidToken, "设备令牌无效")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "读取设备令牌失败")
		return
	}
	out := desktopTokenJSON(tok)
	out["api_version"] = cscontract.APIVersion
	out["min_client_version"] = cscontract.MinClientVersion
	out["server_version"] = deps.Version
	out["capabilities"] = map[string]bool{"desktop_tokens": true, "desktop_stream": true}
	writeJSON(w, http.StatusOK, out)
}
