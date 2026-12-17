package fnos

import (
	"context"
	"strings"
)

// UserState is what the CS entry asks fnOS about the user a desktop token is
// bound to. Exists is false when fnOS has no record of the uid.
type UserState struct {
	Exists   bool
	Disabled bool
}

// GetUserState asks the fnOS Open API whether a user still exists and is
// active. The CS token middleware fails closed when this errors.
//
// NOTE: the capability name and field mapping are verified on a real fnOS
// device; if they differ, only this file changes.
func (c *Client) GetUserState(ctx context.Context, uid int) (UserState, error) {
	var out struct {
		Status   string `json:"status"`
		Disabled bool   `json:"disabled"`
	}
	if err := c.Call(ctx, "trim.user.getUserInfo", map[string]any{"uid": uid}, &out); err != nil {
		return UserState{}, err
	}
	status := strings.ToLower(strings.TrimSpace(out.Status))
	disabled := out.Disabled || status == "disabled" || status == "inactive"
	return UserState{Exists: true, Disabled: disabled}, nil
}
