package httpapi

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/probe"
	"fnos-pikpak/internal/store"
)

const (
	// shareCacheDirTTL survives as the trust window of a favourite's
	// remembered totals (shareFavoriteStatsFresh). Directory freshness itself
	// is the layered next_refresh_at policy in share_cache_ttl.go; the
	// share-level due helpers below are kept only for the old callers' tests.
	shareCacheDirTTL = 24 * time.Hour
	// shareCacheFailureBackoff is the fallback wait for a failure whose cause
	// says nothing more specific.
	shareCacheFailureBackoff = time.Hour
)

// shareCacheFailureKind is why a crawl failed. The retry window follows it: a
// throttle clears in minutes, a share that was deleted does not come back, and
// re-authorizing is the user's move rather than the crawler's.
type shareCacheFailureKind string

const (
	shareCacheFailAuth        shareCacheFailureKind = "auth"
	shareCacheFailUnavailable shareCacheFailureKind = "unavailable"
	shareCacheFailRateLimited shareCacheFailureKind = "rate_limited"
	shareCacheFailNetwork     shareCacheFailureKind = "network"
	shareCacheFailServer      shareCacheFailureKind = "server"
	shareCacheFailOther       shareCacheFailureKind = "other"
)

// shareCacheFailureJitter spreads one failure window by ±20%, so directories
// that failed together (a network outage, an upstream restart) do not all come
// back in the same second. The jittered wait is what gets persisted on the job
// and the directory row. Tests replace the function to pin base windows.
var shareCacheFailureJitter = func(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	return time.Duration(float64(d) * (0.8 + rand.Float64()*0.4))
}

// shareCacheFailurePolicy classifies one crawl failure and returns how long
// the directory waits before its next attempt. A server Retry-After is a hard
// floor, never shortened by jitter.
func shareCacheFailurePolicy(err error) (shareCacheFailureKind, time.Duration) {
	kind := shareCacheFailureKindOf(err)
	wait := shareCacheFailureJitter(shareCacheFailureWindow(kind))
	var apiErr *pikpak.APIError
	if kind == shareCacheFailRateLimited && errors.As(err, &apiErr) && apiErr.RetryAfter > wait {
		wait = apiErr.RetryAfter
	}
	return kind, wait
}

func shareCacheFailureWindow(kind shareCacheFailureKind) time.Duration {
	switch kind {
	case shareCacheFailAuth:
		return 6 * time.Hour
	case shareCacheFailUnavailable:
		return 24 * time.Hour
	case shareCacheFailRateLimited:
		return 10 * time.Minute
	case shareCacheFailNetwork:
		return 15 * time.Minute
	case shareCacheFailServer:
		return 30 * time.Minute
	}
	return shareCacheFailureBackoff
}

func shareCacheFailureKindOf(err error) shareCacheFailureKind {
	if err == nil {
		return shareCacheFailOther
	}
	if errors.Is(err, pikpak.ErrShareUnavailable) {
		return shareCacheFailUnavailable
	}
	var apiErr *pikpak.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Reauth(), apiErr.HTTPStatus() == http.StatusUnauthorized:
			return shareCacheFailAuth
		case apiErr.RateLimited():
			return shareCacheFailRateLimited
		case apiErr.HTTPStatus() >= http.StatusInternalServerError:
			return shareCacheFailServer
		}
		return shareCacheFailOther
	}
	var transportErr *pikpak.TransportError
	if errors.As(err, &transportErr) {
		return shareCacheFailNetwork
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) {
		return shareCacheFailNetwork
	}
	return shareCacheFailOther
}

// shareCacheRetryAt is when a failed share may be tried again: its recorded
// cause picks the window, measured from the attempt that failed.
func shareCacheRetryAt(st store.ShareCacheState) (time.Time, bool) {
	attempted, err := time.Parse(time.RFC3339Nano, st.AttemptedAt)
	if err != nil {
		return time.Time{}, false
	}
	return attempted.Add(shareCacheFailureWindow(shareCacheFailureKind(st.ErrorKind))), true
}

// shareCacheProgress is the in-memory progress of one share's queue.
type shareCacheProgress struct {
	Crawling    bool  `json:"crawling"`
	FoldersDone int64 `json:"folders_done"`
	EntriesDone int64 `json:"entries_done"`
}

func shareCacheKey(uid int, shareID string) string {
	return strconv.Itoa(uid) + "/" + shareID
}

// shareCacheStaleDue reports whether a share may be refreshed because a cached
// directory has gone stale, even when the share-level index still looks fresh.
// Only the failure backoff gates this path.
func shareCacheStaleDue(st store.ShareCacheState, now time.Time) bool {
	if st.AttemptedAt == "" {
		return true
	}
	attempted, err := time.Parse(time.RFC3339Nano, st.AttemptedAt)
	if err != nil {
		return true
	}
	if st.Error != "" {
		if at, ok := shareCacheRetryAt(st); ok {
			return !now.Before(at)
		}
		return now.Sub(attempted) > shareCacheFailureBackoff
	}
	return true
}

// shareCacheDue reports whether a share's last attempt is old enough to be
// retried. A never-attempted share is due; a success and a truncated walk are
// trusted for a day; a failure backs off by its cause.
func shareCacheDue(st store.ShareCacheState, now time.Time) bool {
	if st.AttemptedAt == "" {
		return true
	}
	attempted, err := time.Parse(time.RFC3339Nano, st.AttemptedAt)
	if err != nil {
		return true
	}
	if st.Truncated {
		return now.Sub(attempted) > shareCacheDirTTL
	}
	if st.Error != "" {
		if at, ok := shareCacheRetryAt(st); ok {
			return !now.Before(at)
		}
		return now.Sub(attempted) > shareCacheFailureBackoff
	}
	indexed := attempted
	if st.IndexedAt != "" {
		if at, err := time.Parse(time.RFC3339Nano, st.IndexedAt); err == nil {
			indexed = at
		}
	}
	return now.Sub(indexed) > shareCacheDirTTL
}

// shareCacheDirFresh reports whether a directory row is complete enough to
// serve without an upstream request.
func shareCacheDirFresh(fetchedAt, now time.Time) bool {
	return !fetchedAt.IsZero() && now.Sub(fetchedAt) <= shareCacheDirTTL
}

// shareFavoriteStatsFresh reports whether a favourite's remembered totals are
// still trusted. They share the directory window (a day) and an empty stamp
// means the share was never counted.
func shareFavoriteStatsFresh(statsAt string, now time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, statsAt)
	return err == nil && now.Sub(at) <= shareCacheDirTTL
}

type shareCacheGenerationKey struct{}

var (
	errShareCacheCanceled = errors.New("share cache crawl canceled")
	errShareCacheDeadline = errors.New("share cache crawl deadline")
	// errShareCacheUserCanceled carries a clear/delete through the share
	// context: the task must be retired, never recorded as an indexing failure.
	errShareCacheUserCanceled = errors.New("share cache crawl canceled by user")
	// errShareCacheStopped carries a worker shutdown: the task keeps its
	// checkpoint and returns to the queue instead of losing progress.
	errShareCacheStopped = errors.New("share cache crawler stopped")
	// errShareCacheShareReleased marks the normal end of a share's last task;
	// it retires the context, not the work.
	errShareCacheShareReleased = errors.New("share cache share context released")
)

// shareCacheCheck distinguishes a user cancellation from a job's own budget.
func shareCacheCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errShareCacheDeadline
		}
		return errShareCacheCanceled
	}
	if changed, ok := ctx.Value(shareCacheGenerationKey{}).(func() bool); ok && changed() {
		return errShareCacheCanceled
	}
	return nil
}

func shareCacheErrText(err error) string {
	text := probe.Redact(err.Error())
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}

// markShareCacheBadges writes the restored / favorited flags of one cached
// share entry. The badge is a display hint, not the action itself: a failed
// write is logged and the user's action still succeeds.
func markShareCacheBadges(ctx context.Context, deps Deps, uid int, shareID, fileID string, restored, favorited *bool) {
	if deps.Store == nil {
		return
	}
	shareID = strings.TrimSpace(shareID)
	fileID = strings.TrimSpace(fileID)
	if shareID == "" || fileID == "" {
		return
	}
	if err := deps.Store.UpdateShareCacheBadges(ctx, uid, shareID, fileID, restored, favorited); err != nil {
		logShareCacheIssue(deps, "share cache: update badges", err)
	}
}

// shareCacheEntriesFromFiles converts one upstream directory page into cache
// rows. folderID is the directory the page came from and is forced onto every
// row: PikPak sometimes omits parent_id, and the cache's read paths key on it.
func shareCacheEntriesFromFiles(ctx context.Context, deps Deps, uid int, shareID, folderID string, files []pikpak.File) []store.ShareCacheEntry {
	return shareAnnotationEntries(folderID, files, loadShareAnnotations(ctx, deps, uid, shareID))
}

// shareAnnotationEntries builds one directory's rows from an already computed
// badge snapshot.
func shareAnnotationEntries(folderID string, files []pikpak.File, annotations shareAnnotations) []store.ShareCacheEntry {
	out := make([]store.ShareCacheEntry, 0, len(files))
	for _, f := range files {
		if f.ID == "" {
			continue
		}
		out = append(out, store.ShareCacheEntry{
			ID:           f.ID,
			ParentID:     folderID,
			Name:         f.Name,
			Kind:         f.Kind,
			Size:         f.Size,
			Category:     f.Category,
			MimeType:     f.MimeType,
			ModifiedTime: f.ModifiedTime,
			Phase:        f.Phase,
			Restored:     false, // computed per response from share_file_copies
			Favorited:    annotations.favoritedFor(f),
		})
	}
	return out
}
