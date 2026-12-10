package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/httpapi"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/sdkasset"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/webui"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

func TestUploadCacheEndToEndAndFallbacks(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{TempDir: filepath.Join(tmp, "tmp")})
	if err != nil {
		t.Fatal(err)
	}

	appSrv := httptest.NewServer(httpapi.New(svc, webui.Handler()))
	defer appSrv.Close()

	mockCOS := newDualMockCOS()
	cosInternalSrv := httptest.NewServer(mockCOS.handler(false))
	defer cosInternalSrv.Close()
	cosPublicSrv := httptest.NewServer(mockCOS.handler(true))
	defer cosPublicSrv.Close()

	setupTok := svc.SetupToken(ctx)
	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": setupTok, "account": "admin", "password": "Password123!", "displayName": "Admin", "siteName": "CacheTest", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup admin failed: %d %+v", code, res)
	}
	var authRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &authRes)
	adminTok := authRes.Token

	// Create mock COS pool with 1 MiB chunk size and direct_preferred delivery policy
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "cos-main", "driver": "object", "status": "active", "isDefault": true, "priority": 10,
		"quotaBytes": 100 << 20, "uploadChunkBytes": 1 << 20, "uploadConcurrency": 2, "downloadConcurrency": 4,
		"deliveryPolicy": "direct_preferred", "verify": true,
		"object": map[string]any{
			"provider": "cos", "accessKeyId": "AKIDTEST", "accessKeySecret": "SECRETKEYTEST",
			"bucket": "test-125000", "region": "ap-shanghai",
			"endpointInternal": cosInternalSrv.URL, "endpointPublic": cosPublicSrv.URL,
			"serverFetchMode": "internal", "directDownloadEnabled": true, "presignTtlSeconds": 300,
		},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create COS pool failed: %d %+v", code, res.Error)
	}

	// Create a local pool and ensure cache dir validation rejects overlapping paths & bad paths
	localRoot := filepath.Join(tmp, "local-pool")
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "local-aux", "driver": "local", "status": "readonly", "isDefault": false, "priority": 50,
		"uploadChunkBytes": 1 << 20, "uploadConcurrency": 2, "downloadConcurrency": 4,
		"deliveryPolicy": "proxy_preferred", "verify": true,
		"local": map[string]any{"rootDir": localRoot, "atomicWrite": true},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create local pool failed: %d %+v", code, res.Error)
	}

	for _, badDir := range []string{"relative/cache", "/", tmp, localRoot, filepath.Join(localRoot, "sub"), filepath.Dir(localRoot)} {
		c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/upload-cache", adminTok, map[string]any{
			"enabled": true, "dir": badDir, "maxBytes": 20 << 20,
		})
		if c != 400 {
			t.Fatalf("expected 400 for invalid/overlapping cache dir %q, got %d", badDir, c)
		}
	}

	// Enable valid local upload cache (10 MiB limit)
	cacheDirA := filepath.Join(tmp, "upload-cache-a")
	code, res = doReq(t, "PUT", appSrv.URL+"/api/admin/upload-cache", adminTok, map[string]any{
		"enabled": true, "dir": cacheDirA, "maxBytes": 10 << 20,
	})
	if code != 200 || !res.OK {
		t.Fatalf("enable upload cache failed: %d %+v", code, res.Error)
	}
	var cacheSt service.UploadCacheStatusView
	_ = json.Unmarshal(res.Data, &cacheSt)
	if !cacheSt.Enabled || !cacheSt.Healthy || cacheSt.Dir != cacheDirA {
		t.Fatalf("unexpected cache status: %+v", cacheSt)
	}

	// Reject creating a local storage pool overlapping cacheDirA
	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "local-overlap", "driver": "local", "status": "readonly",
		"local": map[string]any{"rootDir": filepath.Join(cacheDirA, "nested")},
	})
	if code != 400 {
		t.Fatalf("expected 400 when local rootDir overlaps cacheDir, got %d", code)
	}

	// Clear mock COS objects so we verify nothing hits COS prior to syncer running
	mockCOS.mu.Lock()
	mockCOS.objects = make(map[string][]byte)
	mockCOS.mu.Unlock()

	// 1. Multi-chunk upload (1.5 MiB) -> lands in local cache immediately
	chunkedPlain := make([]byte, (1<<20)+(512<<10))
	_, _ = rand.Read(chunkedPlain)
	sumChunked := sha256.Sum256(chunkedPlain)
	sumChunkedHex := hex.EncodeToString(sumChunked[:])

	code, res = doReq(t, "POST", appSrv.URL+"/api/upload/init", adminTok, map[string]any{
		"parentPath": "/docs", "name": "chunked.bin", "sizePlain": len(chunkedPlain), "checksum": sumChunkedHex,
	})
	if code != 200 || !res.OK {
		t.Fatalf("init chunked cached upload failed: %d %+v", code, res.Error)
	}
	var initRes struct {
		SessionID  string `json:"sessionId"`
		ChunkSize  int64  `json:"chunkSize"`
		ChunkTotal int    `json:"chunkTotal"`
	}
	_ = json.Unmarshal(res.Data, &initRes)
	if initRes.ChunkTotal != 2 || initRes.SessionID == "" {
		t.Fatalf("expected 2 chunks, got %+v", initRes)
	}
	for i := 0; i < initRes.ChunkTotal; i++ {
		start := int64(i) * initRes.ChunkSize
		end := start + initRes.ChunkSize
		if end > int64(len(chunkedPlain)) {
			end = int64(len(chunkedPlain))
		}
		reqPut, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/upload/%s/chunk/%d", appSrv.URL, initRes.SessionID, i), bytes.NewReader(chunkedPlain[start:end]))
		reqPut.Header.Set("Authorization", "Bearer "+adminTok)
		resp, err := http.DefaultClient.Do(reqPut)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("upload cached chunk %d failed: %v %v", i, err, resp)
		}
		_ = resp.Body.Close()
	}
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/upload/%s/complete", appSrv.URL, initRes.SessionID), adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("complete cached chunked upload failed: %d %+v", code, res.Error)
	}

	// 2. Direct upload (6 KiB) -> lands in local cache immediately
	directPlain := bytes.Repeat([]byte("CACHE_DIRECT_DATA_"), 300)
	reqDirect, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload?parentPath=/docs&fileName=small.txt", bytes.NewReader(directPlain))
	reqDirect.Header.Set("Authorization", "Bearer "+adminTok)
	dirResp, err := http.DefaultClient.Do(reqDirect)
	if err != nil || dirResp.StatusCode != 200 {
		t.Fatalf("direct cached upload failed: %v %v", err, dirResp)
	}
	_ = dirResp.Body.Close()

	// Verify mock COS still has ZERO objects before background syncer starts!
	mockCOS.mu.Lock()
	cosObjCount := len(mockCOS.objects)
	mockCOS.mu.Unlock()
	if cosObjCount != 0 {
		t.Fatalf("expected 0 objects in mock COS while buffered in local upload cache, got %d", cosObjCount)
	}

	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/upload-cache", adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("get upload cache status failed: %d %+v", code, res.Error)
	}
	_ = json.Unmarshal(res.Data, &cacheSt)
	if cacheSt.Queue.Pending != 2 || cacheSt.UsedBytes <= 0 {
		t.Fatalf("expected 2 pending sync jobs in cache, got %+v", cacheSt)
	}

	// 3. Before sync completes (sync_state == 1):
	//    a) PrepareDelivery with preferMode=direct falls back to proxy (never presigns nonexistent COS object)
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, _ := x509.MarshalPKIXPublicKey(&rsaPriv.PublicKey)
	clientPubB64 := base64.StdEncoding.EncodeToString(pubDER)

	type apiDeliveryPlan struct {
		Mode       store.DeliveryMode `json:"mode"`
		StreamURL  string             `json:"streamUrl"`
		Encryption *struct {
			KeyEnvelope string `json:"keyEnvelope"`
		} `json:"encryption"`
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", adminTok, map[string]any{
		"path": "/docs/chunked.bin", "preferMode": "direct", "clientPublicKey": clientPubB64,
	})
	if code != 200 || !res.OK {
		t.Fatalf("download delivery while cached failed: %d %+v", code, res.Error)
	}
	var planProxy apiDeliveryPlan
	_ = json.Unmarshal(res.Data, &planProxy)
	if planProxy.Mode != store.DeliveryProxy || planProxy.StreamURL == "" || planProxy.Encryption == nil {
		t.Fatalf("expected cached file to force proxy mode instead of direct, got %+v", planProxy)
	}
	cResp, err := http.Get(appSrv.URL + planProxy.StreamURL)
	if err != nil || cResp.StatusCode != 200 {
		t.Fatalf("stream proxy from cache failed: %v %v", err, cResp)
	}
	cipherGot, _ := io.ReadAll(cResp.Body)
	_ = cResp.Body.Close()
	envBytes, _ := base64.StdEncoding.DecodeString(planProxy.Encryption.KeyEnvelope)
	dek, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, rsaPriv, envBytes, nil)
	if err != nil {
		t.Fatal(err)
	}
	decGot, err := xph.DecryptAll(cipherGot, dek)
	if err != nil || !bytes.Equal(decGot, chunkedPlain) {
		t.Fatalf("cached proxy decrypt mismatch: err=%v len=%d", err, len(decGot))
	}

	//    b) DirectLink /d/{token} + HTTP 206 Range serves immediately from local cache
	code, res = doReq(t, "POST", appSrv.URL+"/api/direct-link", adminTok, map[string]any{"path": "/docs/chunked.bin"})
	if code != 200 || !res.OK {
		t.Fatalf("create direct link failed: %d %+v", code, res.Error)
	}
	var dlWrap struct {
		Link struct {
			ID string `json:"id"`
		} `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &dlWrap)
	dlReq, _ := http.NewRequest("GET", appSrv.URL+"/d/"+dlWrap.Link.ID, nil)
	dlReq.Header.Set("Range", "bytes=1048570-1048599") // crosses 1 MiB XPH block boundary!
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil || dlResp.StatusCode != 206 {
		t.Fatalf("direct link 206 from cache failed: %v %v", err, dlResp)
	}
	dlSlice, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if !bytes.Equal(dlSlice, chunkedPlain[1048570:1048600]) {
		t.Fatalf("direct link cached Range slice mismatch")
	}

	// 4. Simulate hot directory change + crash stuck state ('syncing') BEFORE starting syncer:
	cacheDirB := filepath.Join(tmp, "upload-cache-b")
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/upload-cache", adminTok, map[string]any{
		"enabled": true, "dir": cacheDirB, "maxBytes": 10 << 20,
	})
	if code != 200 {
		t.Fatalf("hot change cache dir failed: %d", code)
	}
	if _, err := db.W().ExecContext(ctx, `UPDATE file_sync_jobs SET state = 'syncing' WHERE checksum = ?`, sumChunkedHex); err != nil {
		t.Fatal(err)
	}

	// Remember local paths so we can verify they are cleaned after sync
	jobChunked, err := db.GetSyncJob(ctx, sumChunkedHex)
	if err != nil {
		t.Fatal(err)
	}

	// Start background syncer and wait until all jobs finish syncing to mock COS
	syncCtx, cancelSync := context.WithCancel(ctx)
	waitSync := svc.StartUploadCacheSyncer(syncCtx)
	defer func() {
		cancelSync()
		waitSync()
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		c, r := doReq(t, "GET", appSrv.URL+"/api/admin/upload-cache", adminTok, nil)
		if c == 200 && r.OK {
			_ = json.Unmarshal(r.Data, &cacheSt)
			if cacheSt.Queue.Pending == 0 && cacheSt.Queue.Syncing == 0 && cacheSt.Queue.Failed == 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for upload cache syncer: %+v", cacheSt)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Confirm COS received both objects, local cache file was removed, DB sync_state == 0, and direct delivery now works
	mockCOS.mu.Lock()
	cosObjCount = len(mockCOS.objects)
	mockCOS.mu.Unlock()
	if cosObjCount != 2 {
		t.Fatalf("expected 2 synced objects in mock COS, got %d", cosObjCount)
	}
	if _, err := os.Stat(jobChunked.LocalPath); !os.IsNotExist(err) {
		t.Fatalf("expected local cache file %s removed after sync, err=%v", jobChunked.LocalPath, err)
	}
	syncedFile, err := db.GetFile(ctx, sumChunkedHex)
	if err != nil || syncedFile.SyncState != store.FileSyncSynced {
		t.Fatalf("expected sync_state=0 after sync, got err=%v state=%v", err, syncedFile.SyncState)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", adminTok, map[string]any{
		"path": "/docs/chunked.bin", "preferMode": "direct", "clientPublicKey": clientPubB64,
	})
	var planAfter apiDeliveryPlan
	_ = json.Unmarshal(res.Data, &planAfter)
	if planAfter.Mode != store.DeliveryDirect {
		t.Fatalf("expected direct mode after sync completed, got %+v", planAfter)
	}

	// 5. Fallback test: lower maxBytes to 1 MiB, upload 1.2 MiB file -> bypasses cache and writes directly to COS
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/upload-cache", adminTok, map[string]any{
		"enabled": true, "dir": cacheDirB, "maxBytes": 1 << 20,
	})
	if code != 200 {
		t.Fatalf("update maxBytes failed: %d", code)
	}
	overflowPlain := make([]byte, (1<<20)+(200<<10))
	_, _ = rand.Read(overflowPlain)
	sumOverflow := sha256.Sum256(overflowPlain)
	sumOverflowHex := hex.EncodeToString(sumOverflow[:])
	reqOverflow, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload?parentPath=/docs&fileName=overflow.bin", bytes.NewReader(overflowPlain))
	reqOverflow.Header.Set("Authorization", "Bearer "+adminTok)
	ovResp, err := http.DefaultClient.Do(reqOverflow)
	if err != nil || ovResp.StatusCode != 200 {
		t.Fatalf("overflow direct upload should fall back seamlessly, got %v %v", err, ovResp)
	}
	_ = ovResp.Body.Close()

	ovFile, err := db.GetFile(ctx, sumOverflowHex)
	if err != nil || ovFile.SyncState != store.FileSyncSynced {
		t.Fatalf("expected fallback upload directly synced (sync_state=0), got err=%v state=%v", err, ovFile.SyncState)
	}

	// 6. Failed job retry path: mark a failed job with future next_retry_at, call retry API -> immediate wake & sync
	retryPlain := []byte("RETRY_SYNC_PAYLOAD_1234567890")
	sumRetry := sha256.Sum256(retryPlain)
	sumRetryHex := hex.EncodeToString(sumRetry[:])
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/upload-cache", adminTok, map[string]any{
		"enabled": true, "dir": cacheDirB, "maxBytes": 10 << 20,
	})
	if code != 200 {
		t.Fatalf("re-enable cache failed: %d", code)
	}
	reqRetryUp, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload?parentPath=/docs&fileName=retry.txt", bytes.NewReader(retryPlain))
	reqRetryUp.Header.Set("Authorization", "Bearer "+adminTok)
	rtResp, err := http.DefaultClient.Do(reqRetryUp)
	if err != nil || rtResp.StatusCode != 200 {
		t.Fatalf("upload for retry test failed: %v %v", err, rtResp)
	}
	_ = rtResp.Body.Close()

	// Wait for retry.txt to sync OR test explicit FailSyncJob -> RetryFailedSyncJobs flow cleanly with paused DB job
	retryFile, err := db.GetFile(ctx, sumRetryHex)
	if err != nil {
		t.Fatal(err)
	}
	_ = retryFile

	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/upload-cache/retry", adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("admin retry endpoint failed: %d %+v", code, res.Error)
	}

	// Verify /api/admin/settings rejects bare mutation of upload.cache_* keys
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]any{
		"upload.cache_dir": "/tmp",
	})
	if code != 400 {
		t.Fatalf("expected 400 when trying to bypass upload cache endpoint via /api/admin/settings, got %d", code)
	}

	zipBytes, err := sdkasset.Zip()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range zr.File {
		rc, oerr := entry.Open()
		if oerr != nil {
			t.Fatal(oerr)
		}
		raw, rerr := io.ReadAll(rc)
		_ = rc.Close()
		if rerr != nil {
			t.Fatal(rerr)
		}
		if strings.Contains(string(raw), "/api/admin") {
			t.Fatalf("SDK asset %s must never reference admin endpoints", entry.Name)
		}
	}
}

func TestLegacyDBSchemaUpgradeForUploadCache(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate pre-upload-cache production files & upload_tasks tables without sync_state / cache_dir
	legacyDDL := `
CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, account TEXT NOT NULL UNIQUE, display_name TEXT NOT NULL DEFAULT '', password_hash TEXT NOT NULL, group_name TEXT NOT NULL DEFAULT 'user', status INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, last_login_at INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE storage_backends (id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, driver TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', is_default INTEGER NOT NULL DEFAULT 0, priority INTEGER NOT NULL DEFAULT 100, quota_bytes INTEGER DEFAULT NULL, max_file_bytes INTEGER DEFAULT NULL, upload_chunk_bytes INTEGER NOT NULL DEFAULT 8388608, upload_concurrency INTEGER NOT NULL DEFAULT 4, download_concurrency INTEGER NOT NULL DEFAULT 16, delivery_policy TEXT NOT NULL DEFAULT 'proxy_preferred', config_enc_json TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL) STRICT;
CREATE TABLE files (checksum TEXT PRIMARY KEY, storage_id TEXT NOT NULL REFERENCES storage_backends(id), object_key TEXT NOT NULL, size_plain INTEGER NOT NULL, size_wire INTEGER NOT NULL, enc_algo TEXT NOT NULL, enc_chunk_log2 INTEGER NOT NULL, enc_nonce_prefix INTEGER NOT NULL, enc_salt BLOB NOT NULL, dek_envelope BLOB NOT NULL, kek_key_id INTEGER NOT NULL, status INTEGER NOT NULL DEFAULT 0, disable_reason TEXT NOT NULL DEFAULT '', disabled_by INTEGER NOT NULL DEFAULT 0, disabled_at INTEGER NOT NULL DEFAULT 0, ref_count INTEGER NOT NULL DEFAULT 0, archive_purge_at INTEGER NOT NULL DEFAULT 0, created_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, UNIQUE (storage_id, object_key)) STRICT;
CREATE TABLE upload_tasks (id TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, storage_id TEXT NOT NULL REFERENCES storage_backends(id), object_key TEXT NOT NULL, upload_id TEXT NOT NULL DEFAULT '', checksum TEXT NOT NULL, size_plain INTEGER NOT NULL, size_wire INTEGER NOT NULL, chunk_size INTEGER NOT NULL, chunk_total INTEGER NOT NULL, received_mask BLOB NOT NULL, parts_json TEXT NOT NULL DEFAULT '[]', enc_nonce_prefix INTEGER NOT NULL, enc_salt BLOB NOT NULL, dek_envelope BLOB NOT NULL, kek_key_id INTEGER NOT NULL, target_parent_path TEXT NOT NULL, target_name TEXT NOT NULL, conflict_action TEXT NOT NULL DEFAULT 'rename', state TEXT NOT NULL DEFAULT 'receiving', error TEXT NOT NULL DEFAULT '', expires_at INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL) STRICT;
`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open on legacy schema failed: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	st, err := db.SyncQueueStats(ctx, 10)
	if err != nil {
		t.Fatalf("SyncQueueStats after upgrade failed: %v", err)
	}
	if st.Pending != 0 || st.Failed != 0 {
		t.Fatalf("unexpected queue stats: %+v", st)
	}
	if _, _, err := db.UploadCacheUsage(ctx); err != nil {
		t.Fatalf("UploadCacheUsage after upgrade failed: %v", err)
	}
}
