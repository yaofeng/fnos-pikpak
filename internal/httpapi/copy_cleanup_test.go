package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

func seedCopyRelation(t *testing.T, deps Deps, accountID, copyID string) {
	t.Helper()
	if err := deps.Store.PutShareFileCopy(t.Context(), 1000, store.ShareFileCopy{
		ShareID: "VOabc123", FileID: "sf-" + copyID, AccountID: accountID, CopyID: copyID,
		Name: "new.mp4", Owner: "张三",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}
}

// Moving a copy to the trash keeps its relation: restoring it later brings the
// badge back.
func TestTrashKeepsShareFileCopyRelation(t *testing.T) {
	srv := opsServer(t, "PHASE_TYPE_COMPLETE", nil)
	defer srv.Close()
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)
	seedCopyRelation(t, deps, testAccountID(1000), "df1")

	rec, body := postJSON(t, h, "/api/files/trash", "1000", `{"ids":["df1"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("trash = %d %v", rec.Code, body)
	}
	if _, err := deps.Store.GetShareFileCopy(context.Background(), 1000, "VOabc123", "sf-df1"); err != nil {
		t.Fatalf("trash removed the relation: %v", err)
	}
}

// Permanent delete removes the relation but keeps the download history.
func TestPermanentDeleteRemovesRelationButKeepsHistory(t *testing.T) {
	srv := opsServer(t, "PHASE_TYPE_COMPLETE", nil)
	defer srv.Close()
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)
	seedCopyRelation(t, deps, testAccountID(1000), "df1")
	if err := deps.Store.UpsertShareDownloads(t.Context(), 1000, []store.ShareDownloadRecord{{
		ShareID: "VOabc123", FileID: "sf-df1", Name: "new.mp4", Owner: "张三",
	}}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}

	rec, body := postJSON(t, h, "/api/files/delete", "1000", `{"ids":["df1"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %v", rec.Code, body)
	}
	if _, err := deps.Store.GetShareFileCopy(context.Background(), 1000, "VOabc123", "sf-df1"); err != store.ErrNotFound {
		t.Fatalf("relation survived permanent delete: %v", err)
	}
	set, err := deps.Store.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VOabc123", FileID: "sf-df1"}})
	if err != nil || len(set) != 1 {
		t.Fatalf("history = %v err=%v", set, err)
	}
}

// A delete task still running at the deadline is pending; nothing is deleted
// yet, so the relation stays and the next 完整播放 self-heals.
func TestPendingDeleteKeepsRelation(t *testing.T) {
	oldTimeout, oldInterval := batchWaitTimeout, taskPollInterval
	batchWaitTimeout, taskPollInterval = 50*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { batchWaitTimeout, taskPollInterval = oldTimeout, oldInterval })

	srv := opsServer(t, "PHASE_TYPE_RUNNING", nil)
	defer srv.Close()
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)
	seedCopyRelation(t, deps, testAccountID(1000), "df1")

	rec, body := postJSON(t, h, "/api/files/delete", "1000", `{"ids":["df1"]}`)
	if rec.Code != http.StatusOK || body["pending"] != true {
		t.Fatalf("delete = %d %v", rec.Code, body)
	}
	if _, err := deps.Store.GetShareFileCopy(context.Background(), 1000, "VOabc123", "sf-df1"); err != nil {
		t.Fatalf("pending delete removed the relation: %v", err)
	}
}

// Emptying the trash drops the relations of the files it removed and keeps
// the others.
func TestEmptyTrashRemovesOnlyTrashedCopyRelations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v1/files":
			if strings.Contains(r.URL.Query().Get("filters"), `"trashed":{"eq":true}`) {
				_, _ = io.WriteString(w, `{"files":[{"id":"df1","name":"a.mp4","kind":"drive#file","size":"1"}],"next_page_token":""}`)
				return
			}
			_, _ = io.WriteString(w, `{"files":[],"next_page_token":""}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/drive/v1/files/trash:empty":
			_, _ = io.WriteString(w, `{"task_id":""}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	deps, _ := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, deps.Store, 1000)
	h := NewMux(deps)
	seedCopyRelation(t, deps, testAccountID(1000), "df1")
	seedCopyRelation(t, deps, testAccountID(1000), "df2")

	rec, body := postJSON(t, h, "/api/trash/empty", "1000", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty = %d %v", rec.Code, body)
	}
	if _, err := deps.Store.GetShareFileCopy(context.Background(), 1000, "VOabc123", "sf-df1"); err != store.ErrNotFound {
		t.Fatalf("trashed relation survived: %v", err)
	}
	if _, err := deps.Store.GetShareFileCopy(context.Background(), 1000, "VOabc123", "sf-df2"); err != nil {
		t.Fatalf("active relation dropped: %v", err)
	}
}

// Unbinding an account drops its copies' relations; other accounts and the
// download history stay.
func TestUnbindAccountRemovesItsRelations(t *testing.T) {
	deps, h, _, _ := newMultiVideoEnv(t, nil, nil)
	seedCopyRelation(t, deps, acctA, "df-a")
	seedCopyRelation(t, deps, acctB, "df-b")
	if err := deps.Store.UpsertShareDownloads(t.Context(), 1000, []store.ShareDownloadRecord{{
		ShareID: "VOabc123", FileID: "sf-df-a", Name: "new.mp4",
	}}, time.Now()); err != nil {
		t.Fatalf("history: %v", err)
	}

	raw, _ := json.Marshal(map[string]any{"account_id": acctA})
	rec, body := postJSON(t, h, "/api/auth/logout", "1000", string(raw))
	if rec.Code != http.StatusOK {
		t.Fatalf("logout = %d %v", rec.Code, body)
	}
	if _, err := deps.Store.GetShareFileCopy(context.Background(), 1000, "VOabc123", "sf-df-a"); err != store.ErrNotFound {
		t.Fatalf("unbound account relation survived: %v", err)
	}
	if _, err := deps.Store.GetShareFileCopy(context.Background(), 1000, "VOabc123", "sf-df-b"); err != nil {
		t.Fatalf("other account relation dropped: %v", err)
	}
	set, err := deps.Store.ShareDownloadsSet(context.Background(), 1000,
		[]store.ShareDownloadRef{{ShareID: "VOabc123", FileID: "sf-df-a"}})
	if err != nil || len(set) != 1 {
		t.Fatalf("history dropped with the account: %v err=%v", set, err)
	}
}
