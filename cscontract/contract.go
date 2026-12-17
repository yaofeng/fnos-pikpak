// Package cscontract holds the shared contract between the fnos-pikpak
// server and the desktop (CS) client. It imports only the standard library so
// both modules (the root module and desktop/) can depend on it.
package cscontract

import "time"

const (
	// APIVersion is the CS API contract version served by this server.
	APIVersion = 1
	// MinClientVersion is the oldest desktop client this server accepts.
	MinClientVersion = "2.8.0"
	// HeaderClientVersion carries the desktop client version on every CS request.
	HeaderClientVersion = "X-Client-Version"
	// TokenPrefix starts every desktop device token.
	TokenPrefix = "pkdt_"
	// WebPlayTokenTTL is how long a Web stream token stays valid.
	WebPlayTokenTTL = 6 * time.Hour
	// DesktopPlayTokenTTL is how long a desktop stream token stays valid.
	DesktopPlayTokenTTL = time.Hour
	// ExpiryWarnDays is how many days before expiry the UI warns about a token.
	ExpiryWarnDays = 14
	// ServiceName is the keyring service and app identifier.
	ServiceName = "top.hypnos.pikpak"
)

// TokenTTL is the lifetime of a desktop device token.
const TokenTTL = 90 * 24 * time.Hour

// Error codes shared by the server, the local desktop proxy and the UI.
const (
	CodeTokenRequired         = "token_required"
	CodeInvalidToken          = "invalid_token"
	CodeTokenExpired          = "token_expired"
	CodeTokenRevoked          = "token_revoked"
	CodeScopeForbidden        = "scope_forbidden"
	CodeUserInactive          = "user_inactive"
	CodeUserStatusUnavailable = "user_status_unavailable"
	CodeClientVersionRequired = "client_version_required"
	CodeClientTooOld          = "client_too_old"
	CodeServerTooOld          = "server_too_old"
	CodeIncompatibleVersion   = "incompatible_version"
	CodeNotConnected          = "not_connected"
	CodeServerUnreachable     = "server_unreachable"
	CodeInvalidURL            = "invalid_url"
	CodeUpstreamError         = "upstream_error"
	CodeBadRequest            = "bad_request"
	CodeBadName               = "bad_name"
	CodeNoUpdate              = "no_update"
)
