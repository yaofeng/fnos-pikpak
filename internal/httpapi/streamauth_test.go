package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/internal/playtoken"
)

func (e *streamEnv) streamTarget(t *testing.T, body map[string]any) string {
	t.Helper()
	streamURL, _ := body["stream_url"].(string)
	if streamURL == "" {
		t.Fatalf("no stream_url in %v", body)
	}
	return streamURL
}

func TestDesktopPlayInfoMintsOneHourBoundToken(t *testing.T) {
	env := newStreamEnv(t, false)
	plain := "pkdt_aaaaaaaaaaaaaaaa_testtoken"
	id := "aaaaaaaaaaaaaaaa"
	createDesktopTokenForTest(t, env.deps, 1000, id, plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(env.deps)

	req := httptest.NewRequest(http.MethodGet, "/api/play/f1", nil)
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set("X-Client-Version", "2.8.0")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	streamURL := env.streamTarget(t, body)
	token := strings.TrimPrefix(streamURL, "/api/stream/f1?t=")
	claims, err := playtoken.Verify(env.deps.PlaySecret, token, time.Now())
	if err != nil || claims.TokenID != id {
		t.Fatalf("claims=%+v err=%v", claims, err)
	}
	if d := time.Until(claims.ExpiresAt); d < 55*time.Minute || d > 61*time.Minute {
		t.Fatalf("desktop ttl=%v", d)
	}
}

func TestDesktopStreamRequiresBearerAndBoundToken(t *testing.T) {
	env := newStreamEnv(t, false)
	plainA, idA := "pkdt_aaaaaaaaaaaaaaaa_tokA", "aaaaaaaaaaaaaaaa"
	plainB, idB := "pkdt_bbbbbbbbbbbbbbbb_tokB", "bbbbbbbbbbbbbbbb"
	createDesktopTokenForTest(t, env.deps, 1000, idA, plainA, time.Now().Add(time.Hour))
	createDesktopTokenForTest(t, env.deps, 1000, idB, plainB, time.Now().Add(time.Hour))
	h := NewDesktopMux(env.deps)

	playReq := httptest.NewRequest(http.MethodGet, "/api/play/f1", nil)
	playReq.Header.Set("Authorization", "Bearer "+plainA)
	playReq.Header.Set("X-Client-Version", "2.8.0")
	playRec := httptest.NewRecorder()
	h.ServeHTTP(playRec, playReq)
	if playRec.Code != http.StatusOK {
		t.Fatalf("play status=%d body=%s", playRec.Code, playRec.Body)
	}
	var body map[string]any
	_ = json.Unmarshal(playRec.Body.Bytes(), &body)
	streamURL := env.streamTarget(t, body)

	// 无 Bearer：401 token_required
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, streamURL, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no bearer status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, cscontract.CodeTokenRequired)
	// 用 token B 的 Bearer 取 token A 的流：401 invalid_token
	req := httptest.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Authorization", "Bearer "+plainB)
	req.Header.Set("X-Client-Version", "2.8.0")
	req.Header.Set("Range", "bytes=0-99")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, cscontract.CodeInvalidToken)
	// 正确 Bearer + Range：206
	req = httptest.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Authorization", "Bearer "+plainA)
	req.Header.Set("X-Client-Version", "2.8.0")
	req.Header.Set("Range", "bytes=0-99")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 100 {
		t.Fatalf("range status=%d len=%d body=%s", rec.Code, rec.Body.Len(), rec.Body)
	}
}

func TestDesktopStreamRevokedTokenFailsNextRange(t *testing.T) {
	env := newStreamEnv(t, false)
	plain, id := "pkdt_aaaaaaaaaaaaaaaa_tokA", "aaaaaaaaaaaaaaaa"
	createDesktopTokenForTest(t, env.deps, 1000, id, plain, time.Now().Add(time.Hour))
	h := NewDesktopMux(env.deps)

	// 签发流地址
	req := httptest.NewRequest(http.MethodGet, "/api/play/f1", nil)
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set("X-Client-Version", "2.8.0")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	streamURL := env.streamTarget(t, body)

	rangeReq := func(start string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, streamURL, nil)
		r.Header.Set("Authorization", "Bearer "+plain)
		r.Header.Set("X-Client-Version", "2.8.0")
		r.Header.Set("Range", "bytes="+start)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if rec := rangeReq("0-99"); rec.Code != http.StatusPartialContent {
		t.Fatalf("first range status=%d body=%s", rec.Code, rec.Body)
	}
	if err := env.deps.Store.RevokeDesktopToken(t.Context(), 1000, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec = rangeReq("100-199")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked range status=%d body=%s", rec.Code, rec.Body)
	}
	assertErrorCode(t, rec, "token_revoked")
}

func TestSignShareStreamTokenBindsDesktopID(t *testing.T) {
	deps := Deps{PlaySecret: []byte("test-play-secret-test-play-secret")}
	now := time.Unix(1_700_000_000, 0)
	ctx := withDesktopAuth(context.Background(), desktopAuthInfo{TokenID: "tokdesktop123456", UID: 1000, Scope: "full"})

	token, err := signShareStreamToken(ctx, deps, 1000, "acct-1", "VO1", "sf1", now)
	if err != nil {
		t.Fatalf("sign desktop share: %v", err)
	}
	claims, err := playtoken.Verify(deps.PlaySecret, token, now)
	if err != nil || claims.TokenID != "tokdesktop123456" || claims.ShareID != "VO1" {
		t.Fatalf("desktop claims=%+v err=%v", claims, err)
	}
	if d := claims.ExpiresAt.Sub(now); d != cscontract.DesktopPlayTokenTTL {
		t.Fatalf("desktop ttl=%v", d)
	}

	webToken, err := signShareStreamToken(context.Background(), deps, 1000, "acct-1", "VO1", "sf1", now)
	if err != nil {
		t.Fatalf("sign web share: %v", err)
	}
	webClaims, err := playtoken.Verify(deps.PlaySecret, webToken, now)
	if err != nil || webClaims.TokenID != "" {
		t.Fatalf("web claims=%+v err=%v", webClaims, err)
	}
	if d := webClaims.ExpiresAt.Sub(now); d != playTokenTTL {
		t.Fatalf("web ttl=%v", d)
	}
}
