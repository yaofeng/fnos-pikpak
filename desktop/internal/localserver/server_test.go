package localserver

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"fnos-pikpak/desktop/internal/credentials"
)

func testAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte("<html><head><title>PikPak</title></head><body><div id=\"root\"></div></body></html>")},
		"assets/app.js": {Data: []byte("console.log('pikpak')")},
	}
}

func startTestServer(t *testing.T, opts Options) *Server {
	t.Helper()
	if opts.Store == nil {
		opts.Store = credentials.NewStore(credentials.NewMemStore(), t.TempDir()+"/config.json", "top.hypnos.pikpak")
	}
	if opts.Assets == nil {
		opts.Assets = testAssets()
	}
	if opts.Version == "" {
		opts.Version = "2.8.0"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	srv, err := Start(opts)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func TestLocalServerServesUIWithBootstrapAndPrefix(t *testing.T) {
	srv := startTestServer(t, Options{})
	res, err := http.Get(srv.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !strings.Contains(string(body), "__PIKPAK_DESKTOP__") || !strings.Contains(string(body), "2.8.0") {
		t.Fatalf("status=%d body=%s", res.StatusCode, body)
	}
	// 前缀之外不可访问
	root := strings.TrimSuffix(srv.URL(), srv.Prefix())
	res2, err := http.Get(root + "/p/not-this-prefix/api/me")
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign prefix status=%d", res2.StatusCode)
	}
}

func TestLocalServerRejectsForeignHostAndOrigin(t *testing.T) {
	srv := startTestServer(t, Options{})
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"__client/status", nil)
	req.Host = "evil.example"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign host status=%d", res.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL()+"__client/disconnect", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin status=%d", res.StatusCode)
	}
}

func TestLocalServerStatusAndDisconnect(t *testing.T) {
	srv := startTestServer(t, Options{})
	get := func() map[string]any {
		res, err := http.Get(srv.URL() + "__client/status")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return out
	}
	if st := get(); st["configured"] != false || st["client_version"] != "2.8.0" {
		t.Fatalf("status=%v", st)
	}
}
