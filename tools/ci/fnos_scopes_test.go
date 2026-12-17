package ci

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFnOSResourceScopesAreDocumented(t *testing.T) {
	raw := readRepoFile(t, "config/resource")
	var doc struct {
		APIScope []string `json:"api-scope"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("config/resource is not valid JSON: %v", err)
	}
	documented := map[string]bool{
		"trim.file.sharedAccess":        true,
		"trim.file.userAccess":          true,
		"trim.file.userAcl":             true,
		"trim.file.path":                true,
		"trim.system.getPlatformConfig": true,
	}
	hasUserAccess := false
	for _, scope := range doc.APIScope {
		if scope == "trim.file.userAccess" {
			hasUserAccess = true
		}
		if !documented[scope] {
			t.Errorf("config/resource declares undocumented fnOS Open API scope %q", scope)
		}
	}
	if !hasUserAccess {
		t.Error("config/resource must declare trim.file.userAccess for the CS user-status probe")
	}
	if strings.Contains(raw, "trim.user") {
		t.Error("config/resource must not declare trim.user.* (not in the fnOS Open API)")
	}

	statusAdapter := readRepoFile(t, "internal/fnos/userstatus.go")
	if strings.Contains(statusAdapter, `"trim.user.getUserInfo"`) {
		t.Error("user status adapter still calls undocumented trim.user.getUserInfo")
	}
	if !strings.Contains(statusAdapter, "getUserAccessibleFolders") {
		t.Error("user status adapter must use the documented trim.file.getUserAccessibleFolders capability")
	}
}
