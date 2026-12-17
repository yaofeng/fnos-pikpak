package localserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/desktop/internal/update"
)

// newUpdateHTTPClient follows redirects (GitHub's releases/latest/download
// always redirects to the release asset) while refusing https -> http
// downgrades and limiting the hop count.
func (s *Server) newUpdateHTTPClient() *http.Client {
	requireHTTPS := strings.HasPrefix(s.updateFeedURL, "https://")
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
				return errors.New("unsupported redirect scheme")
			}
			if requireHTTPS && req.URL.Scheme != "https" {
				return errors.New("redirect downgrades https")
			}
			return nil
		},
	}
}

// handleUpdateCheck verifies the signed update manifest and remembers the
// download URL only when it is verified and newer.
func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !isJSONRequest(r) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求必须使用 application/json")
		return
	}
	result := update.Check(r.Context(), s.newUpdateHTTPClient(), s.updateFeedURL, s.updatePublicKey, s.platformKey, s.version)
	s.updateMu.Lock()
	if result.Available && result.DownloadURL != "" {
		s.lastUpdateURL = result.DownloadURL
	} else {
		s.lastUpdateURL = ""
	}
	s.updateMu.Unlock()
	writeJSON(w, http.StatusOK, result)
}

// handleOpenUpdate opens only the verified download URL from the last check.
// The request body is ignored, so the frontend cannot supply an arbitrary URL.
func (s *Server) handleOpenUpdate(w http.ResponseWriter, r *http.Request) {
	if !isJSONRequest(r) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求必须使用 application/json")
		return
	}
	s.updateMu.Lock()
	target := s.lastUpdateURL
	s.updateMu.Unlock()
	if target == "" {
		writeError(w, http.StatusConflict, cscontract.CodeNoUpdate, "没有已验证的更新")
		return
	}
	if s.opener == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "未配置浏览器打开方式")
		return
	}
	if err := s.opener(target); err != nil {
		writeError(w, http.StatusBadGateway, cscontract.CodeUpstreamError, "打开下载页失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleOpenURL opens an https link (such as the PikPak device-code verify
// page) in the system browser. Wails' WebView does not open target=_blank
// links by itself on macOS.
func (s *Server) handleOpenURL(w http.ResponseWriter, r *http.Request) {
	if !isJSONRequest(r) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求必须使用 application/json")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, cscontract.CodeBadRequest, "请求体不是合法 JSON")
		return
	}
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		writeError(w, http.StatusBadRequest, cscontract.CodeInvalidURL, "仅允许打开 https 地址")
		return
	}
	if s.opener == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "未配置浏览器打开方式")
		return
	}
	if err := s.opener(u.String()); err != nil {
		writeError(w, http.StatusBadGateway, cscontract.CodeUpstreamError, "打开链接失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
