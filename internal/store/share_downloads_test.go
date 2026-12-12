package store

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestUpsertShareDownloadsIsIdempotent(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	ref := ShareDownloadRef{ShareID: "VO1", FileID: "sf1"}
	first := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	rec := ShareDownloadRecord{ShareID: "VO1", FileID: "sf1", Name: "a.mp4", Owner: "alice"}
	if err := s.UpsertShareDownloads(ctx, 1000, []ShareDownloadRecord{rec}, first); err != nil {
		t.Fatalf("first: %v", err)
	}
	second := first.Add(time.Hour)
	// A repeat download with no metadata must keep the first record's name and
	// owner and only move the last-downloaded stamp.
	if err := s.UpsertShareDownloads(ctx, 1000, []ShareDownloadRecord{
		{ShareID: "VO1", FileID: "sf1"},
	}, second); err != nil {
		t.Fatalf("second: %v", err)
	}
	var rows int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_downloads`).Scan(&rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 1 {
		t.Fatalf("rows = %d, want 1", rows)
	}
	var name, owner, firstAt, lastAt string
	if err := s.db.QueryRowContext(ctx, `
SELECT share_file_name, share_owner, first_downloaded_at, last_downloaded_at
FROM share_downloads WHERE uid = ? AND share_id = ? AND share_file_id = ?`,
		1000, "VO1", "sf1").Scan(&name, &owner, &firstAt, &lastAt); err != nil {
		t.Fatalf("read: %v", err)
	}
	if name != "a.mp4" || owner != "alice" {
		t.Fatalf("metadata = %q/%q", name, owner)
	}
	if parseTime(firstAt) != parseTime(formatTime(first)) {
		t.Fatalf("first_downloaded_at = %q, want %q", firstAt, formatTime(first))
	}
	if parseTime(lastAt) != parseTime(formatTime(second)) {
		t.Fatalf("last_downloaded_at = %q, want %q", lastAt, formatTime(second))
	}
	if !hasShareDownload(t, s, ctx, 1000, ref) {
		t.Fatal("history row missing")
	}
}

// hasShareDownload is the test's read of ShareDownloadsSet for one ref.
func hasShareDownload(t *testing.T, s *Store, ctx context.Context, uid int, refs ...ShareDownloadRef) bool {
	t.Helper()
	set, err := s.ShareDownloadsSet(ctx, uid, refs)
	if err != nil {
		t.Fatalf("ShareDownloadsSet: %v", err)
	}
	for _, ref := range refs {
		if !set[ref] {
			return false
		}
	}
	return true
}

func TestDownloadedCopyIDsJoinsRelationAndHistory(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	for _, c := range []ShareFileCopy{
		{ShareID: "VO1", FileID: "sf1", AccountID: "acct-a", CopyID: "df1"},
		{ShareID: "VO1", FileID: "sf2", AccountID: "acct-a", CopyID: "df2"},
	} {
		if err := s.PutShareFileCopy(ctx, 1000, c); err != nil {
			t.Fatalf("put: %v", err)
		}
	}
	if err := s.UpsertShareDownloads(ctx, 1000, []ShareDownloadRecord{
		{ShareID: "VO1", FileID: "sf1", Name: "a.mp4"},
	}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}
	got, err := s.DownloadedCopyIDs(ctx, 1000, []string{"df1", "df2", "df-none"})
	if err != nil {
		t.Fatalf("downloaded ids: %v", err)
	}
	if !got["df1"] || got["df2"] || got["df-none"] {
		t.Fatalf("downloaded ids = %+v", got)
	}
}

func TestShareDownloadsAreScopedToUser(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	ref := ShareDownloadRef{ShareID: "VO1", FileID: "sf1"}
	if err := s.UpsertShareDownloads(ctx, 1000, []ShareDownloadRecord{
		{ShareID: "VO1", FileID: "sf1", Name: "a.mp4"},
	}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}
	set, err := s.ShareDownloadsSet(ctx, 1001, []ShareDownloadRef{ref})
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if len(set) != 0 {
		t.Fatalf("other user history = %+v", set)
	}
	if err := s.DeleteShareDownloads(ctx, 1001, []ShareDownloadRef{ref}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !hasShareDownload(t, s, ctx, 1000, ref) {
		t.Fatal("deleting another user's ref removed the row")
	}
}

func TestUpgradeDoesNotBackfillRelationsOrHistory(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/pikpak.db"
	keyPath := dir + "/secret.key"

	// Build the database as the previous release left it: every migration but
	// the last, plus data that could tempt a backfill.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		t.Fatalf("schema_migrations: %v", err)
	}
	for i, m := range migrations[:len(migrations)-1] {
		if _, err := db.Exec(m); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`,
			i+1, "2026-01-01"); err != nil {
			t.Fatalf("record migration %d: %v", i+1, err)
		}
	}
	if _, err := db.Exec(`
INSERT INTO pikpak_accounts(id, uid, display_name, status, bound_at, updated_at)
VALUES('acct-a', 1000, 'A', 'active', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	if _, err := db.Exec(`
INSERT INTO download_jobs(id, uid, account_id, file_id, file_name, dest_dir, dest_path,
  size, downloaded, status, created_at, updated_at)
VALUES('job-old', 1000, 'acct-a', 'df1', 'a.mp4', '/vol1/dl', '/vol1/dl/a.mp4',
  10, 10, 'done', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("seed job: %v", err)
	}
	if _, err := db.Exec(`
INSERT INTO video_favorites(uid, share_id, file_id, name, owner, created_at,
  restored_file_id, restored_account_id)
VALUES(1000, 'VO1', 'sf1', 'a.mp4', 'alice', '2026-01-01T00:00:00Z', 'df1', 'acct-a')`); err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}

	// Opening runs the last migration only; it must create empty tables and
	// read the old rows without guessing relations or history from them.
	s, err := Open(dbPath, keyPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()

	var copies, downloads int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_file_copies`).Scan(&copies); err != nil {
		t.Fatalf("count copies: %v", err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_downloads`).Scan(&downloads); err != nil {
		t.Fatalf("count downloads: %v", err)
	}
	if copies != 0 || downloads != 0 {
		t.Fatalf("backfilled copies=%d downloads=%d", copies, downloads)
	}
	job, err := s.GetDownloadJob(ctx, 1000, "job-old")
	if err != nil {
		t.Fatalf("old job: %v", err)
	}
	if job.SourceShareID != "" || job.SourceShareFileID != "" {
		t.Fatalf("old job got a source: %+v", job)
	}
	favs, err := s.ListVideoFavorites(ctx, 1000)
	if err != nil {
		t.Fatalf("old favorites: %v", err)
	}
	if len(favs) != 1 {
		t.Fatalf("favorites = %d, want 1", len(favs))
	}
}

func TestCompleteDownloadJobRecordsHistoryAndRelation(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	job := DownloadJob{
		ID: "j1", UID: 1000, AccountID: "acct-a", FileID: "df1", FileName: "a.mp4",
		DestDir: "/vol1/dl", DestPath: "/vol1/dl/a.mp4", Size: 10, Status: "queued",
		SourceShareID: "VO1", SourceShareFileID: "sf1",
		SourceShareName: "a.mp4", SourceShareOwner: "alice",
	}
	if err := s.PutDownloadJob(ctx, job); err != nil {
		t.Fatalf("put: %v", err)
	}
	if ok, err := s.StartDownloadJob(ctx, 1000, "j1"); err != nil || !ok {
		t.Fatalf("start = %v %v", ok, err)
	}
	job.Status = "running"
	ok, err := s.CompleteDownloadJob(ctx, job)
	if err != nil || !ok {
		t.Fatalf("complete = %v %v", ok, err)
	}
	got, err := s.GetDownloadJob(ctx, 1000, "j1")
	if err != nil || got.Status != "done" || got.Downloaded != 10 {
		t.Fatalf("job = %+v err=%v", got, err)
	}
	if !hasShareDownload(t, s, ctx, 1000, ShareDownloadRef{ShareID: "VO1", FileID: "sf1"}) {
		t.Fatal("history missing")
	}
	rel, err := s.GetShareFileCopy(ctx, 1000, "VO1", "sf1")
	if err != nil || rel.AccountID != "acct-a" || rel.CopyID != "df1" || rel.Name != "a.mp4" || rel.Owner != "alice" {
		t.Fatalf("relation = %+v err=%v", rel, err)
	}
}

func TestCompleteDownloadJobWithoutSourceWritesNothing(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	job := DownloadJob{
		ID: "j1", UID: 1000, AccountID: "acct-a", FileID: "df1", FileName: "a.mp4",
		DestDir: "/vol1/dl", DestPath: "/vol1/dl/a.mp4", Size: 10, Status: "queued",
	}
	if err := s.PutDownloadJob(ctx, job); err != nil {
		t.Fatalf("put: %v", err)
	}
	job.Status = "running"
	if ok, err := s.CompleteDownloadJob(ctx, job); err != nil || !ok {
		t.Fatalf("complete = %v %v", ok, err)
	}
	var history, copies int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_downloads`).Scan(&history)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_file_copies`).Scan(&copies)
	if history != 0 || copies != 0 {
		t.Fatalf("wrote history=%d copies=%d for a non-share download", history, copies)
	}
}

func TestCompleteDownloadJobAfterDeleteWritesNothing(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	job := DownloadJob{
		ID: "j1", UID: 1000, AccountID: "acct-a", FileID: "df1", FileName: "a.mp4",
		DestDir: "/vol1/dl", DestPath: "/vol1/dl/a.mp4", Size: 10, Status: "running",
		SourceShareID: "VO1", SourceShareFileID: "sf1",
	}
	if err := s.PutDownloadJob(ctx, job); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := s.DeleteDownloadJob(ctx, 1000, "j1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	ok, err := s.CompleteDownloadJob(ctx, job)
	if err != nil || ok {
		t.Fatalf("complete = %v %v", ok, err)
	}
	var history, copies int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_downloads`).Scan(&history)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_file_copies`).Scan(&copies)
	if history != 0 || copies != 0 {
		t.Fatalf("wrote rows for a deleted job: history=%d copies=%d", history, copies)
	}
}

func TestCompleteDownloadJobIsIdempotent(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	job := DownloadJob{
		ID: "j1", UID: 1000, AccountID: "acct-a", FileID: "df1", FileName: "a.mp4",
		DestDir: "/vol1/dl", DestPath: "/vol1/dl/a.mp4", Size: 10, Status: "running",
		SourceShareID: "VO1", SourceShareFileID: "sf1", SourceShareName: "a.mp4",
	}
	if err := s.PutDownloadJob(ctx, job); err != nil {
		t.Fatalf("put: %v", err)
	}
	for i := 0; i < 2; i++ {
		if ok, err := s.CompleteDownloadJob(ctx, job); err != nil || !ok {
			t.Fatalf("complete %d = %v %v", i, ok, err)
		}
	}
	var history, copies int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_downloads`).Scan(&history)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_file_copies`).Scan(&copies)
	if history != 1 || copies != 1 {
		t.Fatalf("history=%d copies=%d, want one each", history, copies)
	}
}
