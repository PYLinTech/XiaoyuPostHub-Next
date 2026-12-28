package storage

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestLocalEmptyFolderCleanupDoesNotRemoveFilesOrFollowSymlinks(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	root := filepath.Join(base, "pool")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{"legacy/2026/12", "occupied", "stale", "_uploads/reserved", ".multipart/work"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(outside, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "occupied", "keep"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	pool, err := NewLocalStore(LocalConfig{RootDir: root})
	if err != nil {
		t.Fatal(err)
	}
	got, err := pool.ListEmptyFolders(ctx, 100)
	want := []string{"legacy/2026/12", "legacy/2026", "legacy", "stale"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("scan: got %v, want %v: %v", got, want, err)
	}
	if err := os.Remove(filepath.Join(root, "stale")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "stale"), []byte("new file"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"legacy/2026/12", "legacy/2026", "legacy"} {
		if removed, err := pool.RemoveEmptyFolder(ctx, dir); err != nil || !removed {
			t.Fatalf("remove %q: %v %v", dir, removed, err)
		}
	}
	for _, dir := range []string{"stale", "linked/empty", "occupied"} {
		if removed, err := pool.RemoveEmptyFolder(ctx, dir); err != nil || removed {
			t.Fatalf("unsafe removal %q: %v %v", dir, removed, err)
		}
	}
	for _, name := range []string{filepath.Join(root, "stale"), filepath.Join(root, "occupied", "keep"), filepath.Join(outside, "empty")} {
		if _, err := os.Stat(name); err != nil {
			t.Fatalf("expected %s to survive: %v", name, err)
		}
	}
}

func TestCOSEmptyFolderCleanupDeletesOnlyRecheckedDirectoryMarkers(t *testing.T) {
	ctx := context.Background()
	objects := map[string]int64{
		"pool/": 0, "pool/archive/": 0, "pool/archive/空目录/": 0, "pool/busy/": 0,
		"pool/busy/keep.xph": 4, "pool/stale/": 0, "other/unrelated/": 0,
		"pool/_uploads/": 0, "pool/nonzero/": 12,
	}
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodDelete {
			delete(objects, strings.TrimPrefix(r.URL.Path, "/"))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		query := r.URL.Query()
		var keys []string
		for key := range objects {
			if key > query.Get("marker") && strings.HasPrefix(key, query.Get("prefix")) {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		max, _ := strconv.Atoi(query.Get("max-keys"))
		max = min(max, 2) // Force the directory scan to cross a page boundary.
		page := cosFolderPage{EncodingType: "url", Truncated: len(keys) > max}
		for _, key := range keys[:min(len(keys), max)] {
			size := objects[key]
			page.Entries = append(page.Entries, cosFolderEntry{Key: url.PathEscape(key), Size: &size})
		}
		if page.Truncated {
			page.NextMarker = page.Entries[len(page.Entries)-1].Key
		}
		_ = xml.NewEncoder(w).Encode(page)
	}))
	defer server.Close()

	pool, err := NewCOSStore(ObjectConfig{
		Provider: ProviderCOS, AccessKeyID: "test-key", AccessKeySecret: "test-secret",
		Bucket: "example-1000000000", Region: "ap-shanghai", Prefix: "pool",
		EndpointPublic: server.URL, ServerFetchMode: FetchPublic,
	}, 8<<20, 2)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pool.ListEmptyFolders(ctx, 100)
	want := []string{"archive/空目录", "archive", "stale"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("scan: got %v, want %v: %v", got, want, err)
	}
	mu.Lock()
	objects["pool/stale/new.xph"] = 1
	mu.Unlock()
	for _, dir := range want[:2] {
		if removed, err := pool.RemoveEmptyFolder(ctx, dir); !removed || err != nil {
			t.Fatalf("remove %q: %v %v", dir, removed, err)
		}
	}
	for _, dir := range []string{"busy", "stale", "nonzero"} {
		if removed, err := pool.RemoveEmptyFolder(ctx, dir); removed || err != nil {
			t.Fatalf("unexpected removal %q: %v %v", dir, removed, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, key := range []string{"pool/", "pool/stale/new.xph", "pool/stale/", "pool/busy/keep.xph", "other/unrelated/", "pool/nonzero/"} {
		if _, exists := objects[key]; !exists {
			t.Fatalf("expected %q to survive", key)
		}
	}
}
