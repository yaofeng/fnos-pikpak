// Package localserver runs the desktop client's local HTTP server on
// 127.0.0.1: it serves the embedded UI, exposes the __client endpoints and
// proxies /api/* to the configured server with the device token injected.
package localserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/desktop/internal/credentials"
	"fnos-pikpak/desktop/internal/update"
)

type Options struct {
	Store              *credentials.Store
	Assets             fs.FS
	Version            string
	Now                func() time.Time
	HTTPClient         *http.Client
	UpdateFeedURL      string
	UpdatePublicKeyHex string
	Opener             func(string) error
	PlatformKey        string
	// Platform is the build's runtime.GOOS, exposed to the frontend bootstrap
	// so it can enable macOS-only window chrome. Defaults to runtime.GOOS.
	Platform string
}

type activeConn struct {
	serverURL string
	token     string
}

type Server struct {
	store          *credentials.Store
	assets         fs.FS
	version        string
	now            func() time.Time
	httpClient     *http.Client
	prefix         string
	port           int
	ln             net.Listener
	srv            *http.Server
	handler        http.Handler
	proxyTransport http.RoundTripper

	mu     sync.RWMutex
	active *activeConn

	updateFeedURL   string
	updatePublicKey ed25519.PublicKey
	platformKey     string
	platform        string
	opener          func(string) error
	updateMu        sync.Mutex
	lastUpdateURL   string
}

func randomPrefix() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "/p/" + hex.EncodeToString(b) + "/", nil
}

func Start(opts Options) (*Server, error) {
	if opts.Assets == nil {
		return nil, errors.New("localserver: assets are required")
	}
	if opts.Version == "" {
		opts.Version = "0.1.0"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	prefix, err := randomPrefix()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	proxyTransport := http.RoundTripper(&http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ResponseHeaderTimeout: 30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		DisableCompression:    true,
	})
	if opts.HTTPClient != nil && opts.HTTPClient.Transport != nil {
		proxyTransport = opts.HTTPClient.Transport
	}
	s := &Server{
		store:          opts.Store,
		assets:         opts.Assets,
		version:        opts.Version,
		now:            opts.Now,
		httpClient:     opts.HTTPClient,
		prefix:         prefix,
		port:           port,
		ln:             ln,
		proxyTransport: proxyTransport,
	}
	if s.store != nil {
		if serverURL, token, err := s.store.Load(); err == nil {
			s.active = &activeConn{serverURL: serverURL, token: token}
		}
	}
	s.updateFeedURL = opts.UpdateFeedURL
	if s.updateFeedURL == "" {
		s.updateFeedURL = update.FeedURL
	}
	keyHex := opts.UpdatePublicKeyHex
	if keyHex == "" {
		keyHex = update.PublicKeyHex
	}
	if keyHex != "" {
		if key, err := update.ParsePublicKey(keyHex); err == nil {
			s.updatePublicKey = key
		} else {
			slog.Warn("desktop update public key invalid", "err", err)
		}
	}
	s.platformKey = opts.PlatformKey
	if s.platformKey == "" {
		s.platformKey = update.AssetKey(runtime.GOOS, runtime.GOARCH)
	}
	s.platform = opts.Platform
	if s.platform == "" {
		s.platform = runtime.GOOS
	}
	s.opener = opts.Opener
	s.handler = s.routes()
	s.srv = &http.Server{Handler: s.handler, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// URL is the full local entry URL, prefix included.
func (s *Server) URL() string {
	return "http://" + s.ln.Addr().String() + s.prefix
}

// Prefix is the random path prefix every route lives under.
func (s *Server) Prefix() string {
	return s.prefix
}

// Handler returns the local server's HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := s.srv.Shutdown(ctx)
	_ = s.srv.Close()
	return err
}

func (s *Server) current() *activeConn {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.active == nil {
		return nil
	}
	c := *s.active
	return &c
}

func (s *Server) setActive(c *activeConn) {
	s.mu.Lock()
	s.active = c
	s.mu.Unlock()
}

func (s *Server) routes() http.Handler {
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, s.prefix) {
			http.NotFound(w, r)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, s.prefix)
		switch {
		case rest == "__client/status" && r.Method == http.MethodGet:
			s.handleStatus(w, r)
		case rest == "__client/connect" && r.Method == http.MethodPost:
			s.handleConnect(w, r)
		case rest == "__client/disconnect" && r.Method == http.MethodPost:
			s.handleDisconnect(w, r)
		case rest == "__client/update/check" && r.Method == http.MethodPost:
			s.handleUpdateCheck(w, r)
		case rest == "__client/open-update" && r.Method == http.MethodPost:
			s.handleOpenUpdate(w, r)
		case rest == "__client/open-url" && r.Method == http.MethodPost:
			s.handleOpenURL(w, r)
		case strings.HasPrefix(rest, "api/"):
			s.proxyHandler().ServeHTTP(w, r)
		case rest == "__client" || strings.HasPrefix(rest, "__client/"):
			http.NotFound(w, r)
		default:
			s.serveStatic(w, r, rest)
		}
	})
	return s.security(mux)
}

func (s *Server) allowedHosts() []string {
	port := strconv.Itoa(s.port)
	return []string{"127.0.0.1:" + port, "localhost:" + port}
}

// security rejects requests whose Host is not this local listener and any
// cross-origin browser request, so another local process or web page cannot
// reach the proxy through the random prefix.
func (s *Server) security(next http.Handler) http.Handler {
	hosts := s.allowedHosts()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		hostOK := false
		for _, h := range hosts {
			if r.Host == h {
				hostOK = true
				break
			}
		}
		if !hostOK {
			writeError(w, http.StatusForbidden, "forbidden", "主机不被允许")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			originOK := false
			for _, h := range hosts {
				if origin == "http://"+h {
					originOK = true
					break
				}
			}
			if !originOK {
				writeError(w, http.StatusForbidden, "forbidden", "来源不被允许")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	conn := s.current()
	resp := map[string]any{
		"configured":     conn != nil,
		"server_url":     "",
		"client_version": s.version,
		"api_version":    cscontract.APIVersion,
	}
	if conn != nil {
		resp["server_url"] = conn.serverURL
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"code": code, "message": message},
	})
}

func (s *Server) logProxyError(msg string, attrs ...any) {
	slog.Warn(msg, attrs...)
}
