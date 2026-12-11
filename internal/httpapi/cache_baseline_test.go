package httpapi

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"fnos-pikpak/internal/store"
)

// TestShareCachePageCapCannotCover500k is the arithmetic behind the
// "large share is forever partial" defect: a 500k-entry share needs at least
// 5,000 pages at PikPak's 100-entry page size, while the crawler stops the
// whole share at 2,000 pages. This is a control test for cache v2 PR-1; PR-3
// removes the cap and must replace it.
func TestShareCachePageCapCannotCover500k(t *testing.T) {
	const (
		entries  = 500_000
		pageSize = 100 // internal/pikpak ListShareFiles asks for limit=100.
		// baselineCap is the value the baseline was measured against. Pinning
		// it makes a cap change fail here instead of silently invalidating
		// docs/cache-baseline.md.
		baselineCap = 2000
	)
	if shareCacheMaxPages != baselineCap {
		t.Fatalf("shareCacheMaxPages moved to %d (baseline %d); re-measure and update docs/cache-baseline.md",
			shareCacheMaxPages, baselineCap)
	}
	pages := (entries + pageSize - 1) / pageSize
	if pages <= shareCacheMaxPages {
		t.Fatalf("500k entries need %d pages, but the crawler cap is %d", pages, shareCacheMaxPages)
	}
	if covered := shareCacheMaxPages * pageSize; covered >= entries {
		t.Fatalf("the %d-page cap covers %d entries, enough for %d", shareCacheMaxPages, covered, entries)
	}
}

// TestShareCacheLargeShareIsTruncatedAtPageCap reproduces what the cap does to
// a large share: while walking a directory that needs three pages, the crawl
// spends the budget and returns truncated, and the whole directory is dropped
// — the rows already fetched are never written and no checkpoint remembers
// them. A retry starts the same directory from page one, so a share larger
// than the budget can never finish.
//
// The production cap is shareCacheMaxPages=2000; the test lowers it to keep
// the suite fast while preserving the exact semantics.
func TestShareCacheLargeShareIsTruncatedAtPageCap(t *testing.T) {
	old := shareCacheMaxPages
	shareCacheMaxPages = 2
	t.Cleanup(func() { shareCacheMaxPages = old })

	up := newCacheUpstream(t, func(parent, page string) map[string]any {
		if parent == "" {
			return map[string]any{"files": []map[string]any{
				{"id": "big", "parent_id": "", "name": "大目录", "kind": "drive#folder"},
			}}
		}
		files := make([]map[string]any, 0, 100)
		for i := 0; i < 100; i++ {
			files = append(files, map[string]any{
				"id":   fmt.Sprintf("f-%s-%03d", page, i),
				"name": fmt.Sprintf("f-%s-%03d.bin", page, i),
				"kind": "drive#file",
				"size": "1",
			})
		}
		next := ""
		switch page {
		case "":
			next = "p2"
		case "p2":
			next = "p3"
		}
		return map[string]any{"files": files, "next_page_token": next}
	})

	var mu sync.Mutex
	var lists []string
	up.setBefore(func(shareID, parent, page string) {
		mu.Lock()
		lists = append(lists, parent+"/"+page)
		mu.Unlock()
	})
	listCount := func(want string) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, v := range lists {
			if v == want {
				n++
			}
		}
		return n
	}

	deps, st := newCrawlerTestDeps(t, up.srv.URL)
	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, 1000, "SHR-big", "大分享", ""); err != nil {
		t.Fatalf("seed favourite: %v", err)
	}

	if err := crawlShareCache(ctx, deps, 1000, "SHR-big", false, nil); err != nil {
		t.Fatalf("first crawl: %v", err)
	}
	state, err := st.GetShareCacheState(ctx, 1000, "SHR-big")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if !state.Truncated || state.IndexedAt != "" {
		t.Fatalf("state = %+v, want truncated without an index", state)
	}
	// The directory being walked when the budget ran out was not written:
	// there is no partial directory and therefore nothing to resume from.
	if _, _, err := st.GetShareCacheDir(ctx, 1000, "SHR-big", "big"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the capped directory was written: %v", err)
	}
	root, rows, err := st.GetShareCacheDir(ctx, 1000, "SHR-big", "")
	if err != nil || !root.Complete || len(rows) != 1 {
		t.Fatalf("root = %+v rows=%d err=%v", root, len(rows), err)
	}
	// Root page plus one big-directory page consumed the budget; page two was
	// never requested, so the fetched page one was discarded with no trace.
	if got := listCount("big/"); got != 1 {
		t.Fatalf("big page one listed %d times, want 1", got)
	}
	if got := listCount("big/p2"); got != 0 {
		t.Fatalf("big page two was listed %d times, want 0", got)
	}

	// A second run starts the same directory from page one again. With the
	// root now cached it fetches page one and page two, then the budget hits
	// and everything is discarded again — page one has been fetched twice and
	// neither attempt got past page two.
	if err := crawlShareCache(ctx, deps, 1000, "SHR-big", false, nil); err != nil {
		t.Fatalf("second crawl: %v", err)
	}
	if got := listCount("big/"); got != 2 {
		t.Fatalf("big page one listed %d times after the retry, want 2", got)
	}
	if got := listCount("big/p2"); got != 1 {
		t.Fatalf("big page two listed %d times after the retry, want 1", got)
	}
	if got := listCount("big/p3"); got != 0 {
		t.Fatalf("big page three was listed %d times, want 0", got)
	}
	state, err = st.GetShareCacheState(ctx, 1000, "SHR-big")
	if err != nil || !state.Truncated {
		t.Fatalf("state after retry = %+v err=%v", state, err)
	}
}
