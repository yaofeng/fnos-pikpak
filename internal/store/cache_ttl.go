package store

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// shareCacheTTLEnv is the documented rollback switch for the layered refresh
// policy. "legacy24h" restores the single 24-hour window while keeping the new
// directory columns populated for a later upgrade.
const shareCacheTTLEnv = "PIKPAK_CACHE_TTL"

// ShareCacheLayer is the heat tier of a cached directory. The layer picks the
// directory's base TTL; the layer itself follows the last time a person opened
// that directory, not the share as a whole.
type ShareCacheLayer string

const (
	// ShareCacheLayerInteractive covers a directory the person is looking at
	// right now (last access within fifteen minutes).
	ShareCacheLayerInteractive ShareCacheLayer = "interactive"
	// ShareCacheLayerHot covers directories visited in the last seven days.
	ShareCacheLayerHot ShareCacheLayer = "hot"
	// ShareCacheLayerWarm covers directories last visited eight to thirty days
	// ago.
	ShareCacheLayerWarm ShareCacheLayer = "warm"
	// ShareCacheLayerCold covers everything older than thirty days and every
	// directory that was never visited, imported cache included.
	ShareCacheLayerCold ShareCacheLayer = "cold"
)

const (
	// ShareCacheInteractiveTTL is how long the directory on screen is trusted
	// before a re-entry or an explicit refresh should recalibrate it. It is not
	// polled: an open page does not generate upstream traffic by itself.
	ShareCacheInteractiveTTL = 15 * time.Minute
	// ShareCacheHotTTL is the base window for directories visited this week.
	ShareCacheHotTTL = 24 * time.Hour
	// ShareCacheWarmTTL is the base window for directories not visited for a
	// week but still within a month.
	ShareCacheWarmTTL = 72 * time.Hour
	// ShareCacheColdTTL is the hard freshness bound for everything else. The
	// cache also serves search, so even unvisited directories are rechecked
	// within seven days.
	ShareCacheColdTTL = 168 * time.Hour
	// ShareCacheMaxTTL caps the adaptive doubling. It is what turns the rolling
	// audit into a seven-day freshness promise for every directory.
	ShareCacheMaxTTL = 168 * time.Hour
	// ShareCacheLegacyTTL is the single window used by PIKPAK_CACHE_TTL=legacy24h.
	ShareCacheLegacyTTL = 24 * time.Hour

	shareCacheLayerHotWindow  = 7 * 24 * time.Hour
	shareCacheLayerWarmWindow = 30 * 24 * time.Hour
)

// cacheNow is the clock every cache policy path reads. Tests replace it to pin
// next_refresh_at and checked_at without sleeping.
var cacheNow = time.Now

// ShareCacheTTLLegacy reports whether the unified 24-hour rollback is active.
func ShareCacheTTLLegacy() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(shareCacheTTLEnv)), "legacy24h")
}

// ShareCacheLayerFor classifies a directory from the last time it was opened.
// A directory that has never been opened is cold: nothing proves it is hot, and
// the seven-day audit is what keeps it fresh.
func ShareCacheLayerFor(lastAccess, now time.Time) ShareCacheLayer {
	if lastAccess.IsZero() {
		return ShareCacheLayerCold
	}
	age := now.Sub(lastAccess)
	switch {
	case age <= ShareCacheInteractiveTTL:
		return ShareCacheLayerInteractive
	case age <= shareCacheLayerHotWindow:
		return ShareCacheLayerHot
	case age <= shareCacheLayerWarmWindow:
		return ShareCacheLayerWarm
	default:
		return ShareCacheLayerCold
	}
}

// ShareCacheBaseTTL is the base calibration window of one layer. The legacy
// switch collapses every layer onto the old fixed day.
func ShareCacheBaseTTL(layer ShareCacheLayer) time.Duration {
	if ShareCacheTTLLegacy() {
		return ShareCacheLegacyTTL
	}
	switch layer {
	case ShareCacheLayerInteractive:
		return ShareCacheInteractiveTTL
	case ShareCacheLayerHot:
		return ShareCacheHotTTL
	case ShareCacheLayerWarm:
		return ShareCacheWarmTTL
	default:
		return ShareCacheColdTTL
	}
}

// ShareCacheEffectiveTTL applies the adaptive interval: after three
// calibrations in a row that found no change, the base window doubles, capped
// at seven days. A detected change resets the counter to zero, so the window
// falls straight back to the layer's base.
func ShareCacheEffectiveTTL(base time.Duration, noChange int) time.Duration {
	if ShareCacheTTLLegacy() {
		return base
	}
	if noChange < 3 {
		return base
	}
	doubled := base * 2
	if doubled > ShareCacheMaxTTL {
		return ShareCacheMaxTTL
	}
	return doubled
}

// ShareCacheNextRefreshAt is when a directory should be calibrated again. It is
// measured from the last successful check, never from the last access, so
// browsing does not postpone freshness. A never-checked directory has no next
// refresh time: callers treat that as due immediately.
func ShareCacheNextRefreshAt(checkedAt time.Time, layer ShareCacheLayer, noChange int) time.Time {
	if checkedAt.IsZero() {
		return time.Time{}
	}
	return checkedAt.Add(ShareCacheEffectiveTTL(ShareCacheBaseTTL(layer), noChange))
}

// CacheDirContentHash canonicalises a complete directory listing. Entries are
// ordered by (name_lower, file_id) and every upstream-visible field is joined
// with the unit separator, one record per line, so two listings that differ
// only in field boundaries cannot collide.
//
// The local restored/favorited badges are deliberately excluded: they describe
// this device's state and changing one must not force a directory rewrite.
func CacheDirContentHash(entries []ShareCacheEntry) string {
	ordered := make([]ShareCacheEntry, len(entries))
	copy(ordered, entries)
	sort.SliceStable(ordered, func(i, j int) bool {
		left, right := strings.ToLower(ordered[i].Name), strings.ToLower(ordered[j].Name)
		if left != right {
			return left < right
		}
		return ordered[i].ID < ordered[j].ID
	})

	h := sha256.New()
	for _, e := range ordered {
		fields := []string{
			strings.ToLower(e.Name),
			e.ID,
			e.ParentID,
			e.Name,
			e.Kind,
			strconv.FormatInt(e.Size, 10),
			e.Category,
			e.MimeType,
			e.ModifiedTime,
			e.Phase,
		}
		_, _ = io.WriteString(h, strings.Join(fields, "\x1f"))
		_, _ = io.WriteString(h, "\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}
