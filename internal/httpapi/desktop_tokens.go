package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

// newDesktopToken mints a desktop device token:
// pkdt_<16 hex id>_<base64url(32 random bytes)>. The plaintext is returned
// once to the caller and only its SHA-256 hex digest is stored.
func newDesktopToken() (id, plaintext, hash string, err error) {
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return "", "", "", err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", "", "", err
	}
	id = hex.EncodeToString(idBytes)
	plaintext = cscontract.TokenPrefix + id + "_" + base64.RawURLEncoding.EncodeToString(secret)
	return id, plaintext, hashDesktopToken(plaintext), nil
}

func hashDesktopToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// validDesktopTokenName trims the device name and rejects empty, overlong or
// control-character names.
func validDesktopTokenName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > 64 || !utf8.ValidString(name) {
		return "", false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return name, true
}

func desktopTokenTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func desktopTokenJSON(t store.DesktopToken) map[string]any {
	return map[string]any{
		"id":           t.ID,
		"name":         t.Name,
		"scope":        t.Scope,
		"created_at":   desktopTokenTime(t.CreatedAt),
		"expires_at":   desktopTokenTime(t.ExpiresAt),
		"last_used_at": desktopTokenTime(t.LastUsedAt),
		"last_used_ip": t.LastUsedIP,
		"last_used_ua": t.LastUsedUA,
	}
}

// registerDesktopTokenRoutes wires the token management API. It is only
// registered on the gateway mux: a desktop token can never mint or revoke
// tokens.
func registerDesktopTokenRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/desktop-tokens", func(w http.ResponseWriter, r *http.Request) {
		if deps.Store == nil {
			writeError(w, http.StatusServiceUnavailable, "not_configured", "存储未配置")
			return
		}
		id, ok := fnos.IdentityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "token_required", "缺少飞牛用户身份")
			return
		}
		tokens, err := deps.Store.ListDesktopTokens(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取设备令牌失败")
			return
		}
		items := make([]map[string]any, 0, len(tokens))
		for _, t := range tokens {
			items = append(items, desktopTokenJSON(t))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("POST /api/desktop-tokens", func(w http.ResponseWriter, r *http.Request) {
		if deps.Store == nil {
			writeError(w, http.StatusServiceUnavailable, "not_configured", "存储未配置")
			return
		}
		id, ok := fnos.IdentityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "token_required", "缺少飞牛用户身份")
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			return
		}
		name, ok := validDesktopTokenName(req.Name)
		if !ok {
			writeError(w, http.StatusBadRequest, cscontract.CodeBadName, "设备名称不能为空且不超过 64 个字符")
			return
		}
		tokenID, plaintext, hash, err := newDesktopToken()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法生成设备令牌")
			return
		}
		now := time.Now().UTC()
		tok := store.DesktopToken{
			ID:        tokenID,
			UID:       id.UID,
			Name:      name,
			Scope:     "full",
			CreatedAt: now,
			ExpiresAt: now.Add(cscontract.TokenTTL),
		}
		if err := deps.Store.CreateDesktopToken(r.Context(), tok, hash); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "保存设备令牌失败")
			return
		}
		slog.Info("desktop_token", "event", "created", "uid", id.UID, "token_id", tokenID, "name", name)
		out := desktopTokenJSON(tok)
		out["token"] = plaintext
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("POST /api/desktop-tokens/{id}/rotate", func(w http.ResponseWriter, r *http.Request) {
		if deps.Store == nil {
			writeError(w, http.StatusServiceUnavailable, "not_configured", "存储未配置")
			return
		}
		id, ok := fnos.IdentityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "token_required", "缺少飞牛用户身份")
			return
		}
		if !requireJSONBody(w, r) {
			return
		}
		oldID := r.PathValue("id")
		tokenID, plaintext, hash, err := newDesktopToken()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法生成设备令牌")
			return
		}
		now := time.Now().UTC()
		tok, err := deps.Store.RotateDesktopToken(r.Context(), id.UID, oldID, tokenID, hash, now, now.Add(cscontract.TokenTTL))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "设备令牌不存在")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "重新生成设备令牌失败")
			return
		}
		slog.Info("desktop_token", "event", "rotated", "uid", id.UID, "token_id", tok.ID, "name", tok.Name)
		out := desktopTokenJSON(tok)
		out["token"] = plaintext
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("DELETE /api/desktop-tokens/{id}", func(w http.ResponseWriter, r *http.Request) {
		if deps.Store == nil {
			writeError(w, http.StatusServiceUnavailable, "not_configured", "存储未配置")
			return
		}
		id, ok := fnos.IdentityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "token_required", "缺少飞牛用户身份")
			return
		}
		if !requireJSONBody(w, r) {
			return
		}
		tokenID := r.PathValue("id")
		err := deps.Store.RevokeDesktopToken(r.Context(), id.UID, tokenID, time.Now().UTC())
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "设备令牌不存在")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "撤销设备令牌失败")
			return
		}
		slog.Info("desktop_token", "event", "revoked", "uid", id.UID, "token_id", tokenID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}
