package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"fnos-pikpak/internal/store"
)

// videoUpstream emulates the PikPak drive calls the prepare worker makes: the
// quota, the folders it walks, restore, purge and move. Every mutation is
// recorded so a test can assert exactly what the worker did.
type videoUpstream struct {
	mu sync.Mutex

	limit int64
	usage int64

	// folders maps a parent id ("" is the drive root) to its children.
	folders map[string][]map[string]any
	// restored is the file a share restore drops into.
	restored map[string]any
	// restoreParent names the folder a restore drops into ("" is the root).
	// PikPak normally uses the root folder "Pack From Shared".
	restoreParent string
	// badPassCode makes /drive/v1/share fail the way PikPak does.
	badPassCode bool

	deleted    []string
	moved      []string
	renamed    []string
	untrashed  []string
	restores   int
	aboutCalls int

	// detailStatus answers FileDetail/GetDownloadLink with a bare status for
	// an id the test wants gone or broken.
	detailStatus map[string]int
	// trash is what a trashed listing returns.
	trash []map[string]any
	// taskFileID is the file_id a restore task reports; empty means the
	// response carries none and the worker must use the directory diff.
	taskFileID string
	// failListsAfterRestore makes every directory listing fail once a restore
	// has run, proving the file_id path never lists.
	failListsAfterRestore bool
	// restoreNothing makes the restore task settle without dropping a file.
	restoreNothing bool
	// restoredList replaces restored with several dropped files, for batch
	// restores.
	restoredList []map[string]any
	// restoreTaskID is the task id the restore response carries. Empty mimics
	// PikPak answering success without a task id.
	restoreTaskID string
	// restoreDelayRounds hides the restored entries for the first N root
	// listings after the restore, to mimic directory visibility lag.
	restoreDelayRounds int
	// restoreDropResponse applies the restore but cuts the response
	// connection before answering, mimicking a lost response.
	restoreDropResponse bool
	// pendingRestored holds the entries a delayed restore has not exposed yet.
	pendingRestored      []map[string]any
	pendingRestoreParent string
	postRestoreRootLists int
	// taskCalls counts /drive/v1/tasks/* requests, to assert an empty task id
	// never polls the task API.
	taskCalls int
	// url is the fake server's URL so a test can build a fresh Deps that
	// reconnects to the same upstream after a simulated process restart.
	url string
	// listsBeforeRestore counts live directory listings taken before any
	// restore ran, which is what the pre-restore snapshot costs.
	listsBeforeRestore int

	// usageLagReads keeps reporting the pre-delete usage for that many
	// /drive/v1/about responses after a delete; 0 reports the new usage at
	// once. The file itself disappears immediately, like PikPak.
	usageLagReads int
	quotaLagLeft  int
	staleUsage    int64
	// requests records quota reads, deletes and restores in arrival order.
	requests []string
	// deleteBatches records the ids sent in each BatchDelete request.
	deleteBatches [][]string
	// deleteFailIDs makes batchDelete leave those files in place and settle
	// its delete task as PHASE_TYPE_ERROR.
	deleteFailIDs map[string]bool
	// deleteSkipIDs leaves those files in place while the delete task still
	// reports PHASE_TYPE_COMPLETE, like an upstream partial deletion.
	deleteSkipIDs map[string]bool
	// deleteTaskPhases maps each delete task id to its phase.
	deleteTaskPhases map[string]string
	nextDeleteTask   int
}

func fileEntry(id, name string, size int64, modified string) map[string]any {
	return map[string]any{
		"id": id, "name": name, "kind": "drive#file",
		"size": size, "modified_time": modified,
	}
}

func folderEntry(id, name string) map[string]any {
	return map[string]any{"id": id, "name": name, "kind": "drive#folder"}
}

func newVideoUpstream() *videoUpstream {
	return &videoUpstream{
		limit:            1000,
		usage:            900,
		folders:          map[string][]map[string]any{},
		restored:         fileEntry("df1", "new.mp4", 50, "2026-11-20T10:00:00Z"),
		restoreTaskID:    "rt1",
		detailStatus:     map[string]int{},
		deleteFailIDs:    map[string]bool{},
		deleteSkipIDs:    map[string]bool{},
		deleteTaskPhases: map[string]string{},
	}
}

// fileByID looks the id up in every folder and in the trash.
func (u *videoUpstream) fileByID(id string) (map[string]any, bool) {
	for _, items := range u.folders {
		for _, item := range items {
			if item["id"] == id {
				return item, true
			}
		}
	}
	for _, item := range u.trash {
		if item["id"] == id {
			return item, true
		}
	}
	return nil, false
}

func (u *videoUpstream) set(parent string, items ...map[string]any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.folders[parent] = items
}

func (u *videoUpstream) children(parent string) []map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	items := u.folders[parent]
	if items == nil {
		return []map[string]any{}
	}
	return items
}

// take removes one entry from any folder, returning the bytes it occupied.
func (u *videoUpstream) take(id string) (int64, bool) {
	for parent, items := range u.folders {
		for i, item := range items {
			if item["id"] != id {
				continue
			}
			size, _ := item["size"].(int64)
			u.folders[parent] = append(items[:i:i], items[i+1:]...)
			return size, true
		}
	}
	return 0, false
}

func (u *videoUpstream) snapshot() (deleted, moved []string, restores, aboutCalls int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.deleted...), append([]string(nil), u.moved...), u.restores, u.aboutCalls
}

// trace returns the quota/delete/restore requests in the order they arrived.
func (u *videoUpstream) trace() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.requests...)
}

func (u *videoUpstream) requestCounts() map[string]int {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make(map[string]int)
	for _, name := range u.requests {
		out[name]++
	}
	return out
}

func (u *videoUpstream) recordRequest(name string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.requests = append(u.requests, name)
}

func (u *videoUpstream) renames() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.renamed...)
}

func (u *videoUpstream) batchDeletes() [][]string {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([][]string, len(u.deleteBatches))
	for i, batch := range u.deleteBatches {
		out[i] = append([]string(nil), batch...)
	}
	return out
}

func (u *videoUpstream) taskCallsCount() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.taskCalls
}

func (u *videoUpstream) handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/drive/v1/about", func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.aboutCalls++
		reportedUsage := u.usage
		if u.quotaLagLeft > 0 {
			reportedUsage = u.staleUsage
			u.quotaLagLeft--
		}
		body := map[string]any{"quota": map[string]any{
			"limit": jsonInt(u.limit), "usage": jsonInt(reportedUsage),
		}}
		u.mu.Unlock()
		_ = json.NewEncoder(w).Encode(body)
	})

	mux.HandleFunc("/drive/v1/share", func(w http.ResponseWriter, r *http.Request) {
		pass := r.URL.Query().Get("pass_code")
		status := "OK"
		if u.badPassCode && pass != "7f3a" {
			status = "PASS_CODE_ERROR"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"share_status":    status,
			"pass_code_token": "tok-1",
			"title":           "资料",
			"share_creator":   map[string]any{"name": "张三"},
			"files":           []map[string]any{fileEntry("sf2", "new.mp4", 50, "2026-11-01T00:00:00Z")},
		})
	})

	mux.HandleFunc("/drive/v1/share/detail", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"files":           u.children(r.URL.Query().Get("parent_id")),
			"next_page_token": "",
		})
	})

	mux.HandleFunc("/drive/v1/share/file_info", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"file_info": map[string]any{
			"id": r.URL.Query().Get("file_id"), "name": "new.mp4",
			"mime_type": "video/mp4", "size": "50",
			"web_content_link": "https://cdn.example/new.mp4",
		}})
	})

	mux.HandleFunc("/drive/v1/share/restore", func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.restores++
		parent := u.restoreParent
		if parent != "" {
			if _, ok := u.folders[parent]; !ok {
				u.folders[""] = append(u.folders[""], folderEntry(parent, packFromSharedName))
				u.folders[parent] = []map[string]any{}
			}
		}
		var drop []map[string]any
		switch {
		case u.restoreNothing:
		case len(u.restoredList) > 0:
			drop = append(drop, u.restoredList...)
		default:
			drop = append(drop, u.restored)
		}
		if len(drop) > 0 && u.restoreDelayRounds > 0 {
			u.pendingRestored = append(u.pendingRestored, drop...)
			u.pendingRestoreParent = parent
			u.postRestoreRootLists = 0
		} else if len(drop) > 0 {
			u.folders[parent] = append(u.folders[parent], drop...)
		}
		taskID := u.restoreTaskID
		dropResp := u.restoreDropResponse
		u.mu.Unlock()
		if dropResp {
			panic(http.ErrAbortHandler)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"task_id": taskID})
	})

	mux.HandleFunc("/drive/v1/tasks/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/drive/v1/tasks/")
		u.mu.Lock()
		u.taskCalls++
		phase := "PHASE_TYPE_COMPLETE"
		if p, ok := u.deleteTaskPhases[id]; ok {
			phase = p
		}
		body := map[string]any{"phase": phase}
		if u.taskFileID != "" {
			body["file_id"] = u.taskFileID
		}
		u.mu.Unlock()
		_ = json.NewEncoder(w).Encode(body)
	})

	mux.HandleFunc("/drive/v1/files/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := strings.TrimPrefix(r.URL.Path, "/drive/v1/files/")
			u.mu.Lock()
			u.renamed = append(u.renamed, id+"="+body.Name)
			for _, items := range u.folders {
				for _, item := range items {
					if item["id"] == id {
						item["name"] = body.Name
					}
				}
			}
			u.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"file": map[string]any{"id": id, "name": body.Name}})
			return
		}
		// A fresh direct link for one drive file (GetDownloadLink) and the
		// file itself (FileDetail): both read this endpoint.
		id := strings.TrimPrefix(r.URL.Path, "/drive/v1/files/")
		u.mu.Lock()
		if status := u.detailStatus[id]; status != 0 {
			u.mu.Unlock()
			w.WriteHeader(status)
			return
		}
		item, found := u.fileByID(id)
		body := map[string]any{"id": id, "name": "", "kind": "drive#file",
			"web_content_link": "https://cdn.example/direct.mp4"}
		if found {
			for k, v := range item {
				body[k] = v
			}
		}
		u.mu.Unlock()
		_ = json.NewEncoder(w).Encode(body)
	})

	mux.HandleFunc("/drive/v1/files", func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		if u.failListsAfterRestore && u.restores > 0 {
			u.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if !strings.Contains(r.URL.Query().Get("filters"), `"trashed":{"eq":true}`) && u.restores == 0 {
			u.listsBeforeRestore++
		}
		if strings.Contains(r.URL.Query().Get("filters"), `"trashed":{"eq":true}`) {
			items := append([]map[string]any(nil), u.trash...)
			u.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"files": items, "next_page_token": ""})
			return
		}
		if r.Method == http.MethodGet && r.URL.Query().Get("parent_id") == "" && len(u.pendingRestored) > 0 {
			u.postRestoreRootLists++
			if u.postRestoreRootLists > u.restoreDelayRounds {
				u.folders[u.pendingRestoreParent] = append(u.folders[u.pendingRestoreParent], u.pendingRestored...)
				u.pendingRestored = nil
			}
		}
		u.mu.Unlock()
		if r.Method == http.MethodPost {
			var body struct {
				Kind     string `json:"kind"`
				Name     string `json:"name"`
				ParentID string `json:"parent_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			u.mu.Lock()
			folder := folderEntry("made-"+body.Name, body.Name)
			u.folders[body.ParentID] = append(u.folders[body.ParentID], folder)
			u.folders["made-"+body.Name] = []map[string]any{}
			u.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"file": folder})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"files":           u.children(r.URL.Query().Get("parent_id")),
			"next_page_token": "",
		})
	})

	mux.HandleFunc("/drive/v1/files:batchDelete", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.mu.Lock()
		u.deleteBatches = append(u.deleteBatches, append([]string(nil), body.IDs...))
		u.nextDeleteTask++
		taskID := "d" + strconv.Itoa(u.nextDeleteTask)
		hadFailure := false
		for _, id := range body.IDs {
			if u.deleteFailIDs[id] {
				hadFailure = true
				continue
			}
			if u.deleteSkipIDs[id] {
				continue
			}
			if size, ok := u.take(id); ok {
				if u.usageLagReads > 0 && u.quotaLagLeft == 0 {
					u.staleUsage = u.usage
					u.quotaLagLeft = u.usageLagReads
				}
				u.usage -= size
				u.deleted = append(u.deleted, id)
			}
		}
		if hadFailure {
			u.deleteTaskPhases[taskID] = "PHASE_TYPE_ERROR"
		}
		u.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"task_id": taskID})
	})

	mux.HandleFunc("/drive/v1/files:batchUntrash", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.mu.Lock()
		for _, id := range body.IDs {
			found := false
			for i, item := range u.trash {
				if item["id"] != id {
					continue
				}
				u.trash = append(u.trash[:i:i], u.trash[i+1:]...)
				delete(item, "trashed")
				u.folders[""] = append(u.folders[""], item)
				u.untrashed = append(u.untrashed, id)
				found = true
				break
			}
			if found {
				continue
			}
			// A trashed row can also still be visible in a listing; untrash
			// clears its flag either way.
			for _, items := range u.folders {
				for _, item := range items {
					if item["id"] == id && item["trashed"] == true {
						delete(item, "trashed")
						u.untrashed = append(u.untrashed, id)
					}
				}
			}
		}
		u.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"task_id": "u1"})
	})

	mux.HandleFunc("/drive/v1/files:batchMove", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"ids"`
			To  struct {
				ParentID string `json:"parent_id"`
			} `json:"to"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.mu.Lock()
		for _, id := range body.IDs {
		find:
			for parent, items := range u.folders {
				for i, item := range items {
					if item["id"] != id {
						continue
					}
					u.folders[parent] = append(items[:i:i], items[i+1:]...)
					moved := map[string]any{}
					for k, v := range item {
						moved[k] = v
					}
					moved["parent_id"] = body.To.ParentID
					u.folders[body.To.ParentID] = append(u.folders[body.To.ParentID], moved)
					u.moved = append(u.moved, id)
					break find
				}
			}
		}
		u.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"task_id": "m1"})
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/about":
			u.recordRequest("about")
		case "/drive/v1/files:batchDelete":
			u.recordRequest("delete")
		case "/drive/v1/share/restore":
			u.recordRequest("restore")
		}
		mux.ServeHTTP(w, r)
	})
}

// jsonInt formats a number the way PikPak sends quota values: as a string.
func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func newVideoEnv(t *testing.T, tweak func(up *videoUpstream)) (Deps, http.Handler, *videoUpstream) {
	t.Helper()
	up := newVideoUpstream()
	if tweak != nil {
		tweak(up)
	}
	srv := httptest.NewServer(up.handler())
	t.Cleanup(srv.Close)
	up.url = srv.URL
	deps, st := newAuthTestDeps(t, srv.URL)
	bindTestUser(t, st, 1000)
	deps.ShareSessions = newShareSessions()
	deps.Videos = newVideoJobs()
	deps.ShareSessions.put(1000, testAccountID(1000), "VOabc123", "tok-1", "", time.Now())
	return deps, NewMux(deps), up
}

// readyVideoJob posts a prepare request and polls until the worker settles.
func readyVideoJob(t *testing.T, h http.Handler, body string) map[string]any {
	t.Helper()
	rec, out := postJSON(t, h, "/api/videos/prepare", "1000", body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("prepare status = %d body=%v", rec.Code, out)
	}
	id, _ := out["job_id"].(string)
	if id == "" {
		t.Fatalf("no job id in %v", out)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec, job := getJSON(t, h, "/api/videos/jobs/"+id, "1000")
		if rec.Code != http.StatusOK {
			t.Fatalf("job status = %d body=%v", rec.Code, job)
		}
		if job["state"] == "ready" || job["state"] == "failed" {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %s never settled", id)
	return nil
}

func TestPrepareJobRunsInTheBackground(t *testing.T) {
	jobs := newVideoJobs()
	release := make(chan struct{})
	id, ok := jobs.Start(1000, func(ctx context.Context) (videoPrepareResult, error) {
		<-release
		return videoPrepareResult{FileID: "df1", Name: "new.mp4", Size: 50, StreamURL: "/api/stream/df1?t=tok"}, nil
	})
	if !ok || id == "" {
		t.Fatalf("start = %q %v", id, ok)
	}
	job, found := jobs.Get(1000, id, time.Now())
	if !found || job.State != videoJobRunning {
		t.Fatalf("running job = %+v found=%v", job, found)
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		job, _ = jobs.Get(1000, id, time.Now())
		if job.State == videoJobReady {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job.State != videoJobReady || job.StreamURL != "/api/stream/df1?t=tok" || job.Size != 50 {
		t.Fatalf("settled job = %+v", job)
	}
	if _, other := jobs.Get(2000, id, time.Now()); other {
		t.Fatal("another user read the job")
	}
}

func TestPrepareRefusesASecondJobForTheSameUser(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	block := make(chan struct{})
	if _, ok := deps.Videos.Start(1000, func(ctx context.Context) (videoPrepareResult, error) {
		<-block
		return videoPrepareResult{}, nil
	}); !ok {
		t.Fatal("the first job was refused")
	}
	defer close(block)

	rec, out := postJSON(t, h, "/api/videos/prepare", "1000", `{"share_id":"VOabc123","file_id":"sf2"}`)
	if rec.Code != http.StatusConflict || errCode(out) != "video_busy" {
		t.Fatalf("second prepare = %d %v", rec.Code, out)
	}
}

func TestPrepareRestoresIntoPackFromShared(t *testing.T) {
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"), fileEntry("old0", "old.bin", 10, "2026-10-01T00:00:00Z"))
		up.set("f1", folderEntry("f3", "临时"))
		up.restoreParent = "f2"
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if url, _ := job["stream_url"].(string); !strings.HasPrefix(url, "/api/stream/df1?t=") {
		t.Fatalf("stream url = %v", job["stream_url"])
	}
	_, moved, restores, _ := up.snapshot()
	if restores != 1 || len(moved) != 0 {
		t.Fatalf("restores=%d moved=%v, want the copy left in Pack From Shared", restores, moved)
	}
	if pack := up.children("f2"); len(pack) != 1 || pack[0]["id"] != "df1" {
		t.Fatalf("Pack From Shared = %v", pack)
	}
	if deleted, _, _, _ := up.snapshot(); len(deleted) != 0 {
		t.Fatalf("deleted %v with enough space", deleted)
	}
}

func TestPrepareDeletesOldestUntilQuotaFits(t *testing.T) {
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usage = 990
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
		up.set("f1", folderEntry("f3", "临时"))
		up.set("f3",
			fileEntry("old1", "old1.mkv", 60, "2026-10-01T00:00:00Z"),
			fileEntry("old2", "old2.mkv", 20, "2026-10-05T00:00:00Z"),
		)
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if deleted, _, _, _ := up.snapshot(); len(deleted) != 1 || deleted[0] != "old1" {
		t.Fatalf("deleted = %v, want only the oldest", deleted)
	}
}

func TestPrepareFallsBackToPackFromShared(t *testing.T) {
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usage = 995
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
		up.set("f1", folderEntry("f3", "临时"))
		up.set("f3", fileEntry("t1", "t1.mkv", 10, "2026-10-01T00:00:00Z"))
		up.set("f2",
			fileEntry("p1", "p1.mkv", 80, "2026-10-02T00:00:00Z"),
			fileEntry("p2", "p2.mkv", 5, "2026-10-03T00:00:00Z"),
		)
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	deleted, _, _, _ := up.snapshot()
	if len(deleted) != 2 || deleted[0] != "t1" || deleted[1] != "p1" {
		t.Fatalf("deleted = %v, want 临时 first then the oldest in Pack From Shared", deleted)
	}
}

func TestPrepareFailsWhenSpaceStillShort(t *testing.T) {
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.usage = 995
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
		up.set("f1", folderEntry("f3", "临时"))
		up.set("f2", fileEntry("p9", "p9.mkv", 10, "2026-10-02T00:00:00Z"))
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "failed" {
		t.Fatalf("job = %v", job)
	}
	msg, _ := job["error"].(string)
	if !strings.Contains(msg, "空间不足") {
		t.Fatalf("error = %q", msg)
	}
	if _, _, restores, _ := up.snapshot(); restores != 0 {
		t.Fatalf("restored %d times without space", restores)
	}
}

func TestPreparePicksTheNewRootFileNotTheOldOne(t *testing.T) {
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"),
			fileEntry("df0", "new.mp4", 50, "2026-09-01T00:00:00Z"))
		up.set("f1", folderEntry("f3", "临时"))
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if job["file_id"] != "df1" {
		t.Fatalf("file_id = %v, want the freshly restored file", job["file_id"])
	}
	if _, moved, _, _ := up.snapshot(); len(moved) != 0 {
		t.Fatalf("moved = %v, want the copy left where it landed", moved)
	}
}

func TestPreviewReturnsASignedShareURL(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	fav, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50, PassCode: "7f3a",
	})
	if err != nil {
		t.Fatalf("AddVideoFavorite: %v", err)
	}

	rec, body := postJSON(t, h, "/api/videos/preview", "1000",
		`{"video_favorite_id":`+jsonInt(fav.ID)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body=%v", rec.Code, body)
	}
	stream, _ := body["stream_url"].(string)
	if !strings.HasPrefix(stream, "/api/share/stream/VOabc123/sf2?t=") {
		t.Fatalf("stream_url = %q", stream)
	}
	if strings.Contains(rec.Body.String(), "7f3a") {
		t.Fatal("the pass code reached the client")
	}
}

func TestPrepareFailsWhenTheSavedPassCodeIsWrong(t *testing.T) {
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.badPassCode = true
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
		up.set("f1", folderEntry("f3", "临时"))
	})
	fav, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50, PassCode: "wrong",
	})
	if err != nil {
		t.Fatalf("AddVideoFavorite: %v", err)
	}

	job := readyVideoJob(t, h, `{"video_favorite_id":`+jsonInt(fav.ID)+`}`)
	if job["state"] != "failed" {
		t.Fatalf("job = %v", job)
	}
	msg, _ := job["error"].(string)
	if !strings.Contains(msg, "密码") {
		t.Fatalf("error = %q", msg)
	}
	if _, _, restores, _ := up.snapshot(); restores != 0 {
		t.Fatalf("restored with a bad pass code %d times", restores)
	}
}

// PikPak restores a share into the root folder Pack From Shared (creating it
// on the first restore), not directly into the root.
func TestPrepareFindsTheVideoInsidePackFromShared(t *testing.T) {
	_, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", folderEntry("f1", "我的视频"))
		up.set("f1", folderEntry("f3", "临时"))
		up.restoreParent = "pack1"
	})

	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if url, _ := job["stream_url"].(string); !strings.HasPrefix(url, "/api/stream/df1?t=") {
		t.Fatalf("stream url = %v", job["stream_url"])
	}
	_, moved, _, _ := up.snapshot()
	if len(moved) != 0 {
		t.Fatalf("moved = %v, want the copy left in Pack From Shared", moved)
	}
	if pack := up.children("pack1"); len(pack) != 1 || pack[0]["id"] != "df1" {
		t.Fatalf("Pack From Shared = %v", pack)
	}
}

// 播放器 = IINA is a global preference: the server hands the browser the
// original CDN link so IINA never goes through the proxy.
func TestPrepareHandsIINATheDirectLink(t *testing.T) {
	deps, h, _ := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", folderEntry("f1", "我的视频"))
		up.set("f1", folderEntry("f3", "临时"))
	})
	if err := deps.Store.SetUserSetting(context.Background(), 1000, "player", "iina"); err != nil {
		t.Fatalf("set player: %v", err)
	}
	job := readyVideoJob(t, h, `{"share_id":"VOabc123","file_id":"sf2"}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if job["direct_url"] != "https://cdn.example/direct.mp4" {
		t.Fatalf("direct_url = %v", job["direct_url"])
	}
	if url, _ := job["stream_url"].(string); !strings.HasPrefix(url, "/api/stream/df1?t=") {
		t.Fatalf("stream url = %v", job["stream_url"])
	}
}

func TestPreviewHandsIINATheDirectLink(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	if err := deps.Store.SetUserSetting(context.Background(), 1000, "player", "iina"); err != nil {
		t.Fatalf("set player: %v", err)
	}
	rec, body := postJSON(t, h, "/api/videos/preview", "1000", `{"share_id":"VOabc123","file_id":"sf2"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d %v", rec.Code, body)
	}
	if body["direct_url"] != "https://cdn.example/new.mp4" {
		t.Fatalf("direct_url = %v", body["direct_url"])
	}
}

// A video 完整播放 already restored is played from Pack From Shared; a second
// click must not restore a duplicate.
func TestPrepareReusesTheRestoredCopy(t *testing.T) {
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
		up.set("f1", folderEntry("f3", "临时"))
		up.set("f2", fileEntry("df1", "new.mp4", 50, "2026-11-20T10:00:00Z"))
	})
	fav, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50,
	})
	if err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if err := deps.Store.PutShareFileCopy(t.Context(), 1000, store.ShareFileCopy{
		ShareID: "VOabc123", FileID: "sf2", AccountID: testAccountID(1000), CopyID: "df1",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}

	job := readyVideoJob(t, h, `{"video_favorite_id":`+jsonInt(fav.ID)+`}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if job["file_id"] != "df1" {
		t.Fatalf("file_id = %v, want the copy in the relation", job["file_id"])
	}
	if _, _, restores, _ := up.snapshot(); restores != 0 {
		t.Fatalf("restored %d times, want the existing copy", restores)
	}
	if pack := up.children("f2"); len(pack) != 1 {
		t.Fatalf("Pack From Shared = %v", pack)
	}
}

// 转存后的文件名 uses the local rename, so Pack From Shared and the download
// both carry the name the person sees in 视频收藏夹.
func TestPrepareRenamesTheRestoredCopyToTheDisplayName(t *testing.T) {
	deps, h, up := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", folderEntry("f1", "我的视频"), folderEntry("f2", "Pack From Shared"))
		up.set("f1", folderEntry("f3", "临时"))
		up.restoreParent = "f2"
	})
	fav, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50,
	})
	if err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if _, err := deps.Store.RenameVideoFavorite(t.Context(), 1000, fav.ID, "我的片名.mp4"); err != nil {
		t.Fatalf("rename: %v", err)
	}

	job := readyVideoJob(t, h, `{"video_favorite_id":`+jsonInt(fav.ID)+`}`)
	if job["state"] != "ready" {
		t.Fatalf("job = %v", job)
	}
	if job["name"] != "我的片名.mp4" {
		t.Fatalf("name = %v", job["name"])
	}
	if got := up.renames(); len(got) != 1 || got[0] != "df1=我的片名.mp4" {
		t.Fatalf("renames = %v", got)
	}
	rel, err := deps.Store.GetShareFileCopy(t.Context(), 1000, "VOabc123", "sf2")
	if err != nil || rel.CopyID != "df1" {
		t.Fatalf("relation = %+v err=%v", rel, err)
	}
}

// 视频收藏夹 marks the videos whose restored copy still exists, so the page
// can show ✅ and 完整播放 can skip the restore.
func TestVideoFavoritesMarkRestoredCopies(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	if _, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50,
	}); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if err := deps.Store.PutShareFileCopy(t.Context(), 1000, store.ShareFileCopy{
		ShareID: "VOabc123", FileID: "sf2", AccountID: testAccountID(1000), CopyID: "df1",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}

	_, list := getJSON(t, h, "/api/video-favorites", "1000")
	items, _ := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["restored"] != true {
		t.Fatalf("items = %v", list["items"])
	}

	if err := deps.Store.DeleteShareFileCopy(t.Context(), 1000, "VOabc123", "sf2"); err != nil {
		t.Fatalf("delete relation: %v", err)
	}
	_, list = getJSON(t, h, "/api/video-favorites", "1000")
	items, _ = list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["restored"] != false {
		t.Fatalf("after the relation went away: %v", list["items"])
	}
}

// 分享收藏夹 badges a video whose copy already sits in Pack From Shared (✅)
// or that is in 视频收藏夹 (🌟); the listing carries both flags and the tile
// shows the restore one first.
func TestShareListingMarksRestoredAndFavoritedVideos(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	if _, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf2", Name: "new.mp4", Size: 50,
	}); err != nil {
		t.Fatalf("favorite: %v", err)
	}
	if err := deps.Store.PutShareFileCopy(t.Context(), 1000, store.ShareFileCopy{
		ShareID: "VOabc123", FileID: "sf2", AccountID: testAccountID(1000), CopyID: "df9",
	}); err != nil {
		t.Fatalf("relation: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share?url=VOabc123", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("open share = %d %v", rec.Code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	item := items[0].(map[string]any)
	if item["restored"] != true || item["favorited"] != true {
		t.Fatalf("flags = %v", item)
	}

	if err := deps.Store.DeleteShareFileCopy(t.Context(), 1000, "VOabc123", "sf2"); err != nil {
		t.Fatalf("delete relation: %v", err)
	}
	_, body = getJSON(t, h, "/api/share?url=VOabc123", "1000")
	item = body["items"].([]any)[0].(map[string]any)
	if item["restored"] != false || item["favorited"] != true {
		t.Fatalf("after the relation went away: %v", item)
	}
}

// A video collected from a share opened through 分享收藏夹 is saved with the
// share id the listing returned; reopening the same favourite must badge it.
// This walks the browser's own calls, so a field the page forgets to send
// fails here instead of in the app.
func TestShareListingBadgesAVideoCollectedTheBrowserWay(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	if _, err := deps.Store.AddShareFavorite(t.Context(), 1000, "VOabc123", "资料", ""); err != nil {
		t.Fatalf("share favorite: %v", err)
	}
	fav := 0
	if items, err := deps.Store.ListShareFavorites(t.Context(), 1000); err == nil && len(items) == 1 {
		fav = int(items[0].ID)
	}
	_, opened := getJSON(t, h, "/api/share?favorite_id="+strconv.Itoa(fav), "1000")
	shareID, _ := opened["share_id"].(string)
	if shareID == "" {
		t.Fatalf("share id missing: %v", opened)
	}

	rec, out := postJSON(t, h, "/api/video-favorites", "1000",
		`{"share_id":"`+shareID+`","file_id":"sf2","name":"new.mp4","size":50,"owner":"张三","share_title":"资料"}`)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("collect = %d %v", rec.Code, out)
	}

	_, again := getJSON(t, h, "/api/share?favorite_id="+strconv.Itoa(fav), "1000")
	item := again["items"].([]any)[0].(map[string]any)
	if item["favorited"] != true {
		t.Fatalf("favorited = %v", item)
	}
}

// A saved video is matched to the listing by its share file id. When PikPak
// reports the same entry under a different id, the badge falls back to the
// name and size a restored copy is already found by.
func TestShareListingBadgesAFavoriteWhoseFileIDChanged(t *testing.T) {
	deps, h, _ := newVideoEnv(t, nil)
	if _, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "old-sf2", Name: "new.mp4", Size: 50,
	}); err != nil {
		t.Fatalf("favorite: %v", err)
	}

	_, body := getJSON(t, h, "/api/share?url=VOabc123", "1000")
	item := body["items"].([]any)[0].(map[string]any)
	if item["favorited"] != true {
		t.Fatalf("favorited = %v", item)
	}
}

// The share browser collects videos inside folders, not just at the root; the
// folder listing must badge them the same way.
func TestShareFolderListingBadgesASavedVideo(t *testing.T) {
	deps, h, _ := newVideoEnv(t, func(up *videoUpstream) {
		up.set("", folderEntry("A", "资料"))
		up.set("A", fileEntry("sf9", "new.mp4", 50, "2026-11-01T00:00:00Z"))
	})
	if _, err := deps.Store.AddVideoFavorite(t.Context(), 1000, store.VideoFavorite{
		ShareID: "VOabc123", FileID: "sf9", Name: "new.mp4", Size: 50,
	}); err != nil {
		t.Fatalf("favorite: %v", err)
	}

	rec, body := getJSON(t, h, "/api/share/files?share_id=VOabc123&parent_id=A", "1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %v", rec.Code, body)
	}
	item := body["items"].([]any)[0].(map[string]any)
	if item["favorited"] != true {
		t.Fatalf("favorited = %v", item)
	}
}
