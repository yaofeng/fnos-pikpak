package localserver

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"fnos-pikpak/cscontract"
)

type connectRequest struct {
	ServerURL string `json:"server_url"`
	Token     string `json:"token"`
}

type selfInfo struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Scope            string `json:"scope"`
	CreatedAt        string `json:"created_at"`
	ExpiresAt        string `json:"expires_at"`
	APIVersion       *int   `json:"api_version"`
	MinClientVersion string `json:"min_client_version"`
	ServerVersion    string `json:"server_version"`
}

func isJSONRequest(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	if !isJSONRequest(r) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求必须使用 application/json")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req connectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, cscontract.CodeBadRequest, "请求体不是合法 JSON")
		return
	}
	baseURL, err := normalizeServerURL(req.ServerURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, cscontract.CodeInvalidURL, "服务器地址无效")
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		writeError(w, http.StatusBadRequest, cscontract.CodeBadRequest, "设备令牌不能为空")
		return
	}
	info, status, code, msg := s.probeSelf(r.Context(), baseURL, token)
	if code != "" {
		writeError(w, status, code, msg)
		return
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "凭据存储未配置")
		return
	}
	if err := s.store.Save(baseURL, token); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "保存配置失败")
		return
	}
	s.setActive(&activeConn{serverURL: baseURL, token: token})
	writeJSON(w, http.StatusOK, map[string]any{
		"server_url":     baseURL,
		"server_version": info.ServerVersion,
		"api_version":    *info.APIVersion,
		"token": map[string]any{
			"id":         info.ID,
			"name":       info.Name,
			"scope":      info.Scope,
			"created_at": info.CreatedAt,
			"expires_at": info.ExpiresAt,
		},
	})
}

// probeSelf verifies the server URL, token and version contract before saving
// anything. It returns a non-empty error code on failure.
func (s *Server) probeSelf(ctx context.Context, baseURL, token string) (selfInfo, int, string, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/desktop-token/self", nil)
	if err != nil {
		return selfInfo{}, http.StatusBadRequest, cscontract.CodeInvalidURL, "服务器地址无效"
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(cscontract.HeaderClientVersion, s.version)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return selfInfo{}, http.StatusBadGateway, cscontract.CodeServerUnreachable, "无法连接服务器：请检查地址与端口；旧版飞牛应用需升级到 2.8.0 才有 CS 入口"
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return selfInfo{}, http.StatusBadGateway, cscontract.CodeServerUnreachable, "服务器发生重定向，无法连接"
	case resp.StatusCode == http.StatusUnauthorized:
		code := errorCodeFrom(body)
		switch code {
		case cscontract.CodeTokenExpired, cscontract.CodeTokenRevoked, cscontract.CodeTokenRequired:
		default:
			code = cscontract.CodeInvalidToken
		}
		return selfInfo{}, http.StatusUnauthorized, code, "设备令牌无效"
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable:
		switch code := errorCodeFrom(body); code {
		case cscontract.CodeUserInactive:
			return selfInfo{}, http.StatusForbidden, code, "飞牛用户不可用或已停用"
		case cscontract.CodeScopeForbidden:
			return selfInfo{}, http.StatusForbidden, code, "设备令牌权限不足"
		case cscontract.CodeUserStatusUnavailable:
			return selfInfo{}, http.StatusServiceUnavailable, code, "无法确认飞牛用户状态，请稍后重试"
		}
		return selfInfo{}, http.StatusBadGateway, cscontract.CodeUpstreamError, "上游服务错误"
	case resp.StatusCode == http.StatusNotFound:
		return selfInfo{}, http.StatusUpgradeRequired, cscontract.CodeServerTooOld, "服务端版本过低，请升级飞牛应用"
	case resp.StatusCode == http.StatusUpgradeRequired:
		code := errorCodeFrom(body)
		if code != cscontract.CodeClientVersionRequired {
			code = cscontract.CodeClientTooOld
		}
		return selfInfo{}, http.StatusUpgradeRequired, code, "客户端版本过低，请升级桌面客户端"
	case resp.StatusCode == http.StatusOK:
		var info selfInfo
		if err := json.Unmarshal(body, &info); err != nil {
			return selfInfo{}, http.StatusBadGateway, cscontract.CodeUpstreamError, "服务端响应无效"
		}
		if info.APIVersion == nil || *info.APIVersion < cscontract.APIVersion {
			return selfInfo{}, http.StatusUpgradeRequired, cscontract.CodeServerTooOld, "服务端版本过低，请升级飞牛应用"
		}
		if *info.APIVersion > cscontract.APIVersion {
			return selfInfo{}, http.StatusUpgradeRequired, cscontract.CodeClientTooOld, "客户端版本过低，请升级桌面客户端"
		}
		if info.MinClientVersion != "" && !cscontract.VersionAtLeast(s.version, info.MinClientVersion) {
			return selfInfo{}, http.StatusUpgradeRequired, cscontract.CodeClientTooOld, "客户端版本过低，请升级桌面客户端"
		}
		return info, http.StatusOK, "", ""
	default:
		return selfInfo{}, http.StatusBadGateway, cscontract.CodeUpstreamError, "上游服务错误"
	}
}

func errorCodeFrom(body []byte) string {
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &out) == nil {
		return out.Error.Code
	}
	return ""
}

func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if !isJSONRequest(r) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求必须使用 application/json")
		return
	}
	if s.store != nil {
		if err := s.store.Clear(); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "清除配置失败")
			return
		}
	}
	s.setActive(nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
