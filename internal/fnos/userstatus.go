package fnos

import (
	"context"
	"errors"
)

// UserState is what the CS entry asks fnOS about the user a desktop token is
// bound to. Exists is false when fnOS has no record of the uid.
type UserState struct {
	Exists   bool
	Disabled bool
}

// GetUserState verifies that fnOS still accepts the uid for this app.
//
// The fnOS Open API does not expose a user-status capability or a trim.user.*
// scope (calling trim.user.getUserInfo is rejected with HTTP 403 Forbidden /
// code 200003), and there is no documented reliable signal that distinguishes
// a disabled user from an active user with no granted folders. The documented
// per-user capability trim.file.getUserAccessibleFolders (scope
// trim.file.userAccess) is therefore the probe: only a well-formed success
// response containing a paths array (an empty array is valid for a user with
// no granted folders) means fnOS accepts the uid and the app's user scope.
// Missing or malformed data is returned as an error so the CS middleware fails
// closed with user_status_unavailable instead of treating it as active. If
// fnOS later exposes an explicit disabled state or error code, map it to
// Disabled here; only this adapter needs to change.
func (c *Client) GetUserState(ctx context.Context, uid int) (UserState, error) {
	var out struct {
		Paths *[]string `json:"paths"`
	}
	if err := c.Call(ctx, "trim.file.getUserAccessibleFolders", map[string]any{"uid": uid}, &out); err != nil {
		return UserState{}, err
	}
	if out.Paths == nil {
		return UserState{}, errors.New("fnos: trim.file.getUserAccessibleFolders: response missing paths array")
	}
	return UserState{Exists: true}, nil
}
