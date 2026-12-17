package transfer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/store"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func newQueue(t *testing.T) (*Queue, *store.Store, context.CancelFunc) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	q := &Queue{Store: st, MaxGlobal: 1, Tick: 20 * time.Millisecond}
	q.Start(ctx)
	t.Cleanup(func() {
		cancel()
		q.Wait()
	})
	return q, st, cancel
}

func queuedDownload(t *testing.T, st *store.Store, id string, size int64) store.DownloadJob {
	t.Helper()
	dir := t.TempDir()
	job := store.DownloadJob{
		ID: id, UID: 1000, FileID: "f-" + id, FileName: id + ".bin",
		DestDir: dir, DestPath: filepath.Join(dir, id+".bin"), Size: size, Status: "queued",
	}
	if err := st.PutDownloadJob(context.Background(), job); err != nil {
		t.Fatalf("put job: %v", err)
	}
	return job
}

func TestQueueDownloadsAndMarksDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "0123456789")
	}))
	defer srv.Close()

	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	job := queuedDownload(t, st, "j1", 10)
	q.Notify()

	waitFor(t, "download to finish", func() bool {
		got, err := st.GetDownloadJob(context.Background(), 1000, "j1")
		return err == nil && got.Status == "done"
	})
	content, err := os.ReadFile(job.DestPath)
	if err != nil || string(content) != "0123456789" {
		t.Fatalf("content=%q err=%v", content, err)
	}
}

func TestQueueSkipsPausedJobs(t *testing.T) {
	var calls int32
	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		atomic.AddInt32(&calls, 1)
		return &Downloader{Links: staticLink("http://127.0.0.1:1", 10)}, nil
	}
	job := queuedDownload(t, st, "j1", 10)
	job.Status = "paused"
	if err := st.PutDownloadJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	q.Notify()
	time.Sleep(150 * time.Millisecond)

	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("a paused job was started")
	}
	if got, _ := st.GetDownloadJob(context.Background(), 1000, "j1"); got.Status != "paused" {
		t.Fatalf("status = %q", got.Status)
	}
}

func TestQueueRespectsGlobalConcurrency(t *testing.T) {
	release := make(chan struct{})
	var started int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&started, 1)
		<-release
		_, _ = io.WriteString(w, "0123456789")
	}))
	defer srv.Close()

	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	queuedDownload(t, st, "j1", 10)
	queuedDownload(t, st, "j2", 10)
	q.Notify()

	waitFor(t, "first transfer to start", func() bool { return atomic.LoadInt32(&started) == 1 })
	time.Sleep(100 * time.Millisecond)
	if got := atomic.LoadInt32(&started); got != 1 {
		t.Fatalf("started = %d with MaxGlobal=1", got)
	}

	close(release)
	waitFor(t, "both transfers", func() bool {
		a, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
		b, _ := st.GetDownloadJob(context.Background(), 1000, "j2")
		return a.Status == "done" && b.Status == "done"
	})
}

func TestQueueMarksDownloadFailure(t *testing.T) {
	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: LinkSourceFunc(func(context.Context, string) (Link, error) {
			return Link{}, errors.New("upstream blew up")
		})}, nil
	}
	queuedDownload(t, st, "j1", 10)
	q.Notify()

	waitFor(t, "failure", func() bool {
		got, err := st.GetDownloadJob(context.Background(), 1000, "j1")
		return err == nil && got.Status == "failed"
	})
	got, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
	if got.ErrorCode != "download_failed" || got.ErrorMessage == "" {
		t.Fatalf("job = %+v", got)
	}
}

func TestQueuePauseKeepsPausedStatus(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer srv.Close()
	defer close(block)

	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	job := queuedDownload(t, st, "j1", 10)
	q.Notify()

	waitFor(t, "running", func() bool {
		got, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
		return got.Status == "running"
	})

	job.Status = "paused"
	if err := st.PutDownloadJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	q.CancelRunning("j1")

	waitFor(t, "paused to settle", func() bool {
		got, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
		return got.Status == "paused"
	})
	time.Sleep(80 * time.Millisecond)
	if got, _ := st.GetDownloadJob(context.Background(), 1000, "j1"); got.Status != "paused" {
		t.Fatalf("worker overwrote the pause: %q", got.Status)
	}
}

func TestQueueUploadsAndAppliesSkipPolicy(t *testing.T) {
	q, st, _ := newQueue(t)
	q.NewUploader = func(int) (*Uploader, error) {
		return &Uploader{Client: &fakeUploadClient{files: []pikpak.File{
			{ID: "x1", Name: "a.mkv", Kind: "drive#file"},
		}}}, nil
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a.mkv")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	job := store.UploadJob{
		ID: "u1", UID: 1000, LocalPath: path, ParentID: "p1",
		RemoteName: "a.mkv", Size: 5, Status: "queued",
	}
	if err := st.PutUploadJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if err := st.SetUserSetting(context.Background(), 1000, "conflict", "skip"); err != nil {
		t.Fatal(err)
	}
	q.Notify()

	waitFor(t, "upload skip", func() bool {
		got, err := st.GetUploadJob(context.Background(), 1000, "u1")
		return err == nil && got.Status == "skipped"
	})
	if got, _ := st.GetUploadJob(context.Background(), 1000, "u1"); got.ErrorCode != "conflict" {
		t.Fatalf("job = %+v", got)
	}
}

func openQueueStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// hangingServer answers a download request and never sends a body, so the
// worker sits in the transfer until its context is canceled.
func hangingServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestShutdownRequeuesRunningDownloads(t *testing.T) {
	srv := hangingServer(t)
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	q := &Queue{Store: st, MaxGlobal: 1, Tick: 20 * time.Millisecond}
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	q.Start(ctx)
	queuedDownload(t, st, "j1", 10)
	q.Notify()
	waitFor(t, "download to start", func() bool {
		got, err := st.GetDownloadJob(context.Background(), 1000, "j1")
		return err == nil && got.Status == "running"
	})

	// A graceful stop is not a cancel: the job goes back to the queue so the
	// next start resumes it.
	cancel()
	q.Wait()
	got, err := st.GetDownloadJob(context.Background(), 1000, "j1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" {
		t.Fatalf("status after shutdown = %q, want queued", got.Status)
	}
}

func TestDeletedJobIsNotResurrectedByItsWorker(t *testing.T) {
	srv := hangingServer(t)
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 1, Tick: 20 * time.Millisecond}
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	q.Start(ctx)
	queuedDownload(t, st, "j1", 10)
	q.Notify()
	waitFor(t, "download to start", func() bool {
		got, err := st.GetDownloadJob(context.Background(), 1000, "j1")
		return err == nil && got.Status == "running"
	})

	if err := st.DeleteDownloadJob(context.Background(), 1000, "j1"); err != nil {
		t.Fatal(err)
	}
	q.CancelRunning("j1")
	waitFor(t, "worker to release the job", func() bool {
		_, err := st.GetDownloadJob(context.Background(), 1000, "j1")
		return errors.Is(err, store.ErrNotFound)
	})
	time.Sleep(100 * time.Millisecond)
	if _, err := st.GetDownloadJob(context.Background(), 1000, "j1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted job came back: %v", err)
	}
}

// blockingUploadClient parks inside RequestUpload until the worker cancels.
type blockingUploadClient struct{ fakeUploadClient }

func (b *blockingUploadClient) RequestUpload(ctx context.Context, in pikpak.UploadRequest) (pikpak.UploadTicket, error) {
	<-ctx.Done()
	return pikpak.UploadTicket{}, ctx.Err()
}

func TestShutdownRequeuesRunningUploads(t *testing.T) {
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	q := &Queue{Store: st, MaxGlobal: 1, Tick: 20 * time.Millisecond}
	q.NewUploader = func(int) (*Uploader, error) {
		return &Uploader{Client: &blockingUploadClient{}}, nil
	}
	q.Start(ctx)

	job := uploadJob(t, "a.mkv")
	job.Status = "queued"
	if err := st.PutUploadJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	q.Notify()
	waitFor(t, "upload to start", func() bool {
		got, err := st.GetUploadJob(context.Background(), 1000, job.ID)
		return err == nil && got.Status == "running"
	})

	cancel()
	q.Wait()
	got, err := st.GetUploadJob(context.Background(), 1000, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" {
		t.Fatalf("status after shutdown = %q, want queued", got.Status)
	}
}

func TestCancelUserStopsOnlyThatUsersJobs(t *testing.T) {
	srv := hangingServer(t)
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 2, Tick: 20 * time.Millisecond}
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	q.Start(ctx)

	for _, job := range []store.DownloadJob{
		{ID: "j1", UID: 1000, FileID: "f1", FileName: "a", DestDir: t.TempDir(), Size: 10, Status: "queued"},
		{ID: "j2", UID: 2000, FileID: "f2", FileName: "b", DestDir: t.TempDir(), Size: 10, Status: "queued"},
	} {
		job.DestPath = filepath.Join(job.DestDir, job.FileName)
		if err := st.PutDownloadJob(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}
	q.Notify()
	waitFor(t, "both downloads to start", func() bool {
		a, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
		b, _ := st.GetDownloadJob(context.Background(), 2000, "j2")
		return a.Status == "running" && b.Status == "running"
	})

	// Unbinding one account must not disturb the other user's transfer.
	q.CancelUser(1000)
	waitFor(t, "the unbound user's job to stop", func() bool {
		got, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
		return got.Status != "running"
	})
	if got, _ := st.GetDownloadJob(context.Background(), 2000, "j2"); got.Status != "running" {
		t.Fatalf("other user's job = %q", got.Status)
	}
}

// CancelAccount with an empty account id is the uid-wide cancel: jobs carry no
// account tag until per-account enqueueing lands.
func TestCancelAccountWithEmptyIDStopsOnlyThatUsersJobs(t *testing.T) {
	srv := hangingServer(t)
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 2, Tick: 20 * time.Millisecond}
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	q.Start(ctx)

	for _, job := range []store.DownloadJob{
		{ID: "j1", UID: 1000, FileID: "f1", FileName: "a", DestDir: t.TempDir(), Size: 10, Status: "queued"},
		{ID: "j2", UID: 2000, FileID: "f2", FileName: "b", DestDir: t.TempDir(), Size: 10, Status: "queued"},
	} {
		job.DestPath = filepath.Join(job.DestDir, job.FileName)
		if err := st.PutDownloadJob(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}
	q.Notify()
	waitFor(t, "both downloads to start", func() bool {
		a, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
		b, _ := st.GetDownloadJob(context.Background(), 2000, "j2")
		return a.Status == "running" && b.Status == "running"
	})

	// A named account can match nothing while jobs are untagged, and it must
	// not stop the user's other work either.
	q.CancelAccount(1000, "acct-x")
	time.Sleep(100 * time.Millisecond)
	if got, _ := st.GetDownloadJob(context.Background(), 1000, "j1"); got.Status != "running" {
		t.Fatalf("untagged job stopped by a named-account cancel = %q", got.Status)
	}

	q.CancelAccount(1000, "")
	waitFor(t, "the unbound user's job to stop", func() bool {
		got, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
		return got.Status != "running"
	})
	if got, _ := st.GetDownloadJob(context.Background(), 2000, "j2"); got.Status != "running" {
		t.Fatalf("other user's job = %q", got.Status)
	}
}

// The provider must be asked with the account the job row carries, so a
// worker always transfers against the account that created its task.
func TestQueueUsesJobAccount(t *testing.T) {
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 2, Tick: 20 * time.Millisecond}
	var mu sync.Mutex
	var used []string
	q.Clients = func(ctx context.Context, uid int, accountID string) (*pikpak.Client, error) {
		mu.Lock()
		used = append(used, accountID)
		mu.Unlock()
		// A client without a session fails fast; this test is about the
		// account id the provider was asked with, not the transfer itself.
		return pikpak.NewClient(pikpak.ClientOptions{BaseDrive: "http://127.0.0.1:1"}), nil
	}
	q.Start(ctx)

	dir := t.TempDir()
	for _, job := range []store.DownloadJob{
		{ID: "j-a", UID: 1000, AccountID: "acct-a", FileID: "f1", FileName: "a",
			DestDir: dir, DestPath: filepath.Join(dir, "a"), Size: 10, Status: "queued"},
		{ID: "j-b", UID: 1000, AccountID: "acct-b", FileID: "f2", FileName: "b",
			DestDir: dir, DestPath: filepath.Join(dir, "b"), Size: 10, Status: "queued"},
	} {
		if err := st.PutDownloadJob(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}
	q.Notify()

	waitFor(t, "both jobs to ask for their clients", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(used) == 2
	})
	mu.Lock()
	got := append([]string(nil), used...)
	mu.Unlock()
	sort.Strings(got)
	if got[0] != "acct-a" || got[1] != "acct-b" {
		t.Fatalf("provider saw %v, want each job's own account", got)
	}
}

func TestCancelAccountScoped(t *testing.T) {
	srv := hangingServer(t)
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 2, PerUser: 2, Tick: 20 * time.Millisecond}
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	q.Start(ctx)

	dir := t.TempDir()
	for _, job := range []store.DownloadJob{
		{ID: "j-a", UID: 1000, AccountID: "acct-a", FileID: "f1", FileName: "a",
			DestDir: dir, DestPath: filepath.Join(dir, "a"), Size: 10, Status: "queued"},
		{ID: "j-b", UID: 1000, AccountID: "acct-b", FileID: "f2", FileName: "b",
			DestDir: dir, DestPath: filepath.Join(dir, "b"), Size: 10, Status: "queued"},
	} {
		if err := st.PutDownloadJob(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}
	q.Notify()
	waitFor(t, "both downloads to start", func() bool {
		a, _ := st.GetDownloadJob(context.Background(), 1000, "j-a")
		b, _ := st.GetDownloadJob(context.Background(), 1000, "j-b")
		return a.Status == "running" && b.Status == "running"
	})

	// Logging out one account stops that account's runs and leaves the
	// others alone.
	q.CancelAccount(1000, "acct-a")
	waitFor(t, "the account's job to stop", func() bool {
		got, _ := st.GetDownloadJob(context.Background(), 1000, "j-a")
		return got.Status == "canceled"
	})
	time.Sleep(100 * time.Millisecond)
	if got, _ := st.GetDownloadJob(context.Background(), 1000, "j-b"); got.Status != "running" {
		t.Fatalf("the other account's job = %q, want still running", got.Status)
	}
}

func TestQueueStartsTheOldestJobWhateverItsKind(t *testing.T) {
	srv := hangingServer(t)
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 1, Tick: 20 * time.Millisecond}
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	q.NewUploader = func(int) (*Uploader, error) {
		return &Uploader{Client: &blockingUploadClient{}}, nil
	}

	// The upload is older than the download; scheduling downloads first would
	// let a busy download queue starve it forever. Both rows exist before the
	// scheduler starts, so the first pass decides the order.
	up := uploadJob(t, "a.mkv")
	up.ID = "u-old"
	up.UID = 2000
	up.Status = "queued"
	if err := st.PutUploadJob(context.Background(), up); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	queuedDownload(t, st, "j-new", 10)
	q.Start(ctx)
	waitFor(t, "the older upload to start", func() bool {
		got, err := st.GetUploadJob(context.Background(), 2000, "u-old")
		return err == nil && got.Status == "running"
	})
	time.Sleep(100 * time.Millisecond)
	if got, _ := st.GetDownloadJob(context.Background(), 1000, "j-new"); got.Status != "queued" {
		t.Fatalf("download status = %q, want it still queued behind the upload", got.Status)
	}
}

func TestQueueHonorsAPerUserCapAboveOne(t *testing.T) {
	srv := hangingServer(t)
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 2, PerUser: 2, Tick: 20 * time.Millisecond}
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}

	queuedDownload(t, st, "j1", 10)
	queuedDownload(t, st, "j2", 10)
	q.Start(ctx)
	waitFor(t, "both jobs of one user to run", func() bool {
		a, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
		b, _ := st.GetDownloadJob(context.Background(), 1000, "j2")
		return a.Status == "running" && b.Status == "running"
	})
}

func TestQueueServesUsersRoundRobin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "0123456789")
	}))
	defer srv.Close()
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 1, Tick: 20 * time.Millisecond}

	// User 1000 has a long queue; user 2000 queued one job later.
	for _, id := range []string{"a1", "a2", "a3"} {
		queuedDownload(t, st, id, 10)
	}
	time.Sleep(5 * time.Millisecond)
	dir := t.TempDir()
	if err := st.PutDownloadJob(context.Background(), store.DownloadJob{
		ID: "b1", UID: 2000, FileID: "f-b1", FileName: "b1.bin",
		DestDir: dir, DestPath: filepath.Join(dir, "b1.bin"), Size: 10, Status: "queued",
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var started []int
	q.NewDownloader = func(uid int) (*Downloader, error) {
		mu.Lock()
		started = append(started, uid)
		mu.Unlock()
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	q.Start(ctx)

	waitFor(t, "all four downloads to finish", func() bool {
		for _, tc := range []struct {
			uid int
			id  string
		}{{1000, "a1"}, {1000, "a2"}, {1000, "a3"}, {2000, "b1"}} {
			got, err := st.GetDownloadJob(context.Background(), tc.uid, tc.id)
			if err != nil || got.Status != "done" {
				return false
			}
		}
		return true
	})

	mu.Lock()
	defer mu.Unlock()
	if len(started) < 2 || started[0] != 1000 || started[1] != 2000 {
		t.Fatalf("start order = %v, want the second user served before the first user's second job", started)
	}
}

func queuedShareDownload(t *testing.T, st *store.Store, id string, size int64) store.DownloadJob {
	t.Helper()
	job := queuedDownload(t, st, id, size)
	job.SourceShareID = "VO1"
	job.SourceShareFileID = "sf-" + id
	job.SourceShareName = job.FileName
	job.SourceShareOwner = "alice"
	if err := st.PutDownloadJob(context.Background(), job); err != nil {
		t.Fatalf("put share job: %v", err)
	}
	return job
}

func TestQueueRecordsShareDownloadOnSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "0123456789")
	}))
	defer srv.Close()

	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	job := queuedShareDownload(t, st, "j1", 10)
	q.Notify()

	waitFor(t, "download to finish", func() bool {
		got, err := st.GetDownloadJob(context.Background(), 1000, "j1")
		return err == nil && got.Status == "done"
	})
	set, err := st.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VO1", FileID: "sf-j1"}})
	if err != nil || !set[store.ShareDownloadRef{ShareID: "VO1", FileID: "sf-j1"}] {
		t.Fatalf("history = %v err=%v", set, err)
	}
	rel, err := st.GetShareFileCopy(context.Background(), 1000, "VO1", "sf-j1")
	if err != nil || rel.CopyID != job.FileID {
		t.Fatalf("relation = %+v err=%v", rel, err)
	}
}

func TestQueueFailureDoesNotRecordShareDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink(srv.URL, 10)}, nil
	}
	queuedShareDownload(t, st, "j1", 10)
	q.Notify()

	waitFor(t, "download to fail", func() bool {
		got, err := st.GetDownloadJob(context.Background(), 1000, "j1")
		return err == nil && got.Status == "failed"
	})
	set, err := st.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VO1", FileID: "sf-j1"}})
	if err != nil || len(set) != 0 {
		t.Fatalf("history written on failure: %v err=%v", set, err)
	}
}

func TestQueuePauseDoesNotRecordShareDownload(t *testing.T) {
	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink("http://127.0.0.1:1", 10)}, nil
	}
	dir := t.TempDir()
	job := store.DownloadJob{
		ID: "j1", UID: 1000, FileID: "f-j1", FileName: "j1.bin",
		DestDir: dir, DestPath: filepath.Join(dir, "j1.bin"), Size: 10, Status: "paused",
		SourceShareID: "VO1", SourceShareFileID: "sf-j1", SourceShareName: "j1.bin",
	}
	if err := st.PutDownloadJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	q.Notify()
	time.Sleep(150 * time.Millisecond)
	set, err := st.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VO1", FileID: "sf-j1"}})
	if err != nil || len(set) != 0 {
		t.Fatalf("history written for a paused job: %v err=%v", set, err)
	}
}

func TestQueueDeletedJobDoesNotRecordShareDownload(t *testing.T) {
	q, st, _ := newQueue(t)
	q.NewDownloader = func(int) (*Downloader, error) {
		return &Downloader{Links: staticLink("http://127.0.0.1:1", 10)}, nil
	}
	job := queuedShareDownload(t, st, "j1", 10)
	if err := st.DeleteDownloadJob(context.Background(), 1000, job.ID); err != nil {
		t.Fatal(err)
	}
	q.Notify()
	time.Sleep(150 * time.Millisecond)
	set, err := st.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VO1", FileID: "sf-j1"}})
	if err != nil || len(set) != 0 {
		t.Fatalf("history written for a deleted job: %v err=%v", set, err)
	}
}

// A queue with no client provider (or a provider configured after a job is
// already visible) must fail the job cleanly rather than dereference a nil
// function in the scheduler worker.
func TestQueueWithoutClientProviderMarksDownloadFailed(t *testing.T) {
	st := openQueueStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := &Queue{Store: st, MaxGlobal: 1, Tick: 20 * time.Millisecond}
	q.Start(ctx)
	queuedDownload(t, st, "j1", 10)
	q.Notify()

	waitFor(t, "job to fail without a provider", func() bool {
		got, err := st.GetDownloadJob(context.Background(), 1000, "j1")
		return err == nil && got.Status == "failed"
	})
	got, _ := st.GetDownloadJob(context.Background(), 1000, "j1")
	if got.ErrorCode != "client_unavailable" {
		t.Fatalf("job = %+v", got)
	}
}
