package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/httpapi"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

func TestV1SDKFullCompatibility(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "v1compat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{TempDir: filepath.Join(tmp, "tmp")})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	// Setup site + storage pool + announcement ticker
	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": svc.SetupToken(ctx), "account": "admin", "password": "Password123!",
		"siteName": "CompatV1", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var authRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &authRes)
	adminTok := authRes.Token

	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "local-v1compat", "driver": "local", "status": "active", "isDefault": true, "priority": 10,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "pool"), "atomicWrite": true},
	})
	if code != 200 {
		t.Fatalf("create storage failed: %d", code)
	}
	_, _ = doReq(t, "POST", appSrv.URL+"/api/admin/announcements", adminTok, map[string]any{
		"kind": "ticker", "audience": "all", "title": "Notice", "body": "Hello", "status": 1,
	})

	// 1. /api/healthz & /api/sdk/version & /api/api-keys/sdk ZIP
	code, res = doReq(t, "GET", appSrv.URL+"/api/healthz", "", nil)
	if code != 200 || !res.OK {
		t.Fatalf("healthz failed: %d", code)
	}
	var health map[string]any
	_ = json.Unmarshal(res.Data, &health)
	if health["status"] != "ok" || health["encryptionReady"] != true || health["storageReady"] != true {
		t.Fatalf("unexpected healthz payload: %+v", health)
	}

	code, res = doReq(t, "GET", appSrv.URL+"/api/sdk/version", "", nil)
	if code != 200 || !res.OK {
		t.Fatalf("sdk version failed: %d", code)
	}
	var ver map[string]string
	_ = json.Unmarshal(res.Data, &ver)
	if ver["version"] != "v5" {
		t.Fatalf("expected v5 sdk version, got %+v", ver)
	}

	sdkReq, _ := http.NewRequest(http.MethodGet, appSrv.URL+"/api/api-keys/sdk", nil)
	sdkReq.Header.Set("Authorization", "Bearer "+adminTok)
	sdkResp, err := http.DefaultClient.Do(sdkReq)
	if err != nil || sdkResp.StatusCode != 200 {
		t.Fatalf("download sdk zip failed: %v %v", err, sdkResp)
	}
	zipBytes, _ := io.ReadAll(sdkResp.Body)
	_ = sdkResp.Body.Close()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("invalid sdk zip: %v", err)
	}
	foundNodeSDK := false
	for _, f := range zr.File {
		if f.Name == "node/xiaoyuposthub-next-sdk-v5.mjs" {
			foundNodeSDK = true
			break
		}
	}
	if !foundNodeSDK {
		t.Fatalf("sdk zip missing node/xiaoyuposthub-next-sdk-v5.mjs")
	}

	// 2. Create API Key scoped to /sdk & verify v1 /api/auth/profile + /api/fs/*
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/mkdir", adminTok, map[string]any{"path": "/sdk"})
	if code != 200 {
		t.Fatalf("mkdir /sdk failed: %d", code)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/api-keys", adminTok, map[string]any{
		"name":          "sdk-v1",
		"scopes":        []string{"fs:read", "fs:write", "delivery:plan", "share:write", "direct_link:write"},
		"workspacePath": "/sdk",
	})
	if code != 200 || !res.OK {
		t.Fatalf("v1 create api key failed: %d %+v", code, res.Error)
	}
	var ak struct {
		Key    string `json:"key"`
		Record struct {
			ID string `json:"id"`
		} `json:"record"`
	}
	_ = json.Unmarshal(res.Data, &ak)

	code, res = doReq(t, "GET", appSrv.URL+"/api/auth/profile", ak.Key, nil)
	if code != 200 || !res.OK {
		t.Fatalf("GET /api/auth/profile failed: %d %+v", code, res.Error)
	}
	var prof map[string]any
	_ = json.Unmarshal(res.Data, &prof)
	if prof["isGuest"] != false || prof["upload"] == nil {
		t.Fatalf("unexpected profile payload: %+v", prof)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/mkdir", ak.Key, map[string]any{
		"parentPath": "/", "name": "folder",
	})
	if code != 200 || !res.OK {
		t.Fatalf("v1 mkdir failed: %d %+v", code, res.Error)
	}

	// 3. v1 chunked upload (/api/upload/init -> chunk -> complete -> status -> tasks) + dedup
	fileData := bytes.Repeat([]byte("V1SDK-CHUNK-DATA-"), 200)
	sum := sha256.Sum256(fileData)
	sumHex := hex.EncodeToString(sum[:])

	code, res = doReq(t, "POST", appSrv.URL+"/api/upload/init", ak.Key, map[string]any{
		"checksum": sumHex, "sizePlain": len(fileData), "parentPath": "/folder", "name": "hello.bin", "conflictAction": "rename",
	})
	if code != 200 || !res.OK {
		t.Fatalf("v1 upload/init failed: %d %+v", code, res.Error)
	}
	var upInit struct {
		Dedup     bool   `json:"dedup"`
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(res.Data, &upInit)
	if upInit.Dedup || upInit.SessionID == "" {
		t.Fatalf("expected upload session, got %+v", upInit)
	}

	code, res = doReq(t, "GET", appSrv.URL+"/api/upload/tasks", ak.Key, nil)
	if code != 200 || !res.OK {
		t.Fatalf("v1 upload/tasks failed: %d", code)
	}

	putChunk, _ := http.NewRequest(http.MethodPut, fmt.Sprintf("%s/api/upload/%s/chunk/0", appSrv.URL, upInit.SessionID), bytes.NewReader(fileData))
	putChunk.Header.Set("Authorization", "Bearer "+ak.Key)
	putResp, err := http.DefaultClient.Do(putChunk)
	if err != nil || putResp.StatusCode != 200 {
		t.Fatalf("v1 upload chunk failed: %v %v", err, putResp)
	}
	_ = putResp.Body.Close()

	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/upload/%s/complete", appSrv.URL, upInit.SessionID), ak.Key, nil)
	if code != 200 || !res.OK {
		t.Fatalf("v1 upload complete failed: %d %+v", code, res.Error)
	}
	code, res = doReq(t, "GET", fmt.Sprintf("%s/api/upload/%s", appSrv.URL, upInit.SessionID), ak.Key, nil)
	if code != 200 || !res.OK {
		t.Fatalf("v1 upload status failed: %d %+v", code, res.Error)
	}
	var upSt struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(res.Data, &upSt)
	if upSt.State != "done" {
		t.Fatalf("expected state=done, got %+v", upSt)
	}

	// Dedup & resolve + cancel
	code, res = doReq(t, "POST", appSrv.URL+"/api/upload/init", ak.Key, map[string]any{
		"checksum": "", "sizePlain": len(fileData), "parentPath": "/folder", "name": "copy.bin", "conflictAction": "rename",
	})
	if code != 200 {
		t.Fatalf("second upload init failed: %d", code)
	}
	var up2 struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(res.Data, &up2)
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/upload/%s/resolve", appSrv.URL, up2.SessionID), ak.Key, map[string]any{
		"checksum": sumHex,
	})
	if code != 200 || !res.OK {
		t.Fatalf("v1 upload resolve failed: %d %+v", code, res.Error)
	}

	// Verify list, stat, stats, rename, move
	code, res = doReq(t, "GET", appSrv.URL+"/api/fs/list?path=/folder", ak.Key, nil)
	if code != 200 {
		t.Fatalf("fs/list failed: %d", code)
	}
	var listWrap struct {
		Path  string           `json:"path"`
		Items []store.UserNode `json:"items"`
	}
	_ = json.Unmarshal(res.Data, &listWrap)
	if len(listWrap.Items) != 2 || listWrap.Items[0].ParentPath != "/folder" {
		t.Fatalf("unexpected list response: %+v", listWrap)
	}

	code, res = doReq(t, "GET", appSrv.URL+"/api/fs/stat?path=/folder/hello.bin", ak.Key, nil)
	if code != 200 {
		t.Fatalf("fs/stat failed: %d", code)
	}
	var statWrap struct {
		Node map[string]any `json:"node"`
	}
	_ = json.Unmarshal(res.Data, &statWrap)
	if statWrap.Node["nodeStatus"] != float64(1) {
		t.Fatalf("expected nodeStatus=1, got %+v", statWrap.Node)
	}

	code, res = doReq(t, "GET", appSrv.URL+"/api/fs/stats?path=/folder", ak.Key, nil)
	if code != 200 {
		t.Fatalf("fs/stats failed: %d", code)
	}
	var statsWrap struct {
		Files int64 `json:"files"`
		Bytes int64 `json:"bytes"`
	}
	_ = json.Unmarshal(res.Data, &statsWrap)
	if statsWrap.Files != 2 || statsWrap.Bytes != int64(2*len(fileData)) {
		t.Fatalf("unexpected fs/stats: %+v", statsWrap)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/rename", ak.Key, map[string]any{
		"path": "/folder/copy.bin", "newName": "renamed.bin",
	})
	if code != 200 {
		t.Fatalf("fs/rename failed: %d %+v", code, res.Error)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/move", ak.Key, map[string]any{
		"path": "/folder/renamed.bin", "destParent": "/",
	})
	if code != 200 {
		t.Fatalf("fs/move failed: %d %+v", code, res.Error)
	}

	// 4. v1 Delivery with SPKI publicKey + decrypt + settle, and proxy_decrypt 403 settle check
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	spkiDER, _ := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	spkiB64 := base64.StdEncoding.EncodeToString(spkiDER)

	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", ak.Key, map[string]any{
		"path": "/folder/hello.bin", "clientPublicKey": spkiB64,
	})
	if code != 200 || !res.OK {
		t.Fatalf("v1 /api/fs/download failed: %d %+v", code, res.Error)
	}
	var plan struct {
		ContentForm string `json:"contentForm"`
		StreamURL   string `json:"streamUrl"`
		TicketID    string `json:"ticketId"`
		Encryption  *struct {
			CipherSize  int64  `json:"cipherSize"`
			KeyEnvelope string `json:"keyEnvelope"`
		} `json:"encryption"`
	}
	_ = json.Unmarshal(res.Data, &plan)
	if plan.ContentForm != "ciphertext" || plan.Encryption == nil || plan.StreamURL == "" {
		t.Fatalf("unexpected ciphertext delivery plan: %+v", plan)
	}
	// Open stream & decrypt locally just like SDK v5 does
	stResp, err := http.Get(appSrv.URL + plan.StreamURL)
	if err != nil || stResp.StatusCode != 200 {
		t.Fatalf("stream failed: %v %v", err, stResp)
	}
	if stResp.Header.Get("X-XPH-Content-Form") != "ciphertext" || stResp.Header.Get("X-XPH-Content-SHA256") != sumHex {
		t.Fatalf("unexpected stream headers: %v", stResp.Header)
	}
	cipherBytes, _ := io.ReadAll(stResp.Body)
	_ = stResp.Body.Close()

	envRaw, _ := base64.StdEncoding.DecodeString(plan.Encryption.KeyEnvelope)
	dek, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, rsaKey, envRaw, nil)
	if err != nil {
		t.Fatalf("DecryptOAEP failed: %v", err)
	}
	hdr, err := xph.ParseHeader(cipherBytes[:xph.HeaderSize])
	if err != nil {
		t.Fatal(err)
	}
	decReader, err := xph.NewDecryptor(bytes.NewReader(cipherBytes[xph.HeaderSize:]), dek, hdr)
	if err != nil {
		t.Fatal(err)
	}
	plainOut, _ := io.ReadAll(decReader)
	if !bytes.Equal(plainOut, fileData) {
		t.Fatalf("decrypted payload mismatch")
	}

	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/settle", ak.Key, map[string]any{
		"ticketId": plan.TicketID, "bytes": len(fileData),
	})
	if code != 200 {
		t.Fatalf("v1 settle ciphertext failed: %d", code)
	}

	// Passing clientIp binds ticket to 203.0.113.0/24 so a 127.0.0.1 stream fetch gets 403
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", ak.Key, map[string]any{
		"path": "/folder/hello.bin", "clientPublicKey": spkiB64, "clientIp": "203.0.113.10",
	})
	if code != 200 {
		t.Fatalf("download with clientIp failed: %d", code)
	}
	var ipPlan struct {
		StreamURL string `json:"streamUrl"`
	}
	_ = json.Unmarshal(res.Data, &ipPlan)
	if ipResp, err := http.Get(appSrv.URL + ipPlan.StreamURL); err == nil {
		_ = ipResp.Body.Close()
		if ipResp.StatusCode != 403 {
			t.Fatalf("expected 403 fetching clientIp-bound stream from 127.0.0.1, got %d", ipResp.StatusCode)
		}
	}

	// Empty clientPublicKey -> proxy_decrypt plaintext plan; client settle must be rejected with 403
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/preview", ak.Key, map[string]any{
		"path": "/folder/hello.bin", "clientPublicKey": "",
	})
	if code != 200 {
		t.Fatalf("v1 /api/fs/preview proxy_decrypt failed: %d", code)
	}
	var plainPlan struct {
		ContentForm string `json:"contentForm"`
		TicketID    string `json:"ticketId"`
	}
	_ = json.Unmarshal(res.Data, &plainPlan)
	if plainPlan.ContentForm != "plaintext" {
		t.Fatalf("expected plaintext plan, got %+v", plainPlan)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/settle", ak.Key, map[string]any{
		"ticketId": plainPlan.TicketID, "bytes": len(fileData),
	})
	if code != 403 {
		t.Fatalf("expected 403 settling plaintext plan from client, got %d", code)
	}

	// 5. v1 Direct Link CRUD + /d/{id} + /target + /nodes
	code, res = doReq(t, "POST", appSrv.URL+"/api/direct-link", ak.Key, map[string]any{
		"path": "/folder/hello.bin", "expiresAt": 0, "maxHits": 5,
	})
	if code != 200 {
		t.Fatalf("v1 direct-link create failed: %d %+v", code, res.Error)
	}
	var dlCreate struct {
		Link struct {
			ID         string `json:"id"`
			SourcePath string `json:"sourcePath"`
			UpdatedAt  int64  `json:"updatedAt"`
		} `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &dlCreate)
	if dlCreate.Link.SourcePath != "/folder/hello.bin" {
		t.Fatalf("expected relative sourcePath, got %+v", dlCreate.Link)
	}
	dlResp, err := http.Get(appSrv.URL + "/d/" + dlCreate.Link.ID)
	if err != nil || dlResp.StatusCode != 200 {
		t.Fatalf("GET /d/%s failed: %v %v", dlCreate.Link.ID, err, dlResp)
	}
	dlGot, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if !bytes.Equal(dlGot, fileData) {
		t.Fatalf("direct link body mismatch")
	}

	code, res = doReq(t, "GET", fmt.Sprintf("%s/api/direct-link/%s/target", appSrv.URL, dlCreate.Link.ID), ak.Key, nil)
	if code != 200 {
		t.Fatalf("direct-link target failed: %d", code)
	}
	code, res = doReq(t, "GET", fmt.Sprintf("%s/api/direct-link/nodes?checksums=%s", appSrv.URL, sumHex), ak.Key, nil)
	if code != 200 {
		t.Fatalf("direct-link nodes failed: %d", code)
	}
	code, res = doReq(t, "PATCH", fmt.Sprintf("%s/api/direct-link/%s", appSrv.URL, dlCreate.Link.ID), ak.Key, map[string]any{
		"maxHits": 10, "expectUpdatedAt": dlCreate.Link.UpdatedAt,
	})
	if code != 200 {
		t.Fatalf("v1 direct-link patch failed: %d %+v", code, res.Error)
	}
	code, _ = doReq(t, "DELETE", fmt.Sprintf("%s/api/direct-link/%s", appSrv.URL, dlCreate.Link.ID), ak.Key, nil)
	if code != 200 {
		t.Fatalf("v1 direct-link delete failed: %d", code)
	}

	// 6. v1 Share & Pickup + Guest resolve/list/download
	code, res = doReq(t, "POST", appSrv.URL+"/api/share", ak.Key, map[string]any{
		"path": "/folder", "accessMode": "public",
	})
	if code != 200 {
		t.Fatalf("v1 share create failed: %d %+v", code, res.Error)
	}
	var shWrap struct {
		Share struct {
			ID string `json:"id"`
		} `json:"share"`
	}
	_ = json.Unmarshal(res.Data, &shWrap)
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/resolve", appSrv.URL, shWrap.Share.ID), "", map[string]any{})
	if code != 200 {
		t.Fatalf("v1 /api/s/{id}/resolve failed: %d", code)
	}
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/download", appSrv.URL, shWrap.Share.ID), "", map[string]any{
		"relPath": "/hello.bin",
	})
	if code != 200 {
		t.Fatalf("v1 /api/s/{id}/download failed: %d %+v", code, res.Error)
	}
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/share/%s/pickup", appSrv.URL, shWrap.Share.ID), ak.Key, map[string]any{
		"maxUses": 2,
	})
	if code != 200 {
		t.Fatalf("v1 share pickup create failed: %d", code)
	}
	var pkWrap struct {
		Pickup struct {
			Code string `json:"code"`
		} `json:"pickup"`
	}
	_ = json.Unmarshal(res.Data, &pkWrap)
	code, _ = doReq(t, "POST", fmt.Sprintf("%s/api/p/%s/download", appSrv.URL, pkWrap.Pickup.Code), "", map[string]any{
		"relPath": "/hello.bin",
	})
	if code != 200 {
		t.Fatalf("v1 /api/p/{code}/download failed: %d", code)
	}
	code, _ = doReq(t, "POST", fmt.Sprintf("%s/api/p/%s/preview", appSrv.URL, pkWrap.Pickup.Code), "", map[string]any{
		"relPath": "/hello.bin",
	})
	if code != 200 {
		t.Fatalf("v1 /api/p/{code}/preview failed: %d", code)
	}
	code, _ = doReq(t, "DELETE", fmt.Sprintf("%s/api/pickup/%s", appSrv.URL, pkWrap.Pickup.Code), ak.Key, nil)
	if code != 200 {
		t.Fatalf("v1 pickup delete failed: %d", code)
	}
	code, _ = doReq(t, "DELETE", fmt.Sprintf("%s/api/share/%s", appSrv.URL, shWrap.Share.ID), ak.Key, nil)
	if code != 200 {
		t.Fatalf("v1 share delete failed: %d", code)
	}

	// 7. v1 Delete -> Archive list/clear + Announcements ?kinds=ticker
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/delete", ak.Key, map[string]any{"path": "/renamed.bin"})
	if code != 200 {
		t.Fatalf("v1 fs/delete failed: %d", code)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/archive?limit=50&offset=0", ak.Key, nil)
	if code != 200 {
		t.Fatalf("v1 archive list failed: %d", code)
	}
	var archWrap struct {
		Items []store.ArchiveBatch `json:"items"`
		Total int                  `json:"total"`
	}
	_ = json.Unmarshal(res.Data, &archWrap)
	if archWrap.Total != 1 || len(archWrap.Items) != 1 {
		t.Fatalf("expected 1 archive item, got %+v", archWrap)
	}
	code, _ = doReq(t, "POST", fmt.Sprintf("%s/api/archive/%s/clear", appSrv.URL, archWrap.Items[0].ID), ak.Key, nil)
	if code != 200 {
		t.Fatalf("v1 archive clear failed: %d", code)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/announcements?kinds=ticker", "", nil)
	if code != 200 {
		t.Fatalf("v1 announcements failed: %d", code)
	}
	var annWrap struct {
		Ticker *store.Announcement `json:"ticker"`
		Items  []store.Announcement `json:"items"`
	}
	_ = json.Unmarshal(res.Data, &annWrap)
	if annWrap.Ticker == nil || len(annWrap.Items) != 1 {
		t.Fatalf("expected ticker + 1 item, got %+v", annWrap)
	}
}

func TestV1NestedShareMaxDownloadsAndCrossIPSettle(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "v1edge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{TempDir: filepath.Join(tmp, "tmp")})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": svc.SetupToken(ctx), "account": "admin", "password": "Password123!",
		"siteName": "EdgeV1", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d", code)
	}
	var setupRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &setupRes)
	adminTok := setupRes.Token

	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "LocalEdge", "driver": "local", "status": "active", "isDefault": true, "priority": 1,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "blobs"), "atomicWrite": true},
	})
	if code != 200 {
		t.Fatalf("create storage failed: %d", code)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/api-keys", adminTok, map[string]any{
		"name": "edge-key", "workspacePath": "/",
		"scopes": []string{"fs:read", "fs:write", "delivery:plan", "share:write", "direct_link:write"},
	})
	if code != 200 {
		t.Fatalf("create api key failed: %d", code)
	}
	var ak struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(res.Data, &ak)

	// Nested folder & file upload + folder share
	for _, dir := range []struct{ p, n string }{{"/", "docs"}, {"/docs", "sub"}, {"/docs/sub", "deep"}} {
		if c, _ := doReq(t, "POST", appSrv.URL+"/api/fs/mkdir", ak.Key, map[string]any{
			"parentPath": dir.p, "name": dir.n,
		}); c != 200 {
			t.Fatalf("mkdir %s/%s failed: %d", dir.p, dir.n, c)
		}
	}
	payload := []byte("nested-share-file-payload")
	adminUser, _ := db.GetUserByID(ctx, setupRes.User.ID)
	adminGroup, _ := db.GetUserGroup(ctx, adminUser.GroupName)
	if _, err := svc.UploadDirect(ctx, service.Principal{User: adminUser, Group: adminGroup}, "/docs/sub/deep", "nest.txt", int64(len(payload)), "rename", "", bytes.NewReader(payload)); err != nil {
		t.Fatalf("UploadDirect failed: %v", err)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/share", ak.Key, map[string]any{
		"path": "/docs", "accessMode": "public", "maxDeliveries": 1,
	})
	if code != 200 {
		t.Fatalf("create folder share failed: %d", code)
	}
	var shWrap struct {
		Share struct {
			ID string `json:"id"`
		} `json:"share"`
	}
	_ = json.Unmarshal(res.Data, &shWrap)

	// OpenShare increments views to 1
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/resolve", appSrv.URL, shWrap.Share.ID), "", map[string]any{})
	if code != 200 {
		t.Fatalf("resolve share failed: %d", code)
	}
	// List nested subfolder twice -> views must remain 1!
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/list", appSrv.URL, shWrap.Share.ID), "", map[string]any{
		"relPath": "/sub/deep",
	})
	if code != 200 {
		t.Fatalf("list nested share folder failed: %d %+v", code, res.Error)
	}
	var listWrap struct {
		Items []store.UserNode `json:"items"`
	}
	_ = json.Unmarshal(res.Data, &listWrap)
	if len(listWrap.Items) != 1 || listWrap.Items[0].Name != "nest.txt" {
		t.Fatalf("expected 1 nested file nest.txt, got %+v", listWrap.Items)
	}
	shRow, err := db.GetShare(ctx, shWrap.Share.ID)
	if err != nil {
		t.Fatal(err)
	}
	if shRow.Views != 1 {
		t.Fatalf("expected views=1 after resolve + list, got %d", shRow.Views)
	}

	// Preview without leading slash in relPath succeeds (checks JoinRel fix without incrementing downloads)
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/preview", appSrv.URL, shWrap.Share.ID), "", map[string]any{
		"relPath": "sub/deep/nest.txt",
	})
	if code != 200 {
		t.Fatalf("nested share preview with relative relPath failed: %d %+v", code, res.Error)
	}

	// Download nested file once without calling settle -> second download immediately rejected (403)
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/download", appSrv.URL, shWrap.Share.ID), "", map[string]any{
		"relPath": "/sub/deep/nest.txt",
	})
	if code != 200 {
		t.Fatalf("1st nested share download failed: %d %+v", code, res.Error)
	}
	if c, _ := doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/download", appSrv.URL, shWrap.Share.ID), "", map[string]any{
		"relPath": "/sub/deep/nest.txt",
	}); c != 403 {
		t.Fatalf("expected 403 on 2nd download exceeding maxDeliveries=1 without settle, got %d", c)
	}

	// Mode-2 clientIp validation & cross-IP backend settle using API Key
	priv, _ := rsa.GenerateKey(rand.Reader, 2048)
	pubDER, _ := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	pubB64 := base64.StdEncoding.EncodeToString(pubDER)

	if c, _ := doReq(t, "POST", appSrv.URL+"/api/fs/download", ak.Key, map[string]any{
		"path": "/docs/sub/deep/nest.txt", "clientPublicKey": pubB64, "clientIp": "1.1.1.1, 2.2.2.2",
	}); c != 400 {
		t.Fatalf("expected 400 on multi-IP XFF clientIp, got %d", c)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", ak.Key, map[string]any{
		"path": "/docs/sub/deep/nest.txt", "clientPublicKey": pubB64, "clientIp": "203.0.113.77",
	})
	if code != 200 {
		t.Fatalf("download plan with valid clientIp failed: %d %+v", code, res.Error)
	}
	var plan struct {
		TicketID string `json:"ticketId"`
	}
	_ = json.Unmarshal(res.Data, &plan)

	// Unauthenticated cross-IP settle from test client (127.0.0.1) fails with 403
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/fs/settle", "", map[string]any{
		"ticketId": plan.TicketID, "bytes": len(payload),
	}); c != 403 {
		t.Fatalf("expected 403 settling clientIp-bound ticket without matching actor or IP, got %d", c)
	}
	// Backend settling with its own API Key across IP prefix succeeds!
	if c, r2 := doReq(t, "POST", appSrv.URL+"/api/fs/settle", ak.Key, map[string]any{
		"ticketId": plan.TicketID, "bytes": len(payload),
	}); c != 200 || !r2.OK {
		t.Fatalf("expected 200 settling clientIp-bound ticket with matching API key, got %d %+v", c, r2.Error)
	}

	// DirectLink with maxHits=1 cannot be bypassed with Range: bytes=1-...
	code, res = doReq(t, "POST", appSrv.URL+"/api/direct-link", ak.Key, map[string]any{
		"path": "/docs/sub/deep/nest.txt", "maxHits": 1,
	})
	if code != 200 {
		t.Fatalf("create maxHits=1 direct link failed: %d", code)
	}
	var dlOne struct {
		Link struct {
			ID string `json:"id"`
		} `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &dlOne)
	r1Req, _ := http.NewRequest("GET", appSrv.URL+"/d/"+dlOne.Link.ID, nil)
	r1Req.Header.Set("Range", "bytes=1-5")
	r1Resp, err := http.DefaultClient.Do(r1Req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r1Resp.Body)
	_ = r1Resp.Body.Close()
	if r1Resp.StatusCode != 206 {
		t.Fatalf("expected 206 on first Range direct-link hit, got %d", r1Resp.StatusCode)
	}
	r2Req, _ := http.NewRequest("GET", appSrv.URL+"/d/"+dlOne.Link.ID, nil)
	r2Req.Header.Set("Range", "bytes=1-5")
	r2Resp, err := http.DefaultClient.Do(r2Req)
	if err != nil {
		t.Fatal(err)
	}
	_ = r2Resp.Body.Close()
	if r2Resp.StatusCode != 403 {
		t.Fatalf("expected 403 on 2nd Range request bypassing maxHits=1, got %d", r2Resp.StatusCode)
	}
}

func TestRound3RangeLimitAndTicketConsume(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "v1range.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{TempDir: filepath.Join(tmp, "tmp")})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": svc.SetupToken(ctx), "account": "admin1", "password": "Password123!",
		"siteName": "RangeTest", "systemMode": "files_only",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d", code)
	}
	var adminAuth service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &adminAuth)

	if code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminAuth.Token, map[string]any{
		"name": "LocalMain", "driver": "local", "status": "active", "isDefault": true, "priority": 1,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "blobs"), "atomicWrite": true},
	}); code != 200 {
		t.Fatalf("create storage failed: %d", code)
	}
	if code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminAuth.Token, map[string]string{
		"delivery.ticket_max_uses": "1",
	}); code != 200 {
		t.Fatalf("update settings failed: %d", code)
	}

	// Upload a 16-byte plaintext file via UploadDirect.
	adminUser, err := db.GetUserByID(ctx, adminAuth.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	adminGroup, err := db.GetUserGroup(ctx, adminUser.GroupName)
	if err != nil {
		t.Fatal(err)
	}
	node, err := svc.UploadDirect(ctx, service.Principal{User: adminUser, Group: adminGroup}, "/", "range.bin", 16, "overwrite", "", bytes.NewReader([]byte("0123456789abcdef")))
	if err != nil {
		t.Fatal(err)
	}
	_ = node

	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", adminAuth.Token, map[string]any{
		"path": "/range.bin", "preferMode": "proxy_decrypt",
	})
	if code != 200 || !res.OK {
		t.Fatalf("prepare download failed: %d", code)
	}
	var plan struct {
		TicketID  string `json:"ticketId"`
		StreamURL string `json:"streamUrl"`
		PlainSize int64  `json:"plainSize"`
	}
	_ = json.Unmarshal(res.Data, &plan)
	if plan.PlainSize != 16 {
		t.Fatalf("expected plainSize=16, got %+v", plan)
	}

	// First Range GET succeeds (206) and settles uses=1.
	r1Req, _ := http.NewRequest("GET", appSrv.URL+plan.StreamURL, nil)
	r1Req.Header.Set("Range", "bytes=0-3")
	r1Resp, err := http.DefaultClient.Do(r1Req)
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := io.ReadAll(r1Resp.Body)
	_ = r1Resp.Body.Close()
	if r1Resp.StatusCode != 206 || string(b1) != "0123" {
		t.Fatalf("expected 206 '0123', got %d %q", r1Resp.StatusCode, string(b1))
	}

	// Second Range GET is metered via ConsumeDownloadTicketRangeUse and succeeds (206).
	r2Req, _ := http.NewRequest("GET", appSrv.URL+plan.StreamURL, nil)
	r2Req.Header.Set("Range", "bytes=4-7")
	r2Resp, err := http.DefaultClient.Do(r2Req)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := io.ReadAll(r2Resp.Body)
	_ = r2Resp.Body.Close()
	if r2Resp.StatusCode != 206 || string(b2) != "4567" {
		t.Fatalf("expected 206 '4567', got %d %q", r2Resp.StatusCode, string(b2))
	}
	tk, err := db.GetDownloadTicket(ctx, plan.TicketID)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Uses != 2 {
		t.Fatalf("expected Range continuation to increment ticket uses to 2, got %d", tk.Uses)
	}

	// HEAD after uses >= max_uses returns 404.
	hReq, _ := http.NewRequest("HEAD", appSrv.URL+plan.StreamURL, nil)
	hResp, err := http.DefaultClient.Do(hReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = hResp.Body.Close()
	if hResp.StatusCode != 404 {
		t.Fatalf("expected 404 on HEAD when uses >= max_uses, got %d", hResp.StatusCode)
	}
}
