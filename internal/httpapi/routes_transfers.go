package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/probe"
	"fnos-pikpak/internal/store"
	"fnos-pikpak/internal/transfer"
)

var (
	ErrDirForbidden   = errors.New("httpapi: path is not writable by this user")
	ErrDirUnavailable = errors.New("httpapi: fnOS file service is unavailable")
)

// DirGuard answers whether uid may read/write dir. It isolates the fnOS ACL
// dependency, which cannot run on a development machine.
type DirGuard func(ctx context.Context, uid int, dir string, needWrite bool) error

// FnosDirGuard is the production directory guard: the folder must be one fnOS
// lists for the user and the ACL must allow the requested access. Cached
// grants are consulted too, because fnOS's list lags behind an authorization
// the user just made in the file picker.
func FnosDirGuard(c *fnos.Client, cached func(ctx context.Context, uid int) []string) DirGuard {
	return fnosDirGuard(c, cached)
}

// CachedGrants reads the folders the user authorized through this app. It is
// exported so the launcher can build the same guard.
func CachedGrants(st *store.Store) func(ctx context.Context, uid int) []string {
	if st == nil {
		return nil
	}
	return func(ctx context.Context, uid int) []string {
		grants, err := st.ListGrantedFolders(ctx, uid)
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(grants))
		for _, g := range grants {
			if g.Path != "" {
				out = append(out, g.Path)
			}
		}
		return out
	}
}

func fnosDirGuard(c *fnos.Client, cached func(ctx context.Context, uid int) []string) DirGuard {
	return func(ctx context.Context, uid int, dir string, needWrite bool) error {
		if c == nil {
			return ErrDirUnavailable
		}
		folders, err := c.GetUserAccessibleFolders(ctx, uid)
		if err != nil {
			return err
		}
		allowed := fnos.IsUnderAny(dir, folders)
		if !allowed && cached != nil {
			// The ACL check below stays authoritative; a cached grant only
			// keeps a just-authorized folder from being rejected for a while.
			allowed = fnos.IsUnderAny(dir, cached(ctx, uid))
		}
		if !allowed {
			return ErrDirForbidden
		}
		acl, err := c.CheckUserACL(ctx, uid, []string{dir})
		if err != nil {
			return err
		}
		if len(acl) != 1 || !acl[0].Readable || (needWrite && !acl[0].Writable) {
			return ErrDirForbidden
		}
		return nil
	}
}

// DevDirGuard is the DirGuard used by --dev-uid runs: there is no fnOS gateway
// on a development machine to answer ACL questions, so every absolute path is
// allowed. Production always goes through FnosDirGuard.
func DevDirGuard() DirGuard {
	return func(_ context.Context, _ int, dir string, _ bool) error {
		if !filepath.IsAbs(dir) {
			return ErrDirForbidden
		}
		return nil
	}
}

func registerTransferRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/downloads", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		var statuses []string
		if raw := r.URL.Query().Get("status"); raw != "" {
			statuses = strings.Split(raw, ",")
		}
		jobs, err := deps.Store.ListDownloadJobs(r.Context(), id.UID, statuses...)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取下载任务")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": jobs})
	})

	mux.HandleFunc("POST /api/downloads", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Items []struct {
				FileID    string `json:"file_id"`
				AccountID string `json:"account_id"`
				// Share source: where the file came from when the download was
				// queued from a share surface. ShareID and ShareFileID must be
				// given together; a successful download records history and
				// the copy relation from them.
				ShareID     string `json:"share_id"`
				ShareFileID string `json:"share_file_id"`
				ShareName   string `json:"share_name"`
				ShareOwner  string `json:"share_owner"`
			} `json:"items"`
			DestDir  string `json:"dest_dir"`
			Conflict string `json:"conflict"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		if len(body.Items) == 0 || len(body.Items) > maxBatchIDs {
			writeError(w, http.StatusBadRequest, "bad_ids", "一次需要选择 1 到 200 个文件")
			return
		}
		destDir := strings.TrimSpace(body.DestDir)
		if destDir == "" {
			// The client sends no directory any more: downloads land in the
			// folder the user configured once, in settings.
			destDir = downloadDir(r, deps.Store, id.UID)
			if destDir == "" {
				writeError(w, http.StatusBadRequest, "download_dir_unset", "请先在设置中指定默认下载目录")
				return
			}
		}
		destDir = filepath.Clean(destDir)
		if !filepath.IsAbs(destDir) {
			writeError(w, http.StatusBadRequest, "bad_path", "下载目录必须是绝对路径")
			return
		}
		if err := checkDir(r, deps, id.UID, destDir, true); err != nil {
			writeDirError(w, err)
			return
		}

		policy := transfer.ConflictPolicy(strings.TrimSpace(body.Conflict))
		if policy == "" {
			policy = transfer.ResolveConflictPolicy(r.Context(), deps.Store, id.UID)
		}

		created := []store.DownloadJob{}
		skipped := []string{}
		// Names claimed by this batch: two files called the same thing in one
		// request would otherwise be written to one path.
		claimed := map[string]bool{}
		// One account can serve several items of a batch; the first item to
		// name it builds the client the rest reuse. An item without its own
		// account falls back to ?account=.
		perAccount := map[string]namedClient{}
		for _, item := range body.Items {
			sourceShareID := strings.TrimSpace(item.ShareID)
			sourceShareFileID := strings.TrimSpace(item.ShareFileID)
			if (sourceShareID == "") != (sourceShareFileID == "") {
				writeError(w, http.StatusBadRequest, "bad_source", "分享来源需要同时提供 share_id 和 share_file_id")
				return
			}
			sourceShareName := strings.TrimSpace(item.ShareName)
			sourceShareOwner := strings.TrimSpace(item.ShareOwner)
			if utf8.RuneCountInString(sourceShareName) > 255 || utf8.RuneCountInString(sourceShareOwner) > 255 {
				writeError(w, http.StatusBadRequest, "bad_source", "分享来源信息太长")
				return
			}
			param := item.AccountID
			if param == "" {
				param = r.URL.Query().Get("account")
			}
			nc, ok := perAccount[param]
			if !ok {
				client, acct, ok := accountForParam(w, r, deps, param)
				if !ok {
					return
				}
				nc = namedClient{Account: acct, C: client}
				perAccount[param] = nc
			}
			file, err := nc.C.FileDetail(r.Context(), item.FileID)
			if err != nil {
				writeUpstreamError(w, err)
				return
			}
			name := filepath.Base(strings.TrimSpace(file.Name))
			if name == "" || name == "." || name == "/" {
				continue
			}
			destPath := filepath.Join(destDir, name)
			switch policy {
			case transfer.PolicySkip:
				if _, err := os.Stat(destPath); err == nil || claimed[destPath] {
					skipped = append(skipped, name)
					continue
				}
			case transfer.PolicyOverwrite:
				// keep the name; the worker replaces the file atomically
			default:
				destPath = uniqueDestPath(destPath, claimed)
			}
			claimed[destPath] = true

			job := store.DownloadJob{
				ID: newJobID(), UID: id.UID, AccountID: nc.Account.ID,
				FileID: file.ID, FileName: name,
				DestDir: destDir, DestPath: destPath, Size: file.Size, Status: "queued",
				SourceShareID: sourceShareID, SourceShareFileID: sourceShareFileID,
				SourceShareName: sourceShareName, SourceShareOwner: sourceShareOwner,
			}
			if err := deps.Store.PutDownloadJob(r.Context(), job); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "无法创建下载任务")
				return
			}
			// Read the row back so the response carries the stored timestamps.
			if stored, err := deps.Store.GetDownloadJob(r.Context(), id.UID, job.ID); err == nil {
				job = stored
			}
			created = append(created, job)
		}
		notifyQueue(deps)
		writeJSON(w, http.StatusCreated, map[string]any{"created": created, "skipped": skipped})
	})

	registerTransferControl(mux, deps, "downloads", func(uid int, jobID, action string) bool {
		return controlDownload(deps, uid, jobID, action)
	})

	mux.HandleFunc("DELETE /api/downloads/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		job, err := deps.Store.GetDownloadJob(r.Context(), id.UID, r.PathValue("id"))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "任务不存在")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取任务")
			return
		}
		cancelRunning(deps, job.ID)
		if r.URL.Query().Get("delete_file") == "true" && job.Status != "running" {
			_ = os.Remove(job.DestPath)
			_ = os.Remove(job.DestPath + ".pikpak-part")
		}
		if err := deps.Store.DeleteDownloadJob(r.Context(), id.UID, job.ID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法删除任务")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /api/uploads", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		jobs, err := deps.Store.ListUploadJobs(r.Context(), id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取上传任务")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": jobs})
	})

	mux.HandleFunc("POST /api/uploads", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			LocalPaths []string `json:"local_paths"`
			ParentID   string   `json:"parent_id"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		if len(body.LocalPaths) == 0 || len(body.LocalPaths) > maxBatchIDs {
			writeError(w, http.StatusBadRequest, "bad_paths", "一次需要选择 1 到 200 个文件")
			return
		}
		// ?account= picks the account the files upload into; absent, the
		// user's default account takes them. The rows remember which one.
		_, acct, ok := accountClient(w, r, deps)
		if !ok {
			return
		}

		created := []store.UploadJob{}
		for _, raw := range body.LocalPaths {
			path, st, err := resolveUploadSource(r, deps, id.UID, raw)
			if err != nil {
				writeUploadSourceError(w, err)
				return
			}
			job := store.UploadJob{
				ID: newJobID(), UID: id.UID, AccountID: acct.ID, LocalPath: path,
				ParentID: strings.TrimSpace(body.ParentID), RemoteName: filepath.Base(path),
				Size: st.Size(), Status: "queued",
			}
			if err := deps.Store.PutUploadJob(r.Context(), job); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "无法创建上传任务")
				return
			}
			if stored, err := deps.Store.GetUploadJob(r.Context(), id.UID, job.ID); err == nil {
				job = stored
			}
			created = append(created, job)
		}
		notifyQueue(deps)
		writeJSON(w, http.StatusCreated, map[string]any{"created": created})
	})

	registerTransferControl(mux, deps, "uploads", func(uid int, jobID, action string) bool {
		return controlUpload(deps, uid, jobID, action)
	})

	mux.HandleFunc("DELETE /api/uploads/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		if _, err := deps.Store.GetUploadJob(r.Context(), id.UID, r.PathValue("id")); errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "任务不存在")
			return
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取任务")
			return
		}
		cancelRunning(deps, r.PathValue("id"))
		if err := deps.Store.DeleteUploadJob(r.Context(), id.UID, r.PathValue("id")); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法删除任务")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}

// registerTransferControl wires pause/resume/cancel and DELETE for one kind.
func registerTransferControl(mux *http.ServeMux, deps Deps, kind string, apply func(uid int, jobID, action string) bool) {
	mux.HandleFunc("POST /api/"+kind+"/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSONBody(w, r) {
			return
		}
		action := r.PathValue("action")
		switch action {
		case "pause", "resume", "cancel":
		default:
			writeError(w, http.StatusNotFound, "not_found", "未知操作")
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		if !apply(id.UID, r.PathValue("id"), action) {
			writeError(w, http.StatusNotFound, "not_found", "任务不存在")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}

func controlDownload(deps Deps, uid int, jobID, action string) bool {
	ctx := context.Background()
	job, err := deps.Store.GetDownloadJob(ctx, uid, jobID)
	if err != nil {
		return false
	}
	switch action {
	case "pause":
		if job.Status == "queued" || job.Status == "running" {
			job.Status = "paused"
			if err := deps.Store.PutDownloadJob(ctx, job); err != nil {
				return false
			}
			cancelRunning(deps, jobID)
		}
	case "resume":
		if job.Status == "paused" || job.Status == "failed" || job.Status == "canceled" {
			job.Status = "queued"
			job.ErrorCode = ""
			job.ErrorMessage = ""
			if err := deps.Store.PutDownloadJob(ctx, job); err != nil {
				return false
			}
			notifyQueue(deps)
		}
	case "cancel":
		if job.Status != "done" {
			job.Status = "canceled"
			if err := deps.Store.PutDownloadJob(ctx, job); err != nil {
				return false
			}
			cancelRunning(deps, jobID)
			_ = os.Remove(job.DestPath + ".pikpak-part")
		}
	}
	return true
}

func controlUpload(deps Deps, uid int, jobID, action string) bool {
	ctx := context.Background()
	job, err := deps.Store.GetUploadJob(ctx, uid, jobID)
	if err != nil {
		return false
	}
	switch action {
	case "pause":
		if job.Status == "queued" || job.Status == "running" {
			job.Status = "paused"
			if err := deps.Store.PutUploadJob(ctx, job); err != nil {
				return false
			}
			cancelRunning(deps, jobID)
		}
	case "resume":
		// Uploads restart from the beginning; PikPak's resumable protocol is
		// driven by the client and a paused file has no live session.
		if job.Status == "paused" || job.Status == "failed" || job.Status == "canceled" {
			job.Status = "queued"
			job.ErrorCode = ""
			job.ErrorMessage = ""
			if err := deps.Store.PutUploadJob(ctx, job); err != nil {
				return false
			}
			notifyQueue(deps)
		}
	case "cancel":
		if job.Status != "done" {
			job.Status = "canceled"
			if err := deps.Store.PutUploadJob(ctx, job); err != nil {
				return false
			}
			cancelRunning(deps, jobID)
		}
	}
	return true
}

func cancelRunning(deps Deps, jobID string) {
	if deps.Queue != nil {
		deps.Queue.CancelRunning(jobID)
	}
}

func notifyQueue(deps Deps) {
	if deps.Queue != nil {
		deps.Queue.Notify()
	}
}

// errBadUploadSource means the given path cannot be uploaded as-is.
var errBadUploadSource = errors.New("httpapi: bad upload source")

// resolveUploadSource canonicalizes a client-supplied upload path. The path is
// not trusted — a link inside a granted folder can point anywhere — so the
// target is resolved and checked against the grants and the file ACL again.
func resolveUploadSource(r *http.Request, deps Deps, uid int, raw string) (string, os.FileInfo, error) {
	path := filepath.Clean(strings.TrimSpace(raw))
	if !filepath.IsAbs(path) {
		return "", nil, errBadUploadSource
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, errBadUploadSource
	}
	if err := checkDir(r, deps, uid, filepath.Dir(resolved), false); err != nil {
		return "", nil, err
	}
	// The directory ACL says nothing about this file's own ACL.
	if deps.Fnos != nil {
		acl, err := deps.Fnos.CheckUserACL(r.Context(), uid, []string{resolved})
		if err != nil {
			return "", nil, err
		}
		if len(acl) != 1 || !acl[0].Readable {
			return "", nil, ErrDirForbidden
		}
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		return "", nil, errBadUploadSource
	}
	return resolved, st, nil
}

// writeUploadSourceError maps the helper's errors onto the protocol.
func writeUploadSourceError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBadUploadSource) {
		writeError(w, http.StatusBadRequest, "bad_path", "上传源必须是可读的普通文件")
		return
	}
	writeDirError(w, err)
}

func checkDir(r *http.Request, deps Deps, uid int, dir string, needWrite bool) error {
	guard := deps.DirGuard
	if guard == nil {
		guard = fnosDirGuard(deps.Fnos, CachedGrants(deps.Store))
	}
	err := guard(r.Context(), uid, dir, needWrite)
	if errors.Is(err, ErrDirUnavailable) {
		return ErrDirUnavailable
	}
	if err != nil {
		// ACL failures and Open API failures both mean "not allowed to write
		// here" from the user's point of view; the message distinguishes them.
		return err
	}
	return nil
}

func writeDirError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrDirUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "fnos_unavailable", "飞牛文件服务未配置")
		return
	}
	if errors.Is(err, ErrDirForbidden) {
		writeError(w, http.StatusForbidden, "forbidden", "该目录不在当前用户的授权范围内")
		return
	}
	writeError(w, http.StatusBadGateway, "fnos_error", probe.Redact(err.Error()))
}

// downloadDir returns the user's configured download folder, falling back to
// the global one. Empty means nothing has been configured yet.
func downloadDir(r *http.Request, st *store.Store, uid int) string {
	return st.EffectiveSetting(r.Context(), uid, "download_dir")
}

func uniqueDestPath(path string, taken map[string]bool) string {
	free := func(p string) bool {
		if taken[p] {
			return false
		}
		_, err := os.Stat(p)
		return errors.Is(err, os.ErrNotExist)
	}
	if free(path) {
		return path
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 1; i < 1000; i++ {
		candidate := base + " (" + itoa(i) + ")" + ext
		if free(candidate) {
			return candidate
		}
	}
	return base + " (" + itoa(int(time.Now().UnixNano())) + ")" + ext
}

func itoa(n int) string { return strconv.Itoa(n) }

func newJobID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}
