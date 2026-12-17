package localserver

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/desktop/internal/credentials"
)

func startConnectedServer(t *testing.T, upstream string, token string) *Server {
	t.Helper()
	secrets := credentials.NewMemStore()
	store := credentials.NewStore(secrets, t.TempDir()+"/config.json", "top.hypnos.pikpak")
	if err := store.Save(upstream, token); err != nil {
		t.Fatal(err)
	}
	return startTestServer(t, Options{Store: store})
}

func TestProxyInjectsBearerAndStripsSpoofedHeaders(t *testing.T) {
	var gotAuth, gotCookie, gotTrim, gotVersion, gotPath, gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		gotTrim = r.Header.Get("X-Trim-Userid")
		gotVersion = r.Header.Get("X-Client-Version")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()
	srv := startConnectedServer(t, upstream.URL, "pkdt_real")

	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/files?account=a1", nil)
	req.Header.Set("Authorization", "Bearer evil")
	req.Header.Set("Cookie", "sid=1")
	req.Header.Set("X-Trim-Userid", "1000")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("status=%d", res.StatusCode)
	}
	if gotAuth != "Bearer pkdt_real" || gotCookie != "" || gotTrim != "" || gotVersion != "2.8.0" {
		t.Fatalf("auth=%q cookie=%q trim=%q version=%q", gotAuth, gotCookie, gotTrim, gotVersion)
	}
	if gotPath != "/api/files" || gotQuery != "account=a1" {
		t.Fatalf("path=%q query=%q", gotPath, gotQuery)
	}
}

func TestProxyPreservesUpstreamBasePath(t *testing.T) {
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()
	srv := startConnectedServer(t, upstream.URL+"/pk", "tok")
	res, err := http.Get(srv.URL() + "api/health")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if gotPath != "/pk/api/health" {
		t.Fatalf("path=%q", gotPath)
	}
}

func TestProxyRangeAndStreaming(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789"), 1024)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/stream/f1" {
			http.ServeContent(w, r, "a.mp4", time.Unix(1_700_000_000, 0), bytes.NewReader(body))
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "first-chunk")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-release
		_, _ = io.WriteString(w, "last-chunk")
	}))
	defer upstream.Close()
	srv := startConnectedServer(t, upstream.URL, "tok")

	// Range 206 原样转发
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/stream/f1", nil)
	req.Header.Set("Range", "bytes=0-99")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Range") != "bytes 0-99/10240" || len(got) != 100 {
		t.Fatalf("status=%d range=%q len=%d", res.StatusCode, res.Header.Get("Content-Range"), len(got))
	}

	// 流式：上游未结束前客户端已读到首块
	res2, err := http.Get(srv.URL() + "api/events")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("first-chunk"))
	done := make(chan error, 1)
	go func() { _, err := io.ReadFull(res2.Body, buf); done <- err }()
	select {
	case err := <-done:
		if err != nil || string(buf) != "first-chunk" {
			t.Fatalf("stream first chunk=%q err=%v", buf, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("proxy buffered the stream")
	}
	close(release)
	rest, _ := io.ReadAll(res2.Body)
	res2.Body.Close()
	if !strings.HasSuffix(string(rest), "last-chunk") {
		t.Fatalf("rest=%q", rest)
	}
}

func TestProxyNotConnectedAndUpstreamDown(t *testing.T) {
	srv := startTestServer(t, Options{})
	res, err := http.Get(srv.URL() + "api/me")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("not connected status=%d", res.StatusCode)
	}
}

func TestProxyPassesUpstreamErrorsAndPreservesQuery(t *testing.T) {
	var gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"token_revoked","message":"revoked"}}`))
	}))
	srv := startConnectedServer(t, upstream.URL, "secret-token-value")

	res, err := http.Get(srv.URL() + "api/stream/f1?t=streamtok")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "token_revoked") {
		t.Fatalf("status=%d body=%s", res.StatusCode, body)
	}
	if gotQuery != "t=streamtok" {
		t.Fatalf("query=%q", gotQuery)
	}

	upstream.Close()
	res, err = http.Get(srv.URL() + "api/me")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "server_unreachable") || strings.Contains(string(body), "secret-token-value") {
		t.Fatalf("down status=%d body=%s", res.StatusCode, body)
	}
}
