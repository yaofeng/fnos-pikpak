package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"fnos-pikpak/internal/applog"
	"fnos-pikpak/internal/fnos"
)

type upstreamRequestKey struct{}

// upstreamRequestIDFrom returns the gateway's X-Request-Id when it is safe to
// keep as a secondary correlation field.
func upstreamRequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(upstreamRequestKey{}).(string)
	return id
}

func safeUpstreamRequestID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 64 {
		return ""
	}
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return ""
	}
	return raw
}

// withRequestContext assigns a server-generated request_id to every request
// (the client's X-Request-Id is never trusted as the primary key) and keeps a
// safe upstream value as a secondary field.
func withRequestContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := applog.WithRequestID(r.Context(), applog.NewRequestID())
		if up := safeUpstreamRequestID(r.Header.Get("X-Request-Id")); up != "" {
			ctx = context.WithValue(ctx, upstreamRequestKey{}, up)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// statusRecorder remembers the status code and passes Flush through so the
// stream proxy can still flush to the player.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func logRequest(logger *slog.Logger, r *http.Request, status, uid int, dur time.Duration, route string) {
	if route == "" {
		route = "-"
	}
	attrs := []any{
		"method", r.Method,
		"route", route,
		"status", status,
		"uid", uid,
		"dur_ms", dur.Milliseconds(),
		"request_id", applog.RequestIDFrom(r.Context()),
	}
	if up := upstreamRequestIDFrom(r.Context()); up != "" {
		attrs = append(attrs, "upstream_request_id", up)
	}
	logger.InfoContext(r.Context(), "request", attrs...)
}

// withRequestLog writes one JSON line per request: method, matched route,
// status, uid, duration and request_id. It logs the mux pattern, never the raw
// path, so a signed playback token cannot end up in the log.
func withRequestLog(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if applog.RequestIDFrom(r.Context()) == "" {
			r = r.WithContext(applog.WithRequestID(r.Context(), applog.NewRequestID()))
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		uid := 0
		if id, ok := fnos.IdentityFrom(r.Context()); ok {
			uid = id.UID
		}
		logRequest(logger, r, rec.status, uid, time.Since(start), r.Pattern)
	})
}
