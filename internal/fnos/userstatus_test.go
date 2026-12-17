package fnos

import (
	"context"
	"testing"

	"fnos-pikpak/internal/fnostest"
)

func TestClientGetUserStateUsesDocumentedFolderCapability(t *testing.T) {
	sock := fnostest.StartGateway(t, func(req string, data map[string]any) (int, string) {
		if req != "trim.file.getUserAccessibleFolders" || data["uid"] != float64(1000) {
			return 1, ""
		}
		return 0, `{"paths":["/vol1/1000/docs"]}`
	})
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	st, err := c.GetUserState(context.Background(), 1000)
	if err != nil || !st.Exists || st.Disabled {
		t.Fatalf("state=%+v err=%v", st, err)
	}
}

func TestClientGetUserStateEmptyFoldersIsActive(t *testing.T) {
	sock := fnostest.StartGateway(t, func(req string, data map[string]any) (int, string) {
		if req != "trim.file.getUserAccessibleFolders" {
			return 1, ""
		}
		return 0, `{"paths":[]}`
	})
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	st, err := c.GetUserState(context.Background(), 1000)
	if err != nil || !st.Exists || st.Disabled {
		t.Fatalf("state=%+v err=%v", st, err)
	}
}

func TestClientGetUserStateForbiddenIsError(t *testing.T) {
	sock := fnostest.StartForbiddenGateway(t)
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	if _, err := c.GetUserState(context.Background(), 1000); err == nil {
		t.Fatal("expected error")
	}
}

func TestClientGetUserStateGatewayErrorIsError(t *testing.T) {
	sock := fnostest.StartGateway(t, func(req string, data map[string]any) (int, string) {
		return 1, ""
	})
	c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
	if _, err := c.GetUserState(context.Background(), 1000); err == nil {
		t.Fatal("expected error")
	}
}
