package httpapi

import (
	"net/http"
	"strings"
	"time"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

const maxDownloadMarkItems = 200

// registerDownloadHistoryRoutes serves the manual 已下载 / 未下载 marking. It
// addresses files either by their share identity (share_id + file_id) or by a
// copy_file_id that the relation table resolves back to that identity. Manual
// marking is a correction, not a blacklist: a later successful download
// records the history again.
func registerDownloadHistoryRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("POST /api/download-history/mark", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Downloaded *bool `json:"downloaded"`
			Items      []struct {
				ShareID    string `json:"share_id"`
				FileID     string `json:"file_id"`
				Name       string `json:"name"`
				Owner      string `json:"owner"`
				CopyFileID string `json:"copy_file_id"`
			} `json:"items"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return
		}
		if body.Downloaded == nil {
			writeError(w, http.StatusBadRequest, "bad_request", "缺少 downloaded")
			return
		}
		if len(body.Items) == 0 || len(body.Items) > maxDownloadMarkItems {
			writeError(w, http.StatusBadRequest, "bad_ids", "一次需要标记 1 到 200 项")
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())

		var (
			refs     []store.ShareDownloadRef
			records  []store.ShareDownloadRecord
			copyIDs  []string
			byCopyID = map[string]string{} // copy id -> share identity's file id? kept for order
		)
		for _, item := range body.Items {
			shareID := strings.TrimSpace(item.ShareID)
			fileID := strings.TrimSpace(item.FileID)
			copyID := strings.TrimSpace(item.CopyFileID)
			switch {
			case copyID != "":
				if strings.TrimSpace(item.ShareID) != "" || strings.TrimSpace(item.FileID) != "" {
					writeError(w, http.StatusBadRequest, "bad_item", "一个条目不能同时给出副本编号和分享身份")
					return
				}
				copyIDs = append(copyIDs, copyID)
			case shareID != "" && fileID != "":
				refs = append(refs, store.ShareDownloadRef{ShareID: shareID, FileID: fileID})
				records = append(records, store.ShareDownloadRecord{
					ShareID: shareID, FileID: fileID,
					Name: strings.TrimSpace(item.Name), Owner: strings.TrimSpace(item.Owner),
				})
			default:
				writeError(w, http.StatusBadRequest, "bad_item", "条目需要 share_id 和 file_id，或 copy_file_id")
				return
			}
		}
		if len(copyIDs) > 0 {
			relations, err := deps.Store.ShareFileCopiesByCopyIDs(r.Context(), id.UID, copyIDs)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "读取副本关系失败")
				return
			}
			for _, copyID := range copyIDs {
				rel, ok := relations[copyID]
				if !ok {
					// A copy that was never restored through the app has no
					// share identity, so there is nothing to mark.
					writeError(w, http.StatusBadRequest, "bad_item", "该副本没有分享来源，无法标记")
					return
				}
				ref := store.ShareDownloadRef{ShareID: rel.ShareID, FileID: rel.FileID}
				refs = append(refs, ref)
				records = append(records, store.ShareDownloadRecord{
					ShareID: rel.ShareID, FileID: rel.FileID, Name: rel.Name, Owner: rel.Owner,
				})
			}
		}
		_ = byCopyID

		distinct := make(map[store.ShareDownloadRef]bool, len(refs))
		unique := refs[:0]
		for _, ref := range refs {
			if distinct[ref] {
				continue
			}
			distinct[ref] = true
			unique = append(unique, ref)
		}
		if *body.Downloaded {
			// One record per distinct ref; keep the first metadata seen.
			seen := make(map[store.ShareDownloadRef]bool, len(records))
			out := records[:0]
			for _, rec := range records {
				ref := store.ShareDownloadRef{ShareID: rec.ShareID, FileID: rec.FileID}
				if seen[ref] {
					continue
				}
				seen[ref] = true
				out = append(out, rec)
			}
			if err := deps.Store.UpsertShareDownloads(r.Context(), id.UID, out, time.Now()); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "标记已下载失败")
				return
			}
		} else {
			if err := deps.Store.DeleteShareDownloads(r.Context(), id.UID, unique); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "标记未下载失败")
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": len(distinct)})
	})
}
