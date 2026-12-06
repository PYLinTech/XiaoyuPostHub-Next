package httpapi_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/httpapi"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailin"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/webui"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

type cosCompleteReq struct {
	Parts []struct {
		PartNumber int    `xml:"PartNumber"`
		ETag       string `xml:"ETag"`
	} `xml:"Part"`
}

type dualMockCOS struct {
	mu            sync.Mutex
	objects       map[string][]byte
	uploads       map[string]map[int][]byte
	seq           int
	internalCalls int
	publicCalls   int
}

func newDualMockCOS() *dualMockCOS {
	return &dualMockCOS{
		objects: make(map[string][]byte),
		uploads: make(map[string]map[int][]byte),
	}
}

func (m *dualMockCOS) handler(isPublic bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		if isPublic {
			m.publicCalls++
		} else {
			m.internalCalls++
		}
		m.mu.Unlock()

		key := strings.TrimPrefix(r.URL.Path, "/")
		q := r.URL.Query()
		if key == "" && r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		if q.Get("q-signature") == "" && !strings.Contains(r.Header.Get("Authorization"), "q-signature=") {
			http.Error(w, "missing auth", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && q.Has("uploads") {
			m.mu.Lock()
			m.seq++
			uid := fmt.Sprintf("up-%d", m.seq)
			m.uploads[uid] = make(map[int][]byte)
			m.mu.Unlock()
			_, _ = fmt.Fprintf(w, `<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, uid)
			return
		}
		if r.Method == http.MethodPost && q.Has("uploadId") {
			uid := q.Get("uploadId")
			var req cosCompleteReq
			_ = xml.NewDecoder(r.Body).Decode(&req)
			m.mu.Lock()
			parts := m.uploads[uid]
			sort.Slice(req.Parts, func(i, j int) bool { return req.Parts[i].PartNumber < req.Parts[j].PartNumber })
			var buf bytes.Buffer
			for _, p := range req.Parts {
				buf.Write(parts[p.PartNumber])
			}
			m.objects[key] = buf.Bytes()
			delete(m.uploads, uid)
			m.mu.Unlock()
			_, _ = w.Write([]byte(`<CompleteMultipartUploadResult/>`))
			return
		}
		if r.Method == http.MethodPut && q.Has("uploadId") {
			uid := q.Get("uploadId")
			pno, _ := strconv.Atoi(q.Get("partNumber"))
			body, _ := io.ReadAll(r.Body)
			sum := md5.Sum(body)
			m.mu.Lock()
			m.uploads[uid][pno] = body
			m.mu.Unlock()
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodDelete && q.Has("uploadId") {
			m.mu.Lock()
			delete(m.uploads, q.Get("uploadId"))
			m.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			m.mu.Lock()
			m.objects[key] = body
			m.mu.Unlock()
			w.Header().Set("ETag", `"put-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodHead:
			m.mu.Lock()
			data, ok := m.objects[key]
			m.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			m.mu.Lock()
			data, ok := m.objects[key]
			m.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			rng := r.Header.Get("Range")
			if strings.HasPrefix(rng, "bytes=") {
				parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
				start, _ := strconv.Atoi(parts[0])
				end := len(data) - 1
				if parts[1] != "" {
					if ev, err := strconv.Atoi(parts[1]); err == nil && ev < end {
						end = ev
					}
				}
				slice := data[start : end+1]
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(slice)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			m.mu.Lock()
			delete(m.objects, key)
			m.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

type apiResult struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func doReq(t *testing.T, method, url, token string, body any) (int, apiResult) {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out apiResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("%s %s decode json failed (%d): %v", method, url, resp.StatusCode, err)
	}
	return resp.StatusCode, out
}

func TestV2EndToEndFlow(t *testing.T) {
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

	// 1. Setup status & initial admin creation + duplicate guard
	code, res := doReq(t, "GET", appSrv.URL+"/api/setup/status", "", nil)
	if code != 200 || !res.OK {
		t.Fatalf("setup status failed: %d %+v", code, res)
	}
	var stStatus service.SetupStatus
	_ = json.Unmarshal(res.Data, &stStatus)
	if !stStatus.NeedsSetup || stStatus.StorageConfigured {
		t.Fatalf("unexpected initial setup status: %+v", stStatus)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"account": "admin", "password": "Password123!", "displayName": "Root", "siteName": "XPH-V2-Test", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup admin failed: %d %+v", code, res)
	}
	var authRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &authRes)
	adminTok := authRes.Token

	code, _ = doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"account": "admin2", "password": "Password123!",
	})
	if code != 409 {
		t.Fatalf("expected duplicate setup 409, got %d", code)
	}

	// 2. Upload blocked when 0 storage pools configured
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/upload/init", adminTok, map[string]any{
		"parentPath": "/docs", "fileName": "empty.txt", "size": 10,
	})
	if code != 503 {
		t.Fatalf("expected 503 when 0 storage configured, got %d", code)
	}

	// 3. Create Local pool (small quota: 300B wire) + mock COS pool (overflow + direct_preferred)
	localRoot := filepath.Join(tmp, "local-pool")
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "local-small", "driver": "local", "status": "active", "isDefault": true, "priority": 10,
		"quotaBytes": 300, "uploadChunkBytes": 1 << 20, "uploadConcurrency": 2, "downloadConcurrency": 4,
		"deliveryPolicy": "proxy_preferred", "verify": true,
		"local": map[string]any{"rootDir": localRoot, "atomicWrite": true},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create local storage failed: %d %+v", code, res.Error)
	}
	var localView service.StoragePoolView
	_ = json.Unmarshal(res.Data, &localView)

	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "cos-main", "driver": "cos", "status": "active", "isDefault": false, "priority": 20,
		"quotaBytes": 100 << 20, "uploadChunkBytes": 8 << 20, "uploadConcurrency": 4, "downloadConcurrency": 8,
		"deliveryPolicy": "direct_preferred", "verify": true,
		"cos": map[string]any{
			"secretId": "AKIDTEST", "secretKey": "SECRETKEYTEST", "bucket": "test-125000", "region": "ap-shanghai",
			"endpointInternal": cosInternalSrv.URL, "endpointPublic": cosPublicSrv.URL,
			"serverFetchMode": "internal", "directDownloadEnabled": true, "presignTtlSeconds": 300,
		},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create cos storage failed: %d %+v", code, res.Error)
	}
	var cosView service.StoragePoolView
	_ = json.Unmarshal(res.Data, &cosView)
	if cosView.COS.SecretKey != "***" {
		t.Fatalf("expected COS secret masked, got %q", cosView.COS.SecretKey)
	}

	// 4. Upload #1 (fits Local 300B quota: 120B plain => 200B wire) via chunked Init->Chunk->Complete
	plain1 := bytes.Repeat([]byte("A123456789"), 12) // 120 bytes
	sum1 := sha256.Sum256(plain1)
	sum1Hex := hex.EncodeToString(sum1[:])
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/upload/init", adminTok, map[string]any{
		"parentPath": "/docs", "fileName": "file1.txt", "size": len(plain1), "checksum": sum1Hex,
	})
	if code != 200 || !res.OK {
		t.Fatalf("init upload #1 failed: %d %+v", code, res.Error)
	}
	var init1 service.InitUploadResponse
	_ = json.Unmarshal(res.Data, &init1)
	if init1.StorageID != localView.ID || init1.Deduplicated {
		t.Fatalf("expected upload #1 routed to local pool, got %+v", init1)
	}

	reqPut, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/fs/upload/%s/chunk/0", appSrv.URL, init1.Task.ID), bytes.NewReader(plain1))
	reqPut.Header.Set("Authorization", "Bearer "+adminTok)
	putResp, err := http.DefaultClient.Do(reqPut)
	if err != nil || putResp.StatusCode != 200 {
		t.Fatalf("upload chunk 0 failed: %v %v", err, putResp)
	}
	_ = putResp.Body.Close()

	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/fs/upload/%s/complete", appSrv.URL, init1.Task.ID), adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("complete upload #1 failed: %d %+v", code, res.Error)
	}

	// Global dedup instant hit
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/upload/init", adminTok, map[string]any{
		"parentPath": "/docs", "fileName": "file1-copy.txt", "size": len(plain1), "checksum": sum1Hex,
	})
	if code != 200 {
		t.Fatalf("dedup upload failed: %d", code)
	}
	var dedupRes service.InitUploadResponse
	_ = json.Unmarshal(res.Data, &dedupRes)
	if !dedupRes.Deduplicated || dedupRes.Node == nil {
		t.Fatalf("expected dedup=true, got %+v", dedupRes)
	}

	// Upload #2 (500B plain => overflows Local 300B pool, automatically routes to COS!)
	plain2 := make([]byte, 500)
	for i := range plain2 {
		plain2[i] = byte('a' + (i % 26))
	}
	reqDirect, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload?parentPath=/media&fileName=big.bin", bytes.NewReader(plain2))
	reqDirect.Header.Set("Authorization", "Bearer "+adminTok)
	dirResp, err := http.DefaultClient.Do(reqDirect)
	if err != nil || dirResp.StatusCode != 200 {
		t.Fatalf("upload #2 failed: %v %v", err, dirResp)
	}
	_ = dirResp.Body.Close()

	code, res = doReq(t, "GET", appSrv.URL+"/api/fs/stat?path=/media/big.bin", adminTok, nil)
	var stat2 struct {
		File struct {
			StorageID string `json:"storageId"`
		} `json:"file"`
	}
	_ = json.Unmarshal(res.Data, &stat2)
	if stat2.File.StorageID != cosView.ID {
		t.Fatalf("expected upload #2 overflowed to COS (%s), got %s", cosView.ID, stat2.File.StorageID)
	}

	// 5. Storage guards: non-empty rootDir/bucket change -> 409; non-empty delete -> 409; quota update -> 200
	code, _ = doReq(t, "PATCH", appSrv.URL+"/api/admin/storages/"+localView.ID, adminTok, map[string]any{
		"name": "local-small", "driver": "local", "status": "active",
		"local": map[string]any{"rootDir": filepath.Join(tmp, "other-dir")},
	})
	if code != 409 {
		t.Fatalf("expected 409 on immutable local rootDir change, got %d", code)
	}
	code, _ = doReq(t, "DELETE", appSrv.URL+"/api/admin/storages/"+localView.ID, adminTok, nil)
	if code != 409 {
		t.Fatalf("expected 409 deleting non-empty pool, got %d", code)
	}
	code, _ = doReq(t, "PATCH", appSrv.URL+"/api/admin/storages/"+localView.ID, adminTok, map[string]any{
		"name": "local-small", "driver": "local", "status": "active", "quotaBytes": 100 << 20, "uploadConcurrency": 8,
	})
	if code != 200 {
		t.Fatalf("expected 200 hot-updating quotaBytes, got %d", code)
	}

	// 6. 3-Mode Delivery verification: proxy_decrypt (Range 206), proxy (RSA-OAEP), direct (COS public presign + RSA-OAEP)
	rsaPriv, _ := rsa.GenerateKey(rand.Reader, 2048)
	jwk := map[string]any{
		"kty": "RSA",
		"n":   base64.RawURLEncoding.EncodeToString(rsaPriv.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(rsaPriv.E)).Bytes()),
	}

	// 6a. proxy_decrypt + Range 206
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download-plan", adminTok, map[string]any{
		"path": "/media/big.bin", "preferMode": "proxy_decrypt",
	})
	if code != 200 || !res.OK {
		t.Fatalf("proxy_decrypt plan failed: %d %+v", code, res.Error)
	}
	var planDec service.DeliveryPlan
	_ = json.Unmarshal(res.Data, &planDec)
	rangeReq, _ := http.NewRequest("GET", appSrv.URL+planDec.StreamURL, nil)
	rangeReq.Header.Set("Range", "bytes=10-59")
	rangeResp, err := http.DefaultClient.Do(rangeReq)
	if err != nil || rangeResp.StatusCode != 206 {
		t.Fatalf("expected 206 range response, got %v %v", err, rangeResp)
	}
	gotSlice, _ := io.ReadAll(rangeResp.Body)
	_ = rangeResp.Body.Close()
	if !bytes.Equal(gotSlice, plain2[10:60]) {
		t.Fatalf("range plaintext mismatch")
	}

	// 6b. proxy + RSA-OAEP unwrap + xph.DecryptAll
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download-plan", adminTok, map[string]any{
		"path": "/docs/file1.txt", "preferMode": "proxy", "clientJwk": jwk,
	})
	var planProxy service.DeliveryPlan
	_ = json.Unmarshal(res.Data, &planProxy)
	if planProxy.Mode != "proxy" || planProxy.KeyEnvelope == "" {
		t.Fatalf("expected proxy mode with keyEnvelope, got %+v", planProxy)
	}
	cipherResp, _ := http.Get(appSrv.URL + planProxy.StreamURL)
	cipher1, _ := io.ReadAll(cipherResp.Body)
	_ = cipherResp.Body.Close()
	envBytes, _ := base64.StdEncoding.DecodeString(planProxy.KeyEnvelope)
	dek1, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, rsaPriv, envBytes, nil)
	if err != nil {
		t.Fatal(err)
	}
	dec1, err := xph.DecryptAll(cipher1, dek1)
	if err != nil || !bytes.Equal(dec1, plain1) {
		t.Fatalf("proxy webcrypto decrypt mismatch: err=%v len=%d", err, len(dec1))
	}

	// 6c. direct on COS pool -> presigned public URL -> decrypt
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download-plan", adminTok, map[string]any{
		"path": "/media/big.bin", "preferMode": "direct", "clientJwk": jwk,
	})
	var planDirect service.DeliveryPlan
	_ = json.Unmarshal(res.Data, &planDirect)
	if planDirect.Mode != "direct" || !strings.HasPrefix(planDirect.DirectURL, cosPublicSrv.URL) {
		t.Fatalf("expected direct URL hitting public COS (%s), got %+v", cosPublicSrv.URL, planDirect)
	}
	cosResp, err := http.Get(planDirect.DirectURL)
	if err != nil || cosResp.StatusCode != 200 {
		t.Fatalf("fetch presigned COS URL failed: %v %v", err, cosResp)
	}
	cipher2, _ := io.ReadAll(cosResp.Body)
	_ = cosResp.Body.Close()
	env2Bytes, _ := base64.StdEncoding.DecodeString(planDirect.KeyEnvelope)
	dek2, _ := rsa.DecryptOAEP(sha256.New(), rand.Reader, rsaPriv, env2Bytes, nil)
	dec2, err := xph.DecryptAll(cipher2, dek2)
	if err != nil || !bytes.Equal(dec2, plain2) {
		t.Fatalf("direct COS webcrypto decrypt mismatch: err=%v", err)
	}

	// 7. Share + Pickup code + DirectLink /d/{token} + Archive & Restore
	code, res = doReq(t, "POST", appSrv.URL+"/api/shares", adminTok, map[string]any{
		"rootPath": "/docs/file1.txt", "accessMode": "password", "password": "s3cr3t", "markdownBody": "# Hello",
	})
	if code != 200 || !res.OK {
		t.Fatalf("create share failed: %d %+v", code, res.Error)
	}
	var sh store.Share
	_ = json.Unmarshal(res.Data, &sh)
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/shares/%s/pickup", appSrv.URL, sh.ID), adminTok, map[string]any{"maxUses": 2})
	if code != 200 || !res.OK {
		t.Fatalf("create pickup failed: %d %+v", code, res.Error)
	}
	var pickup store.PickupCode
	_ = json.Unmarshal(res.Data, &pickup)
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/p/%s/resolve", appSrv.URL, pickup.Code), "", nil)
	if code != 200 || !res.OK {
		t.Fatalf("resolve pickup failed: %d", code)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/direct-links", adminTok, map[string]any{"path": "/media/big.bin"})
	var dl store.DirectLink
	_ = json.Unmarshal(res.Data, &dl)
	dlReq, _ := http.NewRequest("GET", appSrv.URL+"/d/"+dl.Token, nil)
	dlReq.Header.Set("Range", "bytes=0-19")
	dlResp, _ := http.DefaultClient.Do(dlReq)
	dlSlice, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != 206 || !bytes.Equal(dlSlice, plain2[:20]) {
		t.Fatalf("direct link range failed: status=%d", dlResp.StatusCode)
	}

	code, res = doReq(t, "DELETE", appSrv.URL+"/api/fs/node?path=/docs/file1.txt", adminTok, nil)
	var batch store.ArchiveBatch
	_ = json.Unmarshal(res.Data, &batch)
	code, _ = doReq(t, "POST", fmt.Sprintf("%s/api/archive/%s/restore", appSrv.URL, batch.ID), adminTok, nil)
	if code != 200 {
		t.Fatalf("restore archive failed: %d", code)
	}

	// 8. Inbound Mail -> Webmail -> Save attachment to drive
	doReq(t, "POST", appSrv.URL+"/api/admin/mail/domains", adminTok, map[string]any{"domain": "pylin.cn"})
	doReq(t, "PUT", appSrv.URL+"/api/admin/mail/group-domains", adminTok, map[string]any{"groupName": "admin", "domain": "pylin.cn", "receiveEnabled": true})
	code, _ = doReq(t, "POST", appSrv.URL+"/api/mail/addresses", adminTok, map[string]any{"localPart": "hi", "domain": "pylin.cn"})
	if code != 200 {
		t.Fatalf("bind mail address failed: %d", code)
	}
	if err := svc.VerifyRecipient(ctx, "hi@pylin.cn", 1024); err != nil {
		t.Fatalf("VerifyRecipient failed: %v", err)
	}
	rawEmail := "From: Sender <sender@example.com>\r\n" +
		"To: <hi@pylin.cn>\r\n" +
		"Subject: Test Attachment\r\n" +
		"Message-ID: <msg-v2-e2e-1@example.com>\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"bnd1\"\r\n\r\n" +
		"--bnd1\r\nContent-Type: text/plain\r\n\r\nHello mail body\r\n" +
		"--bnd1\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=\"note.txt\"\r\n\r\nATT_DATA\r\n--bnd1--\r\n"
	env := mailin.Envelope{RemoteIP: "1.2.3.4", Helo: "example.com", MailFrom: "sender@example.com", Recipients: []string{"hi@pylin.cn"}, SPFResult: "pass"}
	if err := svc.Receive(ctx, env, strings.NewReader(rawEmail)); err != nil {
		t.Fatalf("svc.Receive failed: %v", err)
	}
	// Idempotent duplicate delivery
	if err := svc.Receive(ctx, env, strings.NewReader(rawEmail)); err != nil {
		t.Fatalf("duplicate svc.Receive failed: %v", err)
	}

	code, res = doReq(t, "GET", appSrv.URL+"/api/mail/messages", adminTok, nil)
	var mbList struct {
		Items []store.MailboxItem `json:"items"`
		Total int64               `json:"total"`
	}
	_ = json.Unmarshal(res.Data, &mbList)
	if mbList.Total != 1 || len(mbList.Items) != 1 {
		t.Fatalf("expected 1 message after idempotent receive, got %+v", mbList)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/mail/messages/"+mbList.Items[0].MessageID, adminTok, nil)
	var detail service.MailDetailView
	_ = json.Unmarshal(res.Data, &detail)
	var attPartID int64
	for _, pt := range detail.Parts {
		if pt.Kind == "attachment" {
			attPartID = pt.ID
		}
	}
	code, _ = doReq(t, "POST", fmt.Sprintf("%s/api/mail/messages/%s/parts/%d/save", appSrv.URL, mbList.Items[0].MessageID, attPartID), adminTok, map[string]any{"parentPath": "/mail-att"})
	if code != 200 {
		t.Fatalf("save mail attachment failed: %d", code)
	}

	// 9. API Key workspace + scope isolation + DB integrity
	code, res = doReq(t, "POST", appSrv.URL+"/api/apikeys", adminTok, map[string]any{
		"name": "docs-reader", "scopes": []string{"fs:read"}, "workspace": "/docs",
	})
	var akResp struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(res.Data, &akResp)
	code, _ = doReq(t, "GET", appSrv.URL+"/api/fs/list?path=/docs", akResp.Key, nil)
	if code != 200 {
		t.Fatalf("API key reading /docs failed: %d", code)
	}
	code, _ = doReq(t, "GET", appSrv.URL+"/api/fs/list?path=/media", akResp.Key, nil)
	if code != 403 {
		t.Fatalf("expected 403 reading outside workspace, got %d", code)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/mkdir", akResp.Key, map[string]any{"path": "/docs/sub"})
	if code != 403 {
		t.Fatalf("expected 403 writing with read-only API key, got %d", code)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/database/integrity", adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("DB integrity check failed: %d", code)
	}
}
