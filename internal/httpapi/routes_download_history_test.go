package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

func markBody(downloaded bool, items string) string {
	flag := "false"
	if downloaded {
		flag = "true"
	}
	return `{"downloaded":` + flag + `,"items":[` + items + `]}`
}

func TestMarkDownloadedByShareIdentity(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	rec, body := postJSON(t, h, "/api/download-history/mark", "1000",
		markBody(true, `{"share_id":"VO1","file_id":"sf1","name":"a.mp4","owner":"alice"}`))
	if rec.Code != http.StatusOK || body["updated"] != float64(1) {
		t.Fatalf("mark = %d %v", rec.Code, body)
	}
	set, err := deps.Store.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VO1", FileID: "sf1"}})
	if err != nil || len(set) != 1 {
		t.Fatalf("history = %v err=%v", set, err)
	}
}

func TestMarkDownloadedByCopyFileID(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	seedCopyRelation(t, deps, testAccountID(1000), "df1")

	rec, body := postJSON(t, h, "/api/download-history/mark", "1000",
		markBody(true, `{"copy_file_id":"df1"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("mark = %d %v", rec.Code, body)
	}
	// The share identity comes from the relation, not from the caller.
	set, err := deps.Store.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VOabc123", FileID: "sf-df1"}})
	if err != nil || len(set) != 1 {
		t.Fatalf("history = %v err=%v", set, err)
	}
}

func TestMarkNotDownloadedByCopyKeepsRelation(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	seedCopyRelation(t, deps, testAccountID(1000), "df1")
	if err := deps.Store.UpsertShareDownloads(t.Context(), 1000, []store.ShareDownloadRecord{
		{ShareID: "VOabc123", FileID: "sf-df1", Name: "new.mp4"},
	}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}

	rec, body := postJSON(t, h, "/api/download-history/mark", "1000",
		markBody(false, `{"copy_file_id":"df1"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("mark = %d %v", rec.Code, body)
	}
	if _, err := deps.Store.GetShareFileCopy(context.Background(), 1000, "VOabc123", "sf-df1"); err != nil {
		t.Fatalf("relation deleted by unmark: %v", err)
	}
	set, err := deps.Store.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VOabc123", FileID: "sf-df1"}})
	if err != nil || len(set) != 0 {
		t.Fatalf("history survived unmark: %v err=%v", set, err)
	}
}

func TestMarkCopyWithoutRelationRejected(t *testing.T) {
	_, h, _ := newVideoEnv(t, nil)
	rec, body := postJSON(t, h, "/api/download-history/mark", "1000",
		markBody(true, `{"copy_file_id":"df-unknown"}`))
	if rec.Code != http.StatusBadRequest || errCode(body) != "bad_item" {
		t.Fatalf("mark = %d %v", rec.Code, body)
	}
}

func TestMarkDownloadedIsIdempotent(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	for i := 0; i < 2; i++ {
		rec, body := postJSON(t, h, "/api/download-history/mark", "1000",
			markBody(true, `{"share_id":"VO1","file_id":"sf1","name":"a.mp4"}`))
		if rec.Code != http.StatusOK || body["updated"] != float64(1) {
			t.Fatalf("mark %d = %d %v", i, rec.Code, body)
		}
	}
	var rows int
	if err := deps.Store.ShareDownloadsCount(t.Context(), &rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 1 {
		t.Fatalf("rows = %d, want 1", rows)
	}
}

func TestManualUnmarkIsNotABlacklist(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	seedCopyRelation(t, deps, testAccountID(1000), "df1")
	postJSON(t, h, "/api/download-history/mark", "1000", markBody(false, `{"copy_file_id":"df1"}`))

	// A later successful download records the history again.
	job := store.DownloadJob{
		ID: "j1", UID: 1000, AccountID: testAccountID(1000), FileID: "df1", FileName: "new.mp4",
		DestDir: "/vol1/dl", DestPath: "/vol1/dl/new.mp4", Size: 50, Status: "running",
		SourceShareID: "VOabc123", SourceShareFileID: "sf-df1", SourceShareName: "new.mp4",
	}
	if err := deps.Store.PutDownloadJob(t.Context(), job); err != nil {
		t.Fatalf("put job: %v", err)
	}
	if ok, err := deps.Store.CompleteDownloadJob(t.Context(), job); err != nil || !ok {
		t.Fatalf("complete = %v %v", ok, err)
	}
	set, err := deps.Store.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VOabc123", FileID: "sf-df1"}})
	if err != nil || len(set) != 1 {
		t.Fatalf("history not restored by a download: %v err=%v", set, err)
	}
}

func TestMarkDownloadedIsScopedToUser(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	postJSON(t, h, "/api/download-history/mark", "1000",
		markBody(true, `{"share_id":"VO1","file_id":"sf1","name":"a.mp4"}`))
	set, err := deps.Store.ShareDownloadsSet(context.Background(), 1001,
		[]store.ShareDownloadRef{{ShareID: "VO1", FileID: "sf1"}})
	if err != nil || len(set) != 0 {
		t.Fatalf("other user history = %v err=%v", set, err)
	}
}
