package httpapi

import (
	"net/http"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
)

// registerDiagRoutes exposes a read-only summary for the settings page. It is
// scoped to the calling user: job counts and failures never cross accounts.
func registerDiagRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/diag", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		ctx := r.Context()

		counts, err := deps.Store.JobCounts(ctx, id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取任务统计")
			return
		}
		failures, err := deps.Store.RecentJobFailures(ctx, id.UID, 10)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "无法读取错误记录")
			return
		}
		dbBytes, err := deps.Store.DBSize()
		if err != nil {
			dbBytes = 0
		}
		// The share cache lives in its own file after cache v2. Report it
		// separately; with the split disabled or the file missing, omit the key
		// so the About card falls back to the business database alone.
		cacheDBBytes, hasCacheDB, err := deps.Store.CacheDBSize()
		if err != nil {
			hasCacheDB = false
		}

		bound := false
		if deps.Sessions != nil {
			if _, err := deps.Sessions.ClientForAccount(ctx, id.UID, ""); err == nil {
				bound = true
			}
		}
		folders, _ := deps.Store.ListGrantedFolders(ctx, id.UID)

		if failures == nil {
			failures = []store.JobFailure{}
		}
		out := map[string]any{
			"version":         deps.Version,
			"uid":             id.UID,
			"bound":           bound,
			"db_bytes":        dbBytes,
			"downloads":       counts.Downloads,
			"uploads":         counts.Uploads,
			"recent_failures": failures,
			"granted_folders": len(folders),
			"fnos_available":  deps.Fnos != nil,
		}
		if hasCacheDB {
			out["cache_db_bytes"] = cacheDBBytes
		}
		writeJSON(w, http.StatusOK, out)
	})
}
