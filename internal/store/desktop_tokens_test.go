package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDesktopTokensCreateListGetAndHashLookup(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	first := DesktopToken{ID: "aaaaaaaaaaaaaaaa", UID: 1000, Name: "MacBook", Scope: "full", CreatedAt: now, ExpiresAt: now.Add(90 * 24 * time.Hour)}
	second := DesktopToken{ID: "bbbbbbbbbbbbbbbb", UID: 1000, Name: "Windows", Scope: "full", CreatedAt: now.Add(time.Minute), ExpiresAt: now.Add(90 * 24 * time.Hour)}
	if err := s.CreateDesktopToken(ctx, first, "hash-1"); err != nil {
		t.Fatalf("create first: %v", err)
	}
	if err := s.CreateDesktopToken(ctx, second, "hash-2"); err != nil {
		t.Fatalf("create second: %v", err)
	}
	list, err := s.ListDesktopTokens(ctx, 1000)
	if err != nil || len(list) != 2 || list[0].ID != second.ID {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	got, err := s.GetDesktopToken(ctx, 1000, first.ID)
	if err != nil || got.Name != "MacBook" || got.Scope != "full" {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	if _, err := s.GetDesktopToken(ctx, 1001, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other uid err=%v", err)
	}
	byHash, err := s.FindDesktopTokenByHash(ctx, "hash-2")
	if err != nil || byHash.ID != second.ID || byHash.UID != 1000 {
		t.Fatalf("byHash=%+v err=%v", byHash, err)
	}
	if _, err := s.FindDesktopTokenByHash(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing hash err=%v", err)
	}
}

func TestDesktopTokensRevokeRotateAndTouch(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	first := DesktopToken{ID: "aaaaaaaaaaaaaaaa", UID: 1000, Name: "MacBook", Scope: "full", CreatedAt: now, ExpiresAt: now.Add(90 * 24 * time.Hour)}
	if err := s.CreateDesktopToken(ctx, first, "hash-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchDesktopToken(ctx, first.ID, now.Add(time.Minute), "192.168.1.5", "ua-1"); err != nil {
		t.Fatal(err)
	}
	touched, _ := s.GetDesktopToken(ctx, 1000, first.ID)
	if !touched.LastUsedAt.Equal(now.Add(time.Minute)) || touched.LastUsedIP != "192.168.1.5" || touched.LastUsedUA != "ua-1" {
		t.Fatalf("touched=%+v", touched)
	}
	if err := s.RevokeDesktopToken(ctx, 1001, first.ID, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other uid revoke err=%v", err)
	}
	if err := s.RevokeDesktopToken(ctx, 1000, first.ID, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListDesktopTokens(ctx, 1000)
	if len(list) != 0 {
		t.Fatalf("revoked token still listed: %+v", list)
	}
	revoked, err := s.FindDesktopTokenByHash(ctx, "hash-1")
	if err != nil || revoked.RevokedAt.IsZero() {
		t.Fatalf("revoked by hash=%+v err=%v", revoked, err)
	}

	second := DesktopToken{ID: "cccccccccccccccc", UID: 1000, Name: "Windows", Scope: "full", CreatedAt: now, ExpiresAt: now.Add(90 * 24 * time.Hour)}
	if err := s.CreateDesktopToken(ctx, second, "hash-2"); err != nil {
		t.Fatal(err)
	}
	rotated, err := s.RotateDesktopToken(ctx, 1000, second.ID, "dddddddddddddddd", "hash-3", now.Add(time.Hour), now.Add(90*24*time.Hour))
	if err != nil || rotated.ID != "dddddddddddddddd" || rotated.Name != "Windows" || rotated.ExpiresAt.IsZero() {
		t.Fatalf("rotated=%+v err=%v", rotated, err)
	}
	oldRow, err := s.FindDesktopTokenByHash(ctx, "hash-2")
	if err != nil || oldRow.RevokedAt.IsZero() {
		t.Fatalf("old row=%+v err=%v", oldRow, err)
	}
	if _, err := s.FindDesktopTokenByHash(ctx, "hash-3"); err != nil {
		t.Fatalf("new hash lookup: %v", err)
	}
	if _, err := s.RotateDesktopToken(ctx, 1000, "missing", "eeeeeeeeeeeeeeee", "hash-4", now, now.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rotate missing err=%v", err)
	}
}
