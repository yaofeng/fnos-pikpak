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

func TestClientGetUserStateRejectsMalformedResponses(t *testing.T) {
	cases := map[string]string{
		"missing_data":  "",
		"null_data":     "null",
		"empty_object":  "{}",
		"missing_paths": `{"other":true}`,
		"null_paths":    `{"paths":null}`,
		"wrong_type":    `{"paths":"/vol1/1000"}`,
		"array_data":    `[]`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			sock := fnostest.StartGateway(t, func(req string, data map[string]any) (int, string) {
				if req != "trim.file.getUserAccessibleFolders" {
					return 1, ""
				}
				return 0, body
			})
			c := &Client{SocketPath: sock, AppName: "pikpak", Token: func() string { return "test-token" }}
			if st, err := c.GetUserState(context.Background(), 1000); err == nil {
				t.Fatalf("malformed response %s accepted as active: %+v", name, st)
			}
		})
	}
}
