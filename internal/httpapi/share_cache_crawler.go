package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/probe"
	"fnos-pikpak/internal/store"
)

const (
	// shareCacheDirTTL is how long a complete directory is trusted. A share
	// indexed within the day is not crawled again.
	shareCacheDirTTL = 24 * time.Hour
	// shareCacheFailureBackoff is the fallback wait for a failure whose cause
	// says nothing more specific. shareCacheFailurePolicy picks the narrower
	// windows; this one keeps a broken share from being retried by every
	// visit to 分享收藏夹.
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

// shareCacheFailurePolicy classifies one crawl failure and returns how long
// the share waits before its next attempt. The windows are deliberately wide
// apart: waiting an hour on a throttle wastes the pass, while retrying a dead
// share every hour only burns requests.
func shareCacheFailurePolicy(err error) (shareCacheFailureKind, time.Duration) {
	kind := shareCacheFailureKindOf(err)
	wait := shareCacheFailureWindow(kind)
	// A throttle that named its own wait gets the longer of the two.
	var apiErr *pikpak.APIError
	if kind == shareCacheFailRateLimited && errors.As(err, &apiErr) && apiErr.RetryAfter > wait {
		wait = apiErr.RetryAfter
	}
	return kind, wait
}

// shareCacheFailureWindow is the retry window for a failure kind. An unknown
// or missing kind, including rows written before the column existed, waits the
// fallback hour.
func shareCacheFailureWindow(kind shareCacheFailureKind) time.Duration {
	switch kind {
	case shareCacheFailAuth:
		// No amount of crawling fixes an expired grant.
		return 6 * time.Hour
	case shareCacheFailUnavailable:
		// The share stays gone until its owner changes something.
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
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) {
		return shareCacheFailNetwork
	}
	return shareCacheFailOther
}

// shareCacheRetryAt is when a failed share may be tried again: its recorded
// cause picks the window, measured from the attempt that failed. Deriving it
// keeps the two from drifting apart, and a row written before error_kind
// existed simply waits the fallback hour.
func shareCacheRetryAt(st store.ShareCacheState) (time.Time, bool) {
	attempted, err := time.Parse(time.RFC3339Nano, st.AttemptedAt)
	if err != nil {
		return time.Time{}, false
	}
	return attempted.Add(shareCacheFailureWindow(shareCacheFailureKind(st.ErrorKind))), true
}

// shareCacheJobTimeout bounds one share's crawl. Hitting it marks the share
// truncated, like the page limit. A variable so the queue-wait test can use a
// short clock.
var shareCacheJobTimeout = 15 * time.Minute

// shareCacheMaxPages bounds one share's walk across all its directories. A
// variable so the truncation test can run a tiny share.
var shareCacheMaxPages = 2000

// shareCacheProgress is the in-memory progress of one share's crawl.
type shareCacheProgress struct {
	Crawling    bool  `json:"crawling"`
	FoldersDone int64 `json:"folders_done"`
	EntriesDone int64 `json:"entries_done"`
}

// shareCacheMode says why a share is being queued. The crawl differs at two
// levels: whether the share runs at all, and whether the per-directory cache
// is trusted while it runs.
type shareCacheMode int

const (
	// shareCacheModeDue is the background path: a share whose index is not due
	// yet is left alone.
	shareCacheModeDue shareCacheMode = iota
	// shareCacheModeStale queues a share when one cached directory has gone
	// stale, even though the share-level index is not due yet.
	shareCacheModeStale
	// shareCacheModeResume runs now but still serves every complete, fresh
	// directory from the cache. The pass fetches only what a previous one
	// never got, so an interrupted crawl is continued rather than redone.
	shareCacheModeResume
	// shareCacheModeForce refetches every directory, ignoring the cache.
	shareCacheModeForce
)

// shareCacheCrawler indexes favourited shares in the background, one at a
// time. It owns the queue state: which shares are running, how far each has
// got, and a per-user generation that lets a cache clear stop writes already
// in flight.
type shareCacheCrawler struct {
	mu          sync.Mutex
	sem         chan struct{}
	running     map[string]bool
	progress    map[string]shareCacheProgress
	generations map[int]int64
	cancels     map[string]context.CancelFunc
	// reruns remembers a pass requested while that share was already running;
	// the job re-runs once when the current pass ends. The value is whether
	// that re-run refetches every directory (a forced rebuild) or only the
	// missing ones (a resume).
	reruns map[string]bool
}

func newShareCacheCrawler() *shareCacheCrawler {
	return &shareCacheCrawler{
		sem:         make(chan struct{}, 1),
		running:     map[string]bool{},
		progress:    map[string]shareCacheProgress{},
		generations: map[int]int64{},
		cancels:     map[string]context.CancelFunc{},
		reruns:      map[string]bool{},
	}
}

func shareCacheKey(uid int, shareID string) string {
	return strconv.Itoa(uid) + "/" + shareID
}

// markShareCacheBadges writes the restored / favorited flags of one cached
// share entry. The badge is a display hint, not the action itself: a failed
// write is logged and the user's action still succeeds. An empty share or file
// id (a local/upload source, a malformed row) names nothing to update.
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

// shareCacheStaleDue reports whether a share may be refreshed because a cached
// directory has gone stale, even when the share-level index still looks fresh.
// The directory's own fetched_at is the sharper clock: a share can be
// re-indexed while one of its directories was skipped as fresh. Only the
// failure backoff still gates this path, so a broken share is not retried by
// every visit.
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
// trusted for a day; a failure backs off for an hour.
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

// Ensure queues one share's crawl when it is due (or when force is set). It
// never blocks. A share already running is not enqueued twice, but a forced
// request arriving mid-run upgrades that job to one forced re-run instead of
// being silently dropped.
func (c *shareCacheCrawler) Ensure(deps Deps, uid int, shareID string, force bool) {
	mode := shareCacheModeDue
	if force {
		mode = shareCacheModeForce
	}
	c.ensure(deps, uid, shareID, mode)
}

// EnsureStale queues one share's crawl when a cached directory has gone stale,
// even if the share-level index is not due yet. The failure backoff still
// applies: a share whose last attempt errored is not retried within the hour.
func (c *shareCacheCrawler) EnsureStale(deps Deps, uid int, shareID string) {
	c.ensure(deps, uid, shareID, shareCacheModeStale)
}

// Resume queues one share's crawl immediately while still serving every
// complete, fresh directory from the cache: only the directories a previous
// pass never finished are fetched. It skips the share-level due check a
// background Ensure applies — a user asking to continue an interrupted crawl
// must not be told to wait for the day to roll over — but it keeps the
// per-directory freshness test, which is what makes it a resume rather than a
// forced rebuild.
func (c *shareCacheCrawler) Resume(deps Deps, uid int, shareID string) {
	c.ensure(deps, uid, shareID, shareCacheModeResume)
}

func (c *shareCacheCrawler) ensure(deps Deps, uid int, shareID string, mode shareCacheMode) {
	if deps.Store == nil || deps.Sessions == nil {
		return
	}
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return
	}
	key := shareCacheKey(uid, shareID)
	force := mode == shareCacheModeForce

	c.mu.Lock()
	if c.running[key] {
		// A running job is upgraded, never duplicated. A forced rebuild wins
		// over a resume; a resume is queued only when nothing else already is,
		// so it can never downgrade a pending forced re-run.
		switch mode {
		case shareCacheModeForce:
			c.reruns[key] = true
		case shareCacheModeResume:
			if _, queued := c.reruns[key]; !queued {
				c.reruns[key] = false
			}
		}
		c.mu.Unlock()
		return
	}
	if !force && mode != shareCacheModeResume {
		st, err := deps.Store.GetShareCacheState(context.Background(), uid, shareID)
		switch {
		case err == nil:
			due := shareCacheDue(st, time.Now())
			if mode == shareCacheModeStale {
				due = shareCacheStaleDue(st, time.Now())
			}
			if !due {
				c.mu.Unlock()
				return
			}
		case errors.Is(err, store.ErrNotFound):
			// Never attempted: due.
		default:
			c.mu.Unlock()
			return
		}
	}
	c.running[key] = true
	c.progress[key] = shareCacheProgress{Crawling: true}
	generation := c.generations[uid]

	// This context carries cancellation and the generation guard only. The
	// 15-minute crawl budget is created per pass, after the global slot is
	// held, so queue wait is not charged to the crawl.
	baseCtx, cancel := context.WithCancel(context.Background())
	baseCtx = context.WithValue(baseCtx, shareCacheGenerationKey{}, func() bool {
		return c.generationChanged(uid, generation)
	})
	c.cancels[key] = cancel
	c.mu.Unlock()

	go func() {
		runForce := force
		semHeld := false
		cleaned := false
		defer func() {
			if semHeld {
				<-c.sem
			}
			cancel()
			c.mu.Lock()
			if !cleaned {
				delete(c.running, key)
				delete(c.progress, key)
				delete(c.cancels, key)
				delete(c.reruns, key)
			}
			c.mu.Unlock()
		}()

		select {
		case c.sem <- struct{}{}:
			semHeld = true
		case <-baseCtx.Done():
			return
		}

		for {
			c.mu.Lock()
			c.progress[key] = shareCacheProgress{Crawling: true}
			c.mu.Unlock()

			jobCtx, jobCancel := context.WithTimeout(baseCtx, shareCacheJobTimeout)
			_ = crawlShareCache(jobCtx, deps, uid, shareID, runForce, func(folders, entries int64) {
				c.mu.Lock()
				if p, ok := c.progress[key]; ok {
					p.FoldersDone, p.EntriesDone = folders, entries
					c.progress[key] = p
				}
				c.mu.Unlock()
			})
			jobCancel()

			// Taking the pending re-run and retiring the job happen under one
			// lock: an Ensure that lands after this sees no running job and
			// starts a fresh one, rather than setting a flag nothing reads.
			c.mu.Lock()
			rerunForce, rerun := c.reruns[key]
			delete(c.reruns, key)
			done := !rerun || baseCtx.Err() != nil
			if done {
				delete(c.running, key)
				delete(c.progress, key)
				delete(c.cancels, key)
				cleaned = true
			}
			c.mu.Unlock()
			if done {
				return
			}
			runForce = rerunForce
		}
	}()
}

// EnsureDue queues every favourited share whose cached index is missing,
// stale, or past its failure backoff.
func (c *shareCacheCrawler) EnsureDue(deps Deps, uid int) {
	if deps.Store == nil {
		return
	}
	ctx := context.Background()
	favs, err := deps.Store.ListShareFavorites(ctx, uid)
	if err != nil {
		return
	}
	states := map[string]store.ShareCacheState{}
	if list, err := deps.Store.ListShareCacheStates(ctx, uid); err == nil {
		for _, st := range list {
			states[st.ShareID] = st
		}
	}
	now := time.Now()
	for _, fav := range favs {
		if st, ok := states[fav.ShareID]; ok && !shareCacheDue(st, now) {
			continue
		}
		c.Ensure(deps, uid, fav.ShareID, false)
	}
}

// CancelShare stops one share's running crawl. Writes it was about to make
// are abandoned, so clearing a favourite cannot be undone by a late crawl.
func (c *shareCacheCrawler) CancelShare(uid int, shareID string) {
	c.mu.Lock()
	if cancel, ok := c.cancels[shareCacheKey(uid, shareID)]; ok {
		cancel()
	}
	c.mu.Unlock()
}

// CancelUser stops every crawl of one user and advances their generation, so
// a crawl that already passed its cancellation check still refuses to write
// after a cache clear.
func (c *shareCacheCrawler) CancelUser(uid int) {
	c.mu.Lock()
	c.generations[uid]++
	prefix := strconv.Itoa(uid) + "/"
	for key, cancel := range c.cancels {
		if strings.HasPrefix(key, prefix) {
			cancel()
		}
	}
	c.mu.Unlock()
}

// Progress reports one share's live progress. The bool is false when no crawl
// is running or queued.
func (c *shareCacheCrawler) Progress(uid int, shareID string) (shareCacheProgress, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.progress[shareCacheKey(uid, shareID)]
	return p, ok
}

func (c *shareCacheCrawler) generationChanged(uid int, generation int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generations[uid] != generation
}

type shareCacheGenerationKey struct{}

var (
	errShareCacheCanceled = errors.New("share cache crawl canceled")
	errShareCacheDeadline = errors.New("share cache crawl deadline")
)

// shareCacheCheck distinguishes a user cancellation from the job's own time
// limit: the former must abandon all writes, the latter is a truncated crawl
// whose partial index is still worth recording.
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

// crawlShareCache walks one share's tree, writing each directory's rows and
// its totals. A complete walk prunes vanished directories; a truncated or
// failed one keeps what it wrote and records the outcome for the next due
// check.
func crawlShareCache(ctx context.Context, deps Deps, uid int, shareID string, force bool, report func(folders, entries int64)) (retErr error) {
	if deps.Store == nil || deps.Sessions == nil {
		return errors.New("share cache: store and sessions are required")
	}
	if report == nil {
		report = func(int64, int64) {}
	}

	var (
		fav                      store.ShareFavorite
		foldersDone, entriesDone int64
		fileCount, totalSize     int64
		truncated                bool
	)
	// A deadline can strike before the lookup fills fav; state still has to
	// be keyed by the share being crawled.
	fav.ShareID = shareID
	visited := map[string]bool{"": true}

	// The writer is installed before the lookup and open so an error there
	// still stamps attempted_at and earns the one-hour backoff. Without it a
	// share whose open fails would look "never attempted" forever and be
	// re-enqueued on every visit to 分享收藏夹.
	defer func() {
		switch {
		case retErr == nil:
			retErr = finishShareCacheCrawl(ctx, deps, uid, fav, foldersDone, entriesDone, fileCount, totalSize, visited, truncated)
		case errors.Is(retErr, errShareCacheCanceled):
			// Clear/delete in flight: never write a row back.
		default:
			// Keep the crawl's own error; a cancellation that raced the
			// failure writer wins so callers still see no durable write.
			if err := writeShareCacheFailure(ctx, deps, uid, shareID, fav, foldersDone, entriesDone, retErr); errors.Is(err, errShareCacheCanceled) {
				retErr = errShareCacheCanceled
			}
		}
	}()

	var err error
	fav, err = deps.Store.ShareFavoriteByShareID(ctx, uid, shareID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errShareCacheCanceled
		}
		return classifyCrawlErr(ctx, err, &truncated)
	}
	client, err := deps.Sessions.ClientForAccount(ctx, uid, "")
	if err != nil {
		return classifyCrawlErr(ctx, err, &truncated)
	}

	acctID := defaultAccountID(ctx, deps, uid)
	token, cached := "", false
	if deps.ShareSessions != nil {
		token, _, cached = deps.ShareSessions.get(uid, acctID, shareID, time.Now())
	}
	// A cached token still needs the share opened again when its metadata was
	// never recorded.
	if !cached || fav.OwnerName == "" || fav.ShareCreatedAt == "" {
		code := fav.PassCode
		if code == "" {
			if saved, err := deps.Store.SharePassCode(ctx, uid, shareID); err == nil {
				code = saved
			}
		}
		info, openErr := client.GetShare(ctx, shareID, code)
		switch {
		case openErr != nil:
			if !cached {
				return classifyCrawlErr(ctx, openErr, &truncated)
			}
			// The cached token still lets the walk run.
		default:
			token = info.PassCodeToken
			if deps.ShareSessions != nil {
				deps.ShareSessions.put(uid, acctID, shareID, token, code, time.Now())
			}
			if info.Title != "" {
				fav.Title = info.Title
			}
			if info.Owner != "" {
				fav.OwnerName = info.Owner
			}
			_ = deps.Store.UpdateShareFavoriteMeta(ctx, uid, fav.ID, store.ShareFavoriteMeta{
				OwnerName:      info.Owner,
				OwnerAvatar:    info.Avatar,
				ShareCreatedAt: info.CreatedAt,
				ExpireAt:       info.ExpireAt,
				// -1 means "leave the remembered totals alone": opening a
				// share must not reset a previous crawl's count to zero.
				FileCount: -1,
				TotalSize: -1,
			})
		}
	}

	// Badges are expensive to compute (one pack listing per account), so the
	// whole share shares a single snapshot.
	annotations := loadShareAnnotations(ctx, deps, uid, shareID)

	var pages int
	queue := []string{""}

	for len(queue) > 0 {
		if err := shareCacheCheck(ctx); err != nil {
			if errors.Is(err, errShareCacheDeadline) {
				truncated = true
				return nil
			}
			return err
		}
		folderID := queue[0]
		queue = queue[1:]

		// Deleting the favourite cancels its crawl; the row also guards
		// against a crawl that was queued just before the delete.
		if _, err := deps.Store.ShareFavoriteByShareID(ctx, uid, shareID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return errShareCacheCanceled
			}
			return classifyCrawlErr(ctx, err, &truncated)
		}

		if !force {
			dir, entries, err := deps.Store.GetShareCacheDir(ctx, uid, shareID, folderID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return classifyCrawlErr(ctx, err, &truncated)
			}
			if err == nil && dir.Complete && shareCacheDirFresh(dir.FetchedAt, time.Now()) {
				foldersDone++
				for _, e := range entries {
					entriesDone++
					if e.Kind == "drive#folder" {
						if !visited[e.ID] {
							visited[e.ID] = true
							queue = append(queue, e.ID)
						}
						continue
					}
					fileCount++
					totalSize += e.Size
				}
				report(foldersDone, entriesDone)
				continue
			}
		}

		var files []pikpak.File
		pageToken := ""
		for {
			if err := shareCacheCheck(ctx); err != nil {
				if errors.Is(err, errShareCacheDeadline) {
					truncated = true
					return nil
				}
				return err
			}
			if pages >= shareCacheMaxPages {
				truncated = true
				return nil
			}
			pages++
			page, err := client.ListShareFiles(ctx, shareID, folderID, token, pageToken)
			if err != nil {
				return classifyCrawlErr(ctx, err, &truncated)
			}
			files = append(files, page.Items...)
			if page.NextPageToken == "" {
				break
			}
			pageToken = page.NextPageToken
		}

		entries := shareAnnotationEntries(folderID, files, annotations)
		foldersDone++
		for _, e := range entries {
			entriesDone++
			if e.Kind == "drive#folder" {
				if !visited[e.ID] {
					visited[e.ID] = true
					queue = append(queue, e.ID)
				}
				continue
			}
			fileCount++
			totalSize += e.Size
		}

		if err := shareCacheCheck(ctx); err != nil {
			if errors.Is(err, errShareCacheDeadline) {
				truncated = true
				return nil
			}
			return err
		}
		if _, err := deps.Store.ReplaceShareCacheDir(ctx, uid, shareID, folderID, time.Now(), true, entries); err != nil {
			return classifyCrawlErr(ctx, err, &truncated)
		}
		report(foldersDone, entriesDone)
	}

	if err := shareCacheCheck(ctx); err != nil {
		if errors.Is(err, errShareCacheDeadline) {
			truncated = true
		} else {
			return err
		}
	}
	return nil
}

// classifyCrawlErr maps a store or upstream error against the job context. A
// deadline is the 15-minute / cancel limit, which is a truncated crawl rather
// than a failure; a user cancellation has its own sentinel so no state is
// written.
func classifyCrawlErr(ctx context.Context, err error, truncated *bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return errShareCacheCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		*truncated = true
		return nil
	}
	if check := shareCacheCheck(ctx); check != nil {
		if errors.Is(check, errShareCacheDeadline) {
			*truncated = true
			return nil
		}
		return check
	}
	return err
}

// writeShareCacheFailure records a failed attempt. It refuses to write once
// the user has cancelled or cleared the cache, and keeps the last successful
// index visible instead of blanking indexed_at and its counts.
func writeShareCacheFailure(ctx context.Context, deps Deps, uid int, shareID string, fav store.ShareFavorite, folders, entries int64, crawlErr error) error {
	if err := shareCacheCheck(ctx); err != nil {
		return err
	}
	// Only the cause is stored; the wait is derived from it when the crawler
	// checks whether the share is due, so the two cannot drift apart.
	kind, _ := shareCacheFailurePolicy(crawlErr)
	now := time.Now().UTC()
	state := store.ShareCacheState{
		ShareID:     shareID,
		Title:       fav.Title,
		Owner:       fav.OwnerName,
		AttemptedAt: now.Format(time.RFC3339Nano),
		Dirs:        folders,
		Entries:     entries,
		Error:       shareCacheErrText(crawlErr),
		ErrorKind:   string(kind),
	}
	if prev, err := deps.Store.GetShareCacheState(ctx, uid, shareID); err == nil && prev.IndexedAt != "" {
		state.IndexedAt = prev.IndexedAt
		state.Dirs = prev.Dirs
		state.Entries = prev.Entries
	}
	return deps.Store.PutShareCacheState(ctx, uid, state)
}

// finishShareCacheCrawl records a complete or truncated walk: the favourite's
// totals, the state row, and (only when complete) the prune of what vanished.
func finishShareCacheCrawl(ctx context.Context, deps Deps, uid int, fav store.ShareFavorite, folders, entries, files, size int64, visited map[string]bool, truncated bool) error {
	if err := shareCacheCheck(ctx); err != nil && !errors.Is(err, errShareCacheDeadline) {
		return errShareCacheCanceled
	}
	writeCtx := ctx
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		writeCtx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if truncated && folders == 0 {
		// Nothing was crawled (the job hit its time limit before the first
		// directory): keep the last good index visible and do not overwrite
		// its totals with zeros.
		state := store.ShareCacheState{
			ShareID:     fav.ShareID,
			Title:       fav.Title,
			Owner:       fav.OwnerName,
			AttemptedAt: now,
			Truncated:   true,
		}
		if prev, err := deps.Store.GetShareCacheState(writeCtx, uid, fav.ShareID); err == nil && prev.IndexedAt != "" {
			state.IndexedAt = prev.IndexedAt
			state.Dirs = prev.Dirs
			state.Entries = prev.Entries
		}
		return deps.Store.PutShareCacheState(writeCtx, uid, state)
	}
	if !truncated {
		if err := deps.Store.PruneShareCache(writeCtx, uid, fav.ShareID, visited); err != nil {
			return err
		}
	}
	statsAt := now
	if err := deps.Store.UpdateShareFavoriteMeta(writeCtx, uid, fav.ID, store.ShareFavoriteMeta{
		FileCount: files,
		TotalSize: size,
		StatsAt:   statsAt,
	}); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errShareCacheCanceled
		}
		return err
	}
	state := store.ShareCacheState{
		ShareID:     fav.ShareID,
		Title:       fav.Title,
		Owner:       fav.OwnerName,
		AttemptedAt: now,
		Dirs:        folders,
		Entries:     entries,
		Truncated:   truncated,
	}
	if !truncated {
		state.IndexedAt = now
	}
	return deps.Store.PutShareCacheState(writeCtx, uid, state)
}

func shareCacheErrText(err error) string {
	text := probe.Redact(err.Error())
	if len(text) > 300 {
		text = text[:300]
	}
	return text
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
			Restored:     annotations.restoredFor(f),
			Favorited:    annotations.favoritedFor(f),
		})
	}
	return out
}
