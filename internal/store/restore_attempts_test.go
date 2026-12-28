package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func sampleRestoreAttempt() RestoreAttempt {
	return RestoreAttempt{
		ShareID:       "VO1",
		FileID:        "sf1",
		AccountID:     "acct-a",
		ShareFileName: "new.mp4",
		TargetName:    "my.mp4",
		Owner:         "alice",
		Size:          50,
		BeforeRoot:    []string{"f1", "old1"},
		BeforePack:    []string{"p1"},
	}
}

func TestCreateRestoreAttemptIsAtomicAndKeepsOriginalSnapshot(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	first := sampleRestoreAttempt()
	got, created, err := s.CreateRestoreAttempt(ctx, 1000, first)
	if err != nil || !created {
		t.Fatalf("first create: created=%v err=%v", created, err)
	}
	if len(got.BeforeRoot) != 2 || len(got.BeforePack) != 1 || got.ShareFileName != "new.mp4" {
		t.Fatalf("first attempt = %+v", got)
	}

	// A second attempt for the same share file must not overwrite the
	// original baseline; the existing row is returned for confirmation.
	second := sampleRestoreAttempt()
	second.AccountID = "acct-b"
	second.BeforeRoot = []string{"different"}
	again, created, err := s.CreateRestoreAttempt(ctx, 1000, second)
	if err != nil || created {
		t.Fatalf("second create: created=%v err=%v", created, err)
	}
	if again.AccountID != "acct-a" || len(again.BeforeRoot) != 2 || again.BeforeRoot[0] != "f1" {
		t.Fatalf("conflict returned %+v, want original row", again)
	}

	// Scoped to the owner.
	if _, err := s.GetRestoreAttempt(ctx, 1001, "VO1", "sf1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user get = %v, want ErrNotFound", err)
	}
}

func TestRestoreAttemptTaskIDAndConfirmTransaction(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if _, _, err := s.CreateRestoreAttempt(ctx, 1000, sampleRestoreAttempt()); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.SetRestoreAttemptTaskID(ctx, 1000, "VO1", "sf1", "task-1"); err != nil {
		t.Fatalf("set task: %v", err)
	}
	got, err := s.GetRestoreAttempt(ctx, 1000, "VO1", "sf1")
	if err != nil || got.TaskID != "task-1" {
		t.Fatalf("after set task: %+v err=%v", got, err)
	}

	copy := ShareFileCopy{
		ShareID: "VO1", FileID: "sf1", AccountID: "acct-a", CopyID: "df1",
		Name: "new.mp4", Owner: "alice",
	}
	if err := s.ConfirmRestoreAttempt(ctx, 1000, "VO1", "sf1", copy); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if _, err := s.GetRestoreAttempt(ctx, 1000, "VO1", "sf1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pending survived confirm: %v", err)
	}
	rel, err := s.GetShareFileCopy(ctx, 1000, "VO1", "sf1")
	if err != nil || rel.CopyID != "df1" || rel.AccountID != "acct-a" {
		t.Fatalf("relation = %+v err=%v", rel, err)
	}
}

func TestRestoreAttemptPersistsAcrossReopenAndDeletesByAccount(t *testing.T) {
	s, dir := newStore(t)
	ctx := context.Background()
	a := sampleRestoreAttempt()
	if _, _, err := s.CreateRestoreAttempt(ctx, 1000, a); err != nil {
		t.Fatalf("create: %v", err)
	}
	other := sampleRestoreAttempt()
	other.FileID = "sf2"
	other.AccountID = "acct-b"
	if _, _, err := s.CreateRestoreAttempt(ctx, 1000, other); err != nil {
		t.Fatalf("create other: %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	s2, err := Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })

	got, err := s2.GetRestoreAttempt(ctx, 1000, "VO1", "sf1")
	if err != nil || got.TargetName != "my.mp4" || len(got.BeforePack) != 1 {
		t.Fatalf("reopened = %+v err=%v", got, err)
	}
	if err := s2.DeleteRestoreAttemptsByAccount(ctx, 1000, "acct-a"); err != nil {
		t.Fatalf("delete by account: %v", err)
	}
	if _, err := s2.GetRestoreAttempt(ctx, 1000, "VO1", "sf1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted account attempt survived: %v", err)
	}
	if _, err := s2.GetRestoreAttempt(ctx, 1000, "VO1", "sf2"); err != nil {
		t.Fatalf("other account attempt gone: %v", err)
	}
}
