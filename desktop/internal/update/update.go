// Package update implements the manual update check: an Ed25519-signed
// latest.json manifest verified before any download link is shown or opened.
package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"fnos-pikpak/cscontract"
)

// FeedURL and PublicKeyHex are build-time defaults injected with -ldflags.
var FeedURL string
var PublicKeyHex string

type Manifest struct {
	Version     string            `json:"version"`
	PublishedAt string            `json:"published_at"`
	Notes       string            `json:"notes"`
	Downloads   map[string]string `json:"downloads"`
}

type Result struct {
	Available   bool   `json:"available"`
	Current     string `json:"current"`
	Latest      string `json:"latest,omitempty"`
	Notes       string `json:"notes,omitempty"`
	DownloadURL string `json:"download_url,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// AssetKey maps a platform to the key used in the manifest downloads map.
func AssetKey(goos, goarch string) string {
	switch goos {
	case "darwin":
		return "darwin-universal"
	case "windows":
		if goarch == "amd64" {
			return "windows-x64"
		}
	}
	return ""
}

func ParsePublicKey(hexKey string) (ed25519.PublicKey, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(hexKey))
	if err != nil {
		return nil, err
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("update: invalid public key length")
	}
	return ed25519.PublicKey(raw), nil
}

func ParseSeed(hexSeed string) ([]byte, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(hexSeed))
	if err != nil {
		return nil, err
	}
	if len(raw) != ed25519.SeedSize {
		return nil, errors.New("update: invalid seed length")
	}
	return raw, nil
}

func Sign(seed, manifest []byte) ([]byte, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("update: invalid seed length")
	}
	return ed25519.Sign(ed25519.NewKeyFromSeed(seed), manifest), nil
}

func Verify(publicKey ed25519.PublicKey, manifest, signature []byte) (Manifest, error) {
	if len(publicKey) != ed25519.PublicKeySize || !ed25519.Verify(publicKey, manifest, signature) {
		return Manifest{}, errors.New("update: invalid signature")
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return Manifest{}, err
	}
	if m.Version == "" {
		return Manifest{}, errors.New("update: manifest has no version")
	}
	return m, nil
}

// Check fetches and verifies the manifest and decides whether a newer version
// with an https download URL exists for platformKey.
func Check(ctx context.Context, client *http.Client, feedURL string, publicKey ed25519.PublicKey, platformKey, current string) Result {
	res := Result{Current: current}
	if feedURL == "" || len(publicKey) == 0 {
		res.Reason = "feed_not_configured"
		return res
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	manifestBytes, err := fetchLimited(ctx, client, feedURL, 64<<10)
	if err != nil {
		res.Reason = "unreachable"
		return res
	}
	sigBytes, err := fetchLimited(ctx, client, feedURL+".sig", 4<<10)
	if err != nil {
		res.Reason = "unreachable"
		return res
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigBytes)))
	if err != nil {
		res.Reason = "invalid_signature"
		return res
	}
	m, err := Verify(publicKey, manifestBytes, sig)
	if err != nil {
		res.Reason = "invalid_signature"
		return res
	}
	res.Latest = m.Version
	res.Notes = m.Notes
	cmp, ok := cscontract.CompareVersions(m.Version, current)
	if !ok {
		res.Reason = "invalid_manifest"
		return res
	}
	if cmp <= 0 {
		res.Reason = "up_to_date"
		return res
	}
	if platformKey == "" {
		res.Reason = "no_asset"
		return res
	}
	download := m.Downloads[platformKey]
	if download == "" {
		res.Reason = "no_asset"
		return res
	}
	u, err := url.Parse(download)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		res.Reason = "no_asset"
		return res
	}
	res.Available = true
	res.DownloadURL = download
	return res
}

func fetchLimited(ctx context.Context, client *http.Client, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("update: http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errors.New("update: response too large")
	}
	return body, nil
}
