package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/store"
	"fnos-pikpak/internal/version"
)

const (
	backupFormat   = 1
	maxBackupBytes = 8 << 20
)

// backupGlobalSettingKeys are stored app-wide, so they are restored globally.
// backupUserSettingKeys belong to one fnOS user and are restored for the
// caller only. Keys outside settingSpecs are skipped, which keeps a backup
// from an older build from writing settings this build never reads.
//
// The search API key is not included in the plaintext export (GET /api/backup):
// it is a secret, and the file is meant to be copied between machines. The
// admin full backup (POST /api/backup/full) does carry it, and a restore
// imports it only for an admin and only into an empty local slot.
var backupGlobalSettingKeys = []string{"download_concurrency"}

var backupUserSettingKeys = []string{"conflict", "play_mode", "player", "tile_size", "language", "search_scope", "download_dir"}

type backupDocument struct {
	Format     int    `json:"format"`
	AppVersion string `json:"app_version"`
	ExportedAt string `json:"exported_at"`

	Settings       map[string]string     `json:"settings"`
	Accounts       []backupAccount       `json:"accounts,omitempty"`
	ShareFavorites []backupShareFavorite `json:"share_favorites"`
	VideoFavorites []backupVideoFavorite `json:"video_favorites"`
	VideoGroups    []backupVideoGroup    `json:"video_groups"`
}

// backupAccount is one bound account together with its OAuth session. It only
// ever appears inside the encrypted full backup; the plain export deliberately
// leaves credentials out.
type backupAccount struct {
	PikPakSub        string `json:"pikpak_sub"`
	DisplayName      string `json:"display_name"`
	Avatar           string `json:"avatar"`
	VIPType          string `json:"vip_type"`
	VIPExpire        string `json:"vip_expire"`
	Status           string `json:"status"`
	BoundAt          string `json:"bound_at"`
	AuthType         string `json:"auth_type"`
	ClientID         string `json:"client_id"`
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	DeviceID         string `json:"device_id"`
	AccessExpiresAt  string `json:"access_expires_at"`
	RefreshExpiresAt string `json:"refresh_expires_at"`
	Scopes           string `json:"scopes"`
}

type backupShareFavorite struct {
	ShareID        string `json:"share_id"`
	Title          string `json:"title"`
	DisplayTitle   string `json:"display_title"`
	Protected      bool   `json:"protected"`
	OwnerName      string `json:"owner_name"`
	OwnerAvatar    string `json:"owner_avatar"`
	ShareCreatedAt string `json:"share_created_at"`
	ExpireAt       int64  `json:"expire_at"`
	FileCount      int64  `json:"file_count"`
	TotalSize      int64  `json:"total_size"`
	StatsAt        string `json:"stats_at"`
	PassCode       string `json:"pass_code,omitempty"`
	CreatedAt      string `json:"created_at"`
}

type backupVideoFavorite struct {
	ShareID     string `json:"share_id"`
	FileID      string `json:"file_id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	Owner       string `json:"owner"`
	ShareTitle  string `json:"share_title"`
	DisplayName string `json:"display_name"`
	GroupLabel  string `json:"group_label"`
	PassCode    string `json:"pass_code,omitempty"`
	CreatedAt   string `json:"created_at"`
}

type backupVideoGroup struct {
	Name string `json:"name"`
}

type restoreResult struct {
	SettingsOverwritten int                `json:"settings_overwritten"`
	Accounts            restoreCounts      `json:"accounts"`
	ShareFavorites      restoreCounts      `json:"share_favorites"`
	VideoFavorites      restoreCounts      `json:"video_favorites"`
	VideoGroups         restoreGroupCounts `json:"video_groups"`
}

type restoreCounts struct {
	Added   int `json:"added"`
	Skipped int `json:"skipped"`
}

type restoreGroupCounts struct {
	Added  int `json:"added"`
	Merged int `json:"merged"`
}

// registerBackupRoutes exports one user's favourites and settings as a single
// JSON file and imports it back. The identity always comes from the gateway,
// so a backup can never name another user.
func registerBackupRoutes(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/backup", func(w http.ResponseWriter, r *http.Request) {
		id, _ := fnos.IdentityFrom(r.Context())
		doc, err := buildBackup(r.Context(), deps, id.UID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "导出备份失败")
			return
		}
		filename := "pikpak-backup-" + time.Now().Format("20060102") + ".json"
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(doc)
	})

	mux.HandleFunc("POST /api/backup/full", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSONBody(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req struct {
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(w, http.StatusRequestEntityTooLarge, "backup_too_large", "请求体过大，最大支持 1 MiB")
				return
			}
			writeError(w, http.StatusBadRequest, "bad_json", "请求体不是合法的 JSON")
			return
		}
		if !validBackupPassphrase(req.Passphrase) {
			writeError(w, http.StatusBadRequest, "backup_passphrase_short", "口令至少 8 位")
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		doc, err := buildFullBackup(r.Context(), deps, id.UID, id.IsAdmin)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "导出备份失败")
			return
		}
		env, err := encryptBackupDoc(req.Passphrase, doc)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "导出备份失败")
			return
		}
		filename := "pikpak-backup-full-" + time.Now().Format("20060102") + ".json"
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(env)
	})

	mux.HandleFunc("POST /api/restore", func(w http.ResponseWriter, r *http.Request) {
		raw, ok := readBackupBody(w, r)
		if !ok {
			return
		}
		var doc backupDocument
		var probe struct {
			Encrypted bool `json:"encrypted"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			writeError(w, http.StatusBadRequest, "bad_json", "备份文件不是合法的 JSON")
			return
		}
		if probe.Encrypted {
			var body struct {
				backupEnvelope
				Passphrase string `json:"passphrase"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				writeError(w, http.StatusBadRequest, "bad_json", "备份文件不是合法的 JSON")
				return
			}
			if body.Passphrase == "" {
				writeError(w, http.StatusBadRequest, "backup_passphrase_required", "备份已加密，请输入口令")
				return
			}
			decrypted, err := decryptBackupEnvelope(body.backupEnvelope, body.Passphrase)
			switch {
			case errors.Is(err, errBackupPassphrase):
				writeError(w, http.StatusBadRequest, "backup_passphrase_wrong", "口令错误，或备份文件已损坏")
				return
			case errors.Is(err, errBackupEnvelope):
				writeError(w, http.StatusBadRequest, "bad_backup_format", "备份文件格式不受支持或已损坏")
				return
			case err != nil:
				writeError(w, http.StatusInternalServerError, "internal", "恢复备份失败")
				return
			}
			if decrypted.Format != backupCryptoFormat {
				writeError(w, http.StatusBadRequest, "bad_backup_format", "备份文件格式不受支持或已损坏")
				return
			}
			doc = decrypted
		} else {
			if err := json.Unmarshal(raw, &doc); err != nil {
				writeError(w, http.StatusBadRequest, "bad_json", "备份文件不是合法的 JSON")
				return
			}
			if doc.Format != backupFormat {
				writeError(w, http.StatusBadRequest, "bad_backup_format", "备份文件格式不受支持或已损坏")
				return
			}
		}
		current := deps.Version
		if current == "" {
			current = version.Version
		}
		if versionNewer(doc.AppVersion, current) {
			writeError(w, http.StatusBadRequest, "backup_version_too_new", "备份文件来自更新版本的应用，请先升级应用后再恢复")
			return
		}
		id, _ := fnos.IdentityFrom(r.Context())
		result, err := restoreBackup(r.Context(), deps, id.UID, id.IsAdmin, doc)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "恢复备份失败")
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

// buildBackup reads only this user's rows plus the app-wide settings. The
// credentials table is never touched: an exported file must not carry an
// account's OAuth session.
func buildBackup(ctx context.Context, deps Deps, uid int) (backupDocument, error) {
	st := deps.Store
	doc := backupDocument{
		Format:         backupFormat,
		AppVersion:     deps.Version,
		ExportedAt:     time.Now().UTC().Format(time.RFC3339),
		Settings:       map[string]string{},
		ShareFavorites: []backupShareFavorite{},
		VideoFavorites: []backupVideoFavorite{},
		VideoGroups:    []backupVideoGroup{},
	}
	if doc.AppVersion == "" {
		doc.AppVersion = version.Version
	}

	for _, key := range backupGlobalSettingKeys {
		if v, err := st.GetSetting(ctx, key); err == nil {
			doc.Settings[key] = v
		}
	}
	for _, key := range backupUserSettingKeys {
		if v, err := st.GetUserSetting(ctx, uid, key); err == nil {
			doc.Settings[key] = v
		}
	}

	shares, err := st.ListShareFavorites(ctx, uid)
	if err != nil {
		return backupDocument{}, err
	}
	for _, fav := range shares {
		item := backupShareFavorite{
			ShareID:        fav.ShareID,
			Title:          fav.Title,
			DisplayTitle:   fav.DisplayTitle,
			Protected:      fav.Protected,
			OwnerName:      fav.OwnerName,
			OwnerAvatar:    fav.OwnerAvatar,
			ShareCreatedAt: fav.ShareCreatedAt,
			ExpireAt:       fav.ExpireAt,
			FileCount:      fav.FileCount,
			TotalSize:      fav.TotalSize,
			StatsAt:        fav.StatsAt,
			CreatedAt:      backupTime(fav.CreatedAt),
		}
		// The list path deliberately keeps the code sealed; a backup carries it
		// so a restored protected share opens without asking again.
		if full, err := st.GetShareFavorite(ctx, uid, fav.ID); err == nil {
			item.PassCode = full.PassCode
		}
		doc.ShareFavorites = append(doc.ShareFavorites, item)
	}

	videos, err := st.ListVideoFavorites(ctx, uid)
	if err != nil {
		return backupDocument{}, err
	}
	groupNames := map[string]bool{}
	for _, fav := range videos {
		item := backupVideoFavorite{
			ShareID:     fav.ShareID,
			FileID:      fav.FileID,
			Name:        fav.Name,
			Size:        fav.Size,
			Owner:       fav.Owner,
			ShareTitle:  fav.ShareTitle,
			DisplayName: fav.DisplayName,
			GroupLabel:  fav.GroupLabel,
			CreatedAt:   backupTime(fav.CreatedAt),
		}
		if full, err := st.GetVideoFavorite(ctx, uid, fav.ID); err == nil {
			item.PassCode = full.PassCode
		}
		doc.VideoFavorites = append(doc.VideoFavorites, item)
		if label := strings.TrimSpace(fav.GroupLabel); label != "" {
			groupNames[label] = true
		}
	}
	names := make([]string, 0, len(groupNames))
	for name := range groupNames {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		doc.VideoGroups = append(doc.VideoGroups, backupVideoGroup{Name: name})
	}
	return doc, nil
}

// buildFullBackup extends the plain export with this user's account sessions,
// so a file can restore a binding on another machine without re-authorizing.
// Only accounts that actually hold a credential are written: a status-only row
// is not a login, and importing it would fake a bound account with no token.
func buildFullBackup(ctx context.Context, deps Deps, uid int, isAdmin bool) (backupDocument, error) {
	doc, err := buildBackup(ctx, deps, uid)
	if err != nil {
		return backupDocument{}, err
	}
	doc.Format = backupCryptoFormat

	accounts, err := deps.Store.ListAccounts(ctx, uid)
	if err != nil {
		return backupDocument{}, err
	}
	for _, a := range accounts {
		// The SetAccountStatus fallback inserts a row with no id; it carries
		// no credential to export either.
		if a.ID == "" {
			continue
		}
		cred, err := deps.Store.GetAccountCredential(ctx, uid, a.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return backupDocument{}, err
		}
		doc.Accounts = append(doc.Accounts, backupAccount{
			PikPakSub:        a.PikPakSub,
			DisplayName:      a.DisplayName,
			Avatar:           a.Avatar,
			VIPType:          a.VIPType,
			VIPExpire:        a.VIPExpire,
			Status:           a.Status,
			BoundAt:          backupTime(a.BoundAt),
			AuthType:         cred.AuthType,
			ClientID:         cred.ClientID,
			AccessToken:      cred.AccessToken,
			RefreshToken:     cred.RefreshToken,
			DeviceID:         cred.DeviceID,
			AccessExpiresAt:  backupTime(cred.AccessExpiresAt),
			RefreshExpiresAt: backupTime(cred.RefreshExpiresAt),
			Scopes:           cred.Scopes,
		})
	}

	// The search key is global to the machine, so only an admin's export
	// carries it. An empty value is the same as unset.
	if isAdmin {
		if key, err := deps.Store.GetSetting(ctx, "search_api_key"); err == nil && key != "" {
			doc.Settings["search_api_key"] = key
		}
	}
	return doc, nil
}

// restoreBackup merges favourites, accounts and settings. It validates the
// document before calling it, so a rejected format never leaves a half import.
func restoreBackup(ctx context.Context, deps Deps, uid int, isAdmin bool, doc backupDocument) (restoreResult, error) {
	st := deps.Store
	result := restoreResult{}

	for key, value := range doc.Settings {
		if _, ok := settingSpecs[key]; !ok {
			continue
		}
		// The search key is machine-wide and secret: only an admin may set it,
		// and only into a slot that is still empty. Every other key keeps the
		// overwrite behaviour.
		if key == "search_api_key" {
			if !isAdmin {
				continue
			}
			current, err := st.GetSetting(ctx, key)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return result, err
			}
			if err == nil && current != "" {
				continue
			}
		}
		// A download directory grant belongs to the machine the backup came
		// from, so the restore writes the saved path as-is instead of asking
		// this machine's ACL guard about it.
		var err error
		if isGlobalSettingKey(key) {
			err = st.SetSetting(ctx, key, value)
		} else {
			err = st.SetUserSetting(ctx, uid, key, value)
		}
		if err != nil {
			return result, err
		}
		result.SettingsOverwritten++
	}

	for _, item := range doc.Accounts {
		matched, err := matchesLocalAccount(ctx, st, uid, item)
		if err != nil {
			return result, err
		}
		if matched {
			result.Accounts.Skipped++
			continue
		}
		// pikpak_accounts.id is a global primary key, so an imported account
		// always gets a fresh local id rather than reusing the exported one.
		accountID, err := store.NewAccountID()
		if err != nil {
			return result, err
		}
		if err := st.PutAccount(ctx, store.PikPakAccount{
			ID:          accountID,
			UID:         uid,
			PikPakSub:   item.PikPakSub,
			DisplayName: item.DisplayName,
			Avatar:      item.Avatar,
			VIPType:     item.VIPType,
			VIPExpire:   item.VIPExpire,
			Status:      normalizeAccountStatus(item.Status),
			BoundAt:     parseBackupTime(item.BoundAt),
		}); err != nil {
			return result, err
		}
		// PutCredential seals the tokens under this machine's master key. On a
		// failure, drop the account row so a half-imported account is not left
		// without its session.
		if err := st.PutCredential(ctx, store.Credential{
			UID:              uid,
			AccountID:        accountID,
			AuthType:         item.AuthType,
			ClientID:         item.ClientID,
			AccessToken:      item.AccessToken,
			RefreshToken:     item.RefreshToken,
			DeviceID:         item.DeviceID,
			AccessExpiresAt:  parseBackupTime(item.AccessExpiresAt),
			RefreshExpiresAt: parseBackupTime(item.RefreshExpiresAt),
			Scopes:           item.Scopes,
		}); err != nil {
			_ = st.DeleteAccount(ctx, uid, accountID)
			return result, err
		}
		result.Accounts.Added++
	}

	for _, item := range doc.ShareFavorites {
		shareID := strings.TrimSpace(item.ShareID)
		if shareID == "" {
			continue
		}
		inserted, err := st.InsertShareFavoriteIfAbsent(ctx, uid, store.ShareFavorite{
			ShareID:        shareID,
			Title:          item.Title,
			DisplayTitle:   item.DisplayTitle,
			OwnerName:      item.OwnerName,
			OwnerAvatar:    item.OwnerAvatar,
			ShareCreatedAt: item.ShareCreatedAt,
			ExpireAt:       item.ExpireAt,
			FileCount:      item.FileCount,
			TotalSize:      item.TotalSize,
			StatsAt:        item.StatsAt,
			PassCode:       item.PassCode,
			CreatedAt:      parseBackupTime(item.CreatedAt),
		})
		if err != nil {
			return result, err
		}
		if inserted {
			result.ShareFavorites.Added++
		} else {
			result.ShareFavorites.Skipped++
		}
	}

	beforeGroups := map[string]bool{}
	local, err := st.ListVideoFavorites(ctx, uid)
	if err != nil {
		return result, err
	}
	for _, fav := range local {
		if label := strings.TrimSpace(fav.GroupLabel); label != "" {
			beforeGroups[label] = true
		}
	}

	addedGroups := map[string]bool{}
	for _, item := range doc.VideoFavorites {
		shareID := strings.TrimSpace(item.ShareID)
		fileID := strings.TrimSpace(item.FileID)
		if shareID == "" || fileID == "" {
			continue
		}
		inserted, err := st.InsertVideoFavoriteIfAbsent(ctx, uid, store.VideoFavorite{
			ShareID:     shareID,
			FileID:      fileID,
			Name:        item.Name,
			Size:        item.Size,
			Owner:       item.Owner,
			ShareTitle:  item.ShareTitle,
			DisplayName: item.DisplayName,
			GroupLabel:  item.GroupLabel,
			PassCode:    item.PassCode,
			CreatedAt:   parseBackupTime(item.CreatedAt),
		})
		if err != nil {
			return result, err
		}
		if inserted {
			result.VideoFavorites.Added++
			if label := strings.TrimSpace(item.GroupLabel); label != "" {
				addedGroups[label] = true
			}
		} else {
			result.VideoFavorites.Skipped++
		}
	}

	// Groups live only as labels on saved videos. A name in the backup is
	// merged when the local list already has it, and added only when an
	// imported video actually brought it in.
	names := map[string]bool{}
	for _, group := range doc.VideoGroups {
		if name := strings.TrimSpace(group.Name); name != "" {
			names[name] = true
		}
	}
	for _, item := range doc.VideoFavorites {
		if name := strings.TrimSpace(item.GroupLabel); name != "" {
			names[name] = true
		}
	}
	for name := range names {
		switch {
		case beforeGroups[name]:
			result.VideoGroups.Merged++
		case addedGroups[name]:
			result.VideoGroups.Added++
		}
	}
	return result, nil
}

// matchesLocalAccount reports whether an imported account is already bound for
// uid. The stable PikPak subject wins; without one, the credential's client_id
// and device_id pair identifies the login. A document carrying neither key is
// always treated as a new account.
func matchesLocalAccount(ctx context.Context, st *store.Store, uid int, item backupAccount) (bool, error) {
	if item.PikPakSub != "" {
		_, err := st.AccountIDBySub(ctx, uid, item.PikPakSub)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return false, err
		}
		return false, nil
	}
	if item.ClientID == "" && item.DeviceID == "" {
		return false, nil
	}
	local, err := st.ListAccounts(ctx, uid)
	if err != nil {
		return false, err
	}
	for _, a := range local {
		if a.ID == "" {
			continue
		}
		cred, err := st.GetAccountCredential(ctx, uid, a.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		if cred.ClientID == item.ClientID && cred.DeviceID == item.DeviceID {
			return true, nil
		}
	}
	return false, nil
}

// normalizeAccountStatus keeps the three statuses the UI understands and folds
// anything else (an older or corrupted backup) onto active.
func normalizeAccountStatus(status string) string {
	switch status {
	case "active", "reauth_required", "disabled":
		return status
	default:
		return "active"
	}
}

// readBackupBody enforces the JSON content type and the 8 MiB cap. Both backup
// formats share it, so a malformed or oversized upload gets the same codes.
func readBackupBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if !requireJSONBody(w, r) {
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBackupBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "backup_too_large", "备份文件过大，最大支持 8 MiB")
			return nil, false
		}
		writeError(w, http.StatusBadRequest, "bad_json", "备份文件不是合法的 JSON")
		return nil, false
	}
	return raw, true
}

func isGlobalSettingKey(key string) bool {
	if globalOnlySettings[key] {
		return true
	}
	for _, k := range backupGlobalSettingKeys {
		if k == key {
			return true
		}
	}
	return false
}

func backupTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func parseBackupTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// versionNewer reports whether candidate is a later x.y.z release than current.
// An unparseable version (the dev builds call themselves "test") means the
// comparison is skipped rather than rejecting a usable file.
func versionNewer(candidate, current string) bool {
	a, okA := parseSemver(candidate)
	b, okB := parseSemver(current)
	if !okA || !okB {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func parseSemver(s string) ([3]int, bool) {
	var out [3]int
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return out, false
	}
	for i := 0; i < len(parts) && i < len(out); i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
