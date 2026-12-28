package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/probe"
	"fnos-pikpak/internal/store"
)

// The folders 完整播放 works with. A restore lands in Pack From Shared, which
// is reused on every later play; 临时 is an older folder that is purged first
// when room has to be made, never restored into.
const (
	videoFolderName    = "我的视频"
	tempFolderName     = "临时"
	packFromSharedName = "Pack From Shared"

	videoTaskTimeout  = 2 * time.Minute
	videoTaskInterval = 500 * time.Millisecond
)

// The errors a route or a job reports; the messages are the user-facing copy.
var (
	errSpaceInsufficient  = errors.New("空间不足：清理「我的视频/临时」和「Pack From Shared」后仍无法容纳该视频")
	errQuotaSettleTimeout = errors.New("网盘配额未及时更新")
	errNotBound           = errors.New("请先绑定 PikPak 账号")
	errSessionGone        = errors.New("分享会话已过期，请重新打开分享")
	errFavoriteMissing    = errors.New("收藏不存在")
	errSessionLoad        = errors.New("无法加载 PikPak 会话")
	errPassRequired       = errors.New("该分享需要访问密码")
	errPassWrong          = errors.New("分享访问密码不正确")
	errShareUnavailable   = errors.New("分享已失效或已被取消")
	errVideoNoLink        = errors.New("该文件没有可播放的链接")
	errReauth             = errors.New("PikPak 授权已失效，请重新绑定账号")
	errUpstream           = errors.New("PikPak 请求失败，请稍后重试")
	errAllAccountsFailed  = errors.New("所有账号都无法完成转存")
)

// videoPrepareRequest names the share video to prepare. A favorite carries a
// sealed pass code, so it reopens without asking; a share tab relies on its
// server-side session.
type videoPrepareRequest struct {
	ShareID string
	FileID  string
	// FavoriteID is positive when the video comes from 视频收藏夹.
	FavoriteID int64
}

// videoSource is the share file a prepare or preview plays. passCode is the
// code the share was opened with, so the account rotation can reopen the
// share under other accounts' identities.
type videoSource struct {
	shareID  string
	fileID   string
	token    string
	passCode string
	owner    string
	title    string
	favorite *store.VideoFavorite
}

// prepareVideo restores one share video into Pack From Shared, making room
// first, and returns a signed URL for that copy. A copy an earlier 完整播放
// left in ANY account's drive is reused: the video is never restored twice.
//
// 转存换号（spec §10）：先在默认账号上解析来源与 share link；任何账号的
// Pack From Shared 已有匹配副本就直接用副本账号播放并回写收藏；未命中则
// 按随机顺序逐账号：makeRoom → openShareAs → 保存待确认记录与原始快照 →
// RestoreShare → 确认副本。提交后响应丢失、task_id 为空或任务未落定时，
// 记录保留；重试先恢复这条记录并只读续查，不再清理或重新提交，避免重复
// 副本。只有提交前被明确拒绝时才换号，耗尽时报 errAllAccountsFailed。
func prepareVideo(ctx context.Context, deps Deps, uid int, req videoPrepareRequest) (videoPrepareResult, error) {
	// A previous submit may still be pending. Check that journal before
	// opening the share, fetching a link, cleaning folders or restoring:
	// after a restart the in-memory share session may be gone, but the copy
	// can still be confirmed from the saved account and snapshot.
	if attempt, ok, err := pendingRestoreForRequest(ctx, deps, uid, req); err != nil {
		return videoPrepareResult{}, err
	} else if ok {
		slog.InfoContext(ctx, "video_prepare_start", "uid", uid,
			"share_id", attempt.ShareID, "share_file_id", attempt.FileID)
		return continueRestoreAttempt(ctx, deps, uid, attempt)
	}

	client, err := deps.Sessions.ClientForAccount(ctx, uid, "")
	if errors.Is(err, pikpak.ErrNotBound) {
		return videoPrepareResult{}, errNotBound
	}
	if err != nil {
		return videoPrepareResult{}, errSessionLoad
	}

	// 来源与 share link 仍走默认账号：分享页和收藏夹都在默认账号下打开，
	// pass-code 会话也以它为键。
	acctID := defaultAccountID(ctx, deps, uid)
	source, err := resolveVideoSource(ctx, deps, uid, req, client, acctID)
	if err != nil {
		return videoPrepareResult{}, err
	}
	slog.InfoContext(ctx, "video_prepare_start", "uid", uid,
		"share_id", source.shareID, "share_file_id", source.fileID)
	link, err := client.GetShareFileLink(ctx, source.shareID, source.fileID, source.token)
	if err != nil {
		return videoPrepareResult{}, videoUpstreamMessage(err)
	}
	// 转存后的文件名 uses the local rename when there is one.
	targetName := link.Name
	if source.favorite != nil {
		if name := strings.TrimSpace(source.favorite.DisplayName); name != "" {
			targetName = name
		}
	}
	if source.favorite != nil {
		// Refresh the saved metadata so the favourites list shows the real
		// name, size and owner; the display name and pass code stay as saved.
		_, _ = deps.Store.AddVideoFavorite(ctx, uid, store.VideoFavorite{
			ShareID: source.shareID, FileID: source.fileID,
			Name: link.Name, Size: link.Size,
			Owner: source.owner, ShareTitle: source.title,
		})
	}

	// 复用关系表里的副本：完整播放不再按名字/大小在盘里猜。没有可用副本
	// 时才进入转存轮换。
	if res, ok, err := reuseShareFileCopy(ctx, deps, uid, source, targetName); err != nil {
		return videoPrepareResult{}, err
	} else if ok {
		// A confirmed relation is authoritative; any older pending row is
		// stale and must not cause a later confirmation loop.
		if deps.Store != nil {
			_ = deps.Store.DeleteRestoreAttempt(ctx, uid, source.shareID, source.fileID)
		}
		slog.InfoContext(ctx, "video_prepare_reuse", "uid", uid,
			"share_id", source.shareID, "share_file_id", source.fileID,
			"file_id", res.FileID, "account_id", res.AccountID, "stage", "reuse")
		return res, nil
	}

	// A previous submit may have succeeded without a usable response, or the
	// process may have restarted while it was pending. Resume it read-only
	// before any cleanup or account rotation.
	if attempt, err := deps.Store.GetRestoreAttempt(ctx, uid, source.shareID, source.fileID); err == nil {
		return continueRestoreAttempt(ctx, deps, uid, attempt)
	} else if !errors.Is(err, store.ErrNotFound) {
		return videoPrepareResult{}, err
	}

	accounts, err := deps.Store.ListAccounts(ctx, uid)
	if err != nil {
		return videoPrepareResult{}, errSessionLoad
	}
	rotation := shuffledActives(accounts)
	if len(accounts) == 0 {
		// A user bound before accounts existed owns exactly the legacy
		// placeholder identity; it is the only account to try.
		if fallback, err := deps.resolveAccount(ctx, uid, ""); err == nil {
			rotation = []store.PikPakAccount{fallback}
		}
	}
	var failures []string
	for _, acct := range rotation {
		res, reason, err := restoreOnAccount(ctx, deps, uid, acct, source, link, targetName)
		if err != nil {
			// The failure would repeat on every account (share-level
			// refusal) or happened after the restore task settled and the
			// copy exists — either way, report instead of rotating.
			return videoPrepareResult{}, err
		}
		if reason == "" {
			return res, nil
		}
		failures = append(failures, accountLabel(acct)+"："+reason)
	}
	slog.WarnContext(ctx, "video_prepare_all_accounts_failed", "uid", uid,
		"share_id", source.shareID, "share_file_id", source.fileID,
		"reason", strings.Join(failures, "；"))
	return videoPrepareResult{}, fmt.Errorf("%w：%s", errAllAccountsFailed, strings.Join(failures, "；"))
}

// restoreOnAccount runs one account's restore pipeline: snapshot the folders,
// make room, open the share as this account, persist the attempt and its
// original snapshot, submit once, then confirm the copy. It answers one of
// three ways:
//
//	(result, "", nil)  the copy exists on this account — done
//	({}, reason, nil)  this account was definitively refused before submit;
//	                   try the next one
//	({}, "", err)      stop and report err: the refusal travels with the
//	                   share, or a restore may already have been accepted and
//	                   its pending attempt must be resumed instead of rotating
func restoreOnAccount(ctx context.Context, deps Deps, uid int, acct store.PikPakAccount, source videoSource, link pikpak.ShareFileLink, targetName string) (videoPrepareResult, string, error) {
	client, err := deps.Sessions.ClientForAccount(ctx, uid, acct.ID)
	if err != nil {
		return videoPrepareResult{}, "无法加载会话", nil
	}

	// PikPak drops a restored share into the root folder "Pack From Shared",
	// creating it on the first restore; older accounts see the file in the
	// root itself. Both are snapshotted before the restore so the freshly
	// restored file can be told apart from same-named files already there.
	beforeRoot, err := client.ListAllFiles(ctx, "")
	if err != nil {
		return videoPrepareResult{}, rotateReason(err), nil
	}
	var beforePack []pikpak.File
	if pack, ok := findFolder(beforeRoot, packFromSharedName); ok {
		if beforePack, err = client.ListAllFiles(ctx, pack.ID); err != nil {
			return videoPrepareResult{}, rotateReason(err), nil
		}
	}

	if err := makeRoom(ctx, client, link.Size, roomScope{uid: uid, accountID: acct.ID}); err != nil {
		slog.WarnContext(ctx, "restore_make_room_failed", "uid", uid,
			"share_id", source.shareID, "share_file_id", source.fileID,
			"account_id", acct.ID, "err", err)
		return videoPrepareResult{}, rotateReason(err), nil
	}
	knownRoot := fileIDs(beforeRoot)
	knownPack := fileIDs(beforePack)
	token, _, err := openShareAs(ctx, deps, uid, acct, client, source.shareID, source.passCode)
	if err != nil {
		switch {
		case errors.Is(err, pikpak.ErrPassCodeRequired):
			return videoPrepareResult{}, "", errPassRequired
		case errors.Is(err, pikpak.ErrPassCodeWrong):
			return videoPrepareResult{}, "", errPassWrong
		case errors.Is(err, pikpak.ErrShareUnavailable):
			return videoPrepareResult{}, "", errShareUnavailable
		case !isAccountLevelErr(err):
			return videoPrepareResult{}, "", videoUpstreamMessage(err)
		}
		return videoPrepareResult{}, rotateReason(err), nil
	}

	// Save the pending attempt and its original snapshot atomically before
	// the non-idempotent POST. If the process dies or the response is lost,
	// the next prepare resumes this baseline instead of resubmitting.
	saved, created, err := deps.Store.CreateRestoreAttempt(ctx, uid, store.RestoreAttempt{
		ShareID: source.shareID, FileID: source.fileID, AccountID: acct.ID,
		ShareFileName: link.Name, TargetName: targetName,
		Owner: source.owner, Size: link.Size,
		BeforeRoot: sortedIDs(knownRoot), BeforePack: sortedIDs(knownPack),
	})
	if err != nil {
		slog.ErrorContext(ctx, "restore_attempt_save_failed", "uid", uid,
			"share_id", source.shareID, "share_file_id", source.fileID,
			"account_id", acct.ID, "err", err)
		return videoPrepareResult{}, "", errors.New("无法保存转存记录，请稍后重试")
	}
	if !created {
		// Another run already saved an attempt for this share file. Never
		// submit a second restore; continue confirming the saved one.
		res, err := continueRestoreAttempt(ctx, deps, uid, saved)
		if err != nil {
			return videoPrepareResult{}, "", err
		}
		return res, "", nil
	}

	restoreTaskID, err := client.RestoreShare(ctx, source.shareID, token, []string{source.fileID})
	if err != nil {
		if restoreSubmitUncertain(err) {
			// Response lost or the request may have been accepted. Keep the
			// pending row and only confirm read-only; never rotate accounts
			// or resubmit.
			slog.WarnContext(ctx, "restore_submit_uncertain", "uid", uid,
				"share_id", source.shareID, "share_file_id", source.fileID,
				"account_id", acct.ID, "err", err)
			res, cerr := confirmRestoreAttempt(ctx, deps, uid, client, saved)
			if cerr != nil {
				return videoPrepareResult{}, "", cerr
			}
			return res, "", nil
		}
		slog.WarnContext(ctx, "restore_submit_failed", "uid", uid,
			"share_id", source.shareID, "share_file_id", source.fileID,
			"account_id", acct.ID, "err", err)
		if derr := deps.Store.DeleteRestoreAttempt(ctx, uid, source.shareID, source.fileID); derr != nil {
			slog.WarnContext(ctx, "restore_attempt_delete_failed", "uid", uid,
				"share_id", source.shareID, "share_file_id", source.fileID,
				"account_id", acct.ID, "err", derr)
		}
		if !isAccountLevelErr(err) {
			return videoPrepareResult{}, "", videoUpstreamMessage(err)
		}
		return videoPrepareResult{}, rotateReason(err), nil
	}
	hasTaskID := strings.TrimSpace(restoreTaskID) != ""
	if hasTaskID {
		if serr := deps.Store.SetRestoreAttemptTaskID(ctx, uid, source.shareID, source.fileID, restoreTaskID); serr != nil {
			slog.WarnContext(ctx, "restore_task_id_save_failed", "uid", uid,
				"share_id", source.shareID, "share_file_id", source.fileID,
				"account_id", acct.ID, "err", serr)
		}
		saved.TaskID = restoreTaskID
	}
	slog.InfoContext(ctx, "restore_submitted", "uid", uid,
		"share_id", source.shareID, "share_file_id", source.fileID,
		"account_id", acct.ID, "task_id", restoreTaskID,
		"has_task_id", hasTaskID, "size", link.Size)

	res, err := confirmRestoreAttempt(ctx, deps, uid, client, saved)
	if err != nil {
		return videoPrepareResult{}, "", err
	}
	return res, "", nil
}

// rotateReason renders one account's failure for the all_accounts_failed
// envelope: redacted upstream text, exactly what the share-restore loop
// reports per account.
func rotateReason(err error) string {
	return strings.TrimSpace(probe.Redact(err.Error()))
}

// reuseShareFileCopy answers from the share-copy relation table: when the
// share file's current copy is still reachable (after untrashing it if
// needed), 完整播放 plays that copy instead of restoring again. A copy that is
// permanently gone — or whose account was unbound — drops the relation; a read
// that merely failed keeps it, so a transient outage cannot cause a duplicate
// restore.
func reuseShareFileCopy(ctx context.Context, deps Deps, uid int, source videoSource, targetName string) (videoPrepareResult, bool, error) {
	rel, err := deps.Store.GetShareFileCopy(ctx, uid, source.shareID, source.fileID)
	if errors.Is(err, store.ErrNotFound) {
		return videoPrepareResult{}, false, nil
	}
	if err != nil {
		return videoPrepareResult{}, false, err
	}
	client, err := deps.Sessions.ClientForAccount(ctx, uid, rel.AccountID)
	if err != nil {
		if errors.Is(err, pikpak.ErrNotBound) {
			_ = deps.Store.DeleteShareFileCopy(ctx, uid, source.shareID, source.fileID)
			return videoPrepareResult{}, false, nil
		}
		return videoPrepareResult{}, false, errSessionLoad
	}

	file, err := client.FileDetail(ctx, rel.CopyID)
	trashed := false
	if err != nil {
		if !fileGone(err) {
			// Network, auth or upstream failure: the copy may still exist, so
			// keep the relation and report instead of restoring a duplicate.
			return videoPrepareResult{}, false, videoUpstreamMessage(err)
		}
		// A 404 can mean the copy sits in the trash. Only a trash listing
		// that also lacks it proves the copy is gone for good.
		f, ok, terr := findFileInTrash(ctx, client, rel.CopyID)
		if terr != nil {
			return videoPrepareResult{}, false, videoUpstreamMessage(terr)
		}
		if !ok {
			_ = deps.Store.DeleteShareFileCopy(ctx, uid, source.shareID, source.fileID)
			return videoPrepareResult{}, false, nil
		}
		file, trashed = f, true
	}
	if file.Trashed {
		trashed = true
	}
	if trashed {
		taskID, err := client.BatchUntrash(ctx, []string{rel.CopyID})
		if err != nil {
			return videoPrepareResult{}, false, videoUpstreamMessage(err)
		}
		if _, err := waitTask(ctx, client, taskID); err != nil {
			return videoPrepareResult{}, false, err
		}
		if f, err := client.FileDetail(ctx, rel.CopyID); err == nil {
			file = f
		}
		file.Trashed = false
	}
	if file.ID == "" {
		file.ID = rel.CopyID
	}
	if file.Name != targetName {
		if err := client.Rename(ctx, rel.CopyID, targetName); err != nil {
			return videoPrepareResult{}, false, videoUpstreamMessage(err)
		}
		file.Name = targetName
	}
	res, err := finishedVideoResult(ctx, deps, client, uid, rel.AccountID, file)
	return res, true, err
}

// recordShareFileCopy records where the share file's copy now lives. The old
// share-cache restored flag is no longer written: every response computes the
// badge from this table.
func recordShareFileCopy(ctx context.Context, deps Deps, uid int, shareID, fileID, accountID, copyID, name, owner string) {
	if deps.Store == nil {
		return
	}
	_ = deps.Store.PutShareFileCopy(ctx, uid, store.ShareFileCopy{
		ShareID: shareID, FileID: fileID, AccountID: accountID, CopyID: copyID,
		Name: name, Owner: owner,
	})
}

// finishedVideoResult signs the proxy URL under the copy's own account and,
// when 设置 says IINA, adds the file's own CDN link so the external player
// never goes through the proxy.
func finishedVideoResult(ctx context.Context, deps Deps, client *pikpak.Client, uid int, accountID string, file pikpak.File) (videoPrepareResult, error) {
	out, err := signVideoResult(ctx, deps, uid, accountID, file)
	if err != nil {
		return videoPrepareResult{}, err
	}
	if videoPlayer(ctx, deps, uid) == "iina" {
		link, err := client.GetDownloadLink(ctx, file.ID)
		if err != nil {
			return videoPrepareResult{}, videoUpstreamMessage(err)
		}
		if link.URL == "" {
			return videoPrepareResult{}, errVideoNoLink
		}
		out.DirectURL = link.URL
	}
	return out, nil
}

// previewShareVideo signs the share's own stream URL: nothing is restored, so
// the video plays straight from the share. It acts as the default account,
// the same one the share browser opens with.
func previewShareVideo(ctx context.Context, deps Deps, uid int, req videoPrepareRequest) (videoPreviewResult, error) {
	client, err := deps.Sessions.ClientForAccount(ctx, uid, "")
	if errors.Is(err, pikpak.ErrNotBound) {
		return videoPreviewResult{}, errNotBound
	}
	if err != nil {
		return videoPreviewResult{}, errSessionLoad
	}
	acctID := defaultAccountID(ctx, deps, uid)
	source, err := resolveVideoSource(ctx, deps, uid, req, client, acctID)
	if err != nil {
		return videoPreviewResult{}, err
	}
	link, err := client.GetShareFileLink(ctx, source.shareID, source.fileID, source.token)
	if err != nil {
		return videoPreviewResult{}, videoUpstreamMessage(err)
	}
	token, err := signShareStreamToken(ctx, deps, uid, acctID, source.shareID, source.fileID, time.Now())
	if err != nil {
		return videoPreviewResult{}, err
	}
	out := videoPreviewResult{
		StreamURL: "/api/share/stream/" + url.PathEscape(source.shareID) + "/" + url.PathEscape(source.fileID) + "?t=" + token,
	}
	if videoPlayer(ctx, deps, uid) == "iina" {
		out.DirectURL = link.URL
	}
	return out, nil
}

// videoPreviewResult is what 预览 answers: the proxy URL the built-in player
// uses, and, for IINA, the share's own CDN link.
type videoPreviewResult struct {
	StreamURL string `json:"stream_url"`
	DirectURL string `json:"direct_url,omitempty"`
}

// videoPlayer returns "iina" when the user chose IINA in 设置, else "builtin".
func videoPlayer(ctx context.Context, deps Deps, uid int) string {
	if deps.Store == nil {
		return "builtin"
	}
	if deps.Store.EffectiveSetting(ctx, uid, "player") == "iina" {
		return "iina"
	}
	return "builtin"
}

// resolveVideoSource locates the share file a prepare or preview asks for.
// acctID is the account the caller acts as — the key the share's pass-code
// session is stored under.
func resolveVideoSource(ctx context.Context, deps Deps, uid int, req videoPrepareRequest, client *pikpak.Client, acctID string) (videoSource, error) {
	if req.FavoriteID > 0 {
		fav, err := deps.Store.GetVideoFavorite(ctx, uid, req.FavoriteID)
		if errors.Is(err, store.ErrNotFound) {
			return videoSource{}, errFavoriteMissing
		}
		if err != nil {
			return videoSource{}, errors.New("读取收藏失败")
		}
		info, err := client.GetShare(ctx, fav.ShareID, fav.PassCode)
		if err != nil {
			return videoSource{}, videoUpstreamMessage(err)
		}
		deps.ShareSessions.put(uid, acctID, fav.ShareID, info.PassCodeToken, fav.PassCode, time.Now())
		return videoSource{
			shareID: fav.ShareID, fileID: fav.FileID,
			token: info.PassCodeToken, passCode: fav.PassCode,
			owner: info.Owner, title: info.Title,
			favorite: &fav,
		}, nil
	}
	token, passCode, ok := deps.ShareSessions.get(uid, acctID, req.ShareID, time.Now())
	if !ok {
		return videoSource{}, errSessionGone
	}
	return videoSource{
		shareID: req.ShareID, fileID: req.FileID,
		token: token, passCode: passCode,
	}, nil
}

// videoUpstreamMessage turns the upstream errors a person can act on into
// Chinese copy; anything else stays generic rather than leaking a URL.
func videoUpstreamMessage(err error) error {
	switch {
	case errors.Is(err, pikpak.ErrPassCodeRequired):
		return errPassRequired
	case errors.Is(err, pikpak.ErrPassCodeWrong):
		return errPassWrong
	case errors.Is(err, pikpak.ErrShareUnavailable):
		return errShareUnavailable
	case errors.Is(err, pikpak.ErrNoDownloadLink):
		return errVideoNoLink
	case errors.Is(err, pikpak.ErrReauthRequired):
		return errReauth
	default:
		return errUpstream
	}
}

func findFolder(files []pikpak.File, name string) (pikpak.File, bool) {
	for _, f := range files {
		if f.Kind == "drive#folder" && f.Name == name {
			return f, true
		}
	}
	return pikpak.File{}, false
}

// quotaPollInterval and quotaSettleTimeout bound how long one delete waits for
// PikPak's quota usage to catch up. quotaNow and quotaSleep are variables so
// tests can drive the polling with a fake clock instead of wall-clock sleeps.
var (
	quotaPollInterval  = 500 * time.Millisecond
	quotaSettleTimeout = 5 * time.Second
	quotaNow           = time.Now
	quotaSleep         = quotaSleepContext
)

func quotaSleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type quotaState struct {
	free  int64
	usage int64
}

type quotaOutcome int

const (
	quotaConvergedEnough quotaOutcome = iota
	quotaConvergedStillShort
	quotaLagTimeout
)

type quotaWaitResult struct {
	state    quotaState
	outcome  quotaOutcome
	attempts int
}

// quotaSettleTimeoutError distinguishes a lagging quota reading from a truly
// full drive. It is account-level: another account has its own quota and may
// still restore the file.
type quotaSettleTimeoutError struct {
	Deleted    int
	LastTaskID string
	Free       int64
	Need       int64
	Timeout    time.Duration
	Attempts   int
	LastUsage  int64
}

func (e *quotaSettleTimeoutError) Error() string {
	lastTask := e.LastTaskID
	if lastTask == "" {
		lastTask = "无"
	}
	wait := e.Timeout.String()
	if e.Timeout > 0 && e.Timeout%time.Second == 0 {
		wait = fmt.Sprintf("%d 秒", int(e.Timeout/time.Second))
	}
	return fmt.Sprintf("%v：已删除 %d 个文件（最后一个删除任务 task_id=%s），但网盘配额在 %s内未更新。为避免多删文件已暂停清理，请稍后重试（上次观测可用 %d 字节，需要 %d 字节）",
		errQuotaSettleTimeout, e.Deleted, lastTask, wait, e.Free, e.Need)
}

func (e *quotaSettleTimeoutError) Unwrap() error { return errQuotaSettleTimeout }

type roomScope struct {
	uid       int
	accountID string
}

type cleanupCandidate struct {
	file  pikpak.File
	stage string
}

type roomCleanup struct {
	uid        int
	accountID  string
	deletedIDs []string
	taskIDs    []string
	failedIDs  map[string]bool
}

func (c *roomCleanup) recordBatch(files []cleanupCandidate, taskID string) {
	for _, f := range files {
		c.deletedIDs = append(c.deletedIDs, f.file.ID)
	}
	if len(files) > 0 && taskID != "" {
		c.taskIDs = append(c.taskIDs, taskID)
	}
}

func (c *roomCleanup) markFailed(fileID string) {
	if c.failedIDs == nil {
		c.failedIDs = make(map[string]bool)
	}
	c.failedIDs[fileID] = true
}

// forgetDeleted removes selected files that turned out to be still present
// from the deleted accounting, so later timeout errors report only real
// deletions.
func (c *roomCleanup) forgetDeleted(files []cleanupCandidate) {
	if len(files) == 0 {
		return
	}
	present := make(map[string]bool, len(files))
	for _, f := range files {
		present[f.file.ID] = true
	}
	kept := c.deletedIDs[:0]
	for _, id := range c.deletedIDs {
		if !present[id] {
			kept = append(kept, id)
		}
	}
	c.deletedIDs = kept
}

func (c *roomCleanup) lastTaskID() string {
	if len(c.taskIDs) == 0 {
		return ""
	}
	return c.taskIDs[len(c.taskIDs)-1]
}

// makeRoom frees enough quota for need bytes. Each round plans one batch from
// the oldest files in 我的视频/临时 first and then the oldest files in Pack From
// Shared, stopping as soon as the planned sizes cover the current shortfall.
// The batch is submitted in one BatchDelete call; once every delete task has
// settled, quota is polled until it catches up before deciding whether to stop
// or plan the next batch. PikPak's usage figure lags the delete task, so
// deleting on a stale reading would empty both folders and still report
// insufficient space.
func makeRoom(ctx context.Context, client *pikpak.Client, need int64, scopes ...roomScope) error {
	if need <= 0 {
		return nil
	}
	var scope roomScope
	if len(scopes) > 0 {
		scope = scopes[0]
	}
	state, err := readQuota(ctx, client)
	if err != nil {
		return videoUpstreamMessage(err)
	}
	slog.InfoContext(ctx, "make_room_start", "uid", scope.uid, "account_id", scope.accountID,
		"need_bytes", need, "free_bytes", state.free)
	if state.free >= need {
		return nil
	}

	cleanup := &roomCleanup{uid: scope.uid, accountID: scope.accountID}
	var outcome quotaOutcome
	for {
		if state.free >= need {
			return nil
		}
		gap := need - state.free
		candidates, err := listCleanupCandidates(ctx, client)
		if err != nil {
			return videoUpstreamMessage(err)
		}
		batch := planCleanupBatch(candidates, gap, cleanup.failedIDs)
		if len(batch) == 0 {
			slog.WarnContext(ctx, "make_room_insufficient", "uid", scope.uid, "account_id", scope.accountID,
				"need_bytes", need, "free_bytes", state.free, "result", "insufficient")
			return fmt.Errorf("%w（已确认配额更新，当前可用 %d 字节，需要 %d 字节）", errSpaceInsufficient, state.free, need)
		}
		stage := batchStage(batch)
		state, outcome, err = executeCleanupBatch(ctx, client, cleanup, batch, state, need, stage)
		if err != nil {
			return err
		}
		if outcome == quotaConvergedEnough {
			slog.InfoContext(ctx, "make_room_ok", "uid", scope.uid, "account_id", scope.accountID,
				"need_bytes", need, "free_bytes", state.free, "stage", stage)
			return nil
		}
	}
}

// listCleanupCandidates returns live files from 我的视频/临时 followed by live
// files from Pack From Shared, each folder sorted oldest first. Folders and
// trashed entries are left alone: folders are cheap and may be someone's
// structure, and trashed files are not live quota candidates.
func listCleanupCandidates(ctx context.Context, client *pikpak.Client) ([]cleanupCandidate, error) {
	root, err := client.ListAllFiles(ctx, "")
	if err != nil {
		return nil, err
	}
	type stageFolder struct {
		id    string
		stage string
	}
	var folders []stageFolder
	if videoFolder, ok := findFolder(root, videoFolderName); ok {
		children, err := client.ListAllFiles(ctx, videoFolder.ID)
		if err != nil {
			return nil, err
		}
		if temp, ok := findFolder(children, tempFolderName); ok {
			folders = append(folders, stageFolder{id: temp.ID, stage: "temp"})
		}
	}
	if pack, ok := findFolder(root, packFromSharedName); ok {
		folders = append(folders, stageFolder{id: pack.ID, stage: "pack"})
	}

	var candidates []cleanupCandidate
	for _, folder := range folders {
		items, err := client.ListAllFiles(ctx, folder.id)
		if err != nil {
			return nil, err
		}
		files := make([]pikpak.File, 0, len(items))
		for _, f := range items {
			if f.Kind == "drive#file" && !f.Trashed && f.Size > 0 {
				files = append(files, f)
			}
		}
		sort.SliceStable(files, func(i, j int) bool {
			return modifiedSortKey(files[i]) < modifiedSortKey(files[j])
		})
		for _, f := range files {
			candidates = append(candidates, cleanupCandidate{file: f, stage: folder.stage})
		}
	}
	return candidates, nil
}

// planCleanupBatch takes candidates oldest first, skipping files whose delete
// already failed in this cleanup, and stops immediately once the accumulated
// size covers gap. Files after the cutoff are deliberately not selected.
func planCleanupBatch(candidates []cleanupCandidate, gap int64, failed map[string]bool) []cleanupCandidate {
	if gap <= 0 {
		return nil
	}
	var batch []cleanupCandidate
	var total int64
	for _, candidate := range candidates {
		if failed[candidate.file.ID] {
			continue
		}
		batch = append(batch, candidate)
		total += candidate.file.Size
		if total >= gap {
			break
		}
	}
	return batch
}

func readQuota(ctx context.Context, client *pikpak.Client) (quotaState, error) {
	about, err := client.About(ctx)
	if err != nil {
		return quotaState{}, err
	}
	return quotaState{
		free:  about.QuotaLimit - about.QuotaUsage,
		usage: about.QuotaUsage,
	}, nil
}

// waitQuotaAfterDelete polls About immediately after a delete batch settles.
// It stops as soon as the reported free space covers need, or once usage has
// dropped below prevUsage and two consecutive reads agree that it stopped
// falling (the release is accounted for, just not enough). If nothing changes
// before timeout it reports quotaLagTimeout so the caller stops cleaning.
func waitQuotaAfterDelete(ctx context.Context, client *pikpak.Client, prevUsage, need int64, timeout time.Duration) (quotaWaitResult, error) {
	deadline := quotaNow().Add(timeout)
	attempts := 0
	sawDrop := false
	stableReads := 0
	lastReadUsage := prevUsage
	for {
		state, err := readQuota(ctx, client)
		if err != nil {
			return quotaWaitResult{}, err
		}
		attempts++
		if state.free >= need {
			return quotaWaitResult{state: state, outcome: quotaConvergedEnough, attempts: attempts}, nil
		}
		if state.usage < prevUsage {
			sawDrop = true
		}
		if sawDrop {
			switch {
			case state.usage < lastReadUsage:
				stableReads = 1
			case state.usage == lastReadUsage:
				stableReads++
			default:
				stableReads = 0
				sawDrop = state.usage < prevUsage
			}
			if stableReads >= 2 {
				return quotaWaitResult{state: state, outcome: quotaConvergedStillShort, attempts: attempts}, nil
			}
		}
		lastReadUsage = state.usage
		now := quotaNow()
		if !now.Before(deadline) {
			return quotaWaitResult{state: state, outcome: quotaLagTimeout, attempts: attempts}, nil
		}
		wait := quotaPollInterval
		if remaining := deadline.Sub(now); remaining < wait {
			wait = remaining
		}
		if wait < 0 {
			wait = 0
		}
		if err := quotaSleep(ctx, wait); err != nil {
			return quotaWaitResult{}, err
		}
	}
}

func batchStage(batch []cleanupCandidate) string {
	stage := ""
	for _, candidate := range batch {
		if stage == "" {
			stage = candidate.stage
		} else if stage != candidate.stage {
			return "temp+pack"
		}
	}
	if stage == "" {
		return "temp"
	}
	return stage
}

func candidateFileIDs(files []cleanupCandidate) []string {
	ids := make([]string, 0, len(files))
	for _, f := range files {
		ids = append(ids, f.file.ID)
	}
	return ids
}

// executeCleanupBatch submits one planned batch and waits for its delete task.
// A task failure can still leave part of the batch deleted, so the actual
// filesystem state is reconciled before waiting for quota; only confirmed
// deletions count towards quota and the next batch's shortfall.
func executeCleanupBatch(ctx context.Context, client *pikpak.Client, cleanup *roomCleanup, batch []cleanupCandidate, state quotaState, need int64, stage string) (quotaState, quotaOutcome, error) {
	ids := candidateFileIDs(batch)
	taskID, submitErr := client.BatchDelete(ctx, ids)
	var taskErr error
	if submitErr == nil {
		taskErr = waitDeleteTask(ctx, client, taskID)
	}

	deleted := batch
	if submitErr != nil || taskErr != nil {
		failure := taskErr
		if submitErr != nil {
			failure = videoUpstreamMessage(submitErr)
		}
		actual, remaining, verifyErr := partitionDeletedBatch(ctx, client, batch)
		if verifyErr != nil {
			return state, quotaConvergedStillShort, failure
		}
		for _, f := range remaining {
			cleanup.markFailed(f.file.ID)
		}
		if len(actual) == 0 {
			return state, quotaConvergedStillShort, failure
		}
		taskIDs := []string{}
		if taskID != "" {
			taskIDs = append(taskIDs, taskID)
		}
		slog.WarnContext(ctx, "make_room_batch_partial", "uid", cleanup.uid, "account_id", cleanup.accountID,
			"deleted_count", len(actual), "deleted_ids", candidateFileIDs(actual),
			"task_ids", taskIDs, "need_bytes", need, "stage", stage, "err", failure)
		deleted = actual
	}

	expectedFree := state.free
	for _, f := range deleted {
		expectedFree += f.file.Size
	}
	cleanup.recordBatch(deleted, taskID)

	res, err := waitQuotaAfterDelete(ctx, client, state.usage, need, quotaSettleTimeout)
	if err != nil {
		return state, quotaConvergedStillShort, videoUpstreamMessage(err)
	}
	confirmed := deleted
	if res.outcome == quotaConvergedStillShort {
		// A delete task can report complete while leaving some selected files
		// behind. If the quota drop accounts for fewer bytes than the batch,
		// re-list once to find what actually disappeared; the next round then
		// plans from the real remaining shortfall and skips still-present files.
		var expectedBytes int64
		for _, f := range deleted {
			expectedBytes += f.file.Size
		}
		if actualDrop := state.usage - res.state.usage; actualDrop < expectedBytes {
			confirmed, _ = reconcileDeletedBatch(ctx, client, cleanup, batch, deleted)
		}
	}
	if res.outcome == quotaLagTimeout {
		// Before reporting a timeout, verify the selected files really left
		// the folders. A delete task can settle complete while silently
		// skipping some (or all) entries, and the timeout log/error must not
		// claim files that are still present.
		confirmed, _ = reconcileDeletedBatch(ctx, client, cleanup, batch, deleted)
		expectedFree = state.free
		for _, f := range confirmed {
			expectedFree += f.file.Size
		}
	}
	logCleanupDeletes(ctx, cleanup, confirmed, taskID)
	switch res.outcome {
	case quotaConvergedEnough, quotaConvergedStillShort:
		return res.state, res.outcome, nil
	case quotaLagTimeout:
		qerr := &quotaSettleTimeoutError{
			Deleted:    len(cleanup.deletedIDs),
			LastTaskID: cleanup.lastTaskID(),
			Free:       res.state.free,
			Need:       need,
			Timeout:    quotaSettleTimeout,
			Attempts:   res.attempts,
			LastUsage:  res.state.usage,
		}
		slog.WarnContext(ctx, "quota_settle_timeout",
			"uid", cleanup.uid, "account_id", cleanup.accountID,
			"deleted_count", len(cleanup.deletedIDs),
			"deleted_ids", cleanup.deletedIDs,
			"task_ids", cleanup.taskIDs,
			"need_bytes", need,
			"expected_free_bytes", expectedFree,
			"free_bytes", res.state.free,
			"last_usage", res.state.usage,
			"attempts", res.attempts,
			"stage", stage,
			"err", qerr)
		return res.state, quotaLagTimeout, qerr
	}
	return res.state, res.outcome, nil
}

// reconcileDeletedBatch re-lists the cleanup folders and reconciles the
// selected batch with what is still present. Files that remain are marked
// failed and removed from the deleted accounting; recorded is the subset of
// selected files that this batch had counted as deleted.
func reconcileDeletedBatch(ctx context.Context, client *pikpak.Client, cleanup *roomCleanup, selected, recorded []cleanupCandidate) ([]cleanupCandidate, bool) {
	_, remaining, err := partitionDeletedBatch(ctx, client, selected)
	if err != nil {
		return recorded, false
	}
	if len(remaining) == 0 {
		return recorded, true
	}
	present := make(map[string]bool, len(remaining))
	for _, f := range remaining {
		present[f.file.ID] = true
		cleanup.markFailed(f.file.ID)
	}
	cleanup.forgetDeleted(remaining)
	confirmed := make([]cleanupCandidate, 0, len(recorded))
	for _, f := range recorded {
		if !present[f.file.ID] {
			confirmed = append(confirmed, f)
		}
	}
	return confirmed, true
}

func logCleanupDeletes(ctx context.Context, cleanup *roomCleanup, files []cleanupCandidate, taskID string) {
	for _, f := range files {
		slog.InfoContext(ctx, "make_room_delete", "uid", cleanup.uid, "account_id", cleanup.accountID,
			"file_id", f.file.ID, "size", f.file.Size, "task_id", taskID, "stage", f.stage)
	}
}

func waitDeleteTask(ctx context.Context, client *pikpak.Client, taskID string) error {
	if taskID == "" {
		return nil
	}
	task, ok, err := client.WaitTaskSettled(ctx, taskID, videoTaskTimeout, videoTaskInterval)
	if err != nil {
		return videoUpstreamMessage(err)
	}
	if ok {
		return nil
	}
	if task.Phase == "PHASE_TYPE_ERROR" {
		return errors.New("PikPak 删除任务失败，请稍后重试")
	}
	return errors.New("PikPak 删除任务超时，请稍后重试")
}

// partitionDeletedBatch re-lists candidates after a failed delete task to tell
// which selected files actually disappeared and which are still present.
func partitionDeletedBatch(ctx context.Context, client *pikpak.Client, batch []cleanupCandidate) (deleted, remaining []cleanupCandidate, err error) {
	candidates, err := listCleanupCandidates(ctx, client)
	if err != nil {
		return nil, nil, err
	}
	present := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		present[candidate.file.ID] = true
	}
	for _, candidate := range batch {
		if present[candidate.file.ID] {
			remaining = append(remaining, candidate)
		} else {
			deleted = append(deleted, candidate)
		}
	}
	return deleted, remaining, nil
}

// modifiedSortKey normalises PikPak's timestamps for oldest-first sorting.
// An unparsable value sorts first, which only ever deletes something older
// than it can prove.
func modifiedSortKey(f pikpak.File) string {
	t, err := time.Parse(time.RFC3339Nano, f.ModifiedTime)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// fileIDs is the set of ids in one folder listing.
func fileIDs(files []pikpak.File) map[string]bool {
	out := make(map[string]bool, len(files))
	for _, f := range files {
		out[f.ID] = true
	}
	return out
}

func waitTask(ctx context.Context, client *pikpak.Client, taskID string) (pikpak.Task, error) {
	if taskID == "" {
		return pikpak.Task{}, nil
	}
	task, ok, err := client.WaitTaskSettled(ctx, taskID, videoTaskTimeout, videoTaskInterval)
	if err != nil {
		return pikpak.Task{}, videoUpstreamMessage(err)
	}
	if !ok {
		return pikpak.Task{}, errors.New("PikPak 任务超时，请稍后重试")
	}
	return task, nil
}

// signVideoResult signs the proxy URL under the copy's own account: the
// stream endpoint then spends exactly that account's session.
func signVideoResult(ctx context.Context, deps Deps, uid int, accountID string, file pikpak.File) (videoPrepareResult, error) {
	token, err := signDriveStreamToken(ctx, deps, uid, accountID, file.ID, time.Now())
	if err != nil {
		return videoPrepareResult{}, err
	}
	return videoPrepareResult{
		FileID:    file.ID,
		AccountID: accountID,
		Name:      file.Name,
		Size:      file.Size,
		StreamURL: "/api/stream/" + url.PathEscape(file.ID) + "?t=" + token,
	}, nil
}

// fileGone reports whether the upstream definitively says the file is not
// there. Only then may a relation be dropped: a 5xx or a network failure says
// nothing about the copy.
func fileGone(err error) bool {
	var apiErr *pikpak.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusGone
	}
	return false
}

// findFileInTrash pages through the drive trash looking for one id.
func findFileInTrash(ctx context.Context, client *pikpak.Client, id string) (pikpak.File, bool, error) {
	pageToken := ""
	for pages := 0; pages < 50; pages++ {
		page, err := client.ListFiles(ctx, "", pikpak.ListOptions{
			PageToken: pageToken,
			Limit:     100,
			Filters:   trashFilters,
		})
		if err != nil {
			return pikpak.File{}, false, err
		}
		for _, f := range page.Items {
			if f.ID == id {
				return f, true, nil
			}
		}
		if page.NextPageToken == "" {
			return pikpak.File{}, false, nil
		}
		pageToken = page.NextPageToken
	}
	return pikpak.File{}, false, nil
}
