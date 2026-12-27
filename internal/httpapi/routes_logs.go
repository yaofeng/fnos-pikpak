package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

// registerLogRoutes serves GET /api/logs, the data behind 设置 → 查看日志.
// Every caller — including administrators — is scoped to their own uid in
// SQL; uid/scope query parameters are deliberately ignored.
func registerLogRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/logs", func(w http.ResponseWriter, r *http.Request) {
		id, ok := fnos.IdentityFrom(r.Context())
		if !ok || id.UID <= 0 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "缺少飞牛用户身份")
			return
		}
		q := r.URL.Query()

		limit := 100
		if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				writeError(w, http.StatusBadRequest, "bad_limit", "limit 不合法")
				return
			}
			limit = n
		}
		var beforeID int64
		if raw := strings.TrimSpace(q.Get("before_id")); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 0 {
				writeError(w, http.StatusBadRequest, "bad_cursor", "before_id 不合法")
				return
			}
			beforeID = n
		}
		var sinceMs, untilMs int64
		if raw := strings.TrimSpace(q.Get("since_ms")); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				writeError(w, http.StatusBadRequest, "bad_since", "since_ms 不合法")
				return
			}
			sinceMs = n
		}
		if raw := strings.TrimSpace(q.Get("until_ms")); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				writeError(w, http.StatusBadRequest, "bad_until", "until_ms 不合法")
				return
			}
			untilMs = n
		}
		level := strings.ToUpper(strings.TrimSpace(q.Get("level")))
		switch level {
		case "", "DEBUG", "INFO", "WARN", "ERROR":
		default:
			writeError(w, http.StatusBadRequest, "bad_level", "level 不合法")
			return
		}
		order := strings.ToLower(strings.TrimSpace(q.Get("order")))
		if order != "" && order != "asc" && order != "desc" {
			writeError(w, http.StatusBadRequest, "bad_order", "order 不合法")
			return
		}
		requestID := strings.TrimSpace(q.Get("request_id"))
		if requestID != "" && order == "" {
			// Following one request's timeline reads chronologically.
			order = "asc"
		}

		entries, err := deps.Store.QueryAppLogs(r.Context(), id.UID, store.AppLogFilter{
			BeforeID:  beforeID,
			Limit:     limit,
			RequestID: requestID,
			Level:     level,
			Q:         strings.TrimSpace(q.Get("q")),
			TaskID:    strings.TrimSpace(q.Get("task_id")),
			SinceMs:   sinceMs,
			UntilMs:   untilMs,
			Order:     order,
			Now:       time.Now(),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取日志失败")
			return
		}
		items := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			items = append(items, map[string]any{
				"id":         e.ID,
				"ts":         e.TS.UTC().Format(time.RFC3339Nano),
				"ts_ms":      e.TS.UnixMilli(),
				"level":      e.Level,
				"msg":        e.Msg,
				"request_id": e.RequestID,
				"fields":     e.Fields,
			})
		}
		var nextBeforeID int64
		if order != "asc" && len(entries) == limit && len(entries) > 0 {
			nextBeforeID = entries[len(entries)-1].ID
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":          items,
			"next_before_id": nextBeforeID,
		})
	})
}
