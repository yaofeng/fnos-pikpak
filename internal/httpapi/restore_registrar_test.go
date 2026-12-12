package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

func seedCacheEntries(t *testing.T, deps Deps, shareID string, entries ...store.ShareCacheEntry) {
	t.Helper()
	if _, err := deps.Store.ReplaceShareCacheDir(t.Context(), 1000, shareID, "", time.Now(), true, entries); err != nil {
		t.Fatalf("seed cache entries: %v", err)
	}
}

func testClient(t *testing.T, deps Deps) *pikpak.Client {
	t.Helper()
	client, err := deps.Sessions.ClientForAccount(context.Background(), 1000, testAccountID(1000))
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return client
}

// A task that reports the copy's id is registered from that id alone: the
// registration never lists the destination folders.
func TestRegisterRestoredCopiesSingleUsesTaskFileID(t *testing.T) {
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.taskFileID = "df1"
		up.failListsAfterRestore = true
	})
	up.restores = 1 // the listing guard is on; only the id path can work
	registerRestoredCopies(context.Background(), deps, 1000, "VOabc123",
		testAccountID(1000), testClient(t, deps), "rt1", []string{"sf2"}, restoreTargets{})

	rel, ok := relationOf(t, deps, "VOabc123", "sf2")
	if !ok || rel.CopyID != "df1" {
		t.Fatalf("relation = %+v ok=%v", rel, ok)
	}
}

// An empty file_id falls back to the before/after diff plus a unique name.
func TestRegisterRestoredCopiesSingleMissingFileIDUsesDiff(t *testing.T) {
	deps, _, _ := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", fileEntry("df1", "new.mp4", 50, "2026-11-20T10:00:00Z"))
	})
	seedCacheEntries(t, deps, "VOabc123", store.ShareCacheEntry{
		ID: "sf2", Name: "new.mp4", Kind: "drive#file", Size: 50,
	})
	registerRestoredCopies(context.Background(), deps, 1000, "VOabc123",
		testAccountID(1000), testClient(t, deps), "rt1", []string{"sf2"}, restoreTargets{})

	rel, ok := relationOf(t, deps, "VOabc123", "sf2")
	if !ok || rel.CopyID != "df1" || rel.Name != "new.mp4" {
		t.Fatalf("relation = %+v ok=%v", rel, ok)
	}
}

// A batch restore cannot attribute one task file_id, so it always uses the
// diff; unique names register each requested file.
func TestRegisterRestoredCopiesBatchUsesDiffAndUniqueNames(t *testing.T) {
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.restoredList = []map[string]any{
			fileEntry("df1", "a.mp4", 50, "2026-11-20T10:00:00Z"),
			fileEntry("df2", "b.mp4", 60, "2026-11-20T10:00:00Z"),
		}
	})
	up.set("", up.restoredList...)
	seedCacheEntries(t, deps, "VOabc123",
		store.ShareCacheEntry{ID: "sf2", Name: "a.mp4", Kind: "drive#file", Size: 50},
		store.ShareCacheEntry{ID: "sf3", Name: "b.mp4", Kind: "drive#file", Size: 60},
	)
	registerRestoredCopies(context.Background(), deps, 1000, "VOabc123",
		testAccountID(1000), testClient(t, deps), "rt1", []string{"sf2", "sf3"}, restoreTargets{})

	for id, want := range map[string]string{"sf2": "df1", "sf3": "df2"} {
		rel, ok := relationOf(t, deps, "VOabc123", id)
		if !ok || rel.CopyID != want {
			t.Fatalf("%s relation = %+v ok=%v", id, rel, ok)
		}
	}
}

// Two new files with the same name cannot be attributed; the share file is
// skipped rather than guessed.
func TestRegisterRestoredCopiesBatchSkipsAmbiguousNames(t *testing.T) {
	deps, _, up := newVideoEnv(t, func(up *videoUpstream) {
		up.restoredList = []map[string]any{
			fileEntry("df1", "a.mp4", 50, "2026-11-20T10:00:00Z"),
			fileEntry("df2", "a.mp4", 50, "2026-11-20T10:00:00Z"),
		}
	})
	up.set("", up.restoredList...)
	seedCacheEntries(t, deps, "VOabc123", store.ShareCacheEntry{
		ID: "sf2", Name: "a.mp4", Kind: "drive#file", Size: 50,
	})
	registerRestoredCopies(context.Background(), deps, 1000, "VOabc123",
		testAccountID(1000), testClient(t, deps), "rt1", []string{"sf2"}, restoreTargets{})

	if rel, ok := relationOf(t, deps, "VOabc123", "sf2"); ok {
		t.Fatalf("ambiguous name registered: %+v", rel)
	}
}

// The route answers immediately but registers in the background once the task
// settles.
func TestRestoreRouteRegistersAfterTask(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	seedCacheEntries(t, deps, "VOabc123", store.ShareCacheEntry{
		ID: "sf2", Name: "new.mp4", Kind: "drive#file", Size: 50,
	})
	rec, body := postJSON(t, h, "/api/share/restore", "1000",
		`{"share_id":"VOabc123","file_ids":["sf2"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore = %d %v", rec.Code, body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if rel, ok := relationOf(t, deps, "VOabc123", "sf2"); ok {
			if rel.CopyID != "df1" {
				t.Fatalf("relation = %+v", rel)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("relation never appeared")
}

// Single and batch restores both snapshot the account's folders before the
// restore runs, so the diff fallback always has a baseline.
func TestRestoreRouteSnapshotsForEveryRestore(t *testing.T) {
	deps, h, up := newVideoEnv(t, nil)
	rec, body := postJSON(t, h, "/api/share/restore", "1000",
		`{"share_id":"VOabc123","file_ids":["sf2"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("single restore = %d %v", rec.Code, body)
	}
	if up.listsBeforeRestore < 1 {
		t.Fatalf("single restore listed %d times before restoring", up.listsBeforeRestore)
	}

	deps2, h2, up2 := newVideoEnv(t, nil)
	rec, body = postJSON(t, h2, "/api/share/restore", "1000",
		`{"share_id":"VOabc123","file_ids":["sf2","sf3"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch restore = %d %v", rec.Code, body)
	}
	if up2.listsBeforeRestore < 1 {
		t.Fatalf("batch restore listed %d times before restoring", up2.listsBeforeRestore)
	}
	_ = deps
	_ = deps2
}
