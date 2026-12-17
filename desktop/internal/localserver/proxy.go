package localserver

import (
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"fnos-pikpak/cscontract"
)

// joinURLPath joins the configured server base path and the request path
// stripped of the random local prefix.
func joinURLPath(base, reqPath string) string {
	base = strings.TrimRight(base, "/")
	if !strings.HasPrefix(reqPath, "/") {
		reqPath = "/" + reqPath
	}
	return base + reqPath
}

func stripForwardedHeaders(h http.Header) {
	for k := range h {
		lk := strings.ToLower(k)
		if lk == "authorization" || lk == "cookie" || lk == "origin" || lk == "referer" ||
			strings.HasPrefix(lk, "x-trim-") {
			delete(h, k)
		}
	}
}

// proxyHandler forwards /api/* to the configured server, injecting the device
// token from the secret store and stripping anything the WebView should not be
// able to spoof. Range requests and streaming responses pass through unchanged.
func (s *Server) proxyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn := s.current()
		if conn == nil {
			writeError(w, http.StatusServiceUnavailable, cscontract.CodeNotConnected, "尚未连接服务器")
			return
		}
		target, err := url.Parse(conn.serverURL)
		if err != nil {
			writeError(w, http.StatusBadGateway, cscontract.CodeServerUnreachable, "服务器地址无效")
			return
		}
		reqPath := strings.TrimPrefix(r.URL.Path, s.prefix)
		if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		token := conn.token
		rp := &httputil.ReverseProxy{
			Transport:     s.proxyTransport,
			FlushInterval: -1,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme = target.Scheme
				pr.Out.URL.Host = target.Host
				pr.Out.URL.Path = joinURLPath(target.Path, reqPath)
				pr.Out.URL.RawPath = ""
				pr.Out.URL.RawQuery = pr.In.URL.RawQuery
				pr.Out.Host = target.Host
				stripForwardedHeaders(pr.Out.Header)
				pr.Out.Header.Set("Authorization", "Bearer "+token)
				pr.Out.Header.Set(cscontract.HeaderClientVersion, s.version)
			},
			ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
				slog.Warn("desktop proxy error", "method", req.Method, "path", req.URL.Path, "err", err)
				writeError(w, http.StatusBadGateway, cscontract.CodeServerUnreachable, "无法连接服务器")
			},
		}
		rp.ServeHTTP(w, r)
	})
}
