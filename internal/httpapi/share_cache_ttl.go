package httpapi

import (
	"context"
	"time"

	"fnos-pikpak/internal/store"
)

// The layered TTL policy itself lives in the store package because the same
// rules are applied inside calibration and access transactions. These names
// are the reviewable seam the HTTP scheduler and its tests use.

// baseTTL is the calibration window of one heat layer: interactive 15m, hot
// 24h, warm 72h, cold 168h. PIKPAK_CACHE_TTL=legacy24h collapses all of them
// onto the old fixed day.
func baseTTL(layer store.ShareCacheLayer) time.Duration {
	return store.ShareCacheBaseTTL(layer)
}

// effectiveTTL doubles the base window after three calibrations in a row found
// no change, capped at seven days. A detected change resets the counter, so the
// next window is the layer's base again.
func effectiveTTL(base time.Duration, noChange int) time.Duration {
	return store.ShareCacheEffectiveTTL(base, noChange)
}

// cacheDirLayer classifies a directory by the last time it was opened. The
// interactive tier covers the directory on screen; hot covers this week, warm
// the past month, and cold everything that has never been opened.
func cacheDirLayer(lastAccess, now time.Time) store.ShareCacheLayer {
	return store.ShareCacheLayerFor(lastAccess, now)
}

// cacheDirNextRefreshAt is when a directory must be calibrated again. It is
// measured from the last successful check, so a browse never postpones
// freshness; a never-checked directory has no stamp and is due immediately.
func cacheDirNextRefreshAt(checkedAt time.Time, layer store.ShareCacheLayer, noChange int) time.Time {
	return store.ShareCacheNextRefreshAt(checkedAt, layer, noChange)
}

// dirContentHash is the canonical hash of a complete directory listing.
func dirContentHash(entries []store.ShareCacheEntry) string {
	return store.CacheDirContentHash(entries)
}

// shareCacheDirDue reports whether a cached directory's own calibration window
// has expired. A missing next_refresh_at means the row predates the layered
// policy and must be checked on its next visit.
func shareCacheDirDue(dir store.ShareCacheDir, now time.Time) bool {
	if dir.NextRefreshAt.IsZero() {
		return true
	}
	return !now.Before(dir.NextRefreshAt)
}

// shareCachePriorityForLayer maps a heat layer onto the queue's priority bands.
// It is used by the favourites page, which queues due directories without the
// person having opened any of them: hot roots stay in front, cold data waits
// for the audit budget.
func shareCachePriorityForLayer(layer store.ShareCacheLayer) int {
	switch layer {
	case store.ShareCacheLayerInteractive, store.ShareCacheLayerHot:
		return shareCachePriorityRoot
	case store.ShareCacheLayerWarm:
		return shareCachePriorityTTL
	default:
		return shareCachePriorityAudit
	}
}

// touchShareCacheDirAccess records that a person just read one directory. The
// layered TTL uses this to promote the directory to the interactive tier. A
// failure is only logged: the browse itself already succeeded.
func touchShareCacheDirAccess(ctx context.Context, deps Deps, uid int, shareID, folderID string, now time.Time) {
	if deps.Store == nil {
		return
	}
	if err := deps.Store.TouchShareCacheDirAccess(ctx, uid, shareID, folderID, now); err != nil {
		logShareCacheIssue(deps, "share cache: record directory access", err)
	}
}
