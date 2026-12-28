package httpapi_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
)

func TestAdminEmptyFolderPreviewAndCleanup(t *testing.T) {
	env := newCloudDownloadTestEnvWithWorker(t, nil, false)
	cfg := env.svc.Storage.List()[0]
	root := cfg.Local.RootDir
	for _, folder := range []string{"dated/2026/12", "filled-later"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const endpoint = "/api/admin/files/empty-folders"
	if code, _ := doReq(t, http.MethodGet, env.srv.URL+endpoint, "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated listing returned %d", code)
	}
	code, res := doReq(t, http.MethodGet, env.srv.URL+endpoint, env.adminToken, nil)
	var plan service.EmptyFolderPlan
	if code != http.StatusOK || json.Unmarshal(res.Data, &plan) != nil || len(plan.Items) != 4 {
		t.Fatalf("preview: %d %s", code, res.Data)
	}
	if err := os.WriteFile(filepath.Join(root, "filled-later", "keep.xph"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Reverse the submitted order to verify the service still removes children first.
	var items []service.EmptyFolderTarget
	for i := len(plan.Items) - 1; i >= 0; i-- {
		items = append(items, plan.Items[i].EmptyFolderTarget)
	}
	code, res = doReq(t, http.MethodPost, env.srv.URL+endpoint, env.adminToken, map[string]any{"items": items})
	var result service.EmptyFolderCleanupResult
	if code != http.StatusOK || json.Unmarshal(res.Data, &result) != nil || result.Removed != 3 ||
		result.Skipped != 1 || len(result.Errors) != 0 {
		t.Fatalf("cleanup: %d %s", code, res.Data)
	}
	if data, err := os.ReadFile(filepath.Join(root, "filled-later", "keep.xph")); err != nil || string(data) != "keep" {
		t.Fatalf("existing file changed after cleanup: %q %v", data, err)
	}
}
