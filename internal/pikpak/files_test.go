package pikpak

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A file the user deleted is only in the trash: PikPak's listing still returns
// it unless the request excludes trashed entries, and every ListAllFiles caller
// asks "does this file exist?", so a trashed copy must never count.
func TestListAllFilesAsksForLiveFilesOnly(t *testing.T) {
	var filters []map[string]any
	pages := []string{
		`{"files":[{"id":"live","kind":"drive#file","name":"a.mp4","size":"10"},{"id":"gone","kind":"drive#file","name":"b.mp4","size":"20","trashed":true}],"next_page_token":"p2"}`,
		`{"files":[{"id":"gone2","kind":"drive#file","name":"c.mp4","size":"30","trashed":true}],"next_page_token":""}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var parsed map[string]any
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &parsed)
		filters = append(filters, parsed)
		page := pages[0]
		if r.URL.Query().Get("page_token") == "p2" {
			page = pages[1]
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	files, err := newTestClient(t, srv.URL, &fakeTokens{token: "t"}).ListAllFiles(context.Background(), "pack")
	if err != nil {
		t.Fatalf("ListAllFiles: %v", err)
	}
	if len(files) != 1 || files[0].ID != "live" {
		t.Fatalf("files = %+v, want only the live one", files)
	}
	if len(filters) != 2 {
		t.Fatalf("asked %d pages, want 2", len(filters))
	}
	for i, f := range filters {
		trashed, _ := f["trashed"].(map[string]any)
		if trashed == nil || trashed["eq"] != false {
			t.Fatalf("page %d filters = %v, want trashed eq false", i, f)
		}
	}
}

// writeTruncatedBody hijacks the connection and closes it after a partial
// JSON body, so the client's response read fails with io.ErrUnexpectedEOF
// exactly like a connection cut mid-response.
func writeTruncatedBody(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	hj, ok := w.(http.Hijacker)
	if !ok {
		t.Fatal("response writer does not support hijacking")
	}
	conn, buf, err := hj.Hijack()
	if err != nil {
		t.Fatalf("hijack: %v", err)
	}
	_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 4096\r\n\r\n{\"files\":[")
	_ = buf.Flush()
	_ = conn.Close()
}

// A GET whose body was cut short is a transport hiccup, not an upstream
// answer: one bounded retry must turn it into a normal page.
func TestListShareFilesRetriesTruncatedBody(t *testing.T) {
	oldBase := retryBase
	retryBase = time.Millisecond
	t.Cleanup(func() { retryBase = oldBase })

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			writeTruncatedBody(t, w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"files":[{"id":"f1","name":"a.bin","kind":"drive#file","size":"5"}],"next_page_token":""}`)
	}))
	defer srv.Close()

	page, err := newTestClient(t, srv.URL, &fakeTokens{token: "t"}).
		ListShareFiles(context.Background(), "S1", "", "tok", "")
	if err != nil {
		t.Fatalf("ListShareFiles: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2 (one retry)", got)
	}
	if len(page.Items) != 1 || page.Items[0].ID != "f1" {
		t.Fatalf("page = %+v, want the retried page", page)
	}
}

// The retry is bounded by the client's normal maxRetries and the final error
// stays a transport error so callers can classify it.
func TestListShareFilesStopsAfterMaxRetries(t *testing.T) {
	oldBase := retryBase
	retryBase = time.Millisecond
	t.Cleanup(func() { retryBase = oldBase })

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeTruncatedBody(t, w)
	}))
	defer srv.Close()

	_, err := newTestClient(t, srv.URL, &fakeTokens{token: "t"}).
		ListShareFiles(context.Background(), "S1", "", "tok", "")
	if err == nil {
		t.Fatal("ListShareFiles succeeded, want a transport error")
	}
	if got := calls.Load(); got != int32(maxRetries+1) {
		t.Fatalf("upstream calls = %d, want %d", got, maxRetries+1)
	}
	var te *TransportError
	if !errors.As(err, &te) {
		t.Fatalf("err = %T %v, want *TransportError", err, err)
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want io.ErrUnexpectedEOF inside", err)
	}
}

// POST is not idempotent: a truncated restore must surface immediately instead
// of being replayed.
func TestRestoreShareDoesNotRetryTruncatedBody(t *testing.T) {
	oldBase := retryBase
	retryBase = time.Millisecond
	t.Cleanup(func() { retryBase = oldBase })

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeTruncatedBody(t, w)
	}))
	defer srv.Close()

	_, err := newTestClient(t, srv.URL, &fakeTokens{token: "t"}).
		RestoreShare(context.Background(), "S1", "tok", []string{"f1"})
	if err == nil {
		t.Fatal("RestoreShare succeeded, want a transport error")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (POST must not retry)", got)
	}
	var te *TransportError
	if !errors.As(err, &te) {
		t.Fatalf("err = %T %v, want *TransportError", err, err)
	}
}

// A canceled context is the caller's decision, not a transport failure: it
// must return at once without spending a retry.
func TestListShareFilesDoesNotRetryCanceledContext(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		once.Do(func() { close(started) })
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-started
		cancel()
	}()

	_, err := newTestClient(t, srv.URL, &fakeTokens{token: "t"}).
		ListShareFiles(ctx, "S1", "", "tok", "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (no retry after cancel)", got)
	}
}

// The 8 MiB response cap truncates the body by design. That is a decode
// failure, not a flaky connection, and must not be retried as transport.
func TestOversizedResponseIsDecodeErrorNotTransportError(t *testing.T) {
	var calls atomic.Int32
	body := `{"files":[{"id":"big","name":"` + strings.Repeat("a", 9<<20) + `"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	_, err := newTestClient(t, srv.URL, &fakeTokens{token: "t"}).
		ListShareFiles(context.Background(), "S1", "", "tok", "")
	if err == nil {
		t.Fatal("ListShareFiles succeeded, want a decode error")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (decode errors are not retried)", got)
	}
	var te *TransportError
	if errors.As(err, &te) {
		t.Fatalf("oversized body classified as transport: %v", err)
	}
	if !strings.Contains(err.Error(), "decode") {
		t.Fatalf("err = %v, want a JSON decode error", err)
	}
}
