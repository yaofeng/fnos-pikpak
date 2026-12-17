package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func testKey(t *testing.T) (ed25519.PublicKey, []byte) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return priv.Public().(ed25519.PublicKey), seed
}

func TestSignVerifyAndTamper(t *testing.T) {
	pub, seed := testKey(t)
	manifest := []byte(`{"version":"2.9.0","published_at":"2026-12-20T00:00:00Z","notes":"fix","downloads":{"darwin-universal":"https://github.com/o/r/releases/download/v2.9.0/a.dmg","windows-x64":"https://github.com/o/r/releases/download/v2.9.0/a.zip"}}`)
	sig, err := Sign(seed, manifest)
	if err != nil || len(sig) != ed25519.SignatureSize {
		t.Fatalf("sig len=%d err=%v", len(sig), err)
	}
	m, err := Verify(pub, manifest, sig)
	if err != nil || m.Version != "2.9.0" {
		t.Fatalf("manifest=%+v err=%v", m, err)
	}
	tampered := append([]byte(nil), manifest...)
	tampered[len(tampered)-1] = ' '
	if _, err := Verify(pub, tampered, sig); err == nil {
		t.Fatal("tampered manifest accepted")
	}
	// 错误公钥也失败
	otherPub := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	if _, err := Verify(otherPub, manifest, sig); err == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestParseKeysAndAssetKey(t *testing.T) {
	pub, seed := testKey(t)
	if got, err := ParsePublicKey(hex.EncodeToString(pub)); err != nil || !got.Equal(pub) {
		t.Fatalf("ParsePublicKey err=%v", err)
	}
	if _, err := ParsePublicKey("zz"); err == nil {
		t.Fatal("bad public key accepted")
	}
	if got, err := ParseSeed(hex.EncodeToString(seed)); err != nil || string(got) != string(seed) {
		t.Fatalf("ParseSeed err=%v", err)
	}
	if AssetKey("darwin", "arm64") != "darwin-universal" || AssetKey("darwin", "amd64") != "darwin-universal" {
		t.Fatal("darwin mapping")
	}
	if AssetKey("windows", "amd64") != "windows-x64" || AssetKey("linux", "amd64") != "" {
		t.Fatal("windows/linux mapping")
	}
}

func TestCheckPlatformFlow(t *testing.T) {
	pub, seed := testKey(t)
	manifest := []byte(`{"version":"2.9.0","published_at":"2026-12-20T00:00:00Z","notes":"n","downloads":{"darwin-universal":"https://example.com/PikPak.dmg","windows-x64":"https://example.com/PikPak.zip"}}`)
	sig, _ := Sign(seed, manifest)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_, _ = w.Write(manifest)
		case "/latest.json.sig":
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(sig)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := srv.Client()

	if got := Check(ctx, client, "", pub, "darwin-universal", "2.8.0"); got.Available || got.Reason != "feed_not_configured" {
		t.Fatalf("empty feed=%+v", got)
	}
	if got := Check(ctx, client, srv.URL+"/latest.json", pub, "darwin-universal", "2.8.0"); !got.Available || got.Latest != "2.9.0" || got.DownloadURL == "" {
		t.Fatalf("available=%+v", got)
	}
	if got := Check(ctx, client, srv.URL+"/latest.json", pub, "darwin-universal", "2.9.0"); got.Available || got.Reason != "up_to_date" {
		t.Fatalf("up_to_date=%+v", got)
	}
	if got := Check(ctx, client, srv.URL+"/latest.json", pub, "linux-amd64", "2.8.0"); got.Available || got.Reason != "no_asset" {
		t.Fatalf("no_asset=%+v", got)
	}
	badPub := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	if got := Check(ctx, client, srv.URL+"/latest.json", badPub, "darwin-universal", "2.8.0"); got.Available || got.Reason != "invalid_signature" {
		t.Fatalf("invalid_signature=%+v", got)
	}
	if got := Check(ctx, client, "http://127.0.0.1:1/latest.json", pub, "darwin-universal", "2.8.0"); got.Available || got.Reason != "unreachable" {
		t.Fatalf("unreachable=%+v", got)
	}
}
