package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func videoFav(shareID, fileID, name string, size int64) VideoFavorite {
	return VideoFavorite{
		ShareID: shareID, FileID: fileID, Name: name, Size: size,
		Owner: "alice", ShareTitle: "资料",
	}
}

func TestVideoFavoritesSealThePassCode(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	fav := videoFav("VOabc123", "sf2", "a.mp4", 9)
	fav.PassCode = "7f3a"
	got, err := s.AddVideoFavorite(ctx, 1000, fav)
	if err != nil {
		t.Fatalf("AddVideoFavorite: %v", err)
	}
	if got.ID == 0 || got.Name != "a.mp4" || got.Owner != "alice" {
		t.Fatalf("favorite = %+v", got)
	}

	list, err := s.ListVideoFavorites(ctx, 1000)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	if list[0].PassCode != "" {
		t.Fatal("the list leaked the pass code")
	}

	one, err := s.GetVideoFavorite(ctx, 1000, got.ID)
	if err != nil || one.PassCode != "7f3a" {
		t.Fatalf("get = %+v err=%v", one, err)
	}
}

func TestVideoFavoritesUpsertKeepsTheOldCode(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	fav := videoFav("VOabc123", "sf2", "a.mp4", 9)
	fav.PassCode = "7f3a"
	first, err := s.AddVideoFavorite(ctx, 1000, fav)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	again, err := s.AddVideoFavorite(ctx, 1000, videoFav("VOabc123", "sf2", "a.mp4", 9))
	if err != nil {
		t.Fatalf("add again: %v", err)
	}
	if again.ID != first.ID {
		t.Fatalf("ids %d then %d", first.ID, again.ID)
	}
	one, err := s.GetVideoFavorite(ctx, 1000, first.ID)
	if err != nil || one.PassCode != "7f3a" {
		t.Fatalf("the code was erased: %+v err=%v", one, err)
	}
}

func TestVideoFavoritesArePerUser(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	got, err := s.AddVideoFavorite(ctx, 1000, videoFav("VOabc123", "sf2", "a.mp4", 9))
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := s.GetVideoFavorite(ctx, 2000, got.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's get: %v", err)
	}
	list, err := s.ListVideoFavorites(ctx, 2000)
	if err != nil || len(list) != 0 {
		t.Fatalf("other user's list = %+v err=%v", list, err)
	}
	if err := s.DeleteVideoFavorite(ctx, 2000, got.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's delete: %v", err)
	}
}

func TestVideoFavoriteRenameIsDisplayOnly(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	got, err := s.AddVideoFavorite(ctx, 1000, videoFav("VOabc123", "sf2", "a.mp4", 9))
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	renamed, err := s.RenameVideoFavorite(ctx, 1000, got.ID, "我的片单")
	if err != nil || renamed.DisplayName != "我的片单" || renamed.Name != "a.mp4" {
		t.Fatalf("rename = %+v err=%v", renamed, err)
	}
	if _, err := s.RenameVideoFavorite(ctx, 2000, got.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's rename: %v", err)
	}
	cleared, err := s.RenameVideoFavorite(ctx, 1000, got.ID, "")
	if err != nil || cleared.DisplayName != "" {
		t.Fatalf("clear = %+v err=%v", cleared, err)
	}
}

func TestVideoFavoriteRefreshKeepsMetadataTheShareOmits(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	first, err := s.AddVideoFavorite(ctx, 1000, videoFav("VOabc123", "sf2", "a.mp4", 4096))
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// The prepare worker refreshes the row from share metadata; a share that
	// stops reporting the owner, title or size must not blank what we saved.
	again, err := s.AddVideoFavorite(ctx, 1000, VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "a.mp4",
	})
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if again.ID != first.ID {
		t.Fatalf("ids %d then %d", first.ID, again.ID)
	}
	if again.Owner != "alice" || again.ShareTitle != "资料" || again.Size != 4096 {
		t.Fatalf("refresh blanked metadata: %+v", again)
	}
}

func TestVideoFavoriteGroupsMoveAndRename(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	aliceFav, err := s.AddVideoFavorite(ctx, 1000, videoFav("VOabc123", "sf2", "a.mp4", 9))
	if err != nil {
		t.Fatalf("add alice: %v", err)
	}
	bob := videoFav("VOabc123", "sf3", "b.mp4", 9)
	bob.Owner = "bob"
	bobFav, err := s.AddVideoFavorite(ctx, 1000, bob)
	if err != nil {
		t.Fatalf("add bob: %v", err)
	}

	moved, err := s.MoveVideoFavoriteGroup(ctx, 1000, aliceFav.ID, "我的功夫片")
	if err != nil || moved.GroupLabel != "我的功夫片" {
		t.Fatalf("move = %+v err=%v", moved, err)
	}
	if _, err := s.MoveVideoFavoriteGroup(ctx, 2000, aliceFav.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's move: %v", err)
	}

	n, err := s.RenameVideoGroup(ctx, 1000, "label:bob", "朋友分享")
	if err != nil || n != 1 {
		t.Fatalf("rename group = %d err=%v", n, err)
	}
	list, err := s.ListVideoFavorites(ctx, 1000)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	byID := map[int64]VideoFavorite{}
	for _, f := range list {
		byID[f.ID] = f
	}
	if byID[aliceFav.ID].GroupLabel != "我的功夫片" {
		t.Fatalf("alice after rename = %+v", byID[aliceFav.ID])
	}
	if byID[bobFav.ID].GroupLabel != "朋友分享" {
		t.Fatalf("bob after rename = %+v", byID[bobFav.ID])
	}
}

// A group is identified by the name it shows: a video whose sharing user is
// bob and a video the user filed under the local label "bob" are one group,
// so renaming or dropping into it addresses both.
func TestVideoFavoriteSameGroupNameIsOneGroup(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	byOwner, err := s.AddVideoFavorite(ctx, 1000, videoFav("VOabc123", "sf2", "a.mp4", 9))
	if err != nil {
		t.Fatalf("add by owner: %v", err)
	}
	labelled := videoFav("VOabc123", "sf3", "b.mp4", 9)
	labelled.Owner = "alice"
	labelled.GroupLabel = "alice"
	byLabel, err := s.AddVideoFavorite(ctx, 1000, labelled)
	if err != nil {
		t.Fatalf("add by label: %v", err)
	}

	n, err := s.RenameVideoGroup(ctx, 1000, "label:alice", "朋友分享")
	if err != nil || n != 2 {
		t.Fatalf("rename group = %d err=%v, want both videos", n, err)
	}
	list, err := s.ListVideoFavorites(ctx, 1000)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	for _, f := range list {
		if f.GroupLabel != "朋友分享" {
			t.Fatalf("video %d kept group %q", f.ID, f.GroupLabel)
		}
	}
	if VideoGroupKey(VideoFavorite{Owner: "alice"}) != "label:alice" {
		t.Fatalf("owner key = %q", VideoGroupKey(VideoFavorite{Owner: "alice"}))
	}
	if VideoGroupKey(VideoFavorite{GroupLabel: "alice", Owner: "bob"}) != "label:alice" {
		t.Fatal("the local label must decide the group")
	}
	if byOwner.ID == byLabel.ID {
		t.Fatal("the fixtures collapsed into one row")
	}
}

func TestVideoFavoriteNoLongerPersistsRestoredIDs(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	// A row written by the previous release still carries the old columns;
	// they are read by SQL but never surfaced again.
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO video_favorites(uid, share_id, file_id, name, owner, created_at,
  restored_file_id, restored_account_id)
VALUES(1000, 'VO1', 'sf1', 'a.mp4', 'alice', '2026-01-01T00:00:00Z', 'df1', 'acct-a')`); err != nil {
		t.Fatalf("seed legacy favorite: %v", err)
	}

	list, err := s.ListVideoFavorites(ctx, 1000)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("list = %d rows", len(list))
	}
	one, err := s.GetVideoFavorite(ctx, 1000, list[0].ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	added, err := s.AddVideoFavorite(ctx, 1000, videoFav("VO2", "sf2", "b.mp4", 10))
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	renamed, err := s.RenameVideoFavorite(ctx, 1000, added.ID, "b-new.mp4")
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	moved, err := s.MoveVideoFavoriteGroup(ctx, 1000, added.ID, "分组")
	if err != nil {
		t.Fatalf("move: %v", err)
	}

	for name, fav := range map[string]VideoFavorite{
		"list": list[0], "get": one, "add": added, "rename": renamed, "move": moved,
	} {
		raw, err := json.Marshal(fav)
		if err != nil {
			t.Fatalf("%s marshal: %v", name, err)
		}
		for _, key := range []string{"restored_file_id", "restored_account_id"} {
			if strings.Contains(string(raw), key) {
				t.Fatalf("%s still serializes %s: %s", name, key, raw)
			}
		}
	}
}
