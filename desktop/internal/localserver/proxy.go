package localserver

import (
	"net/http"

	"fnos-pikpak/cscontract"
)

// proxyHandler forwards /api/* to the configured server. The real reverse
// proxy is added in Task 12; until then every call reports not_connected.
func (s *Server) proxyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusServiceUnavailable, cscontract.CodeNotConnected, "尚未连接服务器")
	})
}
