package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/fnostest"
	"fnos-pikpak/internal/store"
)

type fakeUserStatus struct {
	active bool
	err    error
}

func (f fakeUserStatus) Active(context.Context, int) (bool, error) { return f.active, f.err }

func createDesktopTokenForTest(t *testing.T, deps Deps, uid int, id, plaintext string, expiresAt time.Time) {
	t.Helper()
	if err := deps.Store.CreateDesktopToken(t.Context(), store.DesktopToken{
		ID: id, UID: uid, Name: "Test " + id, Scope: "full",
		CreatedAt: time.Now().UTC(), ExpiresAt: expiresAt,
	}, hashDesktopToken(plaintext)); err != nil {
		t.Fatal(err)
	}
}

func desktopReq(h http.Handler, method, path, token, version string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if version != "" {
		req.Header.Set(cscontract.HeaderClientVersion, version)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestDesktopMuxRequiresBearerTokenAndIgnoresGatewayHeader(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewDesktopMux(deps)

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("X-Trim-Userid", "1000")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, "token_required")

	rec = desktopReq(h, http.MethodGet, "/api/me", "", "2.8.0")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status=%d", rec.Code)
	}
}

func TestDesktopMuxAcceptsValidTokenAndHealth(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	bindTestUser(t, deps.Store, 1000)
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	id := "aaaaaaaaaaaaaaaa"
	createDesktopTokenForTest(t, deps, 1000, id, plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(deps)

	rec := desktopReq(h, http.MethodGet, "/api/me", plain, "2.8.0")
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body)
	}
	rec = desktopReq(h, http.MethodGet, "/api/health", plain, "2.8.0")
	var health map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &health)
	if rec.Code != http.StatusOK || health["api_version"] != float64(1) || health["min_client_version"] != cscontract.MinClientVersion {
		t.Fatalf("health=%v", health)
	}
	if caps, _ := health["capabilities"].(map[string]any); caps["desktop_tokens"] != true || caps["desktop_stream"] != true {
		t.Fatalf("capabilities=%v", health["capabilities"])
	}
	rec = desktopReq(h, http.MethodGet, "/", plain, "2.8.0")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("CS entry must not serve SPA: %d", rec.Code)
	}
}

func TestDesktopMuxRejectsOldClientVersion(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(deps)

	for _, version := range []string{"", "2.7.1", "not-a-version"} {
		rec := desktopReq(h, http.MethodGet, "/api/me", plain, version)
		if rec.Code != http.StatusUpgradeRequired {
			t.Fatalf("version=%q status=%d body=%s", version, rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "min_client_version") {
			t.Fatalf("version=%q body=%s", version, rec.Body)
		}
		wantCode := cscontract.CodeClientTooOld
		if version == "" {
			wantCode = cscontract.CodeClientVersionRequired
		}
		assertErrorCode(t, rec, wantCode)
	}
	if rec := desktopReq(h, http.MethodGet, "/api/me", plain, "2.8.0-1"); rec.Code != http.StatusOK {
		t.Fatalf("2.8.0-1 status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestDesktopMuxRejectsRevokedExpiredUnknownTokens(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	expiredPlain := "pkdt_bbbbbbbbbbbbbbbb_expired"
	createDesktopTokenForTest(t, deps, 1000, "bbbbbbbbbbbbbbbb", expiredPlain, time.Now().Add(-time.Hour))
	revokedPlain := "pkdt_cccccccccccccccc_revoked"
	createDesktopTokenForTest(t, deps, 1000, "cccccccccccccccc", revokedPlain, time.Now().Add(time.Hour))
	if err := deps.Store.RevokeDesktopToken(t.Context(), 1000, "cccccccccccccccc", time.Now()); err != nil {
		t.Fatal(err)
	}
	h := NewDesktopMux(deps)

	rec := desktopReq(h, http.MethodGet, "/api/me", "pkdt_unknown", "2.8.0")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown status=%d", rec.Code)
	}
	assertErrorCode(t, rec, "invalid_token")

	rec = desktopReq(h, http.MethodGet, "/api/me", expiredPlain, "2.8.0")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired status=%d", rec.Code)
	}
	assertErrorCode(t, rec, "token_expired")

	rec = desktopReq(h, http.MethodGet, "/api/me", revokedPlain, "2.8.0")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked status=%d", rec.Code)
	}
	assertErrorCode(t, rec, "token_revoked")
}

func TestDesktopMuxRejectsInactiveUser(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))

	deps.UserStatus = fakeUserStatus{active: false}
	rec := desktopReq(NewDesktopMux(deps), http.MethodGet, "/api/me", plain, "2.8.0")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("inactive status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, cscontract.CodeUserInactive)

	deps.UserStatus = fakeUserStatus{err: errors.New("down")}
	rec = desktopReq(NewDesktopMux(deps), http.MethodGet, "/api/me", plain, "2.8.0")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("error status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, cscontract.CodeUserStatusUnavailable)

	deps.UserStatus = fakeUserStatus{active: true}
	rec = desktopReq(NewDesktopMux(deps), http.MethodGet, "/api/me", plain, "2.8.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("active status=%d body=%s", rec.Code, rec.Body)
	}
}

// The fnOS Open API has no trim.user.* capability (it answers 403 Forbidden),
// so the user-status probe must use the documented per-user folder capability;
// a successful probe unlocks the CS request, while a gateway error fails
// closed with user_status_unavailable rather than claiming the user is disabled.
func TestDesktopMuxUserStatusUsesFnOSFolderCapability(t *testing.T) {
	sock := fnostest.StartGateway(t, func(req string, data map[string]any) (int, string) {
		if req != "trim.file.getUserAccessibleFolders" || data["uid"] != float64(1000) {
			return 1, ""
		}
		return 0, `{"paths":["/vol1/1000/docs"]}`
	})
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	deps.Fnos = &fnos.Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(deps)

	rec := desktopReq(h, http.MethodGet, "/api/desktop-token/self", plain, "2.8.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	// The CS listener has no built-in prefix: a path prefix only works behind
	// a stripping reverse proxy, so a direct prefixed request is a 404 once
	// authentication and the user-status check pass.
	if rec := desktopReq(h, http.MethodGet, "/pikpak-cs/api/desktop-token/self", plain, "2.8.0"); rec.Code != http.StatusNotFound {
		t.Fatalf("direct prefixed path status=%d body=%s", rec.Code, rec.Body)
	}

	forbiddenSock := fnostest.StartForbiddenGateway(t)
	deps.Fnos = &fnos.Client{SocketPath: forbiddenSock, AppName: "pikpak", Token: func() string { return "test-token" }}
	h = NewDesktopMux(deps)
	rec = desktopReq(h, http.MethodGet, "/api/desktop-token/self", plain, "2.8.0")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("forbidden status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, cscontract.CodeUserStatusUnavailable)
}

func TestDesktopMuxDoesNotExposeTokenManagement(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(deps)

	if rec := desktopReq(h, http.MethodGet, "/api/desktop-tokens", plain, "2.8.0"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET tokens on CS mux status=%d body=%s", rec.Code, rec.Body)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/desktop-tokens", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set(cscontract.HeaderClientVersion, "2.8.0")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST tokens on CS mux status=%d body=%s", rec.Code, rec.Body)
	}
	// The gateway mux still requires the gateway identity header.
	req = httptest.NewRequest(http.MethodGet, "/api/desktop-tokens", nil)
	req.Header.Set("Authorization", "Bearer "+plain)
	rec = httptest.NewRecorder()
	NewMux(deps).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("gateway mux without X-Trim-Userid status=%d", rec.Code)
	}
}

func TestDesktopMuxSelfRoute(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(deps)

	rec := desktopReq(h, http.MethodGet, "/api/desktop-token/self", plain, "2.8.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["id"] != "aaaaaaaaaaaaaaaa" || body["name"] != "Test aaaaaaaaaaaaaaaa" ||
		body["api_version"] != float64(1) || body["server_version"] != "test" || body["expires_at"] == "" {
		t.Fatalf("body=%v", body)
	}
	if strings.Contains(rec.Body.String(), plain) || strings.Contains(rec.Body.String(), "hash") {
		t.Fatalf("self response leaked secret: %s", rec.Body)
	}
}

func TestDesktopMuxTouchesLastUsedThrottled(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	id := "aaaaaaaaaaaaaaaa"
	createDesktopTokenForTest(t, deps, 1000, id, plain, time.Now().Add(time.Hour))
	old := time.Now().UTC().Add(-2 * time.Minute)
	if err := deps.Store.TouchDesktopToken(t.Context(), id, old, "", ""); err != nil {
		t.Fatal(err)
	}
	h := NewDesktopMux(deps)

	if rec := desktopReq(h, http.MethodGet, "/api/me", plain, "2.8.0"); rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	first, err := deps.Store.GetDesktopToken(t.Context(), 1000, id)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(first.LastUsedAt); d > time.Minute || d < -time.Minute {
		t.Fatalf("last_used_at not refreshed: %v", first.LastUsedAt)
	}
	if rec := desktopReq(h, http.MethodGet, "/api/me", plain, "2.8.0"); rec.Code != http.StatusOK {
		t.Fatalf("second status=%d", rec.Code)
	}
	second, err := deps.Store.GetDesktopToken(t.Context(), 1000, id)
	if err != nil {
		t.Fatal(err)
	}
	if !second.LastUsedAt.Equal(first.LastUsedAt) {
		t.Fatalf("last_used_at not throttled: %v -> %v", first.LastUsedAt, second.LastUsedAt)
	}
}

func TestDesktopMuxRecordsIPAndUserAgent(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	id := "aaaaaaaaaaaaaaaa"
	createDesktopTokenForTest(t, deps, 1000, id, plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(deps)

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.RemoteAddr = "10.1.2.3:5555"
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set(cscontract.HeaderClientVersion, "2.8.0")
	req.Header.Set("User-Agent", strings.Repeat("u", 300))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	got, err := deps.Store.GetDesktopToken(t.Context(), 1000, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastUsedIP != "10.1.2.3" || len(got.LastUsedUA) != 200 {
		t.Fatalf("ip=%q ua len=%d", got.LastUsedIP, len(got.LastUsedUA))
	}
}
func TestDesktopMuxLogsAuthFailures(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	var buf bytes.Buffer
	deps.Logger = slog.New(slog.NewJSONHandler(&buf, nil))
	h := NewDesktopMux(deps)

	rec := desktopReq(h, http.MethodGet, "/api/me", "", "2.8.0")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d", rec.Code)
	}
	if !strings.Contains(buf.String(), `"status":401`) || !strings.Contains(buf.String(), `"method":"GET"`) {
		t.Fatalf("401 auth failure not logged: %s", buf.String())
	}
	buf.Reset()

	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))
	h = NewDesktopMux(deps)
	rec = desktopReq(h, http.MethodGet, "/api/me", plain, "2.7.1")
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("status=%d", rec.Code)
	}
	logged := buf.String()
	if !strings.Contains(logged, `"status":426`) || !strings.Contains(logged, `"uid":1000`) {
		t.Fatalf("426 version failure not logged: %s", logged)
	}
	buf.Reset()

	rec = desktopReq(h, http.MethodGet, "/api/me", plain, "2.8.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if !strings.Contains(buf.String(), `"route":"GET /api/me"`) || !strings.Contains(buf.String(), `"status":200`) {
		t.Fatalf("success not logged with route: %s", buf.String())
	}
}

// A client that disconnects while the fnOS status probe is in flight must not
// poison the 5-minute cache: the next request retries the gateway immediately.
func TestDesktopMuxImmediateRetryAfterCanceledStatusCheck(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	createDesktopTokenForTest(t, deps, 1000, "aaaaaaaaaaaaaaaa", plain, time.Now().Add(time.Hour))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	deps.UserStatus = NewCachedUserStatus(func(fctx context.Context, uid int) (bool, error) {
		calls++
		if calls == 1 {
			cancel()
			<-fctx.Done()
			return false, fctx.Err()
		}
		return true, nil
	}, 5*time.Minute, time.Now)
	h := NewDesktopMux(deps)

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set(cscontract.HeaderClientVersion, "2.8.0")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("canceled status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, cscontract.CodeUserStatusUnavailable)

	rec = desktopReq(h, http.MethodGet, "/api/me", plain, "2.8.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("immediate retry status=%d body=%s", rec.Code, rec.Body)
	}
	if calls != 2 {
		t.Fatalf("status probe calls=%d, want immediate retry (2)", calls)
	}
}
