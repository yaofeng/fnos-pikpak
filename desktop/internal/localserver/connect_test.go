package localserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fnos-pikpak/desktop/internal/credentials"
)

type jsonResp struct {
	status int
	body   string
	code   string
}

func postJSON(t *testing.T, url string, body any) jsonResp {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("post %s: %v", url, err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(res.Body)
	out := jsonResp{status: res.StatusCode, body: buf.String()}
	var parsed struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(buf.Bytes(), &parsed) == nil {
		out.code = parsed.Error.Code
	}
	return out
}

func getStatus(t *testing.T, srv *Server) map[string]any {
	t.Helper()
	res, err := http.Get(srv.URL() + "__client/status")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}

func TestLocalServerConnectStoresProfileAfterProbingSelf(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop-token/self" || r.Header.Get("Authorization") != "Bearer pkdt_good" || r.Header.Get("X-Client-Version") != "2.8.0" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_token","message":"bad"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"t1","name":"MacBook","scope":"full","created_at":"2026-12-17T00:00:00Z","expires_at":"2027-03-17T00:00:00Z","api_version":1,"min_client_version":"2.8.0","server_version":"2.8.0"}`))
	}))
	defer upstream.Close()
	secrets := credentials.NewMemStore()
	store := credentials.NewStore(secrets, t.TempDir()+"/config.json", "top.hypnos.pikpak")
	srv := startTestServer(t, Options{Store: store})

	res := postJSON(t, srv.URL()+"__client/connect", map[string]any{"server_url": upstream.URL + "/", "token": "pkdt_good"})
	if res.status != http.StatusOK {
		t.Fatalf("connect status=%d body=%s", res.status, res.body)
	}
	if strings.Contains(res.body, "pkdt_good") {
		t.Fatalf("connect response leaked token: %s", res.body)
	}
	url, token, err := store.Load()
	if err != nil || url != upstream.URL || token != "pkdt_good" {
		t.Fatalf("stored=%q %q %v", url, token, err)
	}
	st := getStatus(t, srv)
	if st["configured"] != true || st["server_url"] != upstream.URL {
		t.Fatalf("status=%v", st)
	}
	// disconnect clears
	res = postJSON(t, srv.URL()+"__client/disconnect", map[string]any{})
	if res.status != http.StatusOK || getStatus(t, srv)["configured"] != false {
		t.Fatalf("disconnect status=%d status=%v", res.status, getStatus(t, srv))
	}
}

func TestLocalServerConnectMapsErrors(t *testing.T) {
	const selfOK = `{"id":"t1","name":"MacBook","scope":"full","created_at":"2026-12-17T00:00:00Z","expires_at":"2027-03-17T00:00:00Z","api_version":1,"min_client_version":"2.8.0","server_version":"2.8.0"}`
	upstreamWith := func(status int, body string, redirect bool) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if redirect {
				http.Redirect(w, r, "http://elsewhere.example/", http.StatusFound)
				return
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(s.Close)
		return s
	}

	cases := []struct {
		name       string
		upstream   string
		wantStatus int
		wantCode   string
	}{
		{"invalid_token", upstreamWith(401, `{"error":{"code":"invalid_token","message":"bad"}}`, false).URL, 401, "invalid_token"},
		{"token_expired", upstreamWith(401, `{"error":{"code":"token_expired","message":"bad"}}`, false).URL, 401, "token_expired"},
		{"token_revoked", upstreamWith(401, `{"error":{"code":"token_revoked","message":"bad"}}`, false).URL, 401, "token_revoked"},
		{"403_user_inactive", upstreamWith(403, `{"error":{"code":"user_inactive","message":"飞牛用户不可用"}}`, false).URL, 403, "user_inactive"},
		{"403_scope_forbidden", upstreamWith(403, `{"error":{"code":"scope_forbidden","message":"设备令牌权限不足"}}`, false).URL, 403, "scope_forbidden"},
		{"403_unknown", upstreamWith(403, ``, false).URL, 502, "upstream_error"},
		{"503_user_status_unavailable", upstreamWith(503, `{"error":{"code":"user_status_unavailable","message":"无法确认飞牛用户状态"}}`, false).URL, 503, "user_status_unavailable"},
		{"404_server_too_old", upstreamWith(404, ``, false).URL, 426, "server_too_old"},
		{"200_missing_api_version", upstreamWith(200, `{"id":"t1","name":"MacBook","scope":"full","created_at":"x","expires_at":"y","min_client_version":"2.8.0","server_version":"2.8.0"}`, false).URL, 426, "server_too_old"},
		{"200_api_version_2", upstreamWith(200, `{"id":"t1","name":"MacBook","scope":"full","created_at":"x","expires_at":"y","api_version":2,"min_client_version":"2.8.0","server_version":"2.9.0"}`, false).URL, 426, "client_too_old"},
		{"200_min_client_9", upstreamWith(200, `{"id":"t1","name":"MacBook","scope":"full","created_at":"x","expires_at":"y","api_version":1,"min_client_version":"9.0.0","server_version":"2.9.0"}`, false).URL, 426, "client_too_old"},
		{"426_client_too_old", upstreamWith(426, `{"error":{"code":"client_too_old","message":"upgrade"}}`, false).URL, 426, "client_too_old"},
		{"302_unreachable", upstreamWith(0, ``, true).URL, 502, "server_unreachable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := startTestServer(t, Options{})
			res := postJSON(t, srv.URL()+"__client/connect", map[string]any{"server_url": c.upstream, "token": "pkdt_x"})
			if res.status != c.wantStatus || res.code != c.wantCode {
				t.Fatalf("status=%d code=%q body=%s, want %d %q", res.status, res.code, res.body, c.wantStatus, c.wantCode)
			}
			if getStatus(t, srv)["configured"] != false {
				t.Fatal("failed connect must not configure the profile")
			}
		})
	}

	t.Run("invalid_url", func(t *testing.T) {
		srv := startTestServer(t, Options{})
		res := postJSON(t, srv.URL()+"__client/connect", map[string]any{"server_url": "ftp://nas:8788", "token": "pkdt_x"})
		if res.status != http.StatusBadRequest || res.code != "invalid_url" {
			t.Fatalf("status=%d code=%q body=%s", res.status, res.code, res.body)
		}
	})

	t.Run("connection_refused", func(t *testing.T) {
		dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := dead.URL
		dead.Close()
		srv := startTestServer(t, Options{})
		res := postJSON(t, srv.URL()+"__client/connect", map[string]any{"server_url": url, "token": "pkdt_x"})
		if res.status != http.StatusBadGateway || res.code != "server_unreachable" {
			t.Fatalf("status=%d code=%q body=%s", res.status, res.code, res.body)
		}
	})

	_ = selfOK
}
