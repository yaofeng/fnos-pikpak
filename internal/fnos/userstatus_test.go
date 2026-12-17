package fnos

import (
	"context"
	"testing"

	"fnos-pikpak/internal/fnostest"
)

func TestClientGetUserState(t *testing.T) {
	sock := fnostest.StartGateway(t, func(req string, data map[string]any) (int, string) {
		if req != "trim.user.getUserInfo" {
			return 1, ""
		}
		if data["uid"] == float64(1001) {
			return 0, `{"status":"disabled"}`
		}
		return 0, `{"status":"active"}`
	})
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	st, err := c.GetUserState(context.Background(), 1000)
	if err != nil || !st.Exists || st.Disabled {
		t.Fatalf("active state=%+v err=%v", st, err)
	}
	st, err = c.GetUserState(context.Background(), 1001)
	if err != nil || !st.Exists || !st.Disabled {
		t.Fatalf("disabled state=%+v err=%v", st, err)
	}
}

func TestClientGetUserStateForbiddenIsError(t *testing.T) {
	sock := fnostest.StartForbiddenGateway(t)
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	if _, err := c.GetUserState(context.Background(), 1000); err == nil {
		t.Fatal("expected error")
	}
}

func TestClientGetUserStateFailsClosedOnMissingStatus(t *testing.T) {
	sock := fnostest.StartGateway(t, func(req string, data map[string]any) (int, string) {
		return 0, `{}`
	})
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	if _, err := c.GetUserState(context.Background(), 1000); err == nil {
		t.Fatal("missing status must fail closed")
	}
}
