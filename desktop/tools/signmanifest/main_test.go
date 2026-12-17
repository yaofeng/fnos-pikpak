package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"fnos-pikpak/desktop/internal/update"
)

func TestRunSignsManifestForVerification(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	publicKey := priv.Public().(ed25519.PublicKey)

	dir := t.TempDir()
	in := filepath.Join(dir, "latest.json")
	out := filepath.Join(dir, "latest.json.sig")
	manifest := []byte(`{"version":"2.9.0","downloads":{"darwin-universal":"https://example.com/a.dmg"}}`)
	if err := os.WriteFile(in, manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(in, out, hex.EncodeToString(seed)); err != nil {
		t.Fatalf("run: %v", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := base64.StdEncoding.DecodeString(string(raw))
	if err != nil {
		t.Fatalf("decode sig: %v", err)
	}
	if _, err := update.Verify(publicKey, manifest, sig); err != nil {
		t.Fatalf("verify: %v", err)
	}
}
