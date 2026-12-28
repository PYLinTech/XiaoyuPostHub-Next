package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/httpapi"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailauth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailin"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/smtpd"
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
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		MailAuthResolver: stubTXTResolver{},
	})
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

	code, _ = doReq(t, "POST", appSrv.URL+"/api/setup/validate", "", map[string]any{
		"step": "token", "token": "wrong-token",
	})
	if code != 403 {
		t.Fatalf("expected invalid setup token 403, got %d", code)
	}
	setupTok := svc.SetupToken(ctx)
	code, res = doReq(t, "POST", appSrv.URL+"/api/setup/validate", "", map[string]any{
		"step": "token", "token": setupTok,
	})
	if code != 200 || !res.OK {
		t.Fatalf("expected valid setup token 200, got %d %+v", code, res)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": "wrong-token", "account": "admin", "password": "Password123!",
	})
	if code != 403 {
		t.Fatalf("expected setup with wrong token 403, got %d", code)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": setupTok, "account": "admin", "password": "Password123!", "displayName": "Root", "siteName": "XPH-V2-Test", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup admin failed: %d %+v", code, res)
	}
	var authRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &authRes)
	adminTok := authRes.Token

	code, _ = doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": setupTok, "account": "admin2", "password": "Password123!",
	})
	if code != 409 {
		t.Fatalf("expected duplicate setup 409, got %d", code)
	}

	// 2. Upload blocked when 0 storage pools configured
	code, _ = doReq(t, "POST", appSrv.URL+"/api/upload/init", adminTok, map[string]any{
		"parentPath": "/docs", "name": "empty.txt", "sizePlain": 10,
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
		"name": "obj-main", "driver": "object", "status": "active", "isDefault": false, "priority": 20,
		"quotaBytes": 100 << 20, "uploadChunkBytes": 8 << 20, "uploadConcurrency": 4, "downloadConcurrency": 8,
		"deliveryPolicy": "direct_preferred", "verify": true,
		"object": map[string]any{
			"provider": "cos", "accessKeyId": "AKIDTEST", "accessKeySecret": "SECRETKEYTEST",
			"bucket": "test-125000", "region": "ap-shanghai",
			"endpointInternal": cosInternalSrv.URL, "endpointPublic": cosPublicSrv.URL,
			"serverFetchMode": "internal", "directDownloadEnabled": true, "presignTtlSeconds": 300,
		},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create object storage failed: %d %+v", code, res.Error)
	}
	var cosView service.StoragePoolView
	_ = json.Unmarshal(res.Data, &cosView)
	if cosView.Object.AccessKeySecret != "***" {
		t.Fatalf("expected Object secret masked, got %q", cosView.Object.AccessKeySecret)
	}

	// 4. Upload #1 (fits Local 300B quota: 120B plain => 200B wire) via chunked Init->Chunk->Complete
	plain1 := bytes.Repeat([]byte("A123456789"), 12) // 120 bytes
	sum1 := sha256.Sum256(plain1)
	sum1Hex := hex.EncodeToString(sum1[:])
	code, res = doReq(t, "POST", appSrv.URL+"/api/upload/init", adminTok, map[string]any{
		"parentPath": "/docs", "name": "file1.txt", "sizePlain": len(plain1), "checksum": sum1Hex,
	})
	if code != 200 || !res.OK {
		t.Fatalf("init upload #1 failed: %d %+v", code, res.Error)
	}
	var init1 struct {
		Dedup     bool   `json:"dedup"`
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(res.Data, &init1)
	if init1.Dedup || init1.SessionID == "" {
		t.Fatalf("expected upload session #1, got %+v", init1)
	}

	reqPut, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/upload/%s/chunk/0", appSrv.URL, init1.SessionID), bytes.NewReader(plain1))
	reqPut.Header.Set("Authorization", "Bearer "+adminTok)
	putResp, err := http.DefaultClient.Do(reqPut)
	if err != nil || putResp.StatusCode != 200 {
		t.Fatalf("upload chunk 0 failed: %v %v", err, putResp)
	}
	_ = putResp.Body.Close()

	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/upload/%s/complete", appSrv.URL, init1.SessionID), adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("complete upload #1 failed: %d %+v", code, res.Error)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/fs/stat?path=/docs/file1.txt", adminTok, nil)
	var stat1 struct {
		File struct {
			StorageID string `json:"storageId"`
		} `json:"file"`
	}
	_ = json.Unmarshal(res.Data, &stat1)
	if stat1.File.StorageID != localView.ID {
		t.Fatalf("expected upload #1 routed to local pool (%s), got %s", localView.ID, stat1.File.StorageID)
	}

	// Global dedup instant hit
	code, res = doReq(t, "POST", appSrv.URL+"/api/upload/init", adminTok, map[string]any{
		"parentPath": "/docs", "name": "file1-copy.txt", "sizePlain": len(plain1), "checksum": sum1Hex,
	})
	if code != 200 {
		t.Fatalf("dedup upload failed: %d", code)
	}
	var dedupRes struct {
		Dedup bool            `json:"dedup"`
		Node  *store.UserNode `json:"node"`
	}
	_ = json.Unmarshal(res.Data, &dedupRes)
	if !dedupRes.Dedup || dedupRes.Node == nil {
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
	spkiDER, _ := x509.MarshalPKIXPublicKey(&rsaPriv.PublicKey)
	clientPubB64 := base64.StdEncoding.EncodeToString(spkiDER)

	type apiDeliveryPlan struct {
		Mode       store.DeliveryMode `json:"mode"`
		TicketID   string             `json:"ticketId"`
		URL        string             `json:"url"`
		StreamURL  string             `json:"streamUrl"`
		Encryption *struct {
			KeyEnvelope string `json:"keyEnvelope"`
		} `json:"encryption"`
	}

	// 6a. proxy_decrypt + Range 206
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", adminTok, map[string]any{
		"path": "/media/big.bin", "preferMode": "proxy_decrypt",
	})
	if code != 200 || !res.OK {
		t.Fatalf("proxy_decrypt plan failed: %d %+v", code, res.Error)
	}
	var planDec apiDeliveryPlan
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
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", adminTok, map[string]any{
		"path": "/docs/file1.txt", "preferMode": "proxy", "clientPublicKey": clientPubB64,
	})
	var planProxy apiDeliveryPlan
	_ = json.Unmarshal(res.Data, &planProxy)
	if planProxy.Mode != "proxy" || planProxy.Encryption == nil || planProxy.Encryption.KeyEnvelope == "" {
		t.Fatalf("expected proxy mode with keyEnvelope, got %+v", planProxy)
	}
	cipherResp, _ := http.Get(appSrv.URL + planProxy.StreamURL)
	cipher1, _ := io.ReadAll(cipherResp.Body)
	_ = cipherResp.Body.Close()
	envBytes, _ := base64.StdEncoding.DecodeString(planProxy.Encryption.KeyEnvelope)
	dek1, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, rsaPriv, envBytes, nil)
	if err != nil {
		t.Fatal(err)
	}
	dec1, err := xph.DecryptAll(cipher1, dek1)
	if err != nil || !bytes.Equal(dec1, plain1) {
		t.Fatalf("proxy webcrypto decrypt mismatch: err=%v len=%d", err, len(dec1))
	}

	// 6c. direct on COS pool -> presigned public URL -> decrypt
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", adminTok, map[string]any{
		"path": "/media/big.bin", "preferMode": "direct", "clientPublicKey": clientPubB64,
	})
	var planDirect apiDeliveryPlan
	_ = json.Unmarshal(res.Data, &planDirect)
	if planDirect.Mode != "direct" || !strings.HasPrefix(planDirect.URL, cosPublicSrv.URL) || planDirect.Encryption == nil {
		t.Fatalf("expected direct URL hitting public COS (%s), got %+v", cosPublicSrv.URL, planDirect)
	}
	cosResp, err := http.Get(planDirect.URL)
	if err != nil || cosResp.StatusCode != 200 {
		t.Fatalf("fetch presigned COS URL failed: %v %v", err, cosResp)
	}
	cipher2, _ := io.ReadAll(cosResp.Body)
	_ = cosResp.Body.Close()
	env2Bytes, _ := base64.StdEncoding.DecodeString(planDirect.Encryption.KeyEnvelope)
	dek2, _ := rsa.DecryptOAEP(sha256.New(), rand.Reader, rsaPriv, env2Bytes, nil)
	dec2, err := xph.DecryptAll(cipher2, dek2)
	if err != nil || !bytes.Equal(dec2, plain2) {
		t.Fatalf("direct COS webcrypto decrypt mismatch: err=%v", err)
	}

	// 7. Share + Pickup code + DirectLink /d/{token} + Archive & Restore
	type apiShare struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		RootPath string `json:"rootPath"`
		Name     string `json:"name"`
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/share", adminTok, map[string]any{
		"path": "/docs/file1.txt", "accessMode": "password", "password": "s3cr3t", "customMarkdown": "# Hello",
	})
	if code != 200 || !res.OK {
		t.Fatalf("create share failed: %d %+v", code, res.Error)
	}
	var shWrap struct {
		Share apiShare `json:"share"`
	}
	_ = json.Unmarshal(res.Data, &shWrap)
	sh := shWrap.Share
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/share/%s/pickup", appSrv.URL, sh.ID), adminTok, map[string]any{"maxUses": 2})
	if code != 200 || !res.OK {
		t.Fatalf("create pickup failed: %d %+v", code, res.Error)
	}
	var pkWrap struct {
		Pickup struct {
			Code string `json:"code"`
		} `json:"pickup"`
	}
	_ = json.Unmarshal(res.Data, &pkWrap)
	pickup := pkWrap.Pickup
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/p/%s/resolve", appSrv.URL, pickup.Code), "", nil)
	if code != 200 || !res.OK {
		t.Fatalf("resolve pickup failed: %d", code)
	}
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/p/%s/download", appSrv.URL, pickup.Code), "", map[string]any{
		"preferMode": "proxy_decrypt",
	})
	if code != 200 || !res.OK {
		t.Fatalf("pickup delivery failed: %d %+v", code, res.Error)
	}
	var pickupPlan apiDeliveryPlan
	_ = json.Unmarshal(res.Data, &pickupPlan)
	pkResp, err := http.Get(appSrv.URL + pickupPlan.StreamURL)
	if err != nil || pkResp.StatusCode != 200 {
		t.Fatalf("pickup stream failed: %v %v", err, pkResp)
	}
	pkGot, _ := io.ReadAll(pkResp.Body)
	_ = pkResp.Body.Close()
	if !bytes.Equal(pkGot, plain1) {
		t.Fatalf("pickup plaintext mismatch")
	}

	// 7b. Ticket Range reuse on MaxUses=1 + settle idempotency + preview vs download share counters
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]any{
		"delivery.ticket_max_uses": "1",
	})
	if code != 200 {
		t.Fatalf("set delivery.ticket_max_uses=1 failed: %d", code)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", adminTok, map[string]any{
		"path": "/media/big.bin", "preferMode": "proxy_decrypt",
	})
	if code != 200 || !res.OK {
		t.Fatalf("single-use plan failed: %d %+v", code, res.Error)
	}
	var singlePlan apiDeliveryPlan
	_ = json.Unmarshal(res.Data, &singlePlan)
	for _, rSpec := range []string{"bytes=0-9", "bytes=10-19"} {
		rReq, _ := http.NewRequest("GET", appSrv.URL+singlePlan.StreamURL, nil)
		rReq.Header.Set("Range", rSpec)
		rResp, err := http.DefaultClient.Do(rReq)
		if err != nil || rResp.StatusCode != 206 {
			t.Fatalf("expected 206 for Range %s on MaxUses=1 ticket, got err=%v resp=%v", rSpec, err, rResp)
		}
		_ = rResp.Body.Close()
	}
	fullReq, _ := http.NewRequest("GET", appSrv.URL+singlePlan.StreamURL, nil)
	fullResp, err := http.DefaultClient.Do(fullReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = fullResp.Body.Close()
	if fullResp.StatusCode == 200 {
		t.Fatalf("expected second full GET on exhausted MaxUses=1 ticket to fail, got 200")
	}
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]any{
		"delivery.ticket_max_uses": "4096",
	})
	if code != 200 {
		t.Fatalf("restore delivery.ticket_max_uses failed: %d", code)
	}

	readShareDownloads := func() int64 {
		t.Helper()
		c, r := doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/resolve", appSrv.URL, sh.ID), "", map[string]any{"password": "s3cr3t"})
		if c != 200 || !r.OK {
			t.Fatalf("resolve share failed: %d %+v", c, r.Error)
		}
		var out struct {
			Meta service.SharePublicMeta `json:"meta"`
		}
		_ = json.Unmarshal(r.Data, &out)
		return out.Meta.Downloads
	}
	dlBefore := readShareDownloads()
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/preview", appSrv.URL, sh.ID), "", map[string]any{
		"password": "s3cr3t", "preferMode": "proxy", "clientPublicKey": clientPubB64,
	})
	if code != 200 || !res.OK {
		t.Fatalf("share preview delivery failed: %d %+v", code, res.Error)
	}
	var shPreviewPlan apiDeliveryPlan
	_ = json.Unmarshal(res.Data, &shPreviewPlan)
	for i := 0; i < 2; i++ {
		code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/settle", "", map[string]any{
			"ticketId": shPreviewPlan.TicketID, "bytes": len(plain1),
		})
		if code != 200 {
			t.Fatalf("settle preview #%d failed: %d", i+1, code)
		}
	}
	if dlAfterPreview := readShareDownloads(); dlAfterPreview != dlBefore {
		t.Fatalf("expected preview settle not to increment share downloads (%d -> %d)", dlBefore, dlAfterPreview)
	}
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/download", appSrv.URL, sh.ID), "", map[string]any{
		"password": "s3cr3t", "preferMode": "proxy", "clientPublicKey": clientPubB64,
	})
	if code != 200 || !res.OK {
		t.Fatalf("share download delivery failed: %d %+v", code, res.Error)
	}
	var shDownloadPlan apiDeliveryPlan
	_ = json.Unmarshal(res.Data, &shDownloadPlan)
	for i := 0; i < 2; i++ {
		code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/settle", "", map[string]any{
			"ticketId": shDownloadPlan.TicketID, "bytes": len(plain1),
		})
		if code != 200 {
			t.Fatalf("settle download #%d failed: %d", i+1, code)
		}
	}
	if dlAfterDownload := readShareDownloads(); dlAfterDownload != dlBefore+1 {
		t.Fatalf("expected idempotent download settle to increment downloads once (%d -> %d)", dlBefore, dlAfterDownload)
	}

	type apiDirectLink struct {
		ID         string `json:"id"`
		SourcePath string `json:"sourcePath"`
		SourceName string `json:"sourceName"`
		Disabled   bool   `json:"disabled"`
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/direct-link", adminTok, map[string]any{"path": "/media/big.bin"})
	var dlWrap struct {
		Link apiDirectLink `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &dlWrap)
	dl := dlWrap.Link
	dlReq, _ := http.NewRequest("GET", appSrv.URL+"/d/"+dl.ID, nil)
	dlReq.Header.Set("Range", "bytes=0-19")
	dlResp, _ := http.DefaultClient.Do(dlReq)
	dlSlice, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != 206 || !bytes.Equal(dlSlice, plain2[:20]) {
		t.Fatalf("direct link range failed: status=%d", dlResp.StatusCode)
	}

	// 7b. Re-target share & direct link without changing ID/token
	code, res = doReq(t, "PATCH", fmt.Sprintf("%s/api/share/%s", appSrv.URL, sh.ID), adminTok, map[string]any{
		"path": "/media/big.bin",
	})
	if code != 200 || !res.OK {
		t.Fatalf("retarget share to file failed: %d %+v", code, res.Error)
	}
	var retargetShWrap struct {
		Share apiShare `json:"share"`
	}
	_ = json.Unmarshal(res.Data, &retargetShWrap)
	retargetSh := retargetShWrap.Share
	if retargetSh.ID != sh.ID || retargetSh.Kind != "file" || retargetSh.RootPath != "/media/big.bin" || retargetSh.Name != "big.bin" {
		t.Fatalf("unexpected retargeted share: %+v", retargetSh)
	}
	code, res = doReq(t, "POST", fmt.Sprintf("%s/api/s/%s/resolve", appSrv.URL, sh.ID), adminTok, map[string]any{"password": ""})
	if code != 200 || !res.OK {
		t.Fatalf("open retargeted share failed: %d %+v", code, res.Error)
	}
	var openRetarget struct {
		Meta service.SharePublicMeta `json:"meta"`
	}
	_ = json.Unmarshal(res.Data, &openRetarget)
	if openRetarget.Meta.Kind != "file" || openRetarget.Meta.Name != "big.bin" {
		t.Fatalf("unexpected public share meta after retarget: %+v", openRetarget.Meta)
	}
	code, res = doReq(t, "PATCH", fmt.Sprintf("%s/api/share/%s", appSrv.URL, sh.ID), adminTok, map[string]any{
		"path": "/docs",
	})
	if code != 200 || !res.OK {
		t.Fatalf("retarget share to folder failed: %d %+v", code, res.Error)
	}
	_ = json.Unmarshal(res.Data, &retargetShWrap)
	retargetSh = retargetShWrap.Share
	if retargetSh.Kind != "folder" || retargetSh.RootPath != "/docs" || retargetSh.Name != "docs" {
		t.Fatalf("unexpected folder retargeted share: %+v", retargetSh)
	}

	code, _ = doReq(t, "PATCH", fmt.Sprintf("%s/api/direct-link/%s", appSrv.URL, dl.ID), adminTok, map[string]any{
		"path": "/docs",
	})
	if code != 400 {
		t.Fatalf("expected 400 retargeting direct link to folder, got %d", code)
	}
	code, res = doReq(t, "PATCH", fmt.Sprintf("%s/api/direct-link/%s", appSrv.URL, dl.ID), adminTok, map[string]any{
		"path": "/docs/file1.txt",
	})
	if code != 200 || !res.OK {
		t.Fatalf("retarget direct link failed: %d %+v", code, res.Error)
	}
	var retargetDLWrap struct {
		Link apiDirectLink `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &retargetDLWrap)
	retargetDL := retargetDLWrap.Link
	if retargetDL.ID != dl.ID || retargetDL.SourcePath != "/docs/file1.txt" || retargetDL.SourceName != "file1.txt" || retargetDL.Disabled {
		t.Fatalf("unexpected retargeted direct link: %+v", retargetDL)
	}
	dlResp2, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil || dlResp2.StatusCode != 200 {
		t.Fatalf("GET retargeted direct link failed: %v %v", err, dlResp2)
	}
	dlBody2, _ := io.ReadAll(dlResp2.Body)
	_ = dlResp2.Body.Close()
	if !bytes.Equal(dlBody2, plain1) {
		t.Fatalf("retargeted direct link content mismatch: got %q", string(dlBody2))
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/delete", adminTok, map[string]any{"path": "/docs/file1.txt"})
	var delWrap struct {
		OK    bool               `json:"ok"`
		Batch store.ArchiveBatch `json:"batch"`
	}
	_ = json.Unmarshal(res.Data, &delWrap)
	code, _ = doReq(t, "POST", fmt.Sprintf("%s/api/archive/%s/restore", appSrv.URL, delWrap.Batch.ID), adminTok, nil)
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

	// 9. API Key workspace + scope isolation + rename/scope update + DB integrity
	code, res = doReq(t, "POST", appSrv.URL+"/api/api-keys", adminTok, map[string]any{
		"name": "docs-reader", "scopes": []string{"fs:read"}, "workspace": "/docs",
	})
	var akResp struct {
		Key    string `json:"key"`
		Record struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Scopes string `json:"scopes"`
		} `json:"record"`
	}
	_ = json.Unmarshal(res.Data, &akResp)
	code, _ = doReq(t, "GET", appSrv.URL+"/api/fs/list?path=/", akResp.Key, nil)
	if code != 200 {
		t.Fatalf("API key reading workspace root / failed: %d", code)
	}
	code, _ = doReq(t, "GET", appSrv.URL+"/api/fs/stat?path=/missing-outside", akResp.Key, nil)
	if code != 404 {
		t.Fatalf("expected 404 for nonexistent path inside scoped workspace, got %d", code)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/mkdir", akResp.Key, map[string]any{"path": "/sub"})
	if code != 403 {
		t.Fatalf("expected 403 writing with read-only API key, got %d", code)
	}

	// API Key cannot modify itself (403); invalid scopes / blank name rejected (400)
	code, _ = doReq(t, "PATCH", appSrv.URL+"/api/api-keys/"+akResp.Record.ID, akResp.Key, map[string]any{
		"name": "self-edit",
	})
	if code != 403 {
		t.Fatalf("expected 403 updating API key with API key auth, got %d", code)
	}
	code, _ = doReq(t, "PATCH", appSrv.URL+"/api/api-keys/"+akResp.Record.ID, adminTok, map[string]any{
		"scopes": []string{"bad:scope"},
	})
	if code != 400 {
		t.Fatalf("expected 400 for invalid scope on PATCH, got %d", code)
	}
	code, _ = doReq(t, "PATCH", appSrv.URL+"/api/api-keys/"+akResp.Record.ID, adminTok, map[string]any{
		"name": "   ",
	})
	if code != 400 {
		t.Fatalf("expected 400 for blank name on PATCH, got %d", code)
	}

	// Session user can rename API key & expand scopes, taking effect immediately
	code, res = doReq(t, "PATCH", appSrv.URL+"/api/api-keys/"+akResp.Record.ID, adminTok, map[string]any{
		"name":   "docs-editor",
		"scopes": []string{"fs:read", "fs:write"},
	})
	if code != 200 || !res.OK {
		t.Fatalf("expected 200 updating API key, got %d %+v", code, res.Error)
	}
	var updatedAK struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Scopes string `json:"scopes"`
	}
	_ = json.Unmarshal(res.Data, &updatedAK)
	if updatedAK.Name != "docs-editor" || updatedAK.Scopes != "fs:read,fs:write" {
		t.Fatalf("unexpected updated API key record: %+v", updatedAK)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/mkdir", akResp.Key, map[string]any{"path": "/sub"})
	if code != 200 {
		t.Fatalf("expected 200 writing after scope update, got %d", code)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/database/integrity", adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("DB integrity check failed: %d", code)
	}

	// 10. Verify explicit unlimited semantic (never accept 0 as unlimited)
	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "bad-zero-quota", "driver": "local", "status": "active",
		"quotaBytes": 0,
		"local":      map[string]any{"rootDir": filepath.Join(tmp, "bad-zero")},
	})
	if code != 400 {
		t.Fatalf("expected 400 when quotaBytes=0, got %d", code)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "unlimited-pool", "driver": "local", "status": "active",
		"quotaBytes": nil, "maxFileBytes": nil,
		"local":      map[string]any{"rootDir": filepath.Join(tmp, "unlim-pool")},
	})
	if code != 200 || !res.OK {
		t.Fatalf("expected 200 creating unlimited pool, got %d %+v", code, res.Error)
	}
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]any{
		"upload.max_file_bytes": "0",
	})
	if code != 400 {
		t.Fatalf("expected 400 setting upload.max_file_bytes=0, got %d", code)
	}
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]any{
		"upload.max_file_bytes": "unlimited",
		"share.pickup_ttl":      "unlimited",
	})
	if code != 200 {
		t.Fatalf("expected 200 setting explicit unlimited values, got %d", code)
	}
	// On unified v1 share/direct-link routes, 0 means unlimited; negative limits are rejected with 400.
	code, _ = doReq(t, "POST", appSrv.URL+"/api/share", adminTok, map[string]any{
		"path": "/docs/file1.txt", "accessMode": "public", "maxViews": -1,
	})
	if code != 400 {
		t.Fatalf("expected 400 creating share with maxViews=-1, got %d", code)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/direct-link", adminTok, map[string]any{
		"path": "/media/big.bin", "maxHits": -1,
	})
	if code != 400 {
		t.Fatalf("expected 400 creating direct link with maxHits=-1, got %d", code)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/invites", adminTok, map[string]any{
		"groupName": "normal", "maxUses": 0,
	})
	if code != 400 {
		t.Fatalf("expected 400 creating invite with maxUses=0, got %d", code)
	}

	// Verify removed duplicate v2 routes return 404
	for _, tc := range []struct {
		method string
		path   string
	}{
		{"GET", "/api/auth/me"},
		{"GET", "/api/apikeys"},
		{"GET", "/api/shares"},
		{"GET", "/api/direct-links"},
		{"POST", "/api/fs/download-plan"},
		{"POST", "/api/fs/preview-plan"},
		{"POST", "/api/fs/upload/init"},
		{"DELETE", "/api/fs/node"},
		{"POST", "/api/s/any/open"},
		{"POST", "/api/s/any/delivery"},
		{"POST", "/api/p/123456/delivery"},
	} {
		code, _ = doReq(t, tc.method, appSrv.URL+tc.path, adminTok, nil)
		if code != 404 {
			t.Fatalf("expected removed duplicate route %s %s to return 404, got %d", tc.method, tc.path, code)
		}
	}
}

func TestHardeningRegressions(t *testing.T) {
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
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		MailAuthResolver: stubTXTResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	setupTok := svc.SetupToken(ctx)
	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": setupTok, "account": "admin", "password": "Password123!", "displayName": "Root", "siteName": "Hardening", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup admin failed: %d %+v", code, res.Error)
	}
	var authRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &authRes)
	adminTok := authRes.Token

	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "local-main", "driver": "local", "status": "active", "isDefault": true, "priority": 10,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "pool"), "atomicWrite": true},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create storage failed: %d %+v", code, res.Error)
	}

	uploadRaw := func(parent, name string, data []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, appSrv.URL+"/api/fs/upload?parentPath="+parent+"&fileName="+name, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("upload %s/%s failed: %d %s", parent, name, resp.StatusCode, b)
		}
	}

	payload := []byte("alpha-reupload-content-123456")
	uploadRaw("/docs", "alpha.txt", payload)
	uploadRaw("/media", "alpha.bin", []byte("other-alpha-content"))

	// Create fs:read API key scoped to /docs
	code, res = doReq(t, "POST", appSrv.URL+"/api/api-keys", adminTok, map[string]any{
		"name": "docs-reader", "scopes": []string{"fs:read"}, "workspace": "/docs",
	})
	if code != 200 || !res.OK {
		t.Fatalf("create api key failed: %d %+v", code, res.Error)
	}
	var akResp struct {
		Key    string `json:"key"`
		Record struct {
			ID string `json:"id"`
		} `json:"record"`
	}
	_ = json.Unmarshal(res.Data, &akResp)

	// 1. API key escalation blocked on session-only & admin endpoints
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{"PATCH", "/api/auth/profile", map[string]any{"displayName": "Hacked"}},
		{"POST", "/api/auth/password", map[string]any{"oldPassword": "Password123!", "newPassword": "NewPassword123!"}},
		{"GET", "/api/api-keys", nil},
		{"POST", "/api/api-keys", map[string]any{"name": "escalate", "scopes": []string{"fs:write"}}},
		{"DELETE", "/api/api-keys/" + akResp.Record.ID, nil},
		{"GET", "/api/admin/overview", nil},
	} {
		code, _ = doReq(t, tc.method, appSrv.URL+tc.path, akResp.Key, tc.body)
		if code != 403 {
			t.Fatalf("expected 403 for API key calling %s %s, got %d", tc.method, tc.path, code)
		}
	}

	// 2. SearchNodes workspace isolation for API key
	code, res = doReq(t, "GET", appSrv.URL+"/api/fs/search?q=alpha", akResp.Key, nil)
	if code != 200 || !res.OK {
		t.Fatalf("API key search failed: %d %+v", code, res.Error)
	}
	var searched []store.UserNode
	_ = json.Unmarshal(res.Data, &searched)
	if len(searched) != 1 || searched[0].LogicalPath != "/alpha.txt" {
		t.Fatalf("expected only workspace-relative /alpha.txt within workspace, got %+v", searched)
	}

	// 3. settings.IsSecretKey blocked via admin settings API
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]any{"crypto.keys": "x"})
	if code != 403 {
		t.Fatalf("expected 403 updating secret key via admin settings, got %d", code)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/settings/reset", adminTok, map[string]any{"key": "crypto.keys"})
	if code != 403 {
		t.Fatalf("expected 403 resetting secret key via admin settings, got %d", code)
	}

	// 4. Re-uploading a FilePurged checksum succeeds
	code, res = doReq(t, "GET", appSrv.URL+"/api/fs/stat?path=/docs/alpha.txt", adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("stat failed: %d", code)
	}
	var statResp struct {
		File struct {
			Checksum string           `json:"checksum"`
			Status   store.FileStatus `json:"status"`
		} `json:"file"`
	}
	_ = json.Unmarshal(res.Data, &statResp)
	if statResp.File.Checksum == "" {
		t.Fatal("missing checksum in stat response")
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/delete", adminTok, map[string]any{"path": "/docs/alpha.txt"})
	if code != 200 {
		t.Fatalf("delete node failed: %d", code)
	}
	var alphaDel struct {
		Batch store.ArchiveBatch `json:"batch"`
	}
	_ = json.Unmarshal(res.Data, &alphaDel)
	// 文件仍在个人回收站时，管理员不得提前彻底删除
	code, _ = doReq(t, "DELETE", appSrv.URL+"/api/admin/files/"+statResp.File.Checksum, adminTok, nil)
	if code != 409 {
		t.Fatalf("expected 409 purging file still in user recycle bin, got %d", code)
	}
	// 用户从个人回收站删除后，文件进入系统回收站，管理员方可彻底删除
	code, _ = doReq(t, "POST", appSrv.URL+"/api/archive/"+alphaDel.Batch.ID+"/clear", adminTok, nil)
	if code != 200 {
		t.Fatalf("clear user archive failed: %d", code)
	}
	code, res = doReq(t, "DELETE", appSrv.URL+"/api/admin/files/"+statResp.File.Checksum, adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("purge file failed: %d %+v", code, res.Error)
	}

	uploadRaw("/docs", "alpha2.txt", payload)
	code, res = doReq(t, "GET", appSrv.URL+"/api/fs/stat?path=/docs/alpha2.txt", adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("stat re-uploaded file failed: %d", code)
	}
	var statResp2 struct {
		File struct {
			Checksum string           `json:"checksum"`
			Status   store.FileStatus `json:"status"`
		} `json:"file"`
	}
	_ = json.Unmarshal(res.Data, &statResp2)
	if statResp2.File.Checksum != statResp.File.Checksum || statResp2.File.Status != store.FileNormal {
		t.Fatalf("expected re-uploaded purged checksum to become FileNormal, got %+v", statResp2.File)
	}
}

func TestSetupAndAdminCryptoKeyLifecycle(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "crypto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		MailAuthResolver: stubTXTResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	// Before setup: encryptionConfigured is false and encryption validation rejects invalid keys
	code, res := doReq(t, "GET", appSrv.URL+"/api/setup/status", "", nil)
	if code != 200 || !res.OK {
		t.Fatalf("setup status failed: %d", code)
	}
	var stStatus service.SetupStatus
	_ = json.Unmarshal(res.Data, &stStatus)
	if !stStatus.NeedsSetup || stStatus.EncryptionConfigured {
		t.Fatalf("expected unconfigured encryption before setup, got %+v", stStatus)
	}

	code, _ = doReq(t, "POST", appSrv.URL+"/api/setup/validate", "", map[string]any{
		"step": "encryption", "encryptionKey": "not-valid-key",
	})
	if code != 400 {
		t.Fatalf("expected 400 for invalid encryption key, got %d", code)
	}
	customKeyBytes := make([]byte, 32)
	_, _ = rand.Read(customKeyBytes)
	customRawURL := base64.RawURLEncoding.EncodeToString(customKeyBytes)
	customStd := base64.StdEncoding.EncodeToString(customKeyBytes)
	for _, k := range []string{"", customRawURL, customStd} {
		code, _ = doReq(t, "POST", appSrv.URL+"/api/setup/validate", "", map[string]any{
			"step": "encryption", "encryptionKey": k,
		})
		if code != 200 {
			t.Fatalf("expected 200 validating key %q, got %d", k, code)
		}
	}

	// Setup with auto-generated key -> returns ID 1 and one-time 43-char URL-safe base64 key
	setupTok := svc.SetupToken(ctx)
	code, res = doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": setupTok, "account": "admin", "password": "Password123!", "siteName": "CryptoTest", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup admin failed: %d %+v", code, res.Error)
	}
	var authRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &authRes)
	if !authRes.EncryptionGenerated || authRes.KeyID != 1 || len(authRes.EncryptionKey) != 43 {
		t.Fatalf("unexpected generated key result: generated=%v keyId=%d len=%d", authRes.EncryptionGenerated, authRes.KeyID, len(authRes.EncryptionKey))
	}
	adminTok := authRes.Token

	// Replace unused key 1 with customStd key
	code, res = doReq(t, "PUT", appSrv.URL+"/api/admin/crypto/keys/1", adminTok, map[string]any{
		"mode": "custom", "encryptionKey": customStd,
	})
	if code != 200 || !res.OK {
		t.Fatalf("replace unused key 1 failed: %d %+v", code, res.Error)
	}

	// Configure local pool & upload file A under sole key 1
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "local-crypto", "driver": "local", "status": "active", "isDefault": true, "priority": 10,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "pool"), "atomicWrite": true},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create storage failed: %d %+v", code, res.Error)
	}

	uploadRaw := func(name string, data []byte) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, appSrv.URL+"/api/fs/upload?parentPath=/&fileName="+name, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("upload %s failed: %d %s", name, resp.StatusCode, b)
		}
	}
	downloadRaw := func(path string) []byte {
		t.Helper()
		c, planRes := doReq(t, "POST", appSrv.URL+"/api/fs/download", adminTok, map[string]any{
			"path": path, "preferMode": "proxy_decrypt",
		})
		if c != 200 || !planRes.OK {
			t.Fatalf("download plan %s failed: %d %+v", path, c, planRes.Error)
		}
		var plan struct {
			StreamURL string `json:"streamUrl"`
		}
		_ = json.Unmarshal(planRes.Data, &plan)
		resp, err := http.Get(appSrv.URL + plan.StreamURL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("stream %s failed: %d %s", path, resp.StatusCode, b)
		}
		return b
	}

	dataA := []byte("file-under-key-1-content")
	uploadRaw("a.txt", dataA)

	// Attempting to replace or delete in-use sole key 1 fails with 409
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/crypto/keys/1", adminTok, map[string]any{
		"mode": "generate",
	})
	if code != 409 {
		t.Fatalf("expected 409 replacing in-use key 1, got %d", code)
	}
	code, _ = doReq(t, "DELETE", appSrv.URL+"/api/admin/crypto/keys/1", adminTok, nil)
	if code != 409 {
		t.Fatalf("expected 409 deleting sole key 1, got %d", code)
	}

	// Add generated key -> gets monotonic ID 2
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/crypto/keys", adminTok, map[string]any{
		"mode": "generate",
	})
	if code != 200 || !res.OK {
		t.Fatalf("add key 2 failed: %d %+v", code, res.Error)
	}
	var cfgRes service.AdminConfigureCryptoKeyResult
	_ = json.Unmarshal(res.Data, &cfgRes)
	if cfgRes.KeyID != 2 || !cfgRes.Generated || len(cfgRes.EncryptionKey) != 43 || cfgRes.Keyring.KeyCount != 2 {
		t.Fatalf("unexpected add key 2 result: %+v", cfgRes)
	}

	// Add key 3, delete unused key 3, then add another -> gets ID 4 (IDs never reuse)
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/crypto/keys", adminTok, map[string]any{"mode": "generate"})
	if code != 200 {
		t.Fatalf("add key 3 failed: %d", code)
	}
	var add3 service.AdminConfigureCryptoKeyResult
	_ = json.Unmarshal(res.Data, &add3)
	if add3.KeyID != 3 {
		t.Fatalf("expected keyId 3, got %d", add3.KeyID)
	}
	if c, _ := doReq(t, "DELETE", appSrv.URL+"/api/admin/crypto/keys/3", adminTok, nil); c != 200 {
		t.Fatalf("delete unused key 3 failed: %d", c)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/crypto/keys", adminTok, map[string]any{"mode": "generate"})
	if code != 200 {
		t.Fatalf("add key 4 failed: %d", code)
	}
	var add4 service.AdminConfigureCryptoKeyResult
	_ = json.Unmarshal(res.Data, &add4)
	if add4.KeyID != 4 {
		t.Fatalf("expected monotonic keyId 4 (never reuse deleted 3), got %d", add4.KeyID)
	}
	if c, _ := doReq(t, "DELETE", appSrv.URL+"/api/admin/crypto/keys/4", adminTok, nil); c != 200 {
		t.Fatalf("delete unused key 4 failed: %d", c)
	}

	// Removed primary endpoint no longer exists
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/crypto/keys/1/primary", adminTok, nil); c != 404 {
		t.Fatalf("expected 404 on removed primary route, got %d", c)
	}

	// Upload 24 distinct files -> randomly distributed across keys 1 and 2, and all decrypt cleanly
	for i := 0; i < 24; i++ {
		name := fmt.Sprintf("f%d.txt", i)
		payload := []byte(fmt.Sprintf("random-group-payload-%d", i))
		uploadRaw(name, payload)
		if got := downloadRaw("/" + name); !bytes.Equal(got, payload) {
			t.Fatalf("%s decrypt mismatch: got=%q", name, got)
		}
	}
	if got := downloadRaw("/a.txt"); !bytes.Equal(got, dataA) {
		t.Fatalf("a.txt decrypt mismatch: got=%q", got)
	}

	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/crypto/keys", adminTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("get keyring failed: %d", code)
	}
	var ring service.CryptoKeyringView
	_ = json.Unmarshal(res.Data, &ring)
	if !ring.Ready || ring.KeyCount != 2 || ring.TotalEncryptedFiles != 25 || len(ring.Keys) != 2 {
		t.Fatalf("unexpected keyring stats: %+v", ring)
	}
	if ring.Keys[0].FileCount == 0 || ring.Keys[1].FileCount == 0 {
		t.Fatalf("expected both keys in group to be selected randomly across 24 uploads: %+v", ring.Keys)
	}
}

func TestRegressionSecurityValidationAndQuotaRefund(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "reg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		MailAuthResolver: stubTXTResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": svc.SetupToken(ctx), "account": "rootadmin", "password": "Password123!",
		"siteName": "SecTest", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var setupRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &setupRes)
	adminTok := setupRes.Token

	// Create local storage pool
	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "LocalMain", "driver": "local", "status": "active", "isDefault": true, "priority": 1,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "blobs"), "atomicWrite": true},
	})
	if code != 200 {
		t.Fatalf("create storage failed: %d", code)
	}

	// Create delegated user-manager group lacking AdminSystem & AdminGroups
	code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/groups/user_mgr", adminTok, map[string]any{
		"DisplayName": "User Manager",
		"Permissions": int64(perm.AdminUsers | perm.Upload | perm.Download),
		"Priority":    10,
		"quotas":      map[string]any{},
	})
	if code != 200 {
		t.Fatalf("create user_mgr group failed: %d", code)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/users", adminTok, map[string]any{
		"account": "subadmin", "password": "Password123!", "groupName": "user_mgr",
	})
	if code != 200 {
		t.Fatalf("create subadmin failed: %d", code)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/auth/login", "", map[string]any{
		"account": "subadmin", "password": "Password123!",
	})
	if code != 200 {
		t.Fatalf("subadmin login failed: %d", code)
	}
	var subAuth service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &subAuth)

	// Privilege escalation checks: user_mgr cannot create admin user or update rootadmin
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/admin/users", subAuth.Token, map[string]any{
		"account": "escalated", "password": "Password123!", "groupName": "admin",
	}); c != 403 {
		t.Fatalf("expected 403 creating admin-group user by user_mgr, got %d", c)
	}
	if c, _ := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, setupRes.User.ID), subAuth.Token, map[string]any{
		"displayName": "Hacked",
	}); c != 403 {
		t.Fatalf("expected 403 updating admin user by user_mgr, got %d", c)
	}

	// Announcement validation & unknown read 404
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/admin/announcements", adminTok, map[string]any{
		"kind": "invalid", "audience": "all", "body": "hello",
	}); c != 400 {
		t.Fatalf("expected 400 on invalid announcement kind, got %d", c)
	}
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/admin/announcements", adminTok, map[string]any{
		"kind": "announcement", "audience": "all", "body": "   ",
	}); c != 400 {
		t.Fatalf("expected 400 on blank announcement body, got %d", c)
	}
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/announcements/999999/read", subAuth.Token, nil); c != 404 {
		t.Fatalf("expected 404 reading nonexistent announcement, got %d", c)
	}

	// Upload a file and verify negative limit / past expiresAt rejection on share & direct link
	adminUser, _ := db.GetUserByID(ctx, setupRes.User.ID)
	adminGroup, _ := db.GetUserGroup(ctx, adminUser.GroupName)
	node, err := svc.UploadDirect(ctx, service.Principal{User: adminUser, Group: adminGroup}, "/", "note.txt", 11, "rename", "", bytes.NewReader([]byte("hello-world")))
	if err != nil {
		t.Fatalf("UploadDirect failed: %v", err)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/share", adminTok, map[string]any{
		"path": node.LogicalPath, "kind": "file", "accessMode": "public",
	})
	if code != 200 {
		t.Fatalf("create share failed: %d", code)
	}
	var shResp struct {
		Share struct {
			ID string `json:"id"`
		} `json:"share"`
	}
	_ = json.Unmarshal(res.Data, &shResp)
	if c, _ := doReq(t, "PATCH", appSrv.URL+"/api/share/"+shResp.Share.ID, adminTok, map[string]any{
		"maxViews": -5,
	}); c != 400 {
		t.Fatalf("expected 400 on negative share maxViews, got %d", c)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/direct-link", adminTok, map[string]any{
		"path": node.LogicalPath,
	})
	if code != 200 {
		t.Fatalf("create direct link failed: %d", code)
	}
	var dlResp struct {
		Link struct {
			ID string `json:"id"`
		} `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &dlResp)
	if c, _ := doReq(t, "PATCH", appSrv.URL+"/api/direct-link/"+dlResp.Link.ID, adminTok, map[string]any{
		"expiresAt": time.Now().Unix() - 60,
	}); c != 400 {
		t.Fatalf("expected 400 on past direct-link expiresAt, got %d", c)
	}
	if c, _ := doReq(t, "PATCH", appSrv.URL+"/api/direct-link/"+dlResp.Link.ID, adminTok, map[string]any{
		"maxHits": -1,
	}); c != 400 {
		t.Fatalf("expected 400 on negative direct-link maxHits, got %d", c)
	}

	// Expired unsettled download ticket refunds reserved_bytes from quota_counters
	now := time.Now().UTC()
	dayPeriod := now.Format("2006-01-02")
	monthPeriod := now.Format("2006-01")
	if err := db.AddQuotaUsage(ctx, store.ActorUser, strconv.FormatInt(subAuth.User.ID, 10), "traffic_daily", dayPeriod, 4096); err != nil {
		t.Fatal(err)
	}
	if err := db.AddQuotaUsage(ctx, store.ActorUser, strconv.FormatInt(subAuth.User.ID, 10), "traffic_monthly", monthPeriod, 4096); err != nil {
		t.Fatal(err)
	}
	fRow, err := db.GetFile(ctx, node.FileChecksum)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateDownloadTicket(ctx, store.DownloadTicket{
		FileChecksum:  node.FileChecksum,
		StorageID:     fRow.StorageID,
		ActorType:     store.ActorUser,
		ActorID:       strconv.FormatInt(subAuth.User.ID, 10),
		OwnerUserID:   setupRes.User.ID,
		BillingUserID: subAuth.User.ID,
		Purpose:       store.PurposeDownload,
		Mode:          store.DeliveryDirect,
		FileName:      "note.txt",
		ReservedBytes: 4096,
		MaxUses:       10,
		ExpiresAt:     now.Unix() - 10,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PurgeExpiredTickets(ctx, now.Unix()); err != nil {
		t.Fatal(err)
	}
	usedDaily, err := db.GetQuotaUsage(ctx, store.ActorUser, strconv.FormatInt(subAuth.User.ID, 10), "traffic_daily", dayPeriod)
	if err != nil {
		t.Fatal(err)
	}
	if usedDaily != 0 {
		t.Fatalf("expected expired unsettled ticket to refund daily quota to 0, got %d", usedDaily)
	}
}

func TestRound3SecurityAndLifecycleRegressions(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "r3int.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		MailAuthResolver: stubTXTResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": svc.SetupToken(ctx), "account": "r3admin", "password": "Password123!",
		"siteName": "R3Test", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var setupRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &setupRes)
	adminTok := setupRes.Token

	if code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "LocalMain", "driver": "local", "status": "active", "isDefault": true, "priority": 1,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "blobs"), "atomicWrite": false},
	}); code != 200 {
		t.Fatalf("create storage failed: %d", code)
	}
	// Reload storage and set ticket max uses = 1 + open registration.
	if code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]string{
		"delivery.ticket_max_uses": "1",
		"auth.register_mode":       "open",
	}); code != 200 {
		t.Fatalf("settings update failed: %d", code)
	}

	// Register regular user and create API key.
	code, res = doReq(t, "POST", appSrv.URL+"/api/auth/register", "", map[string]any{
		"account": "r3user", "password": "Password123!", "displayName": "R3 User",
	})
	if code != 200 || !res.OK {
		t.Fatalf("register failed: %d %+v", code, res.Error)
	}
	var userAuth service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &userAuth)
	userTok := userAuth.Token

	code, res = doReq(t, "POST", appSrv.URL+"/api/api-keys", adminTok, map[string]any{
		"name": "r3key", "scopes": []string{"fs:read", "fs:write", "delivery:plan", "share:write", "direct_link:write"},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create api key failed: %d %+v", code, res.Error)
	}
	var keyRes struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(res.Data, &keyRes)

	// Upload /hello.txt via v1 upload API using multipart/form-data.
	var upBuf bytes.Buffer
	mw := multipart.NewWriter(&upBuf)
	_ = mw.WriteField("parentPath", "/")
	_ = mw.WriteField("conflictAction", "overwrite")
	fw, _ := mw.CreateFormFile("file", "hello.txt")
	_, _ = fw.Write([]byte("hello-round3"))
	_ = mw.Close()
	upReq, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload", &upBuf)
	upReq.Header.Set("Authorization", "Bearer "+userTok)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = upResp.Body.Close()
	if upResp.StatusCode != 200 {
		t.Fatalf("direct upload failed: %d", upResp.StatusCode)
	}

	// 1. Download ticket: full stream consumes use; subsequent HEAD returns 404; Range use metering works.
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", userTok, map[string]any{
		"path": "/hello.txt", "preferMode": "proxy_decrypt",
	})
	if code != 200 || !res.OK {
		t.Fatalf("prepare download failed: %d %+v", code, res.Error)
	}
	var plan1 service.DeliveryPlan
	_ = json.Unmarshal(res.Data, &plan1)
	sResp, err := http.Get(appSrv.URL + plan1.StreamURL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(sResp.Body)
	_ = sResp.Body.Close()
	if sResp.StatusCode != 200 {
		t.Fatalf("expected 200 on stream, got %d", sResp.StatusCode)
	}
	headReq, _ := http.NewRequest("HEAD", appSrv.URL+plan1.StreamURL, nil)
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = headResp.Body.Close()
	if headResp.StatusCode != 404 {
		t.Fatalf("expected 404 on HEAD after ticket uses exhausted, got %d", headResp.StatusCode)
	}

	// 2. Direct link returns 404 after underlying file at path is overwritten.
	code, res = doReq(t, "POST", appSrv.URL+"/api/direct-link", userTok, map[string]any{"path": "/hello.txt"})
	if code != 200 || !res.OK {
		t.Fatalf("create direct link failed: %d %+v", code, res.Error)
	}
	var dlOut struct {
		Link struct {
			ID string `json:"id"`
		} `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &dlOut)
	dlGet1, err := http.Get(appSrv.URL + "/d/" + dlOut.Link.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = dlGet1.Body.Close()
	if dlGet1.StatusCode != 200 {
		t.Fatalf("expected 200 before overwrite, got %d", dlGet1.StatusCode)
	}
	var upBuf2 bytes.Buffer
	mw2 := multipart.NewWriter(&upBuf2)
	_ = mw2.WriteField("parentPath", "/")
	_ = mw2.WriteField("conflictAction", "overwrite")
	fw2, _ := mw2.CreateFormFile("file", "hello.txt")
	_, _ = fw2.Write([]byte("hello-round3-v2"))
	_ = mw2.Close()
	upReq2, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload", &upBuf2)
	upReq2.Header.Set("Authorization", "Bearer "+userTok)
	upReq2.Header.Set("Content-Type", mw2.FormDataContentType())
	upResp2, err := http.DefaultClient.Do(upReq2)
	if err != nil {
		t.Fatal(err)
	}
	_ = upResp2.Body.Close()
	if upResp2.StatusCode != 200 {
		t.Fatalf("overwrite upload failed: %d", upResp2.StatusCode)
	}
	dlGet2, err := http.Get(appSrv.URL + "/d/" + dlOut.Link.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = dlGet2.Body.Close()
	if dlGet2.StatusCode != 404 {
		t.Fatalf("expected 404 on direct link after path checksum changed, got %d", dlGet2.StatusCode)
	}

	// 3. Share: UpdateShare clears PasswordHash when leaving password mode; throttle returns 429 on resolve; pickup rejects <0 & rolls back on error.
	code, res = doReq(t, "POST", appSrv.URL+"/api/share", userTok, map[string]any{
		"path": "/hello.txt", "accessMode": "password", "password": "pass1234",
	})
	if code != 200 || !res.OK {
		t.Fatalf("create share failed: %d %+v", code, res.Error)
	}
	var shOut struct {
		Share struct {
			ID string `json:"id"`
		} `json:"share"`
	}
	_ = json.Unmarshal(res.Data, &shOut)

	// Switch to public and try switching back to password without supplying password -> must reject 400.
	if code, _ = doReq(t, "PATCH", appSrv.URL+"/api/share/"+shOut.Share.ID, userTok, map[string]any{
		"accessMode": "public",
	}); code != 200 {
		t.Fatalf("patch share public failed: %d", code)
	}
	if code, _ = doReq(t, "PATCH", appSrv.URL+"/api/share/"+shOut.Share.ID, userTok, map[string]any{
		"accessMode": "password",
	}); code != 400 {
		t.Fatalf("expected 400 switching back to password without password after clearing hash, got %d", code)
	}
	if code, _ = doReq(t, "PATCH", appSrv.URL+"/api/share/"+shOut.Share.ID, userTok, map[string]any{
		"accessMode": "password", "password": "pass1234",
	}); code != 200 {
		t.Fatalf("set password failed: %d", code)
	}
	// Empty password calls must NOT burn throttle quota.
	for i := 0; i < 6; i++ {
		c, _ := doReq(t, "POST", appSrv.URL+"/api/s/"+shOut.Share.ID+"/resolve", "", map[string]any{"password": ""})
		if c != 200 {
			t.Fatalf("expected empty password resolve to prompt with 200 (not 429), got %d on try %d", c, i)
		}
	}
	// 5 bad passwords lock out; 6th returns HTTP 429 rather than 200 RequiresAuth.
	var saw429 bool
	for i := 0; i < 8; i++ {
		c, _ := doReq(t, "POST", appSrv.URL+"/api/s/"+shOut.Share.ID+"/resolve", "", map[string]any{"password": "wrong"})
		if c == 429 {
			saw429 = true
			break
		}
	}
	if !saw429 {
		t.Fatal("expected HTTP 429 from handleShareResolve after bad password attempts")
	}

	if code, _ = doReq(t, "POST", appSrv.URL+"/api/share/"+shOut.Share.ID+"/pickup", userTok, map[string]any{"maxUses": -1}); code != 400 {
		t.Fatalf("expected 400 for negative pickup maxUses, got %d", code)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/share/"+shOut.Share.ID+"/pickup", userTok, map[string]any{"maxUses": 2})
	if code != 200 {
		t.Fatalf("create pickup failed: %d", code)
	}
	var pcOut struct {
		Pickup struct {
			Code string `json:"code"`
		} `json:"pickup"`
	}
	_ = json.Unmarshal(res.Data, &pcOut)
	// Disable underlying file so PreparePickupDelivery fails -> pickup uses must roll back to 0!
	statCode, statRes := doReq(t, "GET", appSrv.URL+"/api/fs/stat?path=/hello.txt", userTok, nil)
	if statCode != 200 {
		t.Fatalf("stat failed: %d", statCode)
	}
	var statPayload struct {
		Node struct {
			Checksum string `json:"checksum"`
		} `json:"node"`
	}
	_ = json.Unmarshal(statRes.Data, &statPayload)
	if c, _ := doReq(t, "PATCH", appSrv.URL+"/api/admin/files/"+statPayload.Node.Checksum+"/status", adminTok, map[string]any{
		"status": 2, "reason": "test rollback",
	}); c != 200 {
		t.Fatalf("disable file failed: %d", c)
	}
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/p/"+pcOut.Pickup.Code+"/download", "", map[string]any{"preferMode": "proxy_decrypt"}); c == 200 {
		t.Fatal("expected pickup download on disabled file to fail")
	}
	pcRow, err := db.GetPickupCode(ctx, pcOut.Pickup.Code)
	if err != nil {
		t.Fatal(err)
	}
	if pcRow.Uses != 0 {
		t.Fatalf("expected pickup uses rolled back to 0 on delivery failure, got %d", pcRow.Uses)
	}

	// 4. Announcements & Admin group delete audit.
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/admin/announcements", adminTok, map[string]any{
		"kind": "announcement", "audience": "users", "title": "Bad", "body": "Body", "targetUserIds": []int64{999999},
	}); c != 400 {
		t.Fatalf("expected 400 for nonexistent targetUserIds, got %d", c)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/announcements", adminTok, map[string]any{
		"kind": "announcement", "audience": "users", "title": "AdminOnly", "body": "Secret", "targetUserIds": []int64{setupRes.User.ID},
	})
	if code != 200 {
		t.Fatalf("create announcement failed: %d", code)
	}
	var annItem store.Announcement
	_ = json.Unmarshal(res.Data, &annItem)
	// API key must receive 403 on MarkAnnouncementRead; non-targeted session user must receive 404.
	if c, _ := doReq(t, "POST", fmt.Sprintf("%s/api/announcements/%d/read", appSrv.URL, annItem.ID), keyRes.Key, nil); c != 403 {
		t.Fatalf("expected 403 on announcement read with API key, got %d", c)
	}
	if c, _ := doReq(t, "POST", fmt.Sprintf("%s/api/announcements/%d/read", appSrv.URL, annItem.ID), userTok, nil); c != 404 {
		t.Fatalf("expected 404 on invisible announcement read, got %d", c)
	}
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/r3custom", adminTok, map[string]any{
		"name": "r3custom", "displayName": "R3 Custom", "permissions": 1, "priority": 100,
	}); c != 200 {
		t.Fatalf("create group failed: %d", c)
	}
	if c, _ := doReq(t, "DELETE", appSrv.URL+"/api/admin/groups/r3custom", adminTok, nil); c != 200 {
		t.Fatalf("delete group failed: %d", c)
	}
	auditCode, auditRes := doReq(t, "GET", appSrv.URL+"/api/admin/audit?action=admin.group", adminTok, nil)
	if auditCode != 200 {
		t.Fatalf("audit query failed: %d", auditCode)
	}
	var auditPage struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(auditRes.Data, &auditPage)
	if auditPage.Total < 1 {
		t.Fatalf("expected admin.group.delete audit log entry, got total=%d", auditPage.Total)
	}
}

func TestRound6Regressions(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "r6int.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		MailAuthResolver: stubTXTResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": svc.SetupToken(ctx), "account": "r6admin", "password": "Password123!",
		"siteName": "R6Test", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var setupRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &setupRes)
	adminTok := setupRes.Token

	if code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "LocalR6", "driver": "local", "status": "active", "isDefault": true, "priority": 1,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "blobs"), "atomicWrite": false},
	}); code != 200 {
		t.Fatalf("create storage failed: %d", code)
	}

	// (a) AbortUpload on a done session must return 409 and preserve the live physical object.
	payload := []byte("keep-alive-chunk-payload")
	sum := sha256.Sum256(payload)
	code, res = doReq(t, "POST", appSrv.URL+"/api/upload/init", adminTok, map[string]any{
		"checksum": hex.EncodeToString(sum[:]), "sizePlain": len(payload),
		"parentPath": "/", "name": "keep.bin", "conflictAction": "overwrite",
	})
	if code != 200 || !res.OK {
		t.Fatalf("upload init failed: %d %+v", code, res.Error)
	}
	var initOut struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(res.Data, &initOut)
	cReq, _ := http.NewRequest("PUT", appSrv.URL+"/api/upload/"+initOut.SessionID+"/chunk/0", bytes.NewReader(payload))
	cReq.Header.Set("Authorization", "Bearer "+adminTok)
	cResp, err := http.DefaultClient.Do(cReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = cResp.Body.Close()
	if cResp.StatusCode != 200 {
		t.Fatalf("upload chunk failed: %d", cResp.StatusCode)
	}
	if code, _ = doReq(t, "POST", appSrv.URL+"/api/upload/"+initOut.SessionID+"/complete", adminTok, nil); code != 200 {
		t.Fatalf("upload complete failed: %d", code)
	}
	if code, _ = doReq(t, "POST", appSrv.URL+"/api/upload/"+initOut.SessionID+"/cancel", adminTok, nil); code != 409 {
		t.Fatalf("expected 409 cancelling done upload session, got %d", code)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/download", adminTok, map[string]any{
		"path": "/keep.bin", "preferMode": "proxy_decrypt",
	})
	if code != 200 || !res.OK {
		t.Fatalf("download keep.bin failed: %d %+v", code, res.Error)
	}
	var dlPlan struct {
		StreamURL string `json:"streamUrl"`
	}
	_ = json.Unmarshal(res.Data, &dlPlan)
	dlResp, err := http.Get(appSrv.URL + dlPlan.StreamURL)
	if err != nil {
		t.Fatal(err)
	}
	gotBody, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != 200 || !bytes.Equal(gotBody, payload) {
		t.Fatalf("expected live /keep.bin payload preserved, got status=%d body=%q", dlResp.StatusCode, string(gotBody))
	}

	// (b) MoveNode preserves nested CJK paths accurately.
	for _, dir := range []string{"/测试目录", "/测试目录/子文件夹", "/新父目录"} {
		if code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/mkdir", adminTok, map[string]any{"path": dir}); code != 200 {
			t.Fatalf("mkdir %s failed: %d", dir, code)
		}
	}
	var upBuf bytes.Buffer
	mw := multipart.NewWriter(&upBuf)
	_ = mw.WriteField("parentPath", "/测试目录/子文件夹")
	_ = mw.WriteField("conflictAction", "overwrite")
	fw, _ := mw.CreateFormFile("file", "文件.txt")
	_, _ = fw.Write([]byte("cjk-nested-payload"))
	_ = mw.Close()
	uReq, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload", &upBuf)
	uReq.Header.Set("Authorization", "Bearer "+adminTok)
	uReq.Header.Set("Content-Type", mw.FormDataContentType())
	uResp, err := http.DefaultClient.Do(uReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = uResp.Body.Close()
	if uResp.StatusCode != 200 {
		t.Fatalf("upload CJK file failed: %d", uResp.StatusCode)
	}
	if code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/move", adminTok, map[string]any{
		"path": "/测试目录", "destParent": "/新父目录",
	}); code != 200 {
		t.Fatalf("move CJK folder failed: %d", code)
	}
	if code, _ = doReq(t, "GET", appSrv.URL+"/api/fs/stat?path="+url.QueryEscape("/新父目录/测试目录/子文件夹/文件.txt"), adminTok, nil); code != 200 {
		t.Fatalf("expected moved CJK file stat 200, got %d", code)
	}
	if code, _ = doReq(t, "GET", appSrv.URL+"/api/fs/stat?path="+url.QueryEscape("/测试目录/子文件夹/文件.txt"), adminTok, nil); code != 404 {
		t.Fatalf("expected old CJK file path 404, got %d", code)
	}
}

type stubTXTResolver map[string][]string

func (s stubTXTResolver) LookupTXT(_ context.Context, domain string) ([]string, error) {
	recs, ok := s[strings.ToLower(domain)]
	if !ok {
		return nil, mailauth.ErrNXDOMAIN
	}
	return recs, nil
}

func signTestDKIMEmail(t *testing.T, priv *rsa.PrivateKey, domain, selector, from, to, subject, body string) string {
	t.Helper()
	bHash := sha256.Sum256([]byte(body))
	rawHdr := fmt.Sprintf("From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\nMessage-ID: <%s@%s>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n",
		from, to, subject, store.NewID("rfc"), domain)
	sigPrefix := fmt.Sprintf("DKIM-Signature: v=1; a=rsa-sha256; c=simple/simple; d=%s; s=%s; h=from:to:subject; bh=%s;",
		domain, selector, base64.StdEncoding.EncodeToString(bHash[:]))
	toSign := fmt.Sprintf("From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\n%s b=", from, to, subject, sigPrefix)
	digest := sha256.Sum256([]byte(toSign))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return sigPrefix + " b=" + base64.StdEncoding.EncodeToString(sig) + "\r\n" + rawHdr + "\r\n" + body
}

func TestInboundMailFullStackStartTLSAndPolicyAndUploadCache(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tmp := t.TempDir()

	// 1. 生成 DKIM 密钥与 STARTTLS 证书
	dkimPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dkimPubDER, err := x509.MarshalPKIXPublicKey(&dkimPriv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	dnsStub := stubTXTResolver{
		"s1._domainkey.trusted.example": {"v=DKIM1; k=rsa; p=" + base64.StdEncoding.EncodeToString(dkimPubDER)},
		"_dmarc.trusted.example":        {"v=DMARC1; p=reject; adkim=r"},
		"_dmarc.spoofed.example":        {"v=DMARC1; p=reject; adkim=r; aspf=r"},
	}

	tlsKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "ph.pylin.cn"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"ph.pylin.cn"},
	}
	certDER, _ := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &tlsKey.PublicKey, tlsKey)
	certPath := filepath.Join(tmp, "smtp.pem")
	keyPath := filepath.Join(tmp, "smtp.key")
	_ = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}), 0o600)
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(tlsKey)}), 0o600)
	_, tlsCfg, err := smtpd.NewCertReloader(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}

	// 2. 初始化服务、COS（初始强制报错以验证异步缓冲）、本地上传缓存及 SMTP 服务
	masterKey := make([]byte, 32)
	_, _ = rand.Read(masterKey)
	box, _ := secretbox.New(masterKey)
	db, err := store.Open(filepath.Join(tmp, "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		SMTPTempDir:      filepath.Join(tmp, "smtp-tmp"),
		MailAuthResolver: dnsStub,
	})
	if err != nil {
		t.Fatal(err)
	}

	var cosDown atomic.Bool
	cosDown.Store(true)
	mockCOS := newDualMockCOS()
	cosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cosDown.Load() && r.Method == http.MethodPut {
			http.Error(w, "cos temporarily down", http.StatusInternalServerError)
			return
		}
		mockCOS.handler(false)(w, r)
	}))
	defer cosSrv.Close()

	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": svc.SetupToken(ctx), "account": "mailadmin", "password": "Password123!",
		"siteName": "MailStack", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var setupRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &setupRes)
	adminTok := setupRes.Token

	if code, res := doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "cos-mail", "driver": "object", "status": "active", "isDefault": true, "priority": 1,
		"deliveryPolicy": "proxy_preferred", "verify": false,
		"object": map[string]any{
			"provider": "cos", "accessKeyId": "AKID", "accessKeySecret": "SECRET",
			"bucket": "mail-125000", "region": "ap-shanghai",
			"endpointInternal": cosSrv.URL, "endpointPublic": cosSrv.URL,
			"serverFetchMode": "internal", "directDownloadEnabled": false, "presignTtlSeconds": 300,
		},
	}); code != 200 {
		t.Fatalf("create cos storage failed: %d %+v", code, res.Error)
	}

	cacheDir := filepath.Join(tmp, "upload-cache")
	if code, res := doReq(t, "PUT", appSrv.URL+"/api/admin/upload-cache", adminTok, map[string]any{
		"enabled": true, "dir": cacheDir, "maxBytes": int64(64 << 20),
	}); code != 200 {
		t.Fatalf("enable upload cache failed: %d %+v", code, res.Error)
	}

	doReq(t, "POST", appSrv.URL+"/api/admin/mail/domains", adminTok, map[string]any{"domain": "ph.pylin.cn"})
	doReq(t, "PUT", appSrv.URL+"/api/admin/mail/group-domains", adminTok, map[string]any{"groupName": "admin", "domain": "ph.pylin.cn", "receiveEnabled": true})
	if code, _ := doReq(t, "POST", appSrv.URL+"/api/mail/addresses", adminTok, map[string]any{"localPart": "pylin", "domain": "ph.pylin.cn"}); code != 200 {
		t.Fatalf("bind mail address failed: %d", code)
	}

	waitSync := svc.StartUploadCacheSyncer(ctx)
	defer func() {
		cancel()
		waitSync()
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	smtpSrv := smtpd.New(smtpd.Config{
		Receiver:  svc,
		Hostname:  "ph.pylin.cn",
		TempDir:   filepath.Join(tmp, "smtp-tmp"),
		TLSConfig: tlsCfg,
		OnEvent: func(ev smtpd.Event) {
			svc.HandleSMTPEvent(ctx, ev)
		},
	})
	go func() { _ = smtpSrv.Serve(ln) }()
	defer smtpSrv.Shutdown(context.Background())

	sendViaStartTLS := func(from, rcpt, rawMsg string) string {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		if line, _ := r.ReadString('\n'); !strings.HasPrefix(line, "220") {
			t.Fatalf("banner=%q", line)
		}
		_, _ = conn.Write([]byte("EHLO sender.example\r\n"))
		for {
			l, _ := r.ReadString('\n')
			if len(l) >= 4 && l[3] == ' ' {
				break
			}
		}
		_, _ = conn.Write([]byte("STARTTLS\r\n"))
		if line, _ := r.ReadString('\n'); !strings.HasPrefix(line, "220") {
			t.Fatalf("starttls=%q", line)
		}
		tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true})
		if err := tc.Handshake(); err != nil {
			t.Fatal(err)
		}
		tr := bufio.NewReader(tc)
		_, _ = tc.Write([]byte("EHLO sender.example\r\n"))
		for {
			l, _ := tr.ReadString('\n')
			if len(l) >= 4 && l[3] == ' ' {
				break
			}
		}
		_, _ = tc.Write([]byte(fmt.Sprintf("MAIL FROM:<%s>\r\n", from)))
		if line, _ := tr.ReadString('\n'); !strings.HasPrefix(line, "250") {
			return line
		}
		_, _ = tc.Write([]byte(fmt.Sprintf("RCPT TO:<%s>\r\n", rcpt)))
		if line, _ := tr.ReadString('\n'); !strings.HasPrefix(line, "250") {
			return line
		}
		_, _ = tc.Write([]byte("DATA\r\n"))
		if line, _ := tr.ReadString('\n'); !strings.HasPrefix(line, "354") {
			return line
		}
		_, _ = tc.Write([]byte(rawMsg + "\r\n.\r\n"))
		respLine, _ := tr.ReadString('\n')
		_, _ = tc.Write([]byte("QUIT\r\n"))
		return respLine
	}

	// 3. 在 COS 故障期间通过 STARTTLS 发送合法 DKIM 签名邮件：仍应立即收信成功（250），并写入本地缓存
	signedEmail := signTestDKIMEmail(t, dkimPriv, "trusted.example", "s1", "ceo@trusted.example", "pylin@ph.pylin.cn", "DKIM TLS Cached", "Hello cached world!\r\n")
	if reply := sendViaStartTLS("ceo@trusted.example", "pylin@ph.pylin.cn", signedEmail); !strings.HasPrefix(reply, "250") {
		t.Fatalf("expected 250 even while COS down via upload cache, got %q", reply)
	}

	// 立即查询邮件列表与正文：应可从本地缓存秒读，且记录 TLS + DKIM + DMARC
	code, res = doReq(t, "GET", appSrv.URL+"/api/mail/messages", adminTok, nil)
	var mbList struct {
		Items []store.MailboxItem `json:"items"`
		Total int64               `json:"total"`
	}
	_ = json.Unmarshal(res.Data, &mbList)
	if code != 200 || mbList.Total != 1 {
		t.Fatalf("expected 1 delivered message, code=%d list=%+v", code, mbList)
	}
	msgID := mbList.Items[0].MessageID
	code, res = doReq(t, "GET", appSrv.URL+"/api/mail/messages/"+msgID, adminTok, nil)
	var detail service.MailDetailView
	_ = json.Unmarshal(res.Data, &detail)
	if code != 200 || !strings.Contains(detail.TextBody, "Hello cached world!") ||
		!detail.Mailbox.Message.TLSUsed || detail.Mailbox.Message.DKIMResult != "pass" || detail.Mailbox.Message.DMARCResult != "pass" {
		t.Fatalf("unexpected mail detail from cache: code=%d detail=%+v", code, detail)
	}

	// 恢复 COS 并重试同步：对象应异步落入 COS 且 sync_state 变为 0
	cosDown.Store(false)
	_, _ = doReq(t, "POST", appSrv.URL+"/api/admin/upload-cache/retry", adminTok, nil)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f, ferr := db.GetFile(ctx, detail.Parts[0].FileChecksum)
		if ferr == nil && f.SyncState == store.FileSyncSynced {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if f, _ := db.GetFile(ctx, detail.Parts[0].FileChecksum); f.SyncState != store.FileSyncSynced {
		t.Fatalf("expected mail body synced to COS, syncState=%v", f.SyncState)
	}

	// 4. 切换 mail.auth_policy=reject_dmarc，发送无有效签名且 DMARC p=reject 的伪造邮件应被 550 拒收
	if code, res := doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]string{
		"mail.auth_policy": "reject_dmarc",
	}); code != 200 {
		t.Fatalf("set auth_policy failed: %d %+v", code, res.Error)
	}
	spoofed := "From: <boss@spoofed.example>\r\nTo: <pylin@ph.pylin.cn>\r\nSubject: Spoof\r\nMessage-ID: <spoof1@spoofed.example>\r\n\r\nFake!\r\n"
	if reply := sendViaStartTLS("boss@spoofed.example", "pylin@ph.pylin.cn", spoofed); !strings.HasPrefix(reply, "550") {
		t.Fatalf("expected 550 reject under reject_dmarc, got %q", reply)
	}
	// 无效收件人拒收也应记录入站日志
	_ = sendViaStartTLS("boss@spoofed.example", "nobody@ph.pylin.cn", spoofed)

	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/mail/inbound-logs", adminTok, nil)
	var logResp struct {
		Items []store.MailInboundLog `json:"items"`
		Total int64                  `json:"total"`
	}
	_ = json.Unmarshal(res.Data, &logResp)
	if code != 200 || logResp.Total < 3 {
		t.Fatalf("expected >=3 inbound logs (delivered + DMARC reject + unknown user reject), code=%d total=%d items=%+v",
			code, logResp.Total, logResp.Items)
	}
}

func TestTwoTierRecycleBinHTTPFlow(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "recycle.db"))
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

	setupTok := svc.SetupToken(ctx)
	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": setupTok, "account": "admin", "password": "Password123!", "displayName": "Root", "siteName": "RecycleTest", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var authRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &authRes)
	adminTok := authRes.Token

	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "Local", "driver": "local", "status": "active", "isDefault": true, "priority": 10,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "objects"), "atomicWrite": true},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create storage failed: %d %+v", code, res.Error)
	}

	// 配置受限配额用户组 (100B)，测试个人回收站占用配额与还原不重复计费
	code, res = doReq(t, "PUT", appSrv.URL+"/api/admin/groups/limited", adminTok, map[string]any{
		"DisplayName": "Limited",
		"Permissions": perm.Of(perm.Upload, perm.Download, perm.ManageOwnNodes),
		"Priority":    10,
		"quotas":      map[string]any{"storage": int64(100)},
	})
	if code != 200 {
		t.Fatalf("create limited group failed: %d %+v", code, res.Error)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/users", adminTok, map[string]any{
		"account": "alice", "password": "Password123!", "displayName": "Alice", "groupName": "limited",
	})
	if code != 200 {
		t.Fatalf("create alice failed: %d %+v", code, res.Error)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/auth/login", "", map[string]any{"account": "alice", "password": "Password123!"})
	var aliceLogin struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(res.Data, &aliceLogin)
	aliceTok := aliceLogin.Token

	uploadDirect := func(tok, name string, data []byte) int {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("parentPath", "/")
		_ = mw.WriteField("conflict", "rename")
		fw, _ := mw.CreateFormFile("file", name)
		_, _ = fw.Write(data)
		_ = mw.Close()
		req, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload", &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	payloadA := bytes.Repeat([]byte("A"), 80)
	payloadB := bytes.Repeat([]byte("B"), 50)
	if c := uploadDirect(aliceTok, "a.bin", payloadA); c != 200 {
		t.Fatalf("upload a.bin failed: %d", c)
	}

	// 删除到个人回收站：配额依然占 80B，上传 50B 应超配额 (507)
	code, res = doReq(t, "POST", appSrv.URL+"/api/fs/delete", aliceTok, map[string]any{"path": "/a.bin"})
	if code != 200 {
		t.Fatalf("delete a.bin failed: %d", code)
	}
	var delA struct {
		Batch store.ArchiveBatch `json:"batch"`
	}
	_ = json.Unmarshal(res.Data, &delA)
	if c := uploadDirect(aliceTok, "b.bin", payloadB); c != 507 {
		t.Fatalf("expected 507 quota exceeded while a.bin is in user recycle bin, got %d", c)
	}

	// 管理员不允许恢复用户回收站（路由已移除）
	code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/archive/"+delA.Batch.ID+"/restore", adminTok, nil)
	if code != 404 && code != 405 {
		t.Fatalf("expected 404/405 for removed admin restore route, got %d", code)
	}

	// 个人回收站还原不重复计费，可顺利还原
	if code, _ = doReq(t, "POST", appSrv.URL+"/api/archive/"+delA.Batch.ID+"/restore", aliceTok, nil); code != 200 {
		t.Fatalf("user restore at 80/100 quota failed: %d", code)
	}

	// 再次删除并清空个人回收站 -> 释放配额、物理文件进入系统回收站
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/delete", aliceTok, map[string]any{"path": "/a.bin"})
	if code != 200 {
		t.Fatalf("re-delete a.bin failed: %d", code)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/archive/clear-all", aliceTok, nil)
	if code != 200 {
		t.Fatalf("clear-all user recycle bin failed: %d", code)
	}
	// 清空后配额已释放，可以上传 b.bin
	if c := uploadDirect(aliceTok, "b.bin", payloadB); c != 200 {
		t.Fatalf("expected upload b.bin to succeed after clearing recycle bin, got %d", c)
	}

	// 系统回收站应列出 a.bin 对应物理对象
	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/archive", adminTok, nil)
	var sysResp struct {
		Items           []store.File `json:"items"`
		Total           int64        `json:"total"`
		TotalPlainBytes int64        `json:"totalPlainBytes"`
	}
	_ = json.Unmarshal(res.Data, &sysResp)
	if code != 200 || sysResp.Total != 1 || len(sysResp.Items) != 1 || sysResp.TotalPlainBytes != 80 {
		t.Fatalf("unexpected system archive list: code=%d resp=%+v", code, sysResp)
	}
	aChecksum := sysResp.Items[0].Checksum

	// 系统回收站中的文件，管理员禁止修改状态（封禁/正常均应返回 409）
	code, _ = doReq(t, "PATCH", appSrv.URL+"/api/admin/files/"+aChecksum+"/status", adminTok, map[string]any{
		"status": store.FileDisabled, "reason": "should reject",
	})
	if code != 409 {
		t.Fatalf("expected 409 modifying status of system archive file, got %d", code)
	}

	// 再把 b.bin 也清空进入系统回收站，测试管理员一键清空系统回收站
	code, _ = doReq(t, "POST", appSrv.URL+"/api/fs/delete", aliceTok, map[string]any{"path": "/b.bin"})
	if code != 200 {
		t.Fatalf("delete b.bin failed: %d", code)
	}
	code, _ = doReq(t, "POST", appSrv.URL+"/api/archive/clear-all", aliceTok, nil)
	if code != 200 {
		t.Fatalf("clear-all b.bin failed: %d", code)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/archive/purge-all", adminTok, nil)
	var purgeAllResp service.AdminPurgeAllResult
	_ = json.Unmarshal(res.Data, &purgeAllResp)
	if code != 200 || purgeAllResp.Purged != 2 || purgeAllResp.Failed != 0 || purgeAllResp.FreedPlainBytes != 130 {
		t.Fatalf("purge-all system archive mismatch: code=%d resp=%+v", code, purgeAllResp)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/archive", adminTok, nil)
	_ = json.Unmarshal(res.Data, &sysResp)
	if code != 200 || sysResp.Total != 0 {
		t.Fatalf("expected empty system archive after purge-all, got %+v", sysResp)
	}

	// 验证系统回收站独立保留天数（设为 0）下的系统自动定时彻底删除
	if code, res = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]string{
		"archive.system_purge_days": "0",
	}); code != 200 {
		t.Fatalf("set system_purge_days=0 failed: %d %+v", code, res.Error)
	}
	payloadC := bytes.Repeat([]byte("C"), 40)
	if c := uploadDirect(aliceTok, "c.bin", payloadC); c != 200 {
		t.Fatalf("upload c.bin failed: %d", c)
	}
	_, _ = doReq(t, "POST", appSrv.URL+"/api/fs/delete", aliceTok, map[string]any{"path": "/c.bin"})
	_, _ = doReq(t, "POST", appSrv.URL+"/api/archive/clear-all", aliceTok, nil)
	svc.RunMaintenanceTick(ctx)
	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/archive", adminTok, nil)
	_ = json.Unmarshal(res.Data, &sysResp)
	if code != 200 || sysResp.Total != 0 {
		t.Fatalf("expected RunMaintenanceTick to auto-purge due system archive file, got %+v", sysResp)
	}
}

func TestArchivedMailBatchAndClear(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "mailbatch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		MailAuthResolver: stubTXTResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	setupTok := svc.SetupToken(ctx)
	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": setupTok, "account": "admin", "password": "Password123!", "displayName": "Root", "siteName": "MailBatch", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var authRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &authRes)
	adminTok := authRes.Token

	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "Local", "driver": "local", "status": "active", "isDefault": true, "priority": 10,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "objects"), "atomicWrite": true},
	})
	if code != 200 || !res.OK {
		t.Fatalf("create storage failed: %d %+v", code, res.Error)
	}

	_, _ = doReq(t, "POST", appSrv.URL+"/api/admin/mail/domains", adminTok, map[string]any{"domain": "pylin.cn"})
	_, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/mail/group-domains", adminTok, map[string]any{"groupName": "admin", "domain": "pylin.cn", "receiveEnabled": true})
	for _, lp := range []string{"a", "b"} {
		if c, r := doReq(t, "POST", appSrv.URL+"/api/mail/addresses", adminTok, map[string]any{"localPart": lp, "domain": "pylin.cn"}); c != 200 {
			t.Fatalf("bind %s@pylin.cn failed: %d %+v", lp, c, r.Error)
		}
	}

	deliver := func(to, id, body string) {
		t.Helper()
		raw := fmt.Sprintf("From: <sender@example.com>\r\nTo: <%s>\r\nSubject: %s\r\nMessage-ID: <%s@example.com>\r\nContent-Type: text/plain\r\n\r\n%s\r\n", to, id, id, body)
		env := mailin.Envelope{RemoteIP: "1.2.3.4", Helo: "example.com", MailFrom: "sender@example.com", Recipients: []string{to}, SPFResult: "pass"}
		if err := svc.Receive(ctx, env, strings.NewReader(raw)); err != nil {
			t.Fatalf("deliver %s failed: %v", id, err)
		}
	}
	deliver("a@pylin.cn", "m1", "body-one-unique")
	deliver("a@pylin.cn", "m2", "body-two-unique")
	deliver("a@pylin.cn", "m3", "body-three-unique")
	deliver("b@pylin.cn", "m4", "body-four-unique")
	deliver("a@pylin.cn", "m5-normal", "body-five-stay-inbox")

	code, res = doReq(t, "GET", appSrv.URL+"/api/mail/messages?status=normal", adminTok, nil)
	var listResp struct {
		Items []store.MailboxItem `json:"items"`
		Total int64               `json:"total"`
	}
	_ = json.Unmarshal(res.Data, &listResp)
	if code != 200 || listResp.Total != 5 {
		t.Fatalf("expected 5 inbox mails, got %d total=%d", code, listResp.Total)
	}
	bySubj := map[string]string{}
	for _, it := range listResp.Items {
		bySubj[it.Message.Subject] = it.MessageID
	}

	// 将 m1..m4 归档，m5-normal 留在收件箱
	for _, subj := range []string{"m1", "m2", "m3", "m4"} {
		if c, _ := doReq(t, "PATCH", appSrv.URL+"/api/mail/messages/"+bySubj[subj], adminTok, map[string]any{"status": "archived"}); c != 200 {
			t.Fatalf("archive %s failed: %d", subj, c)
		}
	}

	// 批量操作不应对收件箱普通邮件 (m5-normal) 生效；同时批量移回 m1 到收件箱
	code, res = doReq(t, "POST", appSrv.URL+"/api/mail/messages/batch", adminTok, map[string]any{
		"messageIds": []string{bySubj["m1"], bySubj["m5-normal"]},
		"action":     "restore",
	})
	var batchWrap struct {
		Updated int64 `json:"updated"`
	}
	_ = json.Unmarshal(res.Data, &batchWrap)
	if code != 200 || batchWrap.Updated != 1 {
		t.Fatalf("expected batch restore updated=1, code=%d resp=%+v", code, batchWrap)
	}

	// 批量删除 m2（同时传入 m5-normal 应被忽略，不删收件箱邮件）
	code, res = doReq(t, "POST", appSrv.URL+"/api/mail/messages/batch", adminTok, map[string]any{
		"messageIds": []string{bySubj["m2"], bySubj["m5-normal"]},
		"action":     "release",
	})
	_ = json.Unmarshal(res.Data, &batchWrap)
	if code != 200 || batchWrap.Updated != 1 {
		t.Fatalf("expected batch release updated=1, code=%d resp=%+v", code, batchWrap)
	}

	// m2 应进入系统邮件回收站（而不是立刻删掉 mail_messages），底层正文对象受邮件回收站保护
	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/mail/trash", adminTok, nil)
	var mailTrash struct {
		Items      []store.SystemTrashedMail `json:"items"`
		Total      int64                     `json:"total"`
		TotalBytes int64                     `json:"totalBytes"`
	}
	_ = json.Unmarshal(res.Data, &mailTrash)
	if code != 200 || mailTrash.Total != 1 || len(mailTrash.Items) != 1 || mailTrash.Items[0].Subject != "m2" {
		t.Fatalf("expected m2 in system mail trash after batch release, code=%d resp=%+v", code, mailTrash)
	}

	// 按地址清空 a@pylin.cn 的已归档邮件 -> 仅清除 m3，保留 b@pylin.cn 的 m4
	code, res = doReq(t, "POST", appSrv.URL+"/api/mail/messages/archived/clear", adminTok, map[string]any{
		"address": "a@pylin.cn",
	})
	var clearWrap struct {
		Cleared int64 `json:"cleared"`
	}
	_ = json.Unmarshal(res.Data, &clearWrap)
	if code != 200 || clearWrap.Cleared != 1 {
		t.Fatalf("expected address-scoped clear=1, code=%d resp=%+v", code, clearWrap)
	}

	// 清空剩余全部已归档邮件 -> 清除 m4
	code, res = doReq(t, "POST", appSrv.URL+"/api/mail/messages/archived/clear", adminTok, nil)
	_ = json.Unmarshal(res.Data, &clearWrap)
	if code != 200 || clearWrap.Cleared != 1 {
		t.Fatalf("expected full clear=1 (m4), code=%d resp=%+v", code, clearWrap)
	}

	// 验证最终状态：用户已归档=0，收件箱=2 (m1 + m5-normal)，系统邮件回收站=3 (m2 + m3 + m4)
	code, res = doReq(t, "GET", appSrv.URL+"/api/mail/messages?status=archived", adminTok, nil)
	_ = json.Unmarshal(res.Data, &listResp)
	if code != 200 || listResp.Total != 0 {
		t.Fatalf("expected 0 archived mails left, got %+v", listResp)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/mail/messages?status=normal", adminTok, nil)
	_ = json.Unmarshal(res.Data, &listResp)
	if code != 200 || listResp.Total != 2 {
		t.Fatalf("expected 2 normal inbox mails (m1 + m5-normal), got %+v", listResp)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/mail/trash", adminTok, nil)
	_ = json.Unmarshal(res.Data, &mailTrash)
	if code != 200 || mailTrash.Total != 3 || mailTrash.TotalBytes <= 0 {
		t.Fatalf("expected 3 mails in system mail trash, got %+v", mailTrash)
	}

	// 管理员单条彻底删除 m2，再一键清空剩余 2 封（m3 + m4）
	if c, r := doReq(t, "DELETE", appSrv.URL+"/api/admin/mail/trash/"+bySubj["m2"], adminTok, nil); c != 200 {
		t.Fatalf("admin single mail trash purge failed: %d %+v", c, r.Error)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/mail/trash/purge-all", adminTok, nil)
	var purgeAllMail service.AdminPurgeMailAllResult
	_ = json.Unmarshal(res.Data, &purgeAllMail)
	if code != 200 || purgeAllMail.Purged != 2 || purgeAllMail.PurgedFiles < 2 {
		t.Fatalf("expected purge-all system mail trash=2, code=%d resp=%+v", code, purgeAllMail)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/mail/trash", adminTok, nil)
	_ = json.Unmarshal(res.Data, &mailTrash)
	if code != 200 || mailTrash.Total != 0 {
		t.Fatalf("expected empty system mail trash after purge-all, got %+v", mailTrash)
	}

	// 验证定时任务自动彻底删除到期系统回收站邮件（system_purge_days = 0）
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]string{
		"archive.system_purge_days": "0",
	}); c != 200 {
		t.Fatalf("set system_purge_days=0 failed: %d %+v", c, r.Error)
	}
	deliver("a@pylin.cn", "m6-auto", "body-six-auto-purge")
	code, res = doReq(t, "GET", appSrv.URL+"/api/mail/messages?status=normal&q=m6-auto", adminTok, nil)
	_ = json.Unmarshal(res.Data, &listResp)
	if len(listResp.Items) != 1 {
		t.Fatalf("expected m6-auto in inbox, got %+v", listResp)
	}
	m6ID := listResp.Items[0].MessageID
	_, _ = doReq(t, "PATCH", appSrv.URL+"/api/mail/messages/"+m6ID, adminTok, map[string]any{"status": "archived"})
	_, _ = doReq(t, "POST", appSrv.URL+"/api/mail/messages/archived/clear", adminTok, nil)
	svc.RunMaintenanceTick(ctx)
	code, res = doReq(t, "GET", appSrv.URL+"/api/admin/mail/trash", adminTok, nil)
	_ = json.Unmarshal(res.Data, &mailTrash)
	if code != 200 || mailTrash.Total != 0 {
		t.Fatalf("expected RunMaintenanceTick to auto-purge due system mail trash, got %+v", mailTrash)
	}
}

func TestGroupLevelHierarchyAndPermissions(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir: filepath.Join(tmp, "tmp"),
	})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	setupTok := svc.SetupToken(ctx)
	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": setupTok, "account": "rootadmin", "password": "Password123!", "displayName": "Root", "siteName": "GroupHierarchy", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var setupRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &setupRes)
	adminTok := setupRes.Token
	if setupRes.User.GroupPriority != perm.LevelAdmin {
		t.Fatalf("expected admin user groupPriority=%d, got %d", perm.LevelAdmin, setupRes.User.GroupPriority)
	}

	// 1. admin 组可关闭普通业务权限（如 DirectLink），但不允许降低级别或移除后台管理权限
	adminNoDL := int64(perm.All) &^ int64(perm.DirectLink)
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/admin", adminTok, map[string]any{
		"DisplayName": "管理员", "Permissions": adminNoDL, "Priority": perm.LevelAdmin, "quotas": map[string]any{},
	}); c != 200 {
		t.Fatalf("admin should be able to toggle off business perm DirectLink: %d %+v", c, r.Error)
	}
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/admin", adminTok, map[string]any{
		"DisplayName": "管理员", "Permissions": adminNoDL, "Priority": 999, "quotas": map[string]any{},
	}); c != 400 {
		t.Fatalf("expected 400 changing admin level away from 1000, got %d", c)
	}
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/admin", adminTok, map[string]any{
		"DisplayName": "管理员", "Permissions": int64(perm.All) &^ int64(perm.AdminSystem), "Priority": perm.LevelAdmin, "quotas": map[string]any{},
	}); c != 400 {
		t.Fatalf("expected 400 stripping AdminSystem from admin, got %d", c)
	}

	// 2. admin 即便没开 DirectLink，仍能自由创建/编辑带 DirectLink + API + BypassQuota 的 svip 组、svip 用户与邀请码
	svipPerms := perm.Of(perm.Upload, perm.Download, perm.Preview, perm.Share, perm.Pickup, perm.ManageOwnNodes, perm.MailAccess, perm.DirectLink, perm.API, perm.BypassQuota)
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/svip", adminTok, map[string]any{
		"DisplayName": "SVIP", "Permissions": svipPerms, "Priority": 300, "quotas": map[string]any{},
	}); c != 200 {
		t.Fatalf("admin without DirectLink should manage svip: %d %+v", c, r.Error)
	}
	// admin 再次编辑 svip（对应原线上卡死场景）必须成功
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/svip", adminTok, map[string]any{
		"DisplayName": "SVIP Pro", "Permissions": svipPerms, "Priority": 320, "quotas": map[string]any{},
	}); c != 200 {
		t.Fatalf("admin re-editing svip failed: %d %+v", c, r.Error)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/users", adminTok, map[string]any{
		"account": "svipuser", "password": "Password123!", "groupName": "svip",
	})
	if code != 200 {
		t.Fatalf("create svip user failed: %d %+v", code, res.Error)
	}
	var svipUser service.PublicUserView
	_ = json.Unmarshal(res.Data, &svipUser)
	code, res = doReq(t, "POST", appSrv.URL+"/api/auth/login", "", map[string]any{
		"account": "svipuser", "password": "Password123!",
	})
	var svipAuth service.AuthSessionResult
	if code != 200 || json.Unmarshal(res.Data, &svipAuth) != nil {
		t.Fatalf("svip login failed: %d %s", code, res.Data)
	}
	if svipAuth.User.GroupName != "svip" || svipAuth.User.GroupDisplayName != "SVIP Pro" {
		t.Fatalf("unexpected group in login response: %q (%q)", svipAuth.User.GroupName, svipAuth.User.GroupDisplayName)
	}
	if c, r := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, svipUser.ID), adminTok, map[string]any{
		"displayName": "SVIP Updated",
	}); c != 200 {
		t.Fatalf("admin updating svip user failed: %d %+v", c, r.Error)
	}
	if c, r := doReq(t, "POST", appSrv.URL+"/api/admin/invites", adminTok, map[string]any{
		"groupName": "svip", "maxUses": 1,
	}); c != 200 {
		t.Fatalf("admin creating svip invite failed: %d %+v", c, r.Error)
	}

	// 3. admin 不可禁用自己或移出 admin 组，但可修改自己的昵称
	if c, _ := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, setupRes.User.ID), adminTok, map[string]any{
		"status": 0,
	}); c != 400 {
		t.Fatalf("expected 400 disabling self admin, got %d", c)
	}
	if c, _ := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, setupRes.User.ID), adminTok, map[string]any{
		"groupName": "normal",
	}); c != 400 {
		t.Fatalf("expected 400 demoting self admin, got %d", c)
	}
	if c, _ := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, setupRes.User.ID), adminTok, map[string]any{
		"displayName": "Root Admin",
	}); c != 200 {
		t.Fatalf("expected 200 updating self displayName, got %d", c)
	}

	// 4. guest 与级别边界保护
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/guest", adminTok, map[string]any{
		"DisplayName": "访客", "Permissions": perm.Of(perm.Download), "Priority": 10, "quotas": map[string]any{},
	}); c != 400 {
		t.Fatalf("expected 400 changing guest level, got %d", c)
	}
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/guest", adminTok, map[string]any{
		"DisplayName": "访客", "Permissions": perm.Of(perm.Download, perm.AdminUsers), "Priority": 0, "quotas": map[string]any{},
	}); c != 400 {
		t.Fatalf("expected 400 granting admin perm to guest, got %d", c)
	}
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/badzero", adminTok, map[string]any{
		"DisplayName": "BadZero", "Permissions": perm.Of(perm.Download), "Priority": 0, "quotas": map[string]any{},
	}); c != 400 {
		t.Fatalf("expected 400 custom group priority=0, got %d", c)
	}
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/badtop", adminTok, map[string]any{
		"DisplayName": "BadTop", "Permissions": perm.Of(perm.Download), "Priority": 1000, "quotas": map[string]any{},
	}); c != 400 {
		t.Fatalf("expected 400 custom group priority=1000, got %d", c)
	}
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/admin/users", adminTok, map[string]any{
		"account": "guestuser", "password": "Password123!", "groupName": "guest",
	}); c != 400 {
		t.Fatalf("expected 400 assigning guest group to user, got %d", c)
	}
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/admin/invites", adminTok, map[string]any{
		"groupName": "guest", "maxUses": 1,
	}); c != 400 {
		t.Fatalf("expected 400 creating invite for guest group, got %d", c)
	}

	// 5. 委托子管理员 (ops=600) 仅有 AdminUsers|AdminGroups|AdminInvites（不含 DirectLink/API/BypassQuota/AdminSystem）
	opsPerms := perm.Of(perm.AdminUsers, perm.AdminGroups, perm.AdminInvites)
	for _, g := range []struct {
		name  string
		prio  int
		perms int64
	}{
		{"ops", 600, opsPerms},
		{"peer_ops", 600, opsPerms},
		{"senior_ops", 800, opsPerms},
		{"junior_ops", 400, perm.Of(perm.AdminUsers, perm.Upload)},
		{"sys_helper", 400, perm.Of(perm.AdminSystem)},
	} {
		if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/"+g.name, adminTok, map[string]any{
			"DisplayName": g.name, "Permissions": g.perms, "Priority": g.prio, "quotas": map[string]any{},
		}); c != 200 {
			t.Fatalf("setup group %s failed: %d %+v", g.name, c, r.Error)
		}
	}
	_, _ = doReq(t, "POST", appSrv.URL+"/api/admin/users", adminTok, map[string]any{
		"account": "ops1", "password": "Password123!", "groupName": "ops",
	})
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/users", adminTok, map[string]any{
		"account": "peer1", "password": "Password123!", "groupName": "peer_ops",
	})
	var peerUser service.PublicUserView
	_ = json.Unmarshal(res.Data, &peerUser)
	code, res = doReq(t, "POST", appSrv.URL+"/api/admin/users", adminTok, map[string]any{
		"account": "sys1", "password": "Password123!", "groupName": "sys_helper",
	})
	var sysUser service.PublicUserView
	_ = json.Unmarshal(res.Data, &sysUser)

	_, res = doReq(t, "POST", appSrv.URL+"/api/auth/login", "", map[string]any{
		"account": "ops1", "password": "Password123!",
	})
	var opsAuth service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &opsAuth)
	opsTok := opsAuth.Token

	// ops(600) 无业务权限，仍能编辑 svip(320)、修改 svip 用户、签发 svip 邀请码，且能编辑下级 junior_ops(400)
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/svip", opsTok, map[string]any{
		"DisplayName": "SVIP by Ops", "Permissions": svipPerms, "Priority": 350, "quotas": map[string]any{},
	}); c != 200 {
		t.Fatalf("ops(600) should edit lower svip(320) despite lacking business perms: %d %+v", c, r.Error)
	}
	code, res = doReq(t, "GET", appSrv.URL+"/api/auth/profile", svipAuth.Token, nil)
	var svipProfile struct {
		User service.PublicUserView `json:"user"`
	}
	if code != 200 || json.Unmarshal(res.Data, &svipProfile) != nil {
		t.Fatalf("svip profile failed: %d %s", code, res.Data)
	}
	if svipProfile.User.GroupName != "svip" || svipProfile.User.GroupDisplayName != "SVIP by Ops" {
		t.Fatalf("unexpected group in refreshed profile: %q (%q)", svipProfile.User.GroupName, svipProfile.User.GroupDisplayName)
	}
	if c, r := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, svipUser.ID), opsTok, map[string]any{
		"displayName": "SVIP Edited by Ops",
	}); c != 200 {
		t.Fatalf("ops(600) should edit svip user: %d %+v", c, r.Error)
	}
	if c, r := doReq(t, "POST", appSrv.URL+"/api/admin/invites", opsTok, map[string]any{
		"groupName": "svip", "maxUses": 2,
	}); c != 200 {
		t.Fatalf("ops(600) should create svip invite: %d %+v", c, r.Error)
	}
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/junior_ops", opsTok, map[string]any{
		"DisplayName": "Junior Ops", "Permissions": perm.Of(perm.AdminUsers, perm.DirectLink, perm.API), "Priority": 450, "quotas": map[string]any{},
	}); c != 200 {
		t.Fatalf("ops(600) should edit junior_ops(400) with subset admin perm + any biz perms: %d %+v", c, r.Error)
	}

	// ops(600) 不可操作同级 peer_ops(600)、上级 senior_ops(800)、admin(1000)，也不可把 svip 升到 >=600
	for _, blocked := range []struct {
		name string
		prio int
	}{
		{"peer_ops", 500},
		{"senior_ops", 500},
		{"admin", 1000},
		{"ops", 600},
		{"svip", 600},
		{"svip", 700},
	} {
		if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/"+blocked.name, opsTok, map[string]any{
			"DisplayName": blocked.name, "Permissions": perm.Of(perm.Upload), "Priority": blocked.prio, "quotas": map[string]any{},
		}); c != 403 {
			t.Fatalf("expected 403 for ops(600) upserting %s prio=%d, got %d", blocked.name, blocked.prio, c)
		}
	}
	// ops(600) 不可编辑同级用户 peer1
	if c, _ := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, peerUser.ID), opsTok, map[string]any{
		"displayName": "Hacked Peer",
	}); c != 403 {
		t.Fatalf("expected 403 for ops(600) editing peer user, got %d", c)
	}

	// ops(600) 不可通过下级组绕道授予/接管自己没有的 AdminSystem 后台管理权
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/svip", opsTok, map[string]any{
		"DisplayName": "Escalate", "Permissions": perm.Of(perm.Upload, perm.AdminSystem), "Priority": 350, "quotas": map[string]any{},
	}); c != 403 {
		t.Fatalf("expected 403 granting AdminSystem by ops lacking it, got %d", c)
	}
	if c, _ := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/sys_helper", opsTok, map[string]any{
		"DisplayName": "Hijack Sys", "Permissions": perm.Of(perm.Upload), "Priority": 300, "quotas": map[string]any{},
	}); c != 403 {
		t.Fatalf("expected 403 editing lower group holding higher admin perm AdminSystem, got %d", c)
	}
	if c, _ := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, sysUser.ID), opsTok, map[string]any{
		"password": "HackedPassword123!",
	}); c != 403 {
		t.Fatalf("expected 403 resetting password of lower-level user holding AdminSystem, got %d", c)
	}
	if c, _ := doReq(t, "POST", appSrv.URL+"/api/admin/invites", opsTok, map[string]any{
		"groupName": "sys_helper", "maxUses": 1,
	}); c != 403 {
		t.Fatalf("expected 403 issuing invite for group holding AdminSystem, got %d", c)
	}

	// 6. admin 可自由把自己的 DirectLink 重新打开，不受历史自锁限制
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/admin", adminTok, map[string]any{
		"DisplayName": "管理员", "Permissions": int64(perm.All), "Priority": perm.LevelAdmin, "quotas": map[string]any{},
	}); c != 200 {
		t.Fatalf("admin should be able to re-enable DirectLink on itself: %d %+v", c, r.Error)
	}
}

func TestDirectLinkOwnerBillingAndSamePathRebind(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	box, err := secretbox.New(master)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "dl_owner_billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:          filepath.Join(tmp, "tmp"),
		MailAuthResolver: stubTXTResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	appSrv := httptest.NewServer(httpapi.New(svc, nil))
	defer appSrv.Close()

	code, res := doReq(t, "POST", appSrv.URL+"/api/setup", "", map[string]any{
		"token": svc.SetupToken(ctx), "account": "dladmin", "password": "Password123!",
		"siteName": "DLBillingTest", "systemMode": "both",
	})
	if code != 200 || !res.OK {
		t.Fatalf("setup failed: %d %+v", code, res.Error)
	}
	var setupRes service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &setupRes)
	adminTok := setupRes.Token

	if code, _ = doReq(t, "POST", appSrv.URL+"/api/admin/storages", adminTok, map[string]any{
		"name": "LocalMain", "driver": "local", "status": "active", "isDefault": true, "priority": 1,
		"local": map[string]any{"rootDir": filepath.Join(tmp, "blobs"), "atomicWrite": false},
	}); code != 200 {
		t.Fatalf("create storage failed: %d", code)
	}
	if code, _ = doReq(t, "PUT", appSrv.URL+"/api/admin/settings", adminTok, map[string]string{
		"auth.register_mode": "open",
	}); code != 200 {
		t.Fatalf("settings update failed: %d", code)
	}

	code, res = doReq(t, "POST", appSrv.URL+"/api/auth/register", "", map[string]any{
		"account": "dlowner", "password": "Password123!", "displayName": "DL Owner",
	})
	if code != 200 || !res.OK {
		t.Fatalf("register owner failed: %d %+v", code, res.Error)
	}
	var ownerAuth service.AuthSessionResult
	_ = json.Unmarshal(res.Data, &ownerAuth)
	ownerTok := ownerAuth.Token
	ownerIDStr := strconv.FormatInt(ownerAuth.User.ID, 10)

	uploadFile := func(name string, content []byte) {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("parentPath", "/")
		fw, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatal(err)
		}
		_ = mw.Close()
		req, _ := http.NewRequest("POST", appSrv.URL+"/api/fs/upload", &buf)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("upload %s failed: status=%d body=%s", name, resp.StatusCode, string(body))
		}
	}

	v1 := []byte("direct-link-owner-billing-v1-content")
	uploadFile("same.txt", v1)

	type dlView struct {
		ID                 string `json:"id"`
		Checksum           string `json:"checksum"`
		SourcePath         string `json:"sourcePath"`
		Hits               int64  `json:"hits"`
		MaxHits            int64  `json:"maxHits"`
		MaxBytesPerIPDaily int64  `json:"maxBytesPerIpDaily"`
		BytesServed        int64  `json:"bytesServed"`
		BytesServedMonth   int64  `json:"bytesServedMonth"`
		TargetAvailable    bool   `json:"targetAvailable"`
	}
	type dlQuotaView struct {
		Bypass           bool   `json:"bypass"`
		MonthlyUsed      int64  `json:"monthlyUsed"`
		MonthlyLimit     *int64 `json:"monthlyLimit"`
		TotalBytesServed int64  `json:"totalBytesServed"`
		MonthPeriod      string `json:"monthPeriod"`
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/direct-link", ownerTok, map[string]any{
		"path":               "/same.txt",
		"maxHits":            5,
		"maxBytesPerIpDaily": len(v1) + 2,
	})
	if code != 200 || !res.OK {
		t.Fatalf("create direct link failed: %d %+v", code, res.Error)
	}
	var dlWrap struct {
		Link dlView `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &dlWrap)
	dl := dlWrap.Link
	if !dl.TargetAvailable || dl.Checksum == "" || dl.MaxHits != 5 || dl.MaxBytesPerIPDaily != int64(len(v1)+2) {
		t.Fatalf("expected valid created direct link with limits, got %+v", dl)
	}

	// 1. 将访客流量与普通下行流量都设为极小值（1B），仅给直链月流量分配 2 次下载的额度，验证三者完全独立计费。
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/guest", adminTok, map[string]any{
		"DisplayName": "访客",
		"Permissions": perm.Of(perm.Download, perm.Preview),
		"Priority":    perm.LevelGuest,
		"quotas": map[string]any{
			"traffic_daily": 1,
		},
	}); c != 200 {
		t.Fatalf("update guest quotas failed: %d %+v", c, r.Error)
	}
	normalPerms := perm.Of(perm.Upload, perm.Download, perm.Preview, perm.Share, perm.Pickup, perm.DirectLink, perm.ManageOwnNodes, perm.MailAccess)
	directMonthlyQuota := int64(len(v1)*2 + 2)
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/normal", adminTok, map[string]any{
		"DisplayName": "普通用户",
		"Permissions": normalPerms,
		"Priority":    perm.LevelNormal,
		"quotas": map[string]any{
			"traffic_daily":          1,
			"traffic_monthly":        1,
			"direct_traffic_monthly": directMonthlyQuota,
		},
	}); c != 200 {
		t.Fatalf("update normal quotas failed: %d %+v", c, r.Error)
	}

	// 第 1 次直链下载：不受访客 1B 和普通下行 1B 限额影响，扣减 direct_traffic_monthly 与单 IP 日限。
	resp1, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != 200 || !bytes.Equal(body1, v1) {
		t.Fatalf("expected 200 with v1 content despite guest & regular traffic 1B quotas, got status=%d body=%q", resp1.StatusCode, string(body1))
	}

	nowUTC := time.Now().UTC()
	dayPeriod := nowUTC.Format("2006-01-02")
	monthPeriod := nowUTC.Format("2006-01")
	directUsed, err := db.GetQuotaUsage(ctx, store.ActorUser, ownerIDStr, "direct_traffic_monthly", monthPeriod)
	if err != nil {
		t.Fatal(err)
	}
	if directUsed != int64(len(v1)) {
		t.Fatalf("expected owner direct_traffic_monthly usage %d, got %d", len(v1), directUsed)
	}
	if regDay, err := db.GetQuotaUsage(ctx, store.ActorUser, ownerIDStr, "traffic_daily", dayPeriod); err != nil || regDay != 0 {
		t.Fatalf("expected regular traffic_daily to stay 0, got %d err=%v", regDay, err)
	}
	if regMon, err := db.GetQuotaUsage(ctx, store.ActorUser, ownerIDStr, "traffic_monthly", monthPeriod); err != nil || regMon != 0 {
		t.Fatalf("expected regular traffic_monthly to stay 0, got %d err=%v", regMon, err)
	}
	if guestUsed, err := db.GetQuotaUsage(ctx, store.ActorGuest, "guest:127.0.0.0/24", "traffic_daily", dayPeriod); err != nil || guestUsed != 0 {
		t.Fatalf("expected guest daily quota usage to stay 0 for direct link, got %d err=%v", guestUsed, err)
	}
	logs, _, err := db.ListTrafficLogs(ctx, 10, 0)
	if err != nil || len(logs) == 0 {
		t.Fatalf("list traffic logs failed: %v len=%d", err, len(logs))
	}
	if logs[0].ActorType != string(store.ActorUser) || logs[0].ActorID != ownerIDStr || logs[0].OwnerUserID != ownerAuth.User.ID || logs[0].Bytes != int64(len(v1)) {
		t.Fatalf("unexpected direct link traffic log: %+v", logs[0])
	}

	// 同 IP 第 2 次直链下载：触发单 IP 每日流量上限（429），并回滚下载次数与月度直链用量。
	respIPLimit, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = respIPLimit.Body.Close()
	if respIPLimit.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when per-IP daily limit exceeded, got %d", respIPLimit.StatusCode)
	}
	gotDL, err := db.GetDirectLinkByToken(ctx, dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotDL.Downloads != 1 {
		t.Fatalf("expected direct link downloads rolled back to 1 after 429, got %d", gotDL.Downloads)
	}

	// 用户调高单 IP 日限后，第 2 次下载成功，第 3 次触发所有者直链月度配额上限（507）。
	if c, r := doReq(t, "PATCH", appSrv.URL+"/api/direct-link/"+dl.ID, ownerTok, map[string]any{
		"maxBytesPerIpDaily": len(v1) * 5,
	}); c != 200 {
		t.Fatalf("raise maxBytesPerIpDaily failed: %d %+v", c, r.Error)
	}
	resp2, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("expected 200 on 2nd download after raising IP limit, got %d", resp2.StatusCode)
	}
	resp3, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("expected 507 when owner direct_traffic_monthly exceeded, got %d", resp3.StatusCode)
	}
	gotDL, _ = db.GetDirectLinkByToken(ctx, dl.ID)
	if gotDL.Downloads != 2 {
		t.Fatalf("expected direct link downloads rolled back to 2 after 507, got %d", gotDL.Downloads)
	}

	// 验证 GET /api/direct-link 返回分链接本月/累计消耗与用户直链月度额度总览。
	code, res = doReq(t, "GET", appSrv.URL+"/api/direct-link", ownerTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("list direct links failed: %d %+v", code, res.Error)
	}
	var listWithQuota struct {
		Items []dlView    `json:"items"`
		Quota dlQuotaView `json:"quota"`
	}
	_ = json.Unmarshal(res.Data, &listWithQuota)
	if len(listWithQuota.Items) != 1 ||
		listWithQuota.Items[0].BytesServed != int64(len(v1)*2) ||
		listWithQuota.Items[0].BytesServedMonth != int64(len(v1)*2) ||
		listWithQuota.Items[0].MaxBytesPerIPDaily != int64(len(v1)*5) {
		t.Fatalf("unexpected per-link usage view: %+v", listWithQuota.Items)
	}
	if listWithQuota.Quota.Bypass ||
		listWithQuota.Quota.MonthlyUsed != int64(len(v1)*2) ||
		listWithQuota.Quota.MonthlyLimit == nil || *listWithQuota.Quota.MonthlyLimit != directMonthlyQuota ||
		listWithQuota.Quota.TotalBytesServed != int64(len(v1)*2) {
		t.Fatalf("unexpected direct link quota summary: %+v", listWithQuota.Quota)
	}

	// 验证与下载次数上限并存：放开月额度后，将 maxHits 设为 2（已用 2 次），应返回 403。
	if c, r := doReq(t, "PUT", appSrv.URL+"/api/admin/groups/normal", adminTok, map[string]any{
		"DisplayName": "普通用户",
		"Permissions": normalPerms,
		"Priority":    perm.LevelNormal,
		"quotas": map[string]any{
			"traffic_daily":          nil,
			"traffic_monthly":        nil,
			"direct_traffic_monthly": nil,
		},
	}); c != 200 {
		t.Fatalf("clear normal quotas failed: %d %+v", c, r.Error)
	}
	if c, r := doReq(t, "PATCH", appSrv.URL+"/api/direct-link/"+dl.ID, ownerTok, map[string]any{
		"maxHits": 2,
	}); c != 200 {
		t.Fatalf("set maxHits=2 failed: %d %+v", c, r.Error)
	}
	respMaxHits, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = respMaxHits.Body.Close()
	if respMaxHits.StatusCode != 403 {
		t.Fatalf("expected 403 when maxHits reached alongside IP limit, got %d", respMaxHits.StatusCode)
	}
	// 清空 maxHits 与单 IP 日限（传 0 表示不限制）
	if c, r := doReq(t, "PATCH", appSrv.URL+"/api/direct-link/"+dl.ID, ownerTok, map[string]any{
		"maxHits":            0,
		"maxBytesPerIpDaily": 0,
	}); c != 200 {
		t.Fatalf("clear direct link limits failed: %d %+v", c, r.Error)
	}

	// 所有者被禁用后，直链应返回 403。
	if c, r := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, ownerAuth.User.ID), adminTok, map[string]any{
		"status": store.UserDisabled,
	}); c != 200 {
		t.Fatalf("disable owner failed: %d %+v", c, r.Error)
	}
	respDisabled, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = respDisabled.Body.Close()
	if respDisabled.StatusCode != 403 {
		t.Fatalf("expected 403 when direct link owner disabled, got %d", respDisabled.StatusCode)
	}

	// 重新启用所有者并重新登录，验证删除后重传同名文件并重绑同路径。
	if c, r := doReq(t, "PATCH", fmt.Sprintf("%s/api/admin/users/%d", appSrv.URL, ownerAuth.User.ID), adminTok, map[string]any{
		"status": store.UserEnabled,
	}); c != 200 {
		t.Fatalf("re-enable owner failed: %d %+v", c, r.Error)
	}
	code, res = doReq(t, "POST", appSrv.URL+"/api/auth/login", "", map[string]any{
		"account": "dlowner", "password": "Password123!",
	})
	if code != 200 || !res.OK {
		t.Fatalf("re-login owner failed: %d %+v", code, res.Error)
	}
	_ = json.Unmarshal(res.Data, &ownerAuth)
	ownerTok = ownerAuth.Token

	if c, r := doReq(t, "POST", appSrv.URL+"/api/fs/delete", ownerTok, map[string]any{"path": "/same.txt"}); c != 200 {
		t.Fatalf("delete /same.txt failed: %d %+v", c, r.Error)
	}
	v2 := []byte("direct-link-owner-billing-v2-replaced-same-name")
	uploadFile("same.txt", v2)

	// 原直链此时 targetAvailable=false 且访问 404。
	code, res = doReq(t, "GET", appSrv.URL+"/api/direct-link", ownerTok, nil)
	if code != 200 || !res.OK {
		t.Fatalf("list direct links failed: %d %+v", code, res.Error)
	}
	var listWrap struct {
		Items []dlView `json:"items"`
	}
	_ = json.Unmarshal(res.Data, &listWrap)
	if len(listWrap.Items) != 1 || listWrap.Items[0].TargetAvailable || listWrap.Items[0].Checksum != dl.Checksum {
		t.Fatalf("expected targetAvailable=false with old checksum after delete+reupload, got %+v", listWrap.Items)
	}
	resp404, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp404.Body.Close()
	if resp404.StatusCode != 404 {
		t.Fatalf("expected 404 before rebind, got %d", resp404.StatusCode)
	}

	// 传入相同路径重新绑定，应更新 checksum 并恢复可访问。
	code, res = doReq(t, "PATCH", appSrv.URL+"/api/direct-link/"+dl.ID, ownerTok, map[string]any{"path": "/same.txt"})
	if code != 200 || !res.OK {
		t.Fatalf("rebind same-path direct link failed: %d %+v", code, res.Error)
	}
	var rebindWrap struct {
		Link dlView `json:"link"`
	}
	_ = json.Unmarshal(res.Data, &rebindWrap)
	if !rebindWrap.Link.TargetAvailable || rebindWrap.Link.Checksum == dl.Checksum || rebindWrap.Link.SourcePath != "/same.txt" {
		t.Fatalf("unexpected rebound direct link: %+v (old checksum=%s)", rebindWrap.Link, dl.Checksum)
	}

	respV2, err := http.Get(appSrv.URL + "/d/" + dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	bodyV2, _ := io.ReadAll(respV2.Body)
	_ = respV2.Body.Close()
	if respV2.StatusCode != 200 || !bytes.Equal(bodyV2, v2) {
		t.Fatalf("expected 200 with v2 content after rebind, got status=%d body=%q", respV2.StatusCode, string(bodyV2))
	}
}
