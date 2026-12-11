package store

import (
	"testing"
	"time"
)

func TestShareCacheTTLLayers(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		lastAccess time.Time
		layer      ShareCacheLayer
		base       time.Duration
	}{
		{"never accessed is cold", time.Time{}, ShareCacheLayerCold, 168 * time.Hour},
		{"just accessed is interactive", now.Add(-time.Minute), ShareCacheLayerInteractive, 15 * time.Minute},
		{"within the interactive window", now.Add(-15 * time.Minute), ShareCacheLayerInteractive, 15 * time.Minute},
		{"just past interactive is hot", now.Add(-15*time.Minute - time.Second), ShareCacheLayerHot, 24 * time.Hour},
		{"seven days is still hot", now.Add(-7 * 24 * time.Hour), ShareCacheLayerHot, 24 * time.Hour},
		{"past seven days is warm", now.Add(-7*24*time.Hour - time.Second), ShareCacheLayerWarm, 72 * time.Hour},
		{"thirty days is still warm", now.Add(-30 * 24 * time.Hour), ShareCacheLayerWarm, 72 * time.Hour},
		{"past thirty days is cold", now.Add(-30*24*time.Hour - time.Second), ShareCacheLayerCold, 168 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShareCacheLayerFor(tc.lastAccess, now); got != tc.layer {
				t.Fatalf("layer = %q, want %q", got, tc.layer)
			}
			if got := ShareCacheBaseTTL(tc.layer); got != tc.base {
				t.Fatalf("base TTL = %v, want %v", got, tc.base)
			}
		})
	}
}

func TestShareCacheEffectiveTTL(t *testing.T) {
	cases := []struct {
		name     string
		base     time.Duration
		noChange int
		want     time.Duration
	}{
		{"no calibration counter", 24 * time.Hour, 0, 24 * time.Hour},
		{"two quiet checks", 24 * time.Hour, 2, 24 * time.Hour},
		{"three quiet checks double", 24 * time.Hour, 3, 48 * time.Hour},
		{"interactive doubles too", 15 * time.Minute, 3, 30 * time.Minute},
		{"doubling is capped at seven days", 168 * time.Hour, 4, 168 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShareCacheEffectiveTTL(tc.base, tc.noChange); got != tc.want {
				t.Fatalf("effective TTL = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestShareCacheNextRefreshAt(t *testing.T) {
	checked := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		layer    ShareCacheLayer
		noChange int
		want     time.Time
	}{
		{"interactive", ShareCacheLayerInteractive, 0, checked.Add(15 * time.Minute)},
		{"hot", ShareCacheLayerHot, 0, checked.Add(24 * time.Hour)},
		{"warm", ShareCacheLayerWarm, 0, checked.Add(72 * time.Hour)},
		{"cold", ShareCacheLayerCold, 0, checked.Add(168 * time.Hour)},
		{"cold after three quiet checks stays at seven days", ShareCacheLayerCold, 3, checked.Add(168 * time.Hour)},
		{"hot after three quiet checks doubles", ShareCacheLayerHot, 3, checked.Add(48 * time.Hour)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShareCacheNextRefreshAt(checked, tc.layer, tc.noChange); !got.Equal(tc.want) {
				t.Fatalf("next_refresh_at = %v, want %v", got, tc.want)
			}
		})
	}
	if got := ShareCacheNextRefreshAt(time.Time{}, ShareCacheLayerHot, 0); !got.IsZero() {
		t.Fatalf("an unchecked directory should have no next refresh, got %v", got)
	}
}

func TestShareCacheTTLLegacy24h(t *testing.T) {
	t.Setenv(shareCacheTTLEnv, "legacy24h")
	for _, layer := range []ShareCacheLayer{
		ShareCacheLayerInteractive, ShareCacheLayerHot, ShareCacheLayerWarm, ShareCacheLayerCold,
	} {
		if got := ShareCacheBaseTTL(layer); got != 24*time.Hour {
			t.Fatalf("legacy %q base TTL = %v, want 24h", layer, got)
		}
	}
	if got := ShareCacheEffectiveTTL(24*time.Hour, 5); got != 24*time.Hour {
		t.Fatalf("legacy adaptive TTL = %v, want the fixed 24h", got)
	}
}

func TestCacheDirContentHash(t *testing.T) {
	base := []ShareCacheEntry{
		{ID: "a", ParentID: "dir", Name: "Apple.mp4", Kind: "drive#file", Size: 1},
		{ID: "b", ParentID: "dir", Name: "banana.mp4", Kind: "drive#file", Size: 2},
		{ID: "c", ParentID: "dir", Name: "Cherry", Kind: "drive#folder"},
	}
	want := CacheDirContentHash(base)
	if want == "" {
		t.Fatal("empty hash")
	}

	// Order never matters: pages may arrive in any upstream order.
	shuffled := []ShareCacheEntry{base[2], base[0], base[1]}
	if got := CacheDirContentHash(shuffled); got != want {
		t.Fatalf("hash depends on input order: %q vs %q", got, want)
	}

	// A renamed file changes the hash.
	renamed := append([]ShareCacheEntry(nil), base...)
	renamed[0].Name = "Apple 2.mp4"
	if got := CacheDirContentHash(renamed); got == want {
		t.Fatal("a renamed entry did not change the hash")
	}

	// Local badges describe this device's state, not upstream content: they
	// must not force a directory rewrite on every calibration.
	badged := append([]ShareCacheEntry(nil), base...)
	badged[0].Restored = true
	badged[1].Favorited = true
	if got := CacheDirContentHash(badged); got != want {
		t.Fatalf("local badges changed the content hash: %q vs %q", got, want)
	}

	// The canonical encoding is separators, not concatenation: two entries
	// whose fields would collide without them must hash differently.
	one := []ShareCacheEntry{{ID: "ab", Name: "c"}}
	two := []ShareCacheEntry{{ID: "a", Name: "bc"}}
	if CacheDirContentHash(one) == CacheDirContentHash(two) {
		t.Fatal("field boundaries were not encoded")
	}
}
