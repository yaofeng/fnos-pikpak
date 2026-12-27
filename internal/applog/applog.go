// Package applog collects structured slog records into the in-app log table
// while still forwarding every record to the original stderr handler. It also
// carries the request_id through HTTP handlers and detached background jobs so
// one request's full timeline can be read back in 设置 → 查看日志.
package applog

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

const (
	queueCapacity = 1024
	batchSize     = 100
	flushInterval = 200 * time.Millisecond
)

type requestIDKey struct{}

// NewRequestID returns a fresh 16-byte random hex request id.
func NewRequestID() string {
	b := make([]byte, 16)
	if _, err := crand.Read(b); err != nil {
		return "req-fallback"
	}
	return hex.EncodeToString(b)
}

// WithRequestID stores the request id in ctx.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestIDFrom returns the request id carried by ctx, or "".
func RequestIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// DetachForBackground keeps identity, desktop auth and request_id values while
// dropping the HTTP request's cancellation signal, so background goroutines
// can log into the same request timeline without dying when the response ends.
func DetachForBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

type core struct {
	store     *store.Store
	ch        chan store.AppLogEntry
	flushCh   chan chan struct{}
	done      chan struct{}
	mu        sync.Mutex
	closed    bool
	closeOnce sync.Once
	dropped   atomic.Int64
}

// Handler is a slog.Handler that forwards records to the next handler and
// asynchronously inserts a redacted copy into app_logs. It never blocks the
// caller: a full queue drops records and records a summary counter.
type Handler struct {
	core   *core
	next   slog.Handler
	attrs  []slog.Attr
	groups []string
}

// NewHandler returns a fanout handler writing to both next and st. Call Close
// before closing the store so queued rows flush.
func NewHandler(st *store.Store, next slog.Handler) *Handler {
	if next == nil {
		next = slog.NewJSONHandler(io.Discard, nil)
	}
	c := &core{
		store:   st,
		ch:      make(chan store.AppLogEntry, queueCapacity),
		flushCh: make(chan chan struct{}),
		done:    make(chan struct{}),
	}
	if st != nil {
		go c.run()
	} else {
		close(c.done)
	}
	return &Handler{core: c, next: next}
}

func (c *core) run() {
	defer close(c.done)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	batch := make([]store.AppLogEntry, 0, batchSize)
	flush := func() {
		if len(batch) == 0 || c.store == nil {
			batch = batch[:0]
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.store.InsertAppLogs(ctx, batch)
		cancel()
		batch = batch[:0]
	}
	for {
		select {
		case entry, ok := <-c.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, entry)
			if len(batch) >= batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case ack := <-c.flushCh:
			for {
				select {
				case entry, ok := <-c.ch:
					if !ok {
						flush()
						close(ack)
						return
					}
					batch = append(batch, entry)
					if len(batch) >= batchSize {
						flush()
					}
					continue
				default:
				}
				break
			}
			flush()
			close(ack)
		}
	}
}

func (c *core) enqueue(entry store.AppLogEntry) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	sent := false
	select {
	case c.ch <- entry:
		sent = true
	default:
		c.dropped.Add(1)
	}
	c.mu.Unlock()
	if sent {
		c.flushDropped()
	}
}

func (c *core) flushDropped() {
	n := c.dropped.Swap(0)
	if n == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	summary := store.AppLogEntry{
		TS: time.Now().UTC(), UID: 0, Level: "WARN", Msg: "log_dropped",
		Fields: map[string]any{"count": n},
	}
	select {
	case c.ch <- summary:
	default:
		c.dropped.Add(n)
	}
}

// Close stops accepting records, flushes the queue and waits for the writer
// goroutine to finish. It is safe to call more than once.
func (h *Handler) Close() error {
	if h.core == nil {
		return nil
	}
	h.core.closeOnce.Do(func() {
		h.core.mu.Lock()
		h.core.closed = true
		close(h.core.ch)
		h.core.mu.Unlock()
		<-h.core.done
	})
	return nil
}

// Flush waits until every record queued before the call has been written.
func (h *Handler) Flush(ctx context.Context) error {
	if h.core == nil || h.core.store == nil {
		return nil
	}
	ack := make(chan struct{})
	h.core.mu.Lock()
	if h.core.closed {
		h.core.mu.Unlock()
		select {
		case <-h.core.done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	h.core.mu.Unlock()
	select {
	case h.core.flushCh <- ack:
	case <-h.core.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-ack:
		return nil
	case <-h.core.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	if h.next != nil && h.next.Enabled(ctx, level) {
		return true
	}
	return level >= slog.LevelInfo
}

func levelName(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "ERROR"
	case level >= slog.LevelWarn:
		return "WARN"
	case level >= slog.LevelInfo:
		return "INFO"
	default:
		return "DEBUG"
	}
}

func attrValue(v slog.Value) any {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindBool:
		return v.Bool()
	case slog.KindDuration:
		return v.Duration().Milliseconds()
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339Nano)
	case slog.KindAny:
		return v.Any()
	default:
		return v.String()
	}
}

func (h *Handler) collect(attrs []slog.Attr, fields map[string]any) {
	for _, a := range attrs {
		if a.Equal(slog.Attr{}) {
			continue
		}
		if a.Value.Kind() == slog.KindGroup {
			// Groups are flattened only one level with the key itself; this
			// keeps stored field names within the allow-list.
			h.collect(a.Value.Group(), fields)
			continue
		}
		fields[a.Key] = attrValue(a.Value)
	}
}

func uidFromAny(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case uint64:
		return int(x), true
	case float64:
		return int(x), true
	}
	return 0, false
}

func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	if h.next != nil {
		_ = h.next.Handle(ctx, r)
	}
	if h.core == nil || h.core.store == nil {
		return nil
	}
	fields := make(map[string]any, r.NumAttrs()+len(h.attrs)+2)
	h.collect(h.attrs, fields)
	r.Attrs(func(a slog.Attr) bool {
		h.collect([]slog.Attr{a}, fields)
		return true
	})

	entry := store.AppLogEntry{
		TS:     r.Time,
		Level:  levelName(r.Level),
		Msg:    r.Message,
		Fields: fields,
	}
	if entry.TS.IsZero() {
		entry.TS = time.Now().UTC()
	}
	if rid, ok := fields["request_id"].(string); ok && strings.TrimSpace(rid) != "" {
		entry.RequestID = rid
	} else {
		entry.RequestID = RequestIDFrom(ctx)
	}
	if v, ok := fields["uid"]; ok {
		if uid, ok := uidFromAny(v); ok {
			entry.UID = uid
		}
		delete(fields, "uid")
	}
	if entry.UID == 0 {
		if id, ok := fnos.IdentityFrom(ctx); ok && id.UID > 0 {
			entry.UID = id.UID
		}
	}
	h.core.enqueue(entry)
	return nil
}

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	clone := *h
	clone.attrs = append(append([]slog.Attr(nil), h.attrs...), attrs...)
	clone.next = h.next.WithAttrs(attrs)
	return &clone
}

func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	clone := *h
	clone.groups = append(append([]string(nil), h.groups...), name)
	clone.next = h.next.WithGroup(name)
	return &clone
}
