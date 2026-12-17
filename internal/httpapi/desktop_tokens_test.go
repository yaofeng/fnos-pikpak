package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/cscontract"
)

func gatewayJSON(t *testing.T, h http.Handler, method, path, uid string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if uid != "" {
		req.Header.Set("X-Trim-Userid", uid)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestDesktopTokenCreateShowsPlaintextOnceAndStoresHash(t *testing.T) {
	deps, st := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)

	rec, body := gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens", "1000", map[string]any{"name": "  MacBook  "})
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	plain, _ := body["token"].(string)
	if !strings.HasPrefix(plain, cscontract.TokenPrefix) || body["name"] != "MacBook" {
		t.Fatalf("body=%v", body)
	}
	if _, ok := body["token_hash"]; ok {
		t.Fatalf("response leaked hash: %v", body)
	}
	if list, _ := st.ListDesktopTokens(t.Context(), 1000); len(list) != 1 || list[0].ID != body["id"] {
		t.Fatalf("store list=%+v body=%v", list, body)
	}
	if got, err := st.FindDesktopTokenByHash(t.Context(), hashDesktopToken(plain)); err != nil || got.ID != body["id"] {
		t.Fatalf("hash lookup=%+v err=%v", got, err)
	}
	if _, err := st.FindDesktopTokenByHash(t.Context(), plain); err == nil {
		t.Fatal("plaintext must not be stored as lookup key")
	}

	rec, listBody := gatewayJSON(t, h, http.MethodGet, "/api/desktop-tokens", "1000", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), plain) {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body)
	}
	items, _ := listBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items=%v", listBody)
	}
	exp, _ := time.Parse(time.RFC3339, items[0].(map[string]any)["expires_at"].(string))
	if d := time.Until(exp); d < 89*24*time.Hour || d > 91*24*time.Hour {
		t.Fatalf("expires_at = %v (ttl %v)", exp, d)
	}
}

func TestDesktopTokenManagementRequiresGatewayIdentity(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/desktop-tokens"},
		{http.MethodPost, "/api/desktop-tokens"},
		{http.MethodDelete, "/api/desktop-tokens/x"},
	} {
		rec, _ := gatewayJSON(t, h, tc.method, tc.path, "", map[string]any{"name": "x"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestDesktopTokenOwnershipRevokeAndRotate(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)

	_, created := gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens", "1000", map[string]any{"name": "Mac"})
	id := created["id"].(string)
	oldPlain := created["token"].(string)

	rec, _ := gatewayJSON(t, h, http.MethodDelete, "/api/desktop-tokens/"+id, "1001", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other uid delete status=%d", rec.Code)
	}
	rec, _ = gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens/"+id+"/rotate", "1001", map[string]any{})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other uid rotate status=%d", rec.Code)
	}

	rec, rotated := gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens/"+id+"/rotate", "1000", map[string]any{})
	if rec.Code != http.StatusOK || rotated["token"] == oldPlain || rotated["name"] != "Mac" {
		t.Fatalf("rotate status=%d body=%v", rec.Code, rotated)
	}
	if _, err := deps.Store.FindDesktopTokenByHash(t.Context(), hashDesktopToken(oldPlain)); err != nil {
		t.Fatalf("old token row should remain for revoked error: %v", err)
	}
	newID := rotated["id"].(string)
	rec, _ = gatewayJSON(t, h, http.MethodDelete, "/api/desktop-tokens/"+newID, "1000", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body)
	}
	rec, _ = gatewayJSON(t, h, http.MethodDelete, "/api/desktop-tokens/"+newID, "1000", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete already revoked status=%d", rec.Code)
	}
}

func TestDesktopTokenNameValidation(t *testing.T) {
	deps, _ := newAuthTestDeps(t, "http://127.0.0.1:1")
	h := NewMux(deps)
	for _, name := range []string{"", "   ", strings.Repeat("a", 65), "bad\x00name"} {
		rec, body := gatewayJSON(t, h, http.MethodPost, "/api/desktop-tokens", "1000", map[string]any{"name": name})
		if rec.Code != http.StatusBadRequest || body["error"] == nil {
			t.Fatalf("name=%q status=%d body=%v", name, rec.Code, body)
		}
	}
}