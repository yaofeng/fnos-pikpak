package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"fnos-pikpak/internal/probe"
)

// AppLogRetention is the fixed window of the in-app log viewer: both queries
// and the server-side cleanup use it, so a row older than this can never be
// read even before the sweeper physically removes it.
const AppLogRetention = 7 * 24 * time.Hour

const (
	appLogMaxRows        = 200000
	appLogMaxFieldsBytes = 8 * 1024
	appLogMaxValueBytes  = 1024
	appLogSweepInterval  = time.Hour
)

// appLogNow and appLogSweepInterval are variables so tests can pin the clock.
var appLogNow = time.Now

// AppLogEntry is one structured event. Fields are stored as a JSON object and
// are sanitized before they reach SQLite; callers may pass arbitrary values
// and unknown/sensitive keys are dropped or redacted at the persistence
// boundary.
type AppLogEntry struct {
	ID        int64          `json:"id"`
	TS        time.Time      `json:"ts"`
	UID       int            `json:"uid"`
	Level     string         `json:"level"`
	Msg       string         `json:"msg"`
	RequestID string         `json:"request_id"`
	Fields    map[string]any `json:"fields"`
}

// AppLogFilter narrows QueryAppLogs. UID is passed separately and always
// enforced in SQL: there is no way to query another user's rows.
type AppLogFilter struct {
	BeforeID  int64
	Limit     int
	RequestID string
	Level     string
	Q         string
	TaskID    string
	SinceMs   int64
	UntilMs   int64
	Order     string // "asc" or "desc" (default)
	Now       time.Time
}

// appLogAllowedFields is the allow-list of structured field names persistence
// accepts. Anything outside it is dropped before the row is written.
var appLogAllowedFields = map[string]bool{
	"method":              true,
	"route":               true,
	"status":              true,
	"dur_ms":              true,
	"upstream_request_id": true,
	"uid":                 true,
	"account_id":          true,
	"account_name":        true,
	"task_id":             true,
	"file_id":             true,
	"copy_file_id":        true,
	"share_id":            true,
	"share_file_id":       true,
	"job_id":              true,
	"stage":               true,
	"attempt":             true,
	"attempts":            true,
	"elapsed_ms":          true,
	"error":               true,
	"err":                 true,
	"message":             true,
	"reason":              true,
	"result":              true,
	"state":               true,
	"code":                true,
	"count":               true,
	"size":                true,
	"need_bytes":          true,
	"free_bytes":          true,
	"expected_free_bytes": true,
	"last_usage":          true,
	"has_task_id":         true,
	"rounds":              true,
	"candidates":          true,
	"phase":               true,
	"deleted_count":       true,
	"deleted_ids":         true,
	"task_ids":            true,
	"url":                 true,
	"direct_url":          true,
	"stream_url":          true,
	"link":                true,
	"name":                true,
	"level":               true,
	"request_id":          true,
}

var appLogURLFields = map[string]bool{
	"url":        true,
	"direct_url": true,
	"stream_url": true,
	"link":       true,
}

var appLogKeyRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,39}$`)

// appLogSecretKVRE catches the common token/password key=value forms that the
// probe package's narrower patterns do not cover (for example "token=...").
// Authorization/Bearer is handled by probe.Redact first.
var appLogSecretKVRE = regexp.MustCompile(`(?i)\b(access_token|refresh_token|token|pass_code|pwd|password|secret|api_key)(["']?\s*[:=]\s*["']?)([^&\s"',}]+)`)

// redactAppLogText is the single text redaction used for msg and field values.
func redactAppLogText(s string) string {
	s = probe.Redact(s)
	return appLogSecretKVRE.ReplaceAllString(s, "${1}${2}<redacted>")
}

// isSensitiveAppLogKey reports whether a field name looks like a credential.
// Its value is always replaced by <redacted> before persistence.
func isSensitiveAppLogKey(key string) bool {
	l := strings.ToLower(key)
	for _, s := range []string{"token", "authorization", "cookie", "pass_code", "password", "secret", "pwd"} {
		if strings.Contains(l, s) {
			return true
		}
	}
	return l == "key" || strings.HasSuffix(l, "_key")
}

func normalizeAppLogLevel(level string) string {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "DEBUG":
		return "DEBUG"
	case "WARN", "WARNING":
		return "WARN"
	case "ERROR":
		return "ERROR"
	default:
		return "INFO"
	}
}

func truncateAppLogString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	// Cut on a rune boundary so the stored text stays valid UTF-8.
	cut := max
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

// sanitizeLogURL keeps only scheme://host + path. Query strings carry signed
// tokens (?t=...) and fragments are never useful in diagnostics.
func sanitizeLogURL(s string) string {
	if u, err := url.Parse(s); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host + u.Path
	}
	// Not an absolute URL: still drop anything after ? or # and run Redact.
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	return redactAppLogText(s)
}

func sanitizeAppLogValue(key string, v any) (any, bool) {
	if v == nil {
		return nil, true
	}
	if appLogURLFields[key] {
		switch x := v.(type) {
		case string:
			return truncateAppLogString(sanitizeLogURL(x), appLogMaxValueBytes), true
		default:
			return truncateAppLogString(sanitizeLogURL(fmt.Sprint(x)), appLogMaxValueBytes), true
		}
	}
	switch x := v.(type) {
	case string:
		return truncateAppLogString(redactAppLogText(x), appLogMaxValueBytes), true
	case []byte:
		return truncateAppLogString(redactAppLogText(string(x)), appLogMaxValueBytes), true
	case error:
		return truncateAppLogString(redactAppLogText(x.Error()), appLogMaxValueBytes), true
	case bool:
		return x, true
	case int:
		return x, true
	case int64:
		return x, true
	case int32:
		return int64(x), true
	case uint64:
		return x, true
	case float64:
		return x, true
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano), true
	case []string:
		items := make([]string, 0, len(x))
		for _, s := range x {
			items = append(items, truncateAppLogString(redactAppLogText(s), 200))
		}
		b, _ := json.Marshal(items)
		return truncateAppLogString(string(b), appLogMaxValueBytes), true
	default:
		return truncateAppLogString(redactAppLogText(fmt.Sprint(x)), appLogMaxValueBytes), true
	}
}

// SanitizeAppLogEntry is the single persistence-boundary redaction/allow-list
// pass. InsertAppLogs always calls it; exported so the log collector can apply
// the same rules before queueing.
func SanitizeAppLogEntry(e AppLogEntry) AppLogEntry {
	e.Level = normalizeAppLogLevel(e.Level)
	e.Msg = truncateAppLogString(redactAppLogText(strings.TrimSpace(e.Msg)), appLogMaxValueBytes)
	if e.Msg == "" {
		e.Msg = "event"
	}
	if e.TS.IsZero() {
		e.TS = appLogNow()
	}
	e.TS = e.TS.UTC()
	if e.UID < 0 {
		e.UID = 0
	}
	// request_id is a correlation key: accept only a short safe alphabet.
	var rid strings.Builder
	for _, r := range e.RequestID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			rid.WriteRune(r)
			if rid.Len() >= 64 {
				break
			}
		}
	}
	e.RequestID = rid.String()

	out := make(map[string]any, len(e.Fields))
	for rawKey, rawVal := range e.Fields {
		key := strings.TrimSpace(rawKey)
		if !appLogKeyRE.MatchString(key) {
			continue
		}
		if isSensitiveAppLogKey(key) {
			out[key] = "<redacted>"
			continue
		}
		if !appLogAllowedFields[key] {
			continue
		}
		if v, ok := sanitizeAppLogValue(key, rawVal); ok {
			out[key] = v
		}
	}
	// The correlation key lives in its own column, not duplicated in fields.
	delete(out, "request_id")
	e.Fields = out
	return e
}

func marshalAppLogFields(fields map[string]any, maxBytes int) string {
	if len(fields) == 0 {
		return "{}"
	}
	data, err := json.Marshal(fields)
	if err == nil && len(data) <= maxBytes {
		return string(data)
	}
	// Drop the largest values (by encoded size) until the object fits. Keys
	// are processed deterministically so stored rows are stable.
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]any, len(fields))
	for k, v := range fields {
		out[k] = v
	}
	for _, k := range keys {
		if b, err := json.Marshal(out); err == nil && len(b) <= maxBytes {
			return string(b)
		}
		delete(out, k)
	}
	if b, err := json.Marshal(out); err == nil && len(b) <= maxBytes {
		return string(b)
	}
	return "{}"
}

// InsertAppLogs writes one batch in a single transaction. Every entry goes
// through SanitizeAppLogEntry, so callers cannot persist unredacted secrets or
// fields outside the allow-list even by accident.
func (s *Store) InsertAppLogs(ctx context.Context, entries []AppLogEntry) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO app_logs(ts_ms, uid, level, msg, request_id, fields)
VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, raw := range entries {
		e := SanitizeAppLogEntry(raw)
		fieldsJSON := marshalAppLogFields(e.Fields, appLogMaxFieldsBytes)
		if _, err := stmt.ExecContext(ctx, e.TS.UnixMilli(), e.UID, e.Level, e.Msg, e.RequestID, fieldsJSON); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// QueryAppLogs returns one user's logs, newest first unless Order is "asc".
// uid is always part of the WHERE clause, and the 7-day cutoff is applied in
// SQL regardless of the sweeper state (query-side双保险).
func (s *Store) QueryAppLogs(ctx context.Context, uid int, f AppLogFilter) ([]AppLogEntry, error) {
	if uid < 0 {
		return nil, errors.New("store: invalid log uid")
	}
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	cutoff := now.Add(-AppLogRetention).UnixMilli()

	where := []string{"uid = ?", "ts_ms >= ?"}
	args := []any{uid, cutoff}
	if f.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, f.BeforeID)
	}
	if f.SinceMs > 0 {
		since := cutoff
		if f.SinceMs > cutoff {
			since = f.SinceMs
		}
		if since > cutoff {
			where = append(where, "ts_ms >= ?")
			args = append(args, since)
		}
	}
	if f.UntilMs > 0 {
		where = append(where, "ts_ms <= ?")
		args = append(args, f.UntilMs)
	}
	if rid := strings.TrimSpace(f.RequestID); rid != "" {
		where = append(where, "request_id = ?")
		args = append(args, rid)
	}
	if level := strings.ToUpper(strings.TrimSpace(f.Level)); level != "" {
		where = append(where, "level = ?")
		args = append(args, normalizeAppLogLevel(level))
	}
	if tid := strings.TrimSpace(f.TaskID); tid != "" {
		where = append(where, `json_extract(fields, '$.task_id') = ?`)
		args = append(args, tid)
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		q = truncateAppLogString(q, 100)
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
		where = append(where, `msg LIKE ? ESCAPE '\'`)
		args = append(args, "%"+esc+"%")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	order := "DESC"
	if strings.EqualFold(strings.TrimSpace(f.Order), "asc") {
		order = "ASC"
	}
	query := `SELECT id, ts_ms, uid, level, msg, request_id, fields FROM app_logs WHERE ` +
		strings.Join(where, " AND ") + ` ORDER BY id ` + order + ` LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AppLogEntry{}
	for rows.Next() {
		var (
			e         AppLogEntry
			tsMs      int64
			fieldsRaw sql.NullString
		)
		if err := rows.Scan(&e.ID, &tsMs, &e.UID, &e.Level, &e.Msg, &e.RequestID, &fieldsRaw); err != nil {
			return nil, err
		}
		e.TS = time.UnixMilli(tsMs).UTC()
		e.Fields = map[string]any{}
		if fieldsRaw.Valid && strings.TrimSpace(fieldsRaw.String) != "" {
			_ = json.Unmarshal([]byte(fieldsRaw.String), &e.Fields)
			if e.Fields == nil {
				e.Fields = map[string]any{}
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// RunAppLogRetention deletes rows older than 7 days and, as a disk safety
// valve, trims the table to the newest appLogMaxRows rows. It runs at startup,
// then hourly, and is also called directly by tests.
func (s *Store) RunAppLogRetention(ctx context.Context, now time.Time) (int64, error) {
	if now.IsZero() {
		now = appLogNow()
	}
	cutoff := now.Add(-AppLogRetention).UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var deleted int64
	res, err := tx.ExecContext(ctx, `DELETE FROM app_logs WHERE ts_ms < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err == nil {
		deleted += n
	}
	res, err = tx.ExecContext(ctx, `
DELETE FROM app_logs WHERE id NOT IN (SELECT id FROM app_logs ORDER BY id DESC LIMIT ?)`, appLogMaxRows)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err == nil {
		deleted += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}

func (s *Store) startAppLogMaintenance() {
	s.logMu.Lock()
	if s.logStarted {
		s.logMu.Unlock()
		return
	}
	s.logStarted = true
	ctx, cancel := context.WithCancel(context.Background())
	s.logCancel = cancel
	s.logWg.Add(1)
	s.logMu.Unlock()

	go func() {
		defer s.logWg.Done()
		_, _ = s.RunAppLogRetention(ctx, appLogNow())
		ticker := time.NewTicker(appLogSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = s.RunAppLogRetention(ctx, appLogNow())
			}
		}
	}()
}
