package localserver

import (
	"net/http"
	"time"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/desktop/internal/update"
)

// handleUpdateCheck verifies the signed update manifest and remembers the
// download URL only when it is verified and newer.
func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !isJSONRequest(r) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求必须使用 application/json")
		return
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	result := update.Check(r.Context(), client, s.updateFeedURL, s.updatePublicKey, s.platformKey, s.version)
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
