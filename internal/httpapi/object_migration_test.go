package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func TestAdminMigratesDatedObjectsAndPreservesFailures(t *testing.T) {
	env := newCloudDownloadTestEnvWithWorker(t, nil, false)
	ctx := context.Background()
	id := env.svc.Storage.List()[0].ID
	pool, err := env.svc.Storage.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("existing ciphertext")
	oldKey := "2026/11/17/legacy.xph"
	failedKey := "2026/11/18/incomplete.xph"
	if err := pool.Store.Put(ctx, oldKey, bytes.NewReader(content), int64(len(content)), storage.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	// The second object is present but disagrees with the stored wire length.
	if err := pool.Store.Put(ctx, failedKey, bytes.NewReader(content), int64(len(content)), storage.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []store.File{
		{Checksum: "fixture-valid", ObjectKey: oldKey, SizeWire: int64(len(content))},
		{Checksum: "fixture-invalid", ObjectKey: failedKey, SizeWire: int64(len(content) + 1)},
	} {
		file.StorageID = id
		file.Status = store.FileNormal
		file.EncAlgo = "XPH1"
		file.EncSalt = []byte{}
		file.DEKEnvelope = []byte{}
		file.KEKKeyID = 1
		if _, _, err := env.svc.DB.UpsertFileForIngest(ctx, file); err != nil {
			t.Fatal(err)
		}
	}
	const endpoint = "/api/admin/files/object-migration"
	code, res := doReq(t, http.MethodGet, env.srv.URL+endpoint+"/pending", env.adminToken, nil)
	var preview struct {
		Items []service.PendingObjectMigration `json:"items"`
	}
	if code != http.StatusOK || json.Unmarshal(res.Data, &preview) != nil ||
		len(preview.Items) != 2 || preview.Items[1].ObjectKey != oldKey {
		t.Fatalf("unexpected migration preview: %d %s", code, res.Data)
	}
	if code, _ := doReq(t, http.MethodPost, env.srv.URL+endpoint, "", nil); code != http.StatusUnauthorized {
		t.Fatalf("anonymous migration returned %d", code)
	}
	if code, res := doReq(t, http.MethodPost, env.srv.URL+endpoint, env.adminToken, nil); code != http.StatusOK {
		t.Fatalf("start migration: %d %+v", code, res.Error)
	}
	env.svc.WaitObjectMigration()
	code, res = doReq(t, http.MethodGet, env.srv.URL+endpoint, env.adminToken, nil)
	var status service.ObjectMigrationStatus
	if code != http.StatusOK || json.Unmarshal(res.Data, &status) != nil ||
		status.Running || status.Moved != 1 || status.Failed != 1 {
		t.Fatalf("unexpected migration status: %d %s", code, res.Data)
	}

	file, err := env.svc.DB.GetFile(ctx, "fixture-valid")
	if err != nil || !strings.HasPrefix(file.ObjectKey, "objects/") {
		t.Fatalf("database did not switch to the new key: %q %v", file.ObjectKey, err)
	}
	body, _, err := pool.Store.OpenRange(ctx, file.ObjectKey, 0, file.SizeWire)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(body)
	_ = body.Close()
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("migrated content changed: %q %v", got, err)
	}
	if _, err := pool.Store.Stat(ctx, oldKey); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected the verified old object to be deleted: %v", err)
	}
	failed, err := env.svc.DB.GetFile(ctx, "fixture-invalid")
	if err != nil || failed.ObjectKey != failedKey {
		t.Fatalf("failed object mapping changed: %q %v", failed.ObjectKey, err)
	}
	if _, err := pool.Store.Stat(ctx, failedKey); err != nil {
		t.Fatalf("failed original object was removed: %v", err)
	}
}

func TestCOSMultipartUploadRenamesConflictingPartAndFinalKeys(t *testing.T) {
	env := newCloudDownloadTestEnvWithWorker(t, nil, false)
	cos := newDualMockCOS()
	handler := cos.handler(false)
	conflicts := map[string]string{"_uploads/": "", "objects/": ""}
	backing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/")
		if r.Method == http.MethodPut && !r.URL.Query().Has("uploadId") {
			for _, prefix := range []string{"_uploads/", "objects/"} {
				if !strings.HasPrefix(key, prefix) {
					continue
				}
				if r.Header.Get("x-cos-forbid-overwrite") != "true" {
					http.Error(w, "missing overwrite protection", http.StatusBadRequest)
					return
				}
				cos.mu.Lock()
				inject := conflicts[prefix] == ""
				if inject {
					conflicts[prefix] = key
					cos.objects[key] = []byte("pre-existing bytes")
				}
				cos.mu.Unlock()
				if inject {
					w.WriteHeader(http.StatusConflict)
					return
				}
			}
		}
		handler(w, r)
	}))
	defer backing.Close()

	code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/admin/storages", env.adminToken, map[string]any{
		"name": "cos-collision-test", "driver": "object", "status": "active",
		"isDefault":        true,
		"uploadChunkBytes": 1 << 20, "uploadConcurrency": 2, "downloadConcurrency": 2,
		"deliveryPolicy": "proxy_preferred", "verify": false,
		"object": map[string]any{
			"provider": "cos", "accessKeyId": "test-key", "accessKeySecret": "test-secret",
			"bucket": "test-1000000000", "region": "ap-shanghai",
			"endpointPublic": backing.URL, "serverFetchMode": "public",
		},
	})
	var pool service.StoragePoolView
	if code != http.StatusOK || json.Unmarshal(res.Data, &pool) != nil {
		t.Fatalf("create COS storage: %d %+v", code, res.Error)
	}
	plain := bytes.Repeat([]byte("parts!"), 200000)
	sum := sha256.Sum256(plain)
	checksum := hex.EncodeToString(sum[:])
	code, res = doReq(t, http.MethodPost, env.srv.URL+"/api/upload/init", env.adminToken, map[string]any{
		"parentPath": "/", "name": "parts.bin", "sizePlain": len(plain),
		"checksum": checksum,
	})
	var init struct {
		SessionID string `json:"sessionId"`
		ChunkSize int    `json:"chunkSize"`
	}
	if code != http.StatusOK || json.Unmarshal(res.Data, &init) != nil || init.SessionID == "" || init.ChunkSize <= 0 {
		t.Fatalf("init COS upload: %d %s", code, res.Data)
	}
	uploadURL := env.srv.URL + "/api/upload/" + init.SessionID
	for index, start := 0, 0; start < len(plain); index, start = index+1, start+init.ChunkSize {
		end := min(start+init.ChunkSize, len(plain))
		req, err := http.NewRequest(http.MethodPut, uploadURL+"/chunk/"+strconv.Itoa(index), bytes.NewReader(plain[start:end]))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+env.adminToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("upload chunk: %d %s", resp.StatusCode, body)
		}
	}
	if code, res := doReq(t, http.MethodPost, uploadURL+"/complete", env.adminToken, nil); code != http.StatusOK {
		t.Fatalf("finish upload without retransmitting chunks: %d %+v", code, res.Error)
	}
	file, err := env.svc.DB.GetFile(context.Background(), checksum)
	if err != nil || file.StorageID != pool.ID || !strings.HasPrefix(file.ObjectKey, "objects/") {
		t.Fatalf("invalid final object: %+v %v", file, err)
	}
	cos.mu.Lock()
	defer cos.mu.Unlock()
	for prefix, key := range conflicts {
		if key == "" || string(cos.objects[key]) != "pre-existing bytes" {
			t.Fatalf("%s collision did not preserve the old object", prefix)
		}
	}
	if file.ObjectKey == conflicts["objects/"] || int64(len(cos.objects[file.ObjectKey])) != file.SizeWire {
		t.Fatalf("final object did not get a new key: %s", file.ObjectKey)
	}
	if len(cos.objects) != 3 {
		t.Fatalf("expected two original objects and one published file, got %d objects", len(cos.objects))
	}
}
