package httpapi

import (
	"context"
	"errors"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// Maintenance must not start while a person is browsing or a directory task is
// queued: retention deletes rows and VACUUM needs an idle writer.
func TestWaitForMaintenanceIdleRequiresAQuietCache(t *testing.T) {
	deps, st, _ := newShareCacheRouteDeps(t, newCacheUpstream(t, cacheTreeAnswer))
	c := newShareCacheCrawler()

	previousIdle, previousPoll, previousMax := shareCacheMaintenanceIdle, shareCacheMaintenancePoll, shareCacheMaintenanceMaxWait
	t.Cleanup(func() {
		shareCacheMaintenanceIdle, shareCacheMaintenancePoll, shareCacheMaintenanceMaxWait = previousIdle, previousPoll, previousMax
	})
	shareCacheMaintenanceIdle = 50 * time.Millisecond
	shareCacheMaintenancePoll = 5 * time.Millisecond
	shareCacheMaintenanceMaxWait = 25 * time.Millisecond

	c.NoteInteractive()
	if err := c.waitForMaintenanceIdle(context.Background(), deps); !errors.Is(err, errShareCacheMaintenanceBusy) {
		t.Fatalf("fresh interaction: err = %v, want busy", err)
	}

	if _, err := st.EnqueueCacheJob(context.Background(), store.CacheJob{UID: 1000, ShareID: "VO1"}); err != nil {
		t.Fatalf("enqueue job: %v", err)
	}
	shareCacheMaintenanceIdle = 0
	if err := c.waitForMaintenanceIdle(context.Background(), deps); !errors.Is(err, errShareCacheMaintenanceBusy) {
		t.Fatalf("active job: err = %v, want busy", err)
	}

	if _, err := st.CancelCacheJobs(context.Background(), 1000, ""); err != nil {
		t.Fatalf("cancel jobs: %v", err)
	}
	if err := c.waitForMaintenanceIdle(context.Background(), deps); err != nil {
		t.Fatalf("idle cache: err = %v, want nil", err)
	}
}
