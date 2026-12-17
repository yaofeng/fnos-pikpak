package fnos

import "context"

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
// code 200003). The documented per-user capability
// trim.file.getUserAccessibleFolders (scope trim.file.userAccess) is therefore
// the probe: a successful response means fnOS knows the uid and accepts the
// app's user scope. Errors are returned to the caller so the CS middleware
// fails closed with user_status_unavailable rather than claiming the user is
// disabled. If fnOS later exposes an explicit disabled state, map it to
// Disabled here; only this adapter needs to change.
func (c *Client) GetUserState(ctx context.Context, uid int) (UserState, error) {
	if _, err := c.GetUserAccessibleFolders(ctx, uid); err != nil {
		return UserState{}, err
	}
	return UserState{Exists: true}, nil
}
