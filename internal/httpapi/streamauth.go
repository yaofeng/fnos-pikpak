package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/internal/playtoken"
)

var (
	errStreamTokenInvalid = errors.New("stream token invalid")
	errStreamTokenRevoked = errors.New("stream token revoked")
	errStreamTokenExpired = errors.New("stream token expired")
)

// signDriveStreamToken mints a stream URL for a drive file. Requests coming
// through the CS entry get a 1-hour token bound to the device token; Web
// requests keep the original 6-hour format.
func signDriveStreamToken(ctx context.Context, deps Deps, uid int, accountID, fileID string, now time.Time) (string, error) {
	if auth, ok := desktopAuthFrom(ctx); ok {
		return playtoken.SignDesktop(deps.PlaySecret, uid, accountID, fileID, auth.TokenID, cscontract.DesktopPlayTokenTTL, now)
	}
	return playtoken.Sign(deps.PlaySecret, uid, accountID, fileID, playTokenTTL, now)
}

// signShareStreamToken is signDriveStreamToken for a file inside a share.
func signShareStreamToken(ctx context.Context, deps Deps, uid int, accountID, shareID, fileID string, now time.Time) (string, error) {
	if auth, ok := desktopAuthFrom(ctx); ok {
		return playtoken.SignShareDesktop(deps.PlaySecret, uid, accountID, shareID, fileID, auth.TokenID, cscontract.DesktopPlayTokenTTL, now)
	}
	return playtoken.SignShare(deps.PlaySecret, uid, accountID, shareID, fileID, playTokenTTL, now)
}

// verifyDesktopStreamClaim runs after the signature and route checks on every
// stream request (including each Range request). On the CS entry the token
// must be bound to the same device token that authenticated the request; any
// token name in the claim must still exist, be unrevoked and unexpired.
func verifyDesktopStreamClaim(ctx context.Context, deps Deps, claims playtoken.Claims, now time.Time) error {
	if auth, ok := desktopAuthFrom(ctx); ok {
		if claims.TokenID == "" || claims.TokenID != auth.TokenID {
			return errStreamTokenInvalid
		}
	}
	if claims.TokenID == "" {
		return nil
	}
	if deps.Store == nil {
		return errStreamTokenInvalid
	}
	tok, err := deps.Store.GetDesktopToken(ctx, claims.UID, claims.TokenID)
	if err != nil {
		return errStreamTokenInvalid
	}
	if !tok.RevokedAt.IsZero() {
		return errStreamTokenRevoked
	}
	if !now.Before(tok.ExpiresAt) {
		return errStreamTokenExpired
	}
	return nil
}

func writeStreamTokenError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errStreamTokenRevoked):
		writeError(w, http.StatusUnauthorized, cscontract.CodeTokenRevoked, "设备令牌已撤销，请重新打开")
	case errors.Is(err, errStreamTokenExpired):
		writeError(w, http.StatusUnauthorized, cscontract.CodeTokenExpired, "设备令牌已过期，请重新打开")
	default:
		writeError(w, http.StatusUnauthorized, cscontract.CodeInvalidToken, "播放链接无效")
	}
}
