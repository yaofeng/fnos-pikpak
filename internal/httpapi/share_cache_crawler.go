package httpapi

import (
	"context"
	"errors"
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
	// shareCacheFailureBackoff keeps a broken share from being retried by
	// every visit to 分享收藏夹.
	shareCacheFailureBackoff = time.Hour
	// shareCacheJobTimeout bounds one share's crawl. Hitting it marks the
	// share truncated, like the page limit.
	shareCacheJobTimeout = 15 * time.Minute
)

// shareCacheMaxPages bounds one share's walk across all its directories. A
// variable so the truncation test can run a tiny share.
var shareCacheMaxPages = 2000

// shareCacheProgress is the in-memory progress of one share's crawl.
type shareCacheProgress struct {
	Crawling    bool  `json:"crawling"`
	FoldersDone int64 `json:"folders_done"`
	EntriesDone int64 `json:"entries_done"`
}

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
}

func newShareCacheCrawler() *shareCacheCrawler {
	return &shareCacheCrawler{
		sem:         make(chan struct{}, 1),
		running:     map[string]bool{},
		progress:    map[string]shareCacheProgress{},
		generations: map[int]int64{},
		cancels:     map[string]context.CancelFunc{},
	}
}

func shareCacheKey(uid int, shareID string) string {
	return strconv.Itoa(uid) + "/" + shareID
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
// never blocks: the crawl runs on its own goroutine, and a share already
// running or queued is skipped.
func (c *shareCacheCrawler) Ensure(deps Deps, uid int, shareID string, force bool) {
	if deps.Store == nil || deps.Sessions == nil {
		return
	}
	shareID = strings.TrimSpace(shareID)
	if shareID == "" {
		return
	}
	key := shareCacheKey(uid, shareID)

	c.mu.Lock()
	if c.running[key] {
		c.mu.Unlock()
		return
	}
	if !force {
		st, err := deps.Store.GetShareCacheState(context.Background(), uid, shareID)
		switch {
		case err == nil:
			if !shareCacheDue(st, time.Now()) {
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

	ctx, cancel := context.WithTimeout(context.Background(), shareCacheJobTimeout)
	ctx = context.WithValue(ctx, shareCacheGenerationKey{}, func() bool {
		return c.generationChanged(uid, generation)
	})
	c.cancels[key] = cancel
	c.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			c.mu.Lock()
			delete(c.running, key)
			delete(c.progress, key)
			delete(c.cancels, key)
			c.mu.Unlock()
		}()

		select {
		case c.sem <- struct{}{}:
			defer func() { <-c.sem }()
		case <-ctx.Done():
			return
		}

		_ = crawlShareCache(ctx, deps, uid, shareID, force, func(folders, entries int64) {
			c.mu.Lock()
			if p, ok := c.progress[key]; ok {
				p.FoldersDone, p.EntriesDone = folders, entries
				c.progress[key] = p
			}
			c.mu.Unlock()
		})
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

	fav, err := deps.Store.ShareFavoriteByShareID(ctx, uid, shareID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errShareCacheCanceled
		}
		return err
	}
	client, err := deps.Sessions.ClientForAccount(ctx, uid, "")
	if err != nil {
		return err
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
				return openErr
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

	var (
		foldersDone, entriesDone, fileCount, totalSize int64
		pages                                          int
		truncated                                      bool
	)
	visited := map[string]bool{"": true}
	queue := []string{""}

	defer func() {
		switch {
		case errors.Is(retErr, errShareCacheDeadline):
			retErr = finishShareCacheCrawl(ctx, deps, uid, fav, foldersDone, entriesDone, fileCount, totalSize, visited, true)
		case retErr == nil:
			retErr = finishShareCacheCrawl(ctx, deps, uid, fav, foldersDone, entriesDone, fileCount, totalSize, visited, truncated)
		case errors.Is(retErr, errShareCacheCanceled):
			// Clear/delete in flight: never write a row back.
		default:
			// The attempted_at stamp is what drives the one-hour backoff.
			writeCtx := ctx
			if ctx.Err() != nil {
				writeCtx = context.Background()
			}
			_ = deps.Store.PutShareCacheState(writeCtx, uid, store.ShareCacheState{
				ShareID:     shareID,
				Title:       fav.Title,
				Owner:       fav.OwnerName,
				AttemptedAt: time.Now().UTC().Format(time.RFC3339Nano),
				Dirs:        foldersDone,
				Entries:     entriesDone,
				Error:       shareCacheErrText(retErr),
			})
		}
	}()

	for len(queue) > 0 {
		if err := shareCacheCheck(ctx); err != nil {
			if errors.Is(err, errShareCacheDeadline) {
				truncated = true
				break
			}
			return errShareCacheCanceled
		}
		folderID := queue[0]
		queue = queue[1:]

		// Deleting the favourite cancels its crawl; the row also guards
		// against a crawl that was queued just before the delete.
		if _, err := deps.Store.ShareFavoriteByShareID(ctx, uid, shareID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return errShareCacheCanceled
			}
			return err
		}

		if !force {
			dir, entries, err := deps.Store.GetShareCacheDir(ctx, uid, shareID, folderID)
			switch {
			case err == nil && dir.Complete && shareCacheDirFresh(dir.FetchedAt, time.Now()):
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
			case err != nil && !errors.Is(err, store.ErrNotFound):
				return err
			}
		}

		var files []pikpak.File
		pageToken := ""
		complete := true
		for {
			if err := shareCacheCheck(ctx); err != nil {
				if errors.Is(err, errShareCacheDeadline) {
					truncated = true
					complete = false
					break
				}
				return errShareCacheCanceled
			}
			if pages >= shareCacheMaxPages {
				truncated = true
				complete = false
				break
			}
			pages++
			page, err := client.ListShareFiles(ctx, shareID, folderID, token, pageToken)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
					truncated = true
					complete = false
					break
				}
				if errors.Is(err, context.Canceled) {
					return errShareCacheCanceled
				}
				return err
			}
			files = append(files, page.Items...)
			if page.NextPageToken == "" {
				break
			}
			pageToken = page.NextPageToken
		}
		if !complete {
			truncated = true
			break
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
				break
			}
			return errShareCacheCanceled
		}
		if _, err := deps.Store.ReplaceShareCacheDir(ctx, uid, shareID, folderID, time.Now(), true, entries); err != nil {
			return err
		}
		report(foldersDone, entriesDone)
	}

	if err := shareCacheCheck(ctx); err != nil && !errors.Is(err, errShareCacheDeadline) {
		return errShareCacheCanceled
	}
	return nil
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
	if !truncated {
		if err := deps.Store.PruneShareCache(writeCtx, uid, fav.ShareID, visited); err != nil {
			return err
		}
	}
	statsAt := time.Now().UTC().Format(time.RFC3339Nano)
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
	now := time.Now().UTC().Format(time.RFC3339Nano)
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

// shareCacheEntriesFromFiles converts an upstream directory page into cache
// rows, with the restored/favorited badges already resolved.
func shareCacheEntriesFromFiles(ctx context.Context, deps Deps, uid int, shareID string, files []pikpak.File) []store.ShareCacheEntry {
	return shareCacheEntries(files, func(f pikpak.File) string { return f.ParentID },
		loadShareAnnotations(ctx, deps, uid, shareID))
}

// shareAnnotationEntries builds one directory's rows, forcing every entry
// under folderID even when upstream omits parent_id.
func shareAnnotationEntries(folderID string, files []pikpak.File, annotations shareAnnotations) []store.ShareCacheEntry {
	return shareCacheEntries(files, func(pikpak.File) string { return folderID }, annotations)
}

func shareCacheEntries(files []pikpak.File, parentOf func(pikpak.File) string, annotations shareAnnotations) []store.ShareCacheEntry {
	out := make([]store.ShareCacheEntry, 0, len(files))
	for _, f := range files {
		if f.ID == "" {
			continue
		}
		out = append(out, store.ShareCacheEntry{
			ID:           f.ID,
			ParentID:     parentOf(f),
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
