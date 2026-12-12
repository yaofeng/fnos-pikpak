package store

import (
	"context"
	"testing"
	"time"
)

func TestPutShareFileCopyUpdatesOneRow(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	first := ShareFileCopy{
		ShareID: "VO1", FileID: "sf1", AccountID: "acct-a", CopyID: "df1",
		Name: "a.mp4", Owner: "alice",
	}
	if err := s.PutShareFileCopy(ctx, 1000, first); err != nil {
		t.Fatalf("put first: %v", err)
	}
	got, err := s.GetShareFileCopy(ctx, 1000, "VO1", "sf1")
	if err != nil {
		t.Fatalf("get first: %v", err)
	}
	if got.AccountID != "acct-a" || got.CopyID != "df1" || got.Name != "a.mp4" || got.Owner != "alice" {
		t.Fatalf("first row = %+v", got)
	}
	created := got.CreatedAt

	// The same share file restored again on another account replaces the row
	// instead of adding a second one: one share file has one current copy.
	time.Sleep(2 * time.Millisecond)
	second := ShareFileCopy{
		ShareID: "VO1", FileID: "sf1", AccountID: "acct-b", CopyID: "df2",
		Name: "", Owner: "",
	}
	if err := s.PutShareFileCopy(ctx, 1000, second); err != nil {
		t.Fatalf("put second: %v", err)
	}
	var rows int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_file_copies`).Scan(&rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 1 {
		t.Fatalf("rows = %d, want 1", rows)
	}
	got, err = s.GetShareFileCopy(ctx, 1000, "VO1", "sf1")
	if err != nil {
		t.Fatalf("get second: %v", err)
	}
	if got.AccountID != "acct-b" || got.CopyID != "df2" {
		t.Fatalf("second row = %+v", got)
	}
	// Empty metadata in the update must not erase what was learned before.
	if got.Name != "a.mp4" || got.Owner != "alice" {
		t.Fatalf("metadata overwritten: %+v", got)
	}
	if !got.CreatedAt.Equal(created) {
		t.Fatalf("created_at = %v, want %v", got.CreatedAt, created)
	}
	if !got.UpdatedAt.After(created) {
		t.Fatalf("updated_at = %v, want after %v", got.UpdatedAt, created)
	}
}

func TestShareFileCopiesAreScopedToUser(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	c := ShareFileCopy{ShareID: "VO1", FileID: "sf1", AccountID: "acct-a", CopyID: "df1"}
	if err := s.PutShareFileCopy(ctx, 1000, c); err != nil {
		t.Fatalf("put: %v", err)
	}
	if _, err := s.GetShareFileCopy(ctx, 1001, "VO1", "sf1"); err != ErrNotFound {
		t.Fatalf("other user get = %v, want ErrNotFound", err)
	}
	refs := []ShareDownloadRef{{ShareID: "VO1", FileID: "sf1"}}
	got, err := s.ShareFileCopies(ctx, 1001, refs)
	if err != nil {
		t.Fatalf("copies: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("other user copies = %+v", got)
	}
}

func TestDeleteShareFileCopiesByCopiesMatchesAccount(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	for _, c := range []ShareFileCopy{
		{ShareID: "VO1", FileID: "sf1", AccountID: "acct-a", CopyID: "df1"},
		{ShareID: "VO1", FileID: "sf2", AccountID: "acct-b", CopyID: "df2"},
	} {
		if err := s.PutShareFileCopy(ctx, 1000, c); err != nil {
			t.Fatalf("put: %v", err)
		}
	}
	if err := s.DeleteShareFileCopiesByCopies(ctx, 1000, "acct-a", []string{"df1"}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.GetShareFileCopy(ctx, 1000, "VO1", "sf1"); err != ErrNotFound {
		t.Fatalf("deleted row still there: %v", err)
	}
	if _, err := s.GetShareFileCopy(ctx, 1000, "VO1", "sf2"); err != nil {
		t.Fatalf("other account row gone: %v", err)
	}
}

func TestDeleteShareFileCopiesByAccount(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	for _, c := range []ShareFileCopy{
		{ShareID: "VO1", FileID: "sf1", AccountID: "acct-a", CopyID: "df1"},
		{ShareID: "VO1", FileID: "sf2", AccountID: "acct-b", CopyID: "df2"},
	} {
		if err := s.PutShareFileCopy(ctx, 1000, c); err != nil {
			t.Fatalf("put: %v", err)
		}
	}
	if err := s.UpsertShareDownloads(ctx, 1000, []ShareDownloadRecord{
		{ShareID: "VO1", FileID: "sf1", Name: "a.mp4", Owner: "alice"},
	}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}
	if err := s.DeleteShareFileCopiesByAccount(ctx, 1000, "acct-a"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.GetShareFileCopy(ctx, 1000, "VO1", "sf1"); err != ErrNotFound {
		t.Fatalf("account row still there: %v", err)
	}
	if _, err := s.GetShareFileCopy(ctx, 1000, "VO1", "sf2"); err != nil {
		t.Fatalf("other account row gone: %v", err)
	}
	// Unbinding an account removes access to the copies, not the memory that
	// the share file was downloaded once.
	set, err := s.ShareDownloadsSet(ctx, 1000, []ShareDownloadRef{{ShareID: "VO1", FileID: "sf1"}})
	if err != nil {
		t.Fatalf("history set: %v", err)
	}
	if !set[ShareDownloadRef{ShareID: "VO1", FileID: "sf1"}] {
		t.Fatal("history row was deleted with the account")
	}
}

func TestShareFileCopiesByCopyIDs(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.PutShareFileCopy(ctx, 1000, ShareFileCopy{
		ShareID: "VO1", FileID: "sf1", AccountID: "acct-a", CopyID: "df1",
	}); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := s.ShareFileCopiesByCopyIDs(ctx, 1000, []string{"df1", "df-missing"})
	if err != nil {
		t.Fatalf("by copy ids: %v", err)
	}
	if len(got) != 1 || got["df1"].FileID != "sf1" || got["df1"].ShareID != "VO1" {
		t.Fatalf("by copy ids = %+v", got)
	}
}
