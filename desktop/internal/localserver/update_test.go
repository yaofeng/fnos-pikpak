package localserver

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func updateTestKey() (ed25519.PublicKey, []byte) {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return priv.Public().(ed25519.PublicKey), seed
}

func TestLocalServerUpdateNotConfigured(t *testing.T) {
	srv := startTestServer(t, Options{})
	res := postJSON(t, srv.URL()+"__client/update/check", map[string]any{})
	if res.status != http.StatusOK || !strings.Contains(res.body, `"reason":"feed_not_configured"`) {
		t.Fatalf("status=%d body=%s", res.status, res.body)
	}
	res = postJSON(t, srv.URL()+"__client/open-update", map[string]any{})
	if res.status != http.StatusConflict || res.code != "no_update" {
		t.Fatalf("open status=%d code=%q body=%s", res.status, res.code, res.body)
	}
}

func TestLocalServerUpdateVerifiedAndOpenOnlyVerifiedURL(t *testing.T) {
	pub, seed := updateTestKey()
	manifest := []byte(`{"version":"2.9.0","published_at":"2026-12-20T00:00:00Z","notes":"fix","downloads":{"darwin-universal":"https://github.com/o/r/releases/download/v2.9.0/PikPak.dmg","windows-x64":"https://github.com/o/r/releases/download/v2.9.0/PikPak.zip"}}`)
	priv := ed25519.NewKeyFromSeed(seed)
	sig := ed25519.Sign(priv, manifest)
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_, _ = w.Write(manifest)
		case "/latest.json.sig":
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(sig)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer feed.Close()

	var opened string
	srv := startTestServer(t, Options{
		UpdateFeedURL:      feed.URL + "/latest.json",
		UpdatePublicKeyHex: hex.EncodeToString(pub),
		PlatformKey:        "darwin-universal",
		Opener:             func(u string) error { opened = u; return nil },
	})

	res := postJSON(t, srv.URL()+"__client/update/check", map[string]any{})
	if res.status != http.StatusOK {
		t.Fatalf("check status=%d body=%s", res.status, res.body)
	}
	var out map[string]any
	_ = json.Unmarshal([]byte(res.body), &out)
	if out["available"] != true || out["download_url"] != "https://github.com/o/r/releases/download/v2.9.0/PikPak.dmg" {
		t.Fatalf("check=%v", out)
	}
	// The request body cannot choose the URL; only the verified manifest URL opens.
	res = postJSON(t, srv.URL()+"__client/open-update", map[string]any{"url": "https://evil.example/x"})
	if res.status != http.StatusOK {
		t.Fatalf("open status=%d body=%s", res.status, res.body)
	}
	if opened != "https://github.com/o/r/releases/download/v2.9.0/PikPak.dmg" {
		t.Fatalf("opened=%q", opened)
	}
}

func TestLocalServerUpdateFollowsRedirects(t *testing.T) {
	pub, seed := updateTestKey()
	manifest := []byte(`{"version":"2.9.0","published_at":"2026-12-20T00:00:00Z","notes":"fix","downloads":{"darwin-universal":"https://github.com/o/r/releases/download/v2.9.0/PikPak.dmg"}}`)
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), manifest)
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			http.Redirect(w, r, "/assets/latest.json", http.StatusFound)
		case "/latest.json.sig":
			http.Redirect(w, r, "/assets/latest.json.sig", http.StatusFound)
		case "/assets/latest.json":
			_, _ = w.Write(manifest)
		case "/assets/latest.json.sig":
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(sig)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer feed.Close()

	srv := startTestServer(t, Options{
		UpdateFeedURL:      feed.URL + "/latest.json",
		UpdatePublicKeyHex: hex.EncodeToString(pub),
		PlatformKey:        "darwin-universal",
	})
	res := postJSON(t, srv.URL()+"__client/update/check", map[string]any{})
	var out map[string]any
	_ = json.Unmarshal([]byte(res.body), &out)
	if res.status != http.StatusOK || out["available"] != true {
		t.Fatalf("status=%d body=%s", res.status, res.body)
	}
}

func TestLocalServerOpenURLOnlyHTTPS(t *testing.T) {
	var opened string
	srv := startTestServer(t, Options{Opener: func(u string) error { opened = u; return nil }})
	res := postJSON(t, srv.URL()+"__client/open-url", map[string]any{"url": "https://mypikpak.com/drive/activate?x=1"})
	if res.status != http.StatusOK || opened != "https://mypikpak.com/drive/activate?x=1" {
		t.Fatalf("open status=%d body=%s opened=%q", res.status, res.body, opened)
	}
	res = postJSON(t, srv.URL()+"__client/open-url", map[string]any{"url": "http://evil.example/x"})
	if res.status != http.StatusBadRequest || res.code != "invalid_url" {
		t.Fatalf("http status=%d code=%q body=%s", res.status, res.code, res.body)
	}
}
