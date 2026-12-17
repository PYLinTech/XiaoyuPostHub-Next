package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/httpapi"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/safenet"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/vpath"
)

type fakeCloudFetcher struct {
	mu sync.Mutex
	fn func(ctx context.Context, rawURL string) (*http.Response, error)
}

func (f *fakeCloudFetcher) Set(fn func(ctx context.Context, rawURL string) (*http.Response, error)) {
	f.mu.Lock()
	f.fn = fn
	f.mu.Unlock()
}

func (f *fakeCloudFetcher) Fetch(ctx context.Context, rawURL string) (*http.Response, error) {
	f.mu.Lock()
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return nil, fmt.Errorf("fakeCloudFetcher: handler not configured for %s", rawURL)
	}
	return fn(ctx, rawURL)
}

func newCloudResp(finalURL string, status int, header http.Header, body []byte, contentLength int64) *http.Response {
	if header == nil {
		header = make(http.Header)
	}
	parsedURL, _ := url.Parse(finalURL)
	statusText := http.StatusText(status)
	if statusText == "" {
		statusText = "Status"
	}
	return &http.Response{
		StatusCode:    status,
		Status:        fmt.Sprintf("%d %s", status, statusText),
		Header:        header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: contentLength,
		Request: &http.Request{
			Method: http.MethodGet,
			URL:    parsedURL,
		},
	}
}

type cloudDownloadTestEnv struct {
	t           *testing.T
	tmpDir      string
	tempDir     string
	db          *store.DB
	svc         *service.Service
	srv         *httptest.Server
	fetcher     *fakeCloudFetcher
	adminToken  string
	adminUserID int64
}

func newCloudDownloadTestEnv(t *testing.T, fetcher *fakeCloudFetcher) *cloudDownloadTestEnv {
	t.Helper()
	return newCloudDownloadTestEnvWithWorker(t, fetcher, true)
}

func newCloudDownloadTestEnvWithWorker(t *testing.T, fetcher *fakeCloudFetcher, startWorker bool) *cloudDownloadTestEnv {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	tempDir := filepath.Join(tmp, "tmp")

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(tmp, "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	st := settings.NewStore(db, box)
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir: tempDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if fetcher == nil {
		fetcher = &fakeCloudFetcher{}
	}
	svc.CloudDownloadFetcher = fetcher

	srv := httptest.NewServer(httpapi.New(svc, nil))
	t.Cleanup(srv.Close)

	setupTok := svc.SetupToken(ctx)
	code, res := doReq(t, http.MethodPost, srv.URL+"/api/setup", "", map[string]any{
		"token":       setupTok,
		"account":     "admin",
		"password":    "Password123!",
		"displayName": "Admin",
		"siteName":    "CloudDownloadTest",
		"systemMode":  "both",
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("setup admin failed: status=%d res=%+v", code, res)
	}
	var authRes service.AuthSessionResult
	if err := json.Unmarshal(res.Data, &authRes); err != nil {
		t.Fatalf("unmarshal setup result: %v", err)
	}

	localRoot := filepath.Join(tmp, "local-pool")
	code, res = doReq(t, http.MethodPost, srv.URL+"/api/admin/storages", authRes.Token, map[string]any{
		"name":                "local-main",
		"driver":              "local",
		"status":              "active",
		"isDefault":           true,
		"priority":            10,
		"quotaBytes":          100 << 20,
		"uploadChunkBytes":    1 << 20,
		"uploadConcurrency":   2,
		"downloadConcurrency": 4,
		"deliveryPolicy":      "proxy_preferred",
		"verify":              true,
		"local": map[string]any{
			"rootDir":     localRoot,
			"atomicWrite": true,
		},
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("create local storage failed: status=%d err=%+v", code, res.Error)
	}

	if startWorker {
		workerCtx, workerCancel := context.WithCancel(context.Background())
		waitWorker := svc.StartCloudDownloadWorker(workerCtx)
		t.Cleanup(func() {
			workerCancel()
			waitWorker()
		})
	}

	return &cloudDownloadTestEnv{
		t:           t,
		tmpDir:      tmp,
		tempDir:     tempDir,
		db:          db,
		svc:         svc,
		srv:         srv,
		fetcher:     fetcher,
		adminToken:  authRes.Token,
		adminUserID: authRes.User.ID,
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func createCloudTask(t *testing.T, env *cloudDownloadTestEnv, token string, payload map[string]any) service.CloudDownloadTaskView {
	t.Helper()
	code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download", token, payload)
	if code != http.StatusOK || !res.OK {
		t.Fatalf("POST /api/cloud-download failed: status=%d err=%+v", code, res.Error)
	}
	var wrap struct {
		Task service.CloudDownloadTaskView `json:"task"`
	}
	if err := json.Unmarshal(res.Data, &wrap); err != nil {
		t.Fatalf("unmarshal create task response: %v", err)
	}
	return wrap.Task
}

func waitCloudTaskState(t *testing.T, env *cloudDownloadTestEnv, token, id, wantState string) service.CloudDownloadTaskView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastCode int
	var lastRes apiResult
	var lastView service.CloudDownloadTaskView

	for time.Now().Before(deadline) {
		code, res := doReq(t, http.MethodGet, env.srv.URL+"/api/cloud-download/"+id, token, nil)
		lastCode, lastRes = code, res
		if code == http.StatusOK && res.OK {
			var wrap struct {
				Task service.CloudDownloadTaskView `json:"task"`
			}
			if err := json.Unmarshal(res.Data, &wrap); err != nil {
				t.Fatalf("unmarshal get task %s: %v", id, err)
			}
			lastView = wrap.Task
			if wrap.Task.State == wantState {
				return wrap.Task
			}
			if (wrap.Task.State == store.CloudDownloadStateDone ||
				wrap.Task.State == store.CloudDownloadStateFailed ||
				wrap.Task.State == store.CloudDownloadStateCanceled) && wrap.Task.State != wantState {
				t.Fatalf("task %s reached terminal state %q, want %q (errorCode=%q error=%q, view=%+v)",
					id, wrap.Task.State, wantState, wrap.Task.ErrorCode, wrap.Task.Error, wrap.Task)
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for task %s to reach state %q; last status=%d res=%+v view=%+v",
		id, wantState, lastCode, lastRes, lastView)
	return service.CloudDownloadTaskView{}
}

func waitCloudTaskDone(t *testing.T, env *cloudDownloadTestEnv, token, id string) service.CloudDownloadTaskView {
	t.Helper()
	return waitCloudTaskState(t, env, token, id, store.CloudDownloadStateDone)
}

func uploadFileDirect(t *testing.T, env *cloudDownloadTestEnv, token, parentPath, fileName string, body []byte) store.UserNode {
	t.Helper()
	u := fmt.Sprintf("%s/api/fs/upload?parentPath=%s&fileName=%s",
		env.srv.URL, url.QueryEscape(parentPath), url.QueryEscape(fileName))
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var res apiResult
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatalf("decode upload response failed (%d): %v", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || !res.OK {
		t.Fatalf("upload %s/%s failed: status=%d err=%+v", parentPath, fileName, resp.StatusCode, res.Error)
	}
	var node store.UserNode
	if err := json.Unmarshal(res.Data, &node); err != nil {
		t.Fatalf("unmarshal upload node: %v", err)
	}
	return node
}

func downloadFilePlain(t *testing.T, env *cloudDownloadTestEnv, token, logicalPath string) []byte {
	t.Helper()
	code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/fs/download", token, map[string]any{
		"path":       logicalPath,
		"preferMode": "proxy_decrypt",
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("POST /api/fs/download %q failed: status=%d err=%+v", logicalPath, code, res.Error)
	}
	var plan struct {
		StreamURL string `json:"streamUrl"`
	}
	if err := json.Unmarshal(res.Data, &plan); err != nil {
		t.Fatalf("unmarshal delivery plan: %v", err)
	}
	if plan.StreamURL == "" {
		t.Fatalf("empty streamUrl for %q: %s", logicalPath, string(res.Data))
	}
	resp, err := http.Get(env.srv.URL + plan.StreamURL)
	if err != nil {
		t.Fatalf("GET stream %q failed: %v", plan.StreamURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET stream %q status=%d, want 200", plan.StreamURL, resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read stream %q: %v", plan.StreamURL, err)
	}
	return raw
}

func listFSNodes(t *testing.T, env *cloudDownloadTestEnv, token, dirPath string) []store.UserNode {
	t.Helper()
	code, res := doReq(t, http.MethodGet, env.srv.URL+"/api/fs/list?path="+url.QueryEscape(dirPath), token, nil)
	if code != http.StatusOK || !res.OK {
		t.Fatalf("GET /api/fs/list?path=%s failed: status=%d err=%+v", dirPath, code, res.Error)
	}
	var out struct {
		Path  string           `json:"path"`
		Items []store.UserNode `json:"items"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal fs list: %v", err)
	}
	return out.Items
}

func listCloudDownloads(t *testing.T, env *cloudDownloadTestEnv, token, query string) ([]service.CloudDownloadTaskView, int64) {
	t.Helper()
	endpoint := env.srv.URL + "/api/cloud-download"
	if query != "" {
		endpoint += "?" + query
	}
	code, res := doReq(t, http.MethodGet, endpoint, token, nil)
	if code != http.StatusOK || !res.OK {
		t.Fatalf("GET %s failed: status=%d err=%+v", endpoint, code, res.Error)
	}
	var out struct {
		Items []service.CloudDownloadTaskView `json:"items"`
		Total int64                           `json:"total"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal cloud download list: %v", err)
	}
	return out.Items, out.Total
}

func TestCloudDownloadHappyPath(t *testing.T) {
	payload := []byte("hello cloud")
	wantChecksum := sha256Hex(payload)
	rawURL := "http://files.example.test/report.pdf?token=secret"

	fetcher := &fakeCloudFetcher{
		fn: func(ctx context.Context, gotURL string) (*http.Response, error) {
			hdr := http.Header{
				"Content-Type":        {"application/pdf"},
				"Content-Disposition": {`attachment; filename="报告.pdf"`},
			}
			return newCloudResp(rawURL, http.StatusOK, hdr, payload, int64(len(payload))), nil
		},
	}
	env := newCloudDownloadTestEnv(t, fetcher)

	created := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":            rawURL,
		"parentPath":     "/",
		"conflictAction": "rename",
	})
	if created.State != store.CloudDownloadStateQueued {
		t.Fatalf("created state = %q, want %q", created.State, store.CloudDownloadStateQueued)
	}
	if !strings.Contains(created.URL, "?<redacted>") || strings.Contains(created.URL, "token=secret") {
		t.Fatalf("created url not properly redacted: %q", created.URL)
	}

	done := waitCloudTaskDone(t, env, env.adminToken, created.ID)
	if done.FileName != "报告.pdf" {
		t.Fatalf("fileName = %q, want %q", done.FileName, "报告.pdf")
	}
	if done.ResultPath != "/报告.pdf" {
		t.Fatalf("resultPath = %q, want %q", done.ResultPath, "/报告.pdf")
	}
	if done.Checksum != wantChecksum {
		t.Fatalf("checksum = %q, want %q", done.Checksum, wantChecksum)
	}
	if done.DownloadedBytes != 11 || done.TotalBytes != 11 {
		t.Fatalf("bytes = %d/%d, want 11/11", done.DownloadedBytes, done.TotalBytes)
	}
	if done.ErrorCode != "" || done.Error != "" {
		t.Fatalf("unexpected error fields: code=%q msg=%q", done.ErrorCode, done.Error)
	}
	if done.Node == nil {
		t.Fatal("expected non-nil node on completed task")
	}
	if done.Node.LogicalPath != "/报告.pdf" || done.Node.SizePlain != 11 {
		t.Fatalf("unexpected node: %+v", done.Node)
	}
	if done.ContentType != "application/pdf" {
		t.Fatalf("contentType = %q, want application/pdf", done.ContentType)
	}
	if done.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", done.Attempts)
	}
	if strings.Contains(done.FinalURL, "token=secret") {
		t.Fatalf("finalUrl leaked query secret: %q", done.FinalURL)
	}

	nodes := listFSNodes(t, env, env.adminToken, "/")
	foundNode := false
	for _, n := range nodes {
		if n.Name == "报告.pdf" && n.LogicalPath == "/报告.pdf" {
			foundNode = true
			break
		}
	}
	if !foundNode {
		t.Fatalf("expected /报告.pdf in fs list, got %+v", nodes)
	}

	gotBytes := downloadFilePlain(t, env, env.adminToken, "/报告.pdf")
	if !bytes.Equal(gotBytes, payload) {
		t.Fatalf("downloaded file content = %q, want %q", string(gotBytes), string(payload))
	}
	dbFile, err := env.db.GetFile(context.Background(), wantChecksum)
	if err != nil {
		t.Fatalf("GetFile(%s): %v", wantChecksum, err)
	}
	if dbFile.SizePlain != 11 {
		t.Fatalf("db file size_plain = %d, want 11", dbFile.SizePlain)
	}

	entries, err := os.ReadDir(env.tempDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("ReadDir(%s): %v", env.tempDir, err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "cdl-") {
			t.Fatalf("found leftover cloud download temp file: %s", ent.Name())
		}
	}

	items, total := listCloudDownloads(t, env, env.adminToken, "")
	if total < 1 {
		t.Fatalf("list total = %d, want >= 1", total)
	}
	foundTask := false
	for _, it := range items {
		if it.ID == created.ID {
			foundTask = true
			break
		}
	}
	if !foundTask {
		t.Fatalf("created task %s not found in list: %+v", created.ID, items)
	}
}

func TestCloudDownloadNamingAndValidation(t *testing.T) {
	fetcher := &fakeCloudFetcher{}
	env := newCloudDownloadTestEnv(t, fetcher)

	// 1. Chunked unknown length (-1), empty Content-Disposition, URL-encoded Chinese filename
	chunkedURL := "http://files.example.test/%E6%96%87%E4%BB%B6.txt?x=1"
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, []byte("abcdef"), -1), nil
	})
	t1 := createCloudTask(t, env, env.adminToken, map[string]any{"url": chunkedURL})
	done1 := waitCloudTaskDone(t, env, env.adminToken, t1.ID)
	if done1.FileName != "文件.txt" {
		t.Fatalf("chunked fileName = %q, want %q", done1.FileName, "文件.txt")
	}
	if done1.TotalBytes != 6 || done1.DownloadedBytes != 6 {
		t.Fatalf("chunked bytes = %d/%d, want 6/6", done1.DownloadedBytes, done1.TotalBytes)
	}

	// 2. Root URL with image/png Content-Type and no Content-Disposition -> download.png
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"image/png"}}, []byte("pngdata"), 7), nil
	})
	t2 := createCloudTask(t, env, env.adminToken, map[string]any{"url": "http://files.example.test/"})
	done2 := waitCloudTaskDone(t, env, env.adminToken, t2.ID)
	if done2.FileName != "download.png" {
		t.Fatalf("fallback png fileName = %q, want %q", done2.FileName, "download.png")
	}

	// 3. Explicit fileName overrides Content-Disposition and URL
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		hdr := http.Header{
			"Content-Type":        {"application/octet-stream"},
			"Content-Disposition": {`attachment; filename="ignored.txt"`},
		}
		return newCloudResp(rawURL, http.StatusOK, hdr, []byte("custom"), 6), nil
	})
	t3 := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":      "http://files.example.test/other.txt",
		"fileName": "自定义.bin",
	})
	done3 := waitCloudTaskDone(t, env, env.adminToken, t3.ID)
	if done3.ResultPath != "/自定义.bin" || done3.FileName != "自定义.bin" {
		t.Fatalf("explicit fileName got path=%q name=%q, want /自定义.bin", done3.ResultPath, done3.FileName)
	}

	// 4. Synchronous validation errors -> 400 bad_request and no new DB tasks
	_, totalBefore := listCloudDownloads(t, env, env.adminToken, "")

	badPayloads := []struct {
		name    string
		payload map[string]any
	}{
		{"fileName traversal", map[string]any{"url": "http://files.example.test/a", "fileName": "../x"}},
		{"fileName slash", map[string]any{"url": "http://files.example.test/a", "fileName": "a/b"}},
		{"ftp scheme", map[string]any{"url": "ftp://files.example.test/a"}},
		{"file scheme", map[string]any{"url": "file:///etc/passwd"}},
		{"loopback ipv4", map[string]any{"url": "http://127.0.0.1/a"}},
		{"loopback ipv6", map[string]any{"url": "http://[::1]/a"}},
		{"metadata ip", map[string]any{"url": "http://169.254.169.254/latest/meta-data/"}},
		{"localhost", map[string]any{"url": "http://localhost/a"}},
		{"bad conflictAction", map[string]any{"url": "http://files.example.test/a", "conflictAction": "bad"}},
		{"bad parentPath", map[string]any{"url": "http://files.example.test/a", "parentPath": "../x"}},
		{"empty url", map[string]any{"url": ""}},
	}
	for _, tc := range badPayloads {
		code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download", env.adminToken, tc.payload)
		if code != http.StatusBadRequest || res.OK || res.Error == nil || res.Error.Code != "bad_request" {
			t.Fatalf("case %q: expected 400 bad_request, got status=%d res=%+v", tc.name, code, res)
		}
	}

	_, totalAfter := listCloudDownloads(t, env, env.adminToken, "")
	if totalAfter != totalBefore {
		t.Fatalf("invalid create requests created DB tasks: before=%d after=%d", totalBefore, totalAfter)
	}

	// 5. Invalid list query parameters
	for _, qs := range []string{"status=bogus", "offset=-1", "offset=abc"} {
		code, res := doReq(t, http.MethodGet, env.srv.URL+"/api/cloud-download?"+qs, env.adminToken, nil)
		if code != http.StatusBadRequest || res.OK || res.Error == nil || res.Error.Code != "bad_request" {
			t.Fatalf("GET /api/cloud-download?%s: expected 400 bad_request, got status=%d res=%+v", qs, code, res)
		}
	}
}

func TestCloudDownloadFilenameSanitization(t *testing.T) {
	fetcher := &fakeCloudFetcher{}
	env := newCloudDownloadTestEnv(t, fetcher)

	// Pre-create /docs directory for parentPath traversal isolation test.
	code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/fs/mkdir", env.adminToken, map[string]any{"path": "/docs"})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("mkdir /docs failed: status=%d err=%+v", code, res.Error)
	}

	longChinese := strings.Repeat("汉", 120) + ".txt"

	assertSafeFileName := func(t *testing.T, parentPath string, done service.CloudDownloadTaskView) {
		t.Helper()
		if done.FileName == "" {
			t.Fatalf("empty fileName in task %+v", done)
		}
		if strings.ContainsAny(done.FileName, `/\`) {
			t.Fatalf("fileName contains slash/backslash: %q", done.FileName)
		}
		for _, r := range done.FileName {
			if r < 0x20 || r == 0x7f {
				t.Fatalf("fileName contains control char %U: %q", r, done.FileName)
			}
		}
		if _, err := vpath.ValidateName(done.FileName); err != nil {
			t.Fatalf("vpath.ValidateName(%q) failed: %v", done.FileName, err)
		}
		if vpath.Parent(done.ResultPath) != parentPath {
			t.Fatalf("resultPath %q is not direct child of %q", done.ResultPath, parentPath)
		}
		if done.Node == nil || done.Node.ParentPath != parentPath || done.Node.LogicalPath != done.ResultPath {
			t.Fatalf("unexpected node placement for parent %q: %+v", parentPath, done.Node)
		}
	}

	runCase := func(name, parentPath, reqURL, cd, contentType string, check func(t *testing.T, done service.CloudDownloadTaskView)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			body := []byte("payload-" + name)
			fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
				hdr := http.Header{"Content-Type": {contentType}}
				if cd != "" {
					hdr.Set("Content-Disposition", cd)
				}
				return newCloudResp(rawURL, http.StatusOK, hdr, body, int64(len(body))), nil
			})
			created := createCloudTask(t, env, env.adminToken, map[string]any{
				"url":            reqURL,
				"parentPath":     parentPath,
				"conflictAction": "rename",
			})
			done := waitCloudTaskDone(t, env, env.adminToken, created.ID)
			assertSafeFileName(t, parentPath, done)
			check(t, done)
		})
	}

	runCase("posix and backslash traversal", "/", "http://files.example.test/raw",
		`attachment; filename="../../evil\\x.txt"`, "text/plain",
		func(t *testing.T, done service.CloudDownloadTaskView) {
			if done.FileName != "x.txt" || done.ResultPath != "/x.txt" {
				t.Fatalf("got name=%q path=%q, want x.txt /x.txt", done.FileName, done.ResultPath)
			}
		},
	)

	runCase("windows backslash traversal", "/", "http://files.example.test/raw",
		`attachment; filename="..\\..\\a.txt"`, "text/plain",
		func(t *testing.T, done service.CloudDownloadTaskView) {
			if done.FileName != "a.txt" || done.ResultPath != "/a.txt" {
				t.Fatalf("got name=%q path=%q, want a.txt /a.txt", done.FileName, done.ResultPath)
			}
		},
	)

	runCase("control chars stripped", "/", "http://files.example.test/raw",
		`attachment; filename*=UTF-8''ctrl%0D%0Aname.txt`, "text/plain",
		func(t *testing.T, done service.CloudDownloadTaskView) {
			if done.FileName != "ctrlname.txt" || done.ResultPath != "/ctrlname.txt" {
				t.Fatalf("got name=%q path=%q, want ctrlname.txt /ctrlname.txt", done.FileName, done.ResultPath)
			}
		},
	)

	runCase("single dot fallback", "/", "http://files.example.test/",
		`attachment; filename="."`, "text/plain",
		func(t *testing.T, done service.CloudDownloadTaskView) {
			if done.FileName != "download.txt" || done.ResultPath != "/download.txt" {
				t.Fatalf("got name=%q path=%q, want download.txt /download.txt", done.FileName, done.ResultPath)
			}
		},
	)

	runCase("double dot fallback", "/", "http://files.example.test/fallback-doc.pdf",
		`attachment; filename=".."`, "application/pdf",
		func(t *testing.T, done service.CloudDownloadTaskView) {
			if done.FileName != "fallback-doc.pdf" || done.ResultPath != "/fallback-doc.pdf" {
				t.Fatalf("got name=%q path=%q, want fallback-doc.pdf /fallback-doc.pdf", done.FileName, done.ResultPath)
			}
		},
	)

	runCase("overlong chinese name", "/", "http://files.example.test/raw",
		fmt.Sprintf(`attachment; filename="%s"`, longChinese), "text/plain",
		func(t *testing.T, done service.CloudDownloadTaskView) {
			if len(done.FileName) > vpath.MaxNameBytes {
				t.Fatalf("fileName byte length %d > %d", len(done.FileName), vpath.MaxNameBytes)
			}
			if !strings.HasSuffix(done.FileName, ".txt") {
				t.Fatalf("expected .txt suffix, got %q", done.FileName)
			}
			if !utf8.ValidString(done.FileName) {
				t.Fatalf("fileName is not valid UTF-8: %q", done.FileName)
			}
		},
	)

	runCase("reserved __xph prefix", "/", "http://files.example.test/raw",
		`attachment; filename="__xph_meta"`, "application/octet-stream",
		func(t *testing.T, done service.CloudDownloadTaskView) {
			if strings.HasPrefix(strings.ToLower(done.FileName), "__xph") {
				t.Fatalf("reserved prefix not sanitized: %q", done.FileName)
			}
			if done.FileName != "file___xph_meta" || done.ResultPath != "/file___xph_meta" {
				t.Fatalf("got name=%q path=%q, want file___xph_meta /file___xph_meta", done.FileName, done.ResultPath)
			}
		},
	)

	runCase("subdir traversal stays under parentPath", "/docs", "http://files.example.test/raw",
		`attachment; filename="../../escape.txt"`, "text/plain",
		func(t *testing.T, done service.CloudDownloadTaskView) {
			if done.FileName != "escape.txt" || done.ResultPath != "/docs/escape.txt" {
				t.Fatalf("got name=%q path=%q, want escape.txt /docs/escape.txt", done.FileName, done.ResultPath)
			}
		},
	)
}

func TestCloudDownloadConflictActions(t *testing.T) {
	fetcher := &fakeCloudFetcher{}
	env := newCloudDownloadTestEnv(t, fetcher)

	oldBody := []byte("old-content!") // 12 bytes
	uploadFileDirect(t, env, env.adminToken, "/", "same.txt", oldBody)

	// 1. rename -> /same (1).txt, /same.txt remains unchanged
	body1 := []byte("new-content-1")
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, body1, int64(len(body1))), nil
	})
	tRename := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":            "http://files.example.test/one",
		"parentPath":     "/",
		"fileName":       "same.txt",
		"conflictAction": "rename",
	})
	doneRename := waitCloudTaskDone(t, env, env.adminToken, tRename.ID)
	if doneRename.ResultPath != "/same (1).txt" {
		t.Fatalf("rename resultPath = %q, want %q", doneRename.ResultPath, "/same (1).txt")
	}
	if gotOld := downloadFilePlain(t, env, env.adminToken, "/same.txt"); !bytes.Equal(gotOld, oldBody) {
		t.Fatalf("/same.txt changed after rename: got %q, want %q", string(gotOld), string(oldBody))
	}
	nodesAfterRename := listFSNodes(t, env, env.adminToken, "/")
	if len(nodesAfterRename) != 2 {
		t.Fatalf("expected 2 files after rename, got %d: %+v", len(nodesAfterRename), nodesAfterRename)
	}

	// 2. overwrite -> /same.txt replaced with new-content-2
	body2 := []byte("new-content-2")
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, body2, int64(len(body2))), nil
	})
	tOverwrite := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":            "http://files.example.test/two",
		"parentPath":     "/",
		"fileName":       "same.txt",
		"conflictAction": "overwrite",
	})
	doneOverwrite := waitCloudTaskDone(t, env, env.adminToken, tOverwrite.ID)
	if doneOverwrite.ResultPath != "/same.txt" {
		t.Fatalf("overwrite resultPath = %q, want /same.txt", doneOverwrite.ResultPath)
	}
	if doneOverwrite.Node == nil || doneOverwrite.Node.SizePlain != int64(len(body2)) {
		t.Fatalf("overwrite node = %+v, want size %d", doneOverwrite.Node, len(body2))
	}
	if doneOverwrite.Checksum != sha256Hex(body2) {
		t.Fatalf("overwrite checksum = %q, want %q", doneOverwrite.Checksum, sha256Hex(body2))
	}
	nodesAfterOverwrite := listFSNodes(t, env, env.adminToken, "/")
	sameCount := 0
	for _, n := range nodesAfterOverwrite {
		if n.Name == "same.txt" {
			sameCount++
			if n.SizePlain != int64(len(body2)) {
				t.Fatalf("listed same.txt size = %d, want %d", n.SizePlain, len(body2))
			}
		}
	}
	if sameCount != 1 {
		t.Fatalf("expected exactly 1 same.txt in /, got %d: %+v", sameCount, nodesAfterOverwrite)
	}
	if gotOverwritten := downloadFilePlain(t, env, env.adminToken, "/same.txt"); !bytes.Equal(gotOverwritten, body2) {
		t.Fatalf("/same.txt content = %q, want %q", string(gotOverwritten), string(body2))
	}

	// 3. skip -> failed with conflict, /same.txt unchanged, no extra files
	body3 := []byte("new-content-3")
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, body3, int64(len(body3))), nil
	})
	tSkip := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":            "http://files.example.test/three",
		"parentPath":     "/",
		"fileName":       "same.txt",
		"conflictAction": "skip",
	})
	failedSkip := waitCloudTaskState(t, env, env.adminToken, tSkip.ID, store.CloudDownloadStateFailed)
	if failedSkip.ErrorCode != "conflict" || failedSkip.Error != "目标目录已存在同名文件" {
		t.Fatalf("skip failed fields: code=%q msg=%q, want conflict / 目标目录已存在同名文件", failedSkip.ErrorCode, failedSkip.Error)
	}
	if gotAfterSkip := downloadFilePlain(t, env, env.adminToken, "/same.txt"); !bytes.Equal(gotAfterSkip, body2) {
		t.Fatalf("/same.txt changed after skip: got %q, want %q", string(gotAfterSkip), string(body2))
	}
	nodesAfterSkip := listFSNodes(t, env, env.adminToken, "/")
	if len(nodesAfterSkip) != len(nodesAfterOverwrite) {
		t.Fatalf("skip created extra files: before=%d after=%d", len(nodesAfterOverwrite), len(nodesAfterSkip))
	}
}

func TestCloudDownloadDedup(t *testing.T) {
	payload := []byte("dedup-payload")
	wantChecksum := sha256Hex(payload)

	fetcher := &fakeCloudFetcher{
		fn: func(ctx context.Context, rawURL string) (*http.Response, error) {
			return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, payload, int64(len(payload))), nil
		},
	}
	env := newCloudDownloadTestEnv(t, fetcher)

	nodeA := uploadFileDirect(t, env, env.adminToken, "/", "a.txt", payload)
	if nodeA.FileChecksum != wantChecksum {
		t.Fatalf("uploaded /a.txt checksum = %q, want %q", nodeA.FileChecksum, wantChecksum)
	}

	task := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":        "http://files.example.test/b.txt",
		"parentPath": "/",
		"fileName":   "b.txt",
	})
	done := waitCloudTaskDone(t, env, env.adminToken, task.ID)
	if done.ResultPath != "/b.txt" {
		t.Fatalf("resultPath = %q, want /b.txt", done.ResultPath)
	}
	if done.Checksum != wantChecksum {
		t.Fatalf("checksum = %q, want %q", done.Checksum, wantChecksum)
	}

	var fileRows int
	if err := env.db.R().QueryRowContext(context.Background(), `SELECT COUNT(1) FROM files WHERE checksum = ?`, wantChecksum).Scan(&fileRows); err != nil {
		t.Fatalf("query files count: %v", err)
	}
	if fileRows != 1 {
		t.Fatalf("files row count for checksum %s = %d, want 1", wantChecksum, fileRows)
	}
	f, err := env.db.GetFile(context.Background(), wantChecksum)
	if err != nil {
		t.Fatalf("GetFile(%s): %v", wantChecksum, err)
	}
	if f.RefCount != 2 {
		t.Fatalf("ref_count = %d, want 2", f.RefCount)
	}
}

func TestCloudDownloadDisabledFile(t *testing.T) {
	payload := []byte("disabled-payload")
	wantChecksum := sha256Hex(payload)

	fetcher := &fakeCloudFetcher{
		fn: func(ctx context.Context, rawURL string) (*http.Response, error) {
			return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, payload, int64(len(payload))), nil
		},
	}
	env := newCloudDownloadTestEnv(t, fetcher)

	node := uploadFileDirect(t, env, env.adminToken, "/", "orig.txt", payload)
	if node.FileChecksum != wantChecksum {
		t.Fatalf("uploaded checksum = %q, want %q", node.FileChecksum, wantChecksum)
	}

	code, res := doReq(t, http.MethodPatch, env.srv.URL+"/api/admin/files/"+wantChecksum+"/status", env.adminToken, map[string]any{
		"status": store.FileDisabled,
		"reason": "test disabled",
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("disable file failed: status=%d err=%+v", code, res.Error)
	}
	f, err := env.db.GetFile(context.Background(), wantChecksum)
	if err != nil {
		t.Fatalf("GetFile(%s): %v", wantChecksum, err)
	}
	if f.Status != store.FileDisabled {
		t.Fatalf("file status = %v, want FileDisabled", f.Status)
	}

	task := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":        "http://files.example.test/c.txt",
		"parentPath": "/",
		"fileName":   "c.txt",
	})
	failed := waitCloudTaskState(t, env, env.adminToken, task.ID, store.CloudDownloadStateFailed)
	if failed.ErrorCode != "file_disabled" || failed.Error != "该文件已被系统禁用" {
		t.Fatalf("disabled file task got code=%q msg=%q, want file_disabled / 该文件已被系统禁用", failed.ErrorCode, failed.Error)
	}

	statCode, _ := doReq(t, http.MethodGet, env.srv.URL+"/api/fs/stat?path=%2Fc.txt", env.adminToken, nil)
	if statCode != http.StatusNotFound {
		t.Fatalf("expected /c.txt not created (404), got %d", statCode)
	}
}

// --- Phase B2 helpers ---

func doReqRaw(t *testing.T, method, rawURL, token string, body any) (int, []byte, apiResult) {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, rawURL, r)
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
	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s read response failed: %v", method, rawURL, err)
	}
	var out apiResult
	if err := json.Unmarshal(rawBody, &out); err != nil {
		t.Fatalf("%s %s decode json failed (%d): %v; raw=%s", method, rawURL, resp.StatusCode, err, string(rawBody))
	}
	return resp.StatusCode, rawBody, out
}

func assertNoCloudTempFiles(t *testing.T, tempDir string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		entries, err := os.ReadDir(tempDir)
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("ReadDir(%s): %v", tempDir, err)
		}
		var leftover []string
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), "cdl-") {
				leftover = append(leftover, ent.Name())
			}
		}
		if len(leftover) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("found leftover cloud download temp files in %s: %v", tempDir, leftover)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func upsertGroup(t *testing.T, env *cloudDownloadTestEnv, name, displayName string, perms int64, priority int, quotas map[string]int64) {
	t.Helper()
	payload := map[string]any{
		"displayName": displayName,
		"permissions": perms,
		"priority":    priority,
	}
	if quotas != nil {
		payload["quotas"] = quotas
	}
	code, res := doReq(t, http.MethodPut, env.srv.URL+"/api/admin/groups/"+name, env.adminToken, payload)
	if code != http.StatusOK || !res.OK {
		t.Fatalf("PUT /api/admin/groups/%s failed: status=%d err=%+v", name, code, res.Error)
	}
}

func createUserAndLogin(t *testing.T, env *cloudDownloadTestEnv, account, groupName string) (int64, string) {
	t.Helper()
	password := "Password123!"
	code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/admin/users", env.adminToken, map[string]any{
		"account":     account,
		"password":    password,
		"displayName": account,
		"groupName":   groupName,
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("create user %s failed: status=%d err=%+v", account, code, res.Error)
	}
	var created store.User
	if err := json.Unmarshal(res.Data, &created); err != nil {
		t.Fatalf("unmarshal created user %s: %v", account, err)
	}
	code, res = doReq(t, http.MethodPost, env.srv.URL+"/api/auth/login", "", map[string]any{
		"account":  account,
		"password": password,
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("login user %s failed: status=%d err=%+v", account, code, res.Error)
	}
	var loginRes service.AuthSessionResult
	if err := json.Unmarshal(res.Data, &loginRes); err != nil {
		t.Fatalf("unmarshal login result for %s: %v", account, err)
	}
	return created.ID, loginRes.Token
}

func createAPIKeyForTest(t *testing.T, env *cloudDownloadTestEnv, token, name string, scopes []string, workspace string) string {
	t.Helper()
	payload := map[string]any{
		"name":   name,
		"scopes": scopes,
	}
	if workspace != "" {
		payload["workspace"] = workspace
	}
	code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/api-keys", token, payload)
	if code != http.StatusOK || !res.OK {
		t.Fatalf("create api key %s failed: status=%d err=%+v", name, code, res.Error)
	}
	var out struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal api key %s: %v", name, err)
	}
	if out.Key == "" {
		t.Fatalf("empty api key returned for %s", name)
	}
	return out.Key
}

func getCloudTask(t *testing.T, env *cloudDownloadTestEnv, token, id string) service.CloudDownloadTaskView {
	t.Helper()
	code, res := doReq(t, http.MethodGet, env.srv.URL+"/api/cloud-download/"+id, token, nil)
	if code != http.StatusOK || !res.OK {
		t.Fatalf("GET /api/cloud-download/%s failed: status=%d err=%+v", id, code, res.Error)
	}
	var wrap struct {
		Task service.CloudDownloadTaskView `json:"task"`
	}
	if err := json.Unmarshal(res.Data, &wrap); err != nil {
		t.Fatalf("unmarshal task %s: %v", id, err)
	}
	return wrap.Task
}

func newCloudRespWithBody(finalURL string, status int, header http.Header, body io.ReadCloser, contentLength int64) *http.Response {
	if header == nil {
		header = make(http.Header)
	}
	parsedURL, _ := url.Parse(finalURL)
	statusText := http.StatusText(status)
	if statusText == "" {
		statusText = "Status"
	}
	return &http.Response{
		StatusCode:    status,
		Status:        fmt.Sprintf("%d %s", status, statusText),
		Header:        header.Clone(),
		Body:          body,
		ContentLength: contentLength,
		Request: &http.Request{
			Method: http.MethodGet,
			URL:    parsedURL,
		},
	}
}

type countingBody struct {
	data      []byte
	offset    int
	readCalls atomic.Int64
	readBytes atomic.Int64
}

func (c *countingBody) Read(p []byte) (int, error) {
	c.readCalls.Add(1)
	if c.offset >= len(c.data) {
		return 0, io.EOF
	}
	n := copy(p, c.data[c.offset:])
	c.offset += n
	c.readBytes.Add(int64(n))
	return n, nil
}

func (c *countingBody) Close() error { return nil }

type errAfterBytesBody struct {
	prefix []byte
	sent   bool
	err    error
}

func (e *errAfterBytesBody) Read(p []byte) (int, error) {
	if !e.sent {
		e.sent = true
		n := copy(p, e.prefix)
		return n, nil
	}
	return 0, e.err
}

func (e *errAfterBytesBody) Close() error { return nil }

type blockingBody struct {
	ctx           context.Context
	firstChunk    []byte
	restChunk     []byte
	release       <-chan struct{}
	holdAfterDrop <-chan struct{} // optional gate to simulate late-exiting worker even after Close/ctx cancel

	onFirstRead func()
	onClosed    func()
	onReadExit  func()

	mu        sync.Mutex
	stage     int // 0=initial, 1=blocked, 2=rest, 3=done
	closedCh  chan struct{}
	closeOnce sync.Once
	exitOnce  sync.Once
}

func newBlockingBody(ctx context.Context, firstChunk, restChunk []byte, release <-chan struct{}) *blockingBody {
	return &blockingBody{
		ctx:        ctx,
		firstChunk: firstChunk,
		restChunk:  restChunk,
		release:    release,
		closedCh:   make(chan struct{}),
	}
}

func (b *blockingBody) markExit() {
	b.exitOnce.Do(func() {
		if b.onReadExit != nil {
			b.onReadExit()
		}
	})
}

func (b *blockingBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	stage := b.stage
	b.mu.Unlock()

	if stage == 0 {
		b.mu.Lock()
		b.stage = 1
		b.mu.Unlock()
		n := copy(p, b.firstChunk)
		if b.onFirstRead != nil {
			b.onFirstRead()
		}
		return n, nil
	}

	if stage == 1 {
		select {
		case <-b.release:
			b.mu.Lock()
			b.stage = 2
			b.mu.Unlock()
		case <-b.closedCh:
			if b.holdAfterDrop != nil {
				<-b.holdAfterDrop
			}
			b.markExit()
			return 0, errors.New("blockingBody closed")
		case <-b.ctx.Done():
			if b.holdAfterDrop != nil {
				<-b.holdAfterDrop
			}
			b.markExit()
			return 0, b.ctx.Err()
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stage == 2 {
		b.stage = 3
		if len(b.restChunk) > 0 {
			n := copy(p, b.restChunk)
			return n, nil
		}
	}
	b.markExit()
	return 0, io.EOF
}

func (b *blockingBody) Close() error {
	b.closeOnce.Do(func() {
		close(b.closedCh)
		if b.onClosed != nil {
			b.onClosed()
		}
	})
	return nil
}

// g) Size limit & storage quota (including BypassQuota)
func TestCloudDownloadSizeLimitAndQuota(t *testing.T) {
	ctx := context.Background()
	fetcher := &fakeCloudFetcher{}
	env := newCloudDownloadTestEnv(t, fetcher)

	// 1. Set single-file upload size limit to 100 bytes
	if err := env.svc.Settings.Set(ctx, settings.KeyUploadMaxFileBytes, "100", 0); err != nil {
		t.Fatalf("set KeyUploadMaxFileBytes=100: %v", err)
	}

	// 1a. Known Content-Length=200 with counting reader -> rejected before reading body
	cb := &countingBody{data: bytes.Repeat([]byte("A"), 200)}
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudRespWithBody(rawURL, http.StatusOK, http.Header{"Content-Type": {"application/octet-stream"}}, cb, 200), nil
	})
	tKnown := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":        "http://files.example.test/too-big-known.bin",
		"parentPath": "/",
		"fileName":   "too-big-known.bin",
	})
	failedKnown := waitCloudTaskState(t, env, env.adminToken, tKnown.ID, store.CloudDownloadStateFailed)
	if failedKnown.ErrorCode != "size_limit_exceeded" || failedKnown.Error != "文件超过云下载大小上限" {
		t.Fatalf("known oversize got code=%q msg=%q, want size_limit_exceeded / 文件超过云下载大小上限", failedKnown.ErrorCode, failedKnown.Error)
	}
	if cb.readCalls.Load() != 0 || cb.readBytes.Load() != 0 {
		t.Fatalf("expected body not to be read on known oversize, got calls=%d bytes=%d", cb.readCalls.Load(), cb.readBytes.Load())
	}
	if nodes := listFSNodes(t, env, env.adminToken, "/"); len(nodes) != 0 {
		t.Fatalf("expected no nodes created on known oversize, got %+v", nodes)
	}

	// 1b. Unknown ContentLength=-1 with 200-byte body -> size_limit_exceeded, no node, no cdl-* temp file
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"application/octet-stream"}}, bytes.Repeat([]byte("B"), 200), -1), nil
	})
	tChunked := createCloudTask(t, env, env.adminToken, map[string]any{
		"url":        "http://files.example.test/too-big-chunked.bin",
		"parentPath": "/",
		"fileName":   "too-big-chunked.bin",
	})
	failedChunked := waitCloudTaskState(t, env, env.adminToken, tChunked.ID, store.CloudDownloadStateFailed)
	if failedChunked.ErrorCode != "size_limit_exceeded" || failedChunked.Error != "文件超过云下载大小上限" {
		t.Fatalf("chunked oversize got code=%q msg=%q, want size_limit_exceeded / 文件超过云下载大小上限", failedChunked.ErrorCode, failedChunked.Error)
	}
	if nodes := listFSNodes(t, env, env.adminToken, "/"); len(nodes) != 0 {
		t.Fatalf("expected no nodes created on chunked oversize, got %+v", nodes)
	}
	assertNoCloudTempFiles(t, env.tempDir)

	// 2. Restore single-file size limit to unlimited, test user group storage quota = 5 bytes
	if err := env.svc.Settings.Set(ctx, settings.KeyUploadMaxFileBytes, settings.Unlimited, 0); err != nil {
		t.Fatalf("restore KeyUploadMaxFileBytes=unlimited: %v", err)
	}

	upsertGroup(t, env, "quota_tiny", "Quota Tiny", perm.Of(perm.Upload, perm.Download, perm.ManageOwnNodes), 100, map[string]int64{
		"storage": 5,
	})
	upsertGroup(t, env, "quota_bypass", "Quota Bypass", perm.Of(perm.Upload, perm.Download, perm.ManageOwnNodes, perm.BypassQuota), 200, map[string]int64{
		"storage": 5,
	})
	quotaUserID, quotaTok := createUserAndLogin(t, env, "quotauser", "quota_tiny")

	tenBytes := []byte("0123456789")

	// 2a. Known Content-Length=10 -> quota_exceeded
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, tenBytes, 10), nil
	})
	tQuotaKnown := createCloudTask(t, env, quotaTok, map[string]any{
		"url":        "http://files.example.test/q1.txt",
		"parentPath": "/",
		"fileName":   "q1.txt",
	})
	failedQK := waitCloudTaskState(t, env, quotaTok, tQuotaKnown.ID, store.CloudDownloadStateFailed)
	if failedQK.ErrorCode != "quota_exceeded" || failedQK.Error != "存储空间配额不足" {
		t.Fatalf("known quota_exceeded got code=%q msg=%q", failedQK.ErrorCode, failedQK.Error)
	}
	if nodes := listFSNodes(t, env, quotaTok, "/"); len(nodes) != 0 {
		t.Fatalf("expected no nodes after known quota_exceeded, got %+v", nodes)
	}

	// 2b. Unknown ContentLength=-1, 10-byte body -> quota_exceeded
	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, tenBytes, -1), nil
	})
	tQuotaUnknown := createCloudTask(t, env, quotaTok, map[string]any{
		"url":        "http://files.example.test/q2.txt",
		"parentPath": "/",
		"fileName":   "q2.txt",
	})
	failedQU := waitCloudTaskState(t, env, quotaTok, tQuotaUnknown.ID, store.CloudDownloadStateFailed)
	if failedQU.ErrorCode != "quota_exceeded" || failedQU.Error != "存储空间配额不足" {
		t.Fatalf("unknown-length quota_exceeded got code=%q msg=%q", failedQU.ErrorCode, failedQU.Error)
	}
	if nodes := listFSNodes(t, env, quotaTok, "/"); len(nodes) != 0 {
		t.Fatalf("expected no nodes after unknown-length quota_exceeded, got %+v", nodes)
	}
	assertNoCloudTempFiles(t, env.tempDir)

	// 2c. Move user to group with BypassQuota + Upload -> same 10-byte request succeeds
	code, res := doReq(t, http.MethodPatch, env.srv.URL+"/api/admin/users/"+strconv.FormatInt(quotaUserID, 10), env.adminToken, map[string]any{
		"groupName": "quota_bypass",
	})
	if code != http.StatusOK || !res.OK {
		t.Fatalf("move user to quota_bypass failed: status=%d err=%+v", code, res.Error)
	}
	tBypass := createCloudTask(t, env, quotaTok, map[string]any{
		"url":        "http://files.example.test/q3.txt",
		"parentPath": "/",
		"fileName":   "q3.txt",
	})
	doneBypass := waitCloudTaskDone(t, env, quotaTok, tBypass.ID)
	if doneBypass.ResultPath != "/q3.txt" || doneBypass.DownloadedBytes != 10 {
		t.Fatalf("bypass quota task unexpected result: %+v", doneBypass)
	}
	if got := downloadFilePlain(t, env, quotaTok, "/q3.txt"); !bytes.Equal(got, tenBytes) {
		t.Fatalf("bypass quota file content = %q, want %q", string(got), string(tenBytes))
	}
}

// h) Timeout / network / SSRF error classification and error message redaction
func TestCloudDownloadErrorClassificationAndRedaction(t *testing.T) {
	fetcher := &fakeCloudFetcher{}
	env := newCloudDownloadTestEnv(t, fetcher)

	cases := []struct {
		name           string
		fetchFn        func(ctx context.Context, rawURL string) (*http.Response, error)
		wantCode       string
		wantMsg        string
		forbiddenTexts []string
	}{
		{
			name: "dial error redacted",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return nil, fmt.Errorf("dial tcp 10.0.0.5:8080: secret-upstream-body")
			},
			wantCode:       "network_error",
			wantMsg:        "无法连接下载地址或连接中断",
			forbiddenTexts: []string{"10.0.0.5", "secret-upstream-body", "dial tcp"},
		},
		{
			name: "blocked ip redacted",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return nil, fmt.Errorf("%w: blocked 127.0.0.1", safenet.ErrBlockedIP)
			},
			wantCode:       "ssrf_blocked",
			wantMsg:        "下载链接指向不被允许的网络地址",
			forbiddenTexts: []string{"127.0.0.1"},
		},
		{
			name: "blocked host",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return nil, fmt.Errorf("%w: host blocked", safenet.ErrBlockedHost)
			},
			wantCode: "ssrf_blocked",
			wantMsg:  "下载链接指向不被允许的网络地址",
		},
		{
			name: "protocol downgrade",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return nil, fmt.Errorf("%w: https to http", safenet.ErrProtocolDowngrade)
			},
			wantCode: "protocol_downgrade",
			wantMsg:  "重定向不允许从 https 降级到 http",
		},
		{
			name: "too many redirects",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return nil, fmt.Errorf("%w: too many", safenet.ErrTooManyRedirects)
			},
			wantCode: "too_many_redirects",
			wantMsg:  "重定向次数过多",
		},
		{
			name: "invalid redirect dns recheck",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return nil, fmt.Errorf("%w: dns recheck", safenet.ErrInvalidRedirect)
			},
			wantCode: "ssrf_blocked",
			wantMsg:  "下载链接指向不被允许的网络地址",
		},
		{
			name: "deadline exceeded timeout",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return nil, fmt.Errorf("wrapped: %w", context.DeadlineExceeded)
			},
			wantCode: "timeout",
			wantMsg:  "下载超时",
		},
		{
			name: "upstream 404 body redacted",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return newCloudResp(rawURL, http.StatusNotFound, http.Header{"Content-Type": {"text/plain"}}, []byte("internal-secret-body"), 20), nil
			},
			wantCode:       "upstream_http_error",
			wantMsg:        "上游服务器返回 HTTP 404",
			forbiddenTexts: []string{"internal-secret-body"},
		},
		{
			name: "short body eof incomplete",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"application/octet-stream"}}, []byte("abcd"), 10), nil
			},
			wantCode: "network_error",
			wantMsg:  "下载中断或数据不完整",
		},
		{
			name: "mid-stream read error redacted",
			fetchFn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				body := &errAfterBytesBody{
					prefix: []byte("xyz"),
					err:    errors.New("socket secret 10.1.2.3 refused"),
				}
				return newCloudRespWithBody(rawURL, http.StatusOK, http.Header{"Content-Type": {"application/octet-stream"}}, body, -1), nil
			},
			wantCode:       "network_error",
			wantMsg:        "无法连接下载地址或连接中断",
			forbiddenTexts: []string{"socket secret", "10.1.2.3"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fetcher.Set(tc.fetchFn)
			created := createCloudTask(t, env, env.adminToken, map[string]any{
				"url":        "http://files.example.test/err-case.bin",
				"parentPath": "/",
			})
			failed := waitCloudTaskState(t, env, env.adminToken, created.ID, store.CloudDownloadStateFailed)
			if failed.ErrorCode != tc.wantCode || failed.Error != tc.wantMsg {
				t.Fatalf("got code=%q msg=%q, want code=%q msg=%q", failed.ErrorCode, failed.Error, tc.wantCode, tc.wantMsg)
			}

			code, rawJSON, res := doReqRaw(t, http.MethodGet, env.srv.URL+"/api/cloud-download/"+created.ID, env.adminToken, nil)
			if code != http.StatusOK || !res.OK {
				t.Fatalf("GET detail failed: status=%d res=%+v", code, res)
			}
			dbTask, err := env.db.GetCloudDownloadTaskByID(context.Background(), created.ID)
			if err != nil {
				t.Fatalf("GetCloudDownloadTaskByID(%s): %v", created.ID, err)
			}
			rawStr := string(rawJSON)
			for _, secret := range tc.forbiddenTexts {
				if strings.Contains(rawStr, secret) {
					t.Fatalf("HTTP detail JSON leaked %q: %s", secret, rawStr)
				}
				if strings.Contains(dbTask.ErrorMessage, secret) {
					t.Fatalf("DB error_message leaked %q: %q", secret, dbTask.ErrorMessage)
				}
			}
		})
	}
	assertNoCloudTempFiles(t, env.tempDir)
}

// i) Cancel / Retry / Delete lifecycle
func TestCloudDownloadCancelRetryDelete(t *testing.T) {
	t.Run("cancel_downloading", func(t *testing.T) {
		fetcher := &fakeCloudFetcher{}
		env := newCloudDownloadTestEnv(t, fetcher)

		release := make(chan struct{})
		var releaseOnce sync.Once
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

		startedCh := make(chan struct{})
		closedCh := make(chan struct{})
		exitedCh := make(chan struct{})
		var startedOnce, closedOnce, exitedOnce sync.Once

		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			b := newBlockingBody(ctx, []byte("part1"), []byte("part2"), release)
			b.onFirstRead = func() { startedOnce.Do(func() { close(startedCh) }) }
			b.onClosed = func() { closedOnce.Do(func() { close(closedCh) }) }
			b.onReadExit = func() { exitedOnce.Do(func() { close(exitedCh) }) }
			return newCloudRespWithBody(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, b, 10), nil
		})

		created := createCloudTask(t, env, env.adminToken, map[string]any{
			"url":        "http://files.example.test/cancel-active.txt",
			"parentPath": "/",
			"fileName":   "cancel-active.txt",
		})

		select {
		case <-startedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for downloading body first read")
		}
		waitCloudTaskState(t, env, env.adminToken, created.ID, store.CloudDownloadStateDownloading)

		// Cancel running task -> 200 canceled
		code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+created.ID+"/cancel", env.adminToken, nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("cancel downloading task failed: status=%d err=%+v", code, res.Error)
		}
		var cancelWrap struct {
			Task service.CloudDownloadTaskView `json:"task"`
		}
		if err := json.Unmarshal(res.Data, &cancelWrap); err != nil {
			t.Fatalf("unmarshal cancel response: %v", err)
		}
		if cancelWrap.Task.State != store.CloudDownloadStateCanceled {
			t.Fatalf("cancel response state = %q, want canceled", cancelWrap.Task.State)
		}

		// Wait for body Close and Read exit, then verify state remains canceled (not overwritten to failed)
		select {
		case <-closedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for canceled response body to close")
		}
		select {
		case <-exitedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for canceled body Read to exit")
		}

		// Poll for 200ms to ensure worker cleanup does not overwrite canceled -> failed
		stableDeadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(stableDeadline) {
			view := getCloudTask(t, env, env.adminToken, created.ID)
			if view.State != store.CloudDownloadStateCanceled {
				t.Fatalf("canceled task state drifted to %q (errorCode=%q error=%q)", view.State, view.ErrorCode, view.Error)
			}
			time.Sleep(25 * time.Millisecond)
		}
		if nodes := listFSNodes(t, env, env.adminToken, "/"); len(nodes) != 0 {
			t.Fatalf("expected no node created for canceled task, got %+v", nodes)
		}
		assertNoCloudTempFiles(t, env.tempDir)

		// Second cancel -> 409 conflict
		code, res = doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+created.ID+"/cancel", env.adminToken, nil)
		if code != http.StatusConflict || res.OK {
			t.Fatalf("second cancel expected 409, got status=%d res=%+v", code, res)
		}

		// DELETE canceled task -> 200, then GET -> 404
		code, res = doReq(t, http.MethodDelete, env.srv.URL+"/api/cloud-download/"+created.ID, env.adminToken, nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("DELETE canceled task failed: status=%d err=%+v", code, res.Error)
		}
		code, _ = doReq(t, http.MethodGet, env.srv.URL+"/api/cloud-download/"+created.ID, env.adminToken, nil)
		if code != http.StatusNotFound {
			t.Fatalf("GET deleted task expected 404, got %d", code)
		}
	})

	t.Run("cancel_queued", func(t *testing.T) {
		fetcher := &fakeCloudFetcher{}
		env := newCloudDownloadTestEnv(t, fetcher)

		release := make(chan struct{})
		var releaseOnce sync.Once
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

		var started atomic.Int32
		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			b := newBlockingBody(ctx, []byte("aaa"), []byte("bbb"), release)
			b.onFirstRead = func() { started.Add(1) }
			return newCloudRespWithBody(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, b, 6), nil
		})

		t1 := createCloudTask(t, env, env.adminToken, map[string]any{
			"url": "http://files.example.test/q1.txt", "parentPath": "/", "fileName": "q1.txt",
		})
		t2 := createCloudTask(t, env, env.adminToken, map[string]any{
			"url": "http://files.example.test/q2.txt", "parentPath": "/", "fileName": "q2.txt",
		})
		waitCloudTaskState(t, env, env.adminToken, t1.ID, store.CloudDownloadStateDownloading)
		waitCloudTaskState(t, env, env.adminToken, t2.ID, store.CloudDownloadStateDownloading)

		deadline := time.Now().Add(5 * time.Second)
		for started.Load() < 2 {
			if time.Now().After(deadline) {
				t.Fatalf("timeout waiting for 2 running tasks to start reading; started=%d", started.Load())
			}
			time.Sleep(10 * time.Millisecond)
		}

		// 3rd task stays queued because per-user running limit is 2
		t3 := createCloudTask(t, env, env.adminToken, map[string]any{
			"url": "http://files.example.test/q3.txt", "parentPath": "/", "fileName": "q3.txt",
		})
		if view3 := getCloudTask(t, env, env.adminToken, t3.ID); view3.State != store.CloudDownloadStateQueued {
			t.Fatalf("3rd task state = %q, want queued", view3.State)
		}

		code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+t3.ID+"/cancel", env.adminToken, nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("cancel queued task failed: status=%d err=%+v", code, res.Error)
		}
		var cancelWrap struct {
			Task service.CloudDownloadTaskView `json:"task"`
		}
		_ = json.Unmarshal(res.Data, &cancelWrap)
		if cancelWrap.Task.State != store.CloudDownloadStateCanceled {
			t.Fatalf("cancel queued state = %q, want canceled", cancelWrap.Task.State)
		}

		// Release first 2 tasks and verify they finish while 3rd stays canceled with no node
		releaseOnce.Do(func() { close(release) })
		waitCloudTaskDone(t, env, env.adminToken, t1.ID)
		waitCloudTaskDone(t, env, env.adminToken, t2.ID)

		if view3 := getCloudTask(t, env, env.adminToken, t3.ID); view3.State != store.CloudDownloadStateCanceled {
			t.Fatalf("3rd task state after release = %q, want canceled", view3.State)
		}
		statCode, _ := doReq(t, http.MethodGet, env.srv.URL+"/api/fs/stat?path=%2Fq3.txt", env.adminToken, nil)
		if statCode != http.StatusNotFound {
			t.Fatalf("expected /q3.txt not created (404), got %d", statCode)
		}
	})

	t.Run("retry_failed_and_guards", func(t *testing.T) {
		fetcher := &fakeCloudFetcher{}
		env := newCloudDownloadTestEnv(t, fetcher)

		var calls atomic.Int32
		okBody := []byte("retry-ok-data")
		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			if calls.Add(1) == 1 {
				return nil, errors.New("temporary connection reset")
			}
			return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, okBody, int64(len(okBody))), nil
		})

		created := createCloudTask(t, env, env.adminToken, map[string]any{
			"url": "http://files.example.test/retry.txt", "parentPath": "/", "fileName": "retry.txt",
		})
		failed := waitCloudTaskState(t, env, env.adminToken, created.ID, store.CloudDownloadStateFailed)
		if failed.Attempts != 1 || failed.ErrorCode != "network_error" {
			t.Fatalf("first attempt failed unexpectedly: %+v", failed)
		}

		code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+created.ID+"/retry", env.adminToken, nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("retry failed task returned status=%d err=%+v", code, res.Error)
		}
		var retryWrap struct {
			Task service.CloudDownloadTaskView `json:"task"`
		}
		_ = json.Unmarshal(res.Data, &retryWrap)
		if retryWrap.Task.State != store.CloudDownloadStateQueued {
			t.Fatalf("retry response state = %q, want queued", retryWrap.Task.State)
		}

		done := waitCloudTaskDone(t, env, env.adminToken, created.ID)
		if done.Attempts != 2 {
			t.Fatalf("done attempts = %d, want 2", done.Attempts)
		}
		if done.ErrorCode != "" || done.Error != "" {
			t.Fatalf("expected cleared error fields after retry, got code=%q msg=%q", done.ErrorCode, done.Error)
		}
		if done.Node == nil || done.ResultPath != "/retry.txt" {
			t.Fatalf("unexpected node/path after retry: %+v", done)
		}
		if got := downloadFilePlain(t, env, env.adminToken, "/retry.txt"); !bytes.Equal(got, okBody) {
			t.Fatalf("retried file content = %q, want %q", string(got), string(okBody))
		}

		// Retry on done task -> 409
		code, _ = doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+created.ID+"/retry", env.adminToken, nil)
		if code != http.StatusConflict {
			t.Fatalf("retry done task expected 409, got %d", code)
		}

		// Retry nonexistent task -> 404
		code, _ = doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/cdl-does-not-exist/retry", env.adminToken, nil)
		if code != http.StatusNotFound {
			t.Fatalf("retry missing task expected 404, got %d", code)
		}
	})

	t.Run("retry_after_cancel_late_worker_ignored", func(t *testing.T) {
		fetcher := &fakeCloudFetcher{}
		env := newCloudDownloadTestEnv(t, fetcher)

		neverRelease := make(chan struct{})
		releaseOldWorker := make(chan struct{})
		var releaseOldOnce sync.Once
		t.Cleanup(func() {
			releaseOldOnce.Do(func() { close(releaseOldWorker) })
		})

		att1Started := make(chan struct{})
		att1Exited := make(chan struct{})
		var att1StartOnce, att1ExitOnce sync.Once

		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			b := newBlockingBody(ctx, []byte("old-1"), []byte("old-2"), neverRelease)
			b.holdAfterDrop = releaseOldWorker
			b.onFirstRead = func() { att1StartOnce.Do(func() { close(att1Started) }) }
			b.onReadExit = func() { att1ExitOnce.Do(func() { close(att1Exited) }) }
			return newCloudRespWithBody(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, b, 10), nil
		})

		created := createCloudTask(t, env, env.adminToken, map[string]any{
			"url": "http://files.example.test/retry-cancel.txt", "parentPath": "/", "fileName": "retry-cancel.txt",
		})
		select {
		case <-att1Started:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for attempt 1 read start")
		}
		waitCloudTaskState(t, env, env.adminToken, created.ID, store.CloudDownloadStateDownloading)

		// Cancel attempt 1 while old worker is held inside Read after Close
		code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+created.ID+"/cancel", env.adminToken, nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("cancel attempt 1 failed: status=%d err=%+v", code, res.Error)
		}

		// Switch fetcher to succeed for attempt 2 and retry
		att2Body := []byte("attempt-2-success")
		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, att2Body, int64(len(att2Body))), nil
		})
		code, res = doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+created.ID+"/retry", env.adminToken, nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("retry after cancel failed: status=%d err=%+v", code, res.Error)
		}

		done := waitCloudTaskDone(t, env, env.adminToken, created.ID)
		if done.Attempts != 2 || done.ResultPath != "/retry-cancel.txt" {
			t.Fatalf("attempt 2 done unexpected: %+v", done)
		}

		// Now let old attempt 1 worker return error and attempt failTask -> must NOT overwrite attempt 2
		releaseOldOnce.Do(func() { close(releaseOldWorker) })
		select {
		case <-att1Exited:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for old worker Read to exit")
		}
		time.Sleep(150 * time.Millisecond)

		after := getCloudTask(t, env, env.adminToken, created.ID)
		if after.State != store.CloudDownloadStateDone || after.Attempts != 2 || after.ErrorCode != "" || after.Error != "" {
			t.Fatalf("old worker clobbered attempt 2: %+v", after)
		}
		if got := downloadFilePlain(t, env, env.adminToken, "/retry-cancel.txt"); !bytes.Equal(got, att2Body) {
			t.Fatalf("file content after late worker = %q, want %q", string(got), string(att2Body))
		}
		assertNoCloudTempFiles(t, env.tempDir)
	})

	t.Run("delete_rules", func(t *testing.T) {
		fetcher := &fakeCloudFetcher{}
		env := newCloudDownloadTestEnv(t, fetcher)

		release := make(chan struct{})
		var releaseOnce sync.Once
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

		var started atomic.Int32
		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			b := newBlockingBody(ctx, []byte("del-"), []byte("ok"), release)
			b.onFirstRead = func() { started.Add(1) }
			return newCloudRespWithBody(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, b, 6), nil
		})

		t1 := createCloudTask(t, env, env.adminToken, map[string]any{
			"url": "http://files.example.test/d1.txt", "parentPath": "/", "fileName": "d1.txt",
		})
		t2 := createCloudTask(t, env, env.adminToken, map[string]any{
			"url": "http://files.example.test/d2.txt", "parentPath": "/", "fileName": "d2.txt",
		})
		waitCloudTaskState(t, env, env.adminToken, t1.ID, store.CloudDownloadStateDownloading)
		waitCloudTaskState(t, env, env.adminToken, t2.ID, store.CloudDownloadStateDownloading)
		deadline := time.Now().Add(5 * time.Second)
		for started.Load() < 2 {
			if time.Now().After(deadline) {
				t.Fatal("timeout waiting for 2 tasks to enter Read")
			}
			time.Sleep(10 * time.Millisecond)
		}
		t3 := createCloudTask(t, env, env.adminToken, map[string]any{
			"url": "http://files.example.test/d3.txt", "parentPath": "/", "fileName": "d3.txt",
		})

		// DELETE downloading task -> 409
		code, _ := doReq(t, http.MethodDelete, env.srv.URL+"/api/cloud-download/"+t1.ID, env.adminToken, nil)
		if code != http.StatusConflict {
			t.Fatalf("DELETE downloading task expected 409, got %d", code)
		}
		// DELETE queued task -> 409
		code, _ = doReq(t, http.MethodDelete, env.srv.URL+"/api/cloud-download/"+t3.ID, env.adminToken, nil)
		if code != http.StatusConflict {
			t.Fatalf("DELETE queued task expected 409, got %d", code)
		}
		// DELETE nonexistent -> 404
		code, _ = doReq(t, http.MethodDelete, env.srv.URL+"/api/cloud-download/cdl-missing", env.adminToken, nil)
		if code != http.StatusNotFound {
			t.Fatalf("DELETE missing task expected 404, got %d", code)
		}

		// Finish all 3 tasks, then delete done task t1 -> 200 & GET 404, but /d1.txt remains in /api/fs/list
		releaseOnce.Do(func() { close(release) })
		waitCloudTaskDone(t, env, env.adminToken, t1.ID)
		waitCloudTaskDone(t, env, env.adminToken, t2.ID)
		waitCloudTaskDone(t, env, env.adminToken, t3.ID)

		code, res := doReq(t, http.MethodDelete, env.srv.URL+"/api/cloud-download/"+t1.ID, env.adminToken, nil)
		if code != http.StatusOK || !res.OK {
			t.Fatalf("DELETE done task failed: status=%d err=%+v", code, res.Error)
		}
		code, _ = doReq(t, http.MethodGet, env.srv.URL+"/api/cloud-download/"+t1.ID, env.adminToken, nil)
		if code != http.StatusNotFound {
			t.Fatalf("GET deleted done task expected 404, got %d", code)
		}

		nodes := listFSNodes(t, env, env.adminToken, "/")
		found := false
		for _, n := range nodes {
			if n.Name == "d1.txt" && n.LogicalPath == "/d1.txt" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected /d1.txt to remain in /api/fs/list after deleting task record, got %+v", nodes)
		}
		if got := downloadFilePlain(t, env, env.adminToken, "/d1.txt"); !bytes.Equal(got, []byte("del-ok")) {
			t.Fatalf("/d1.txt content = %q, want del-ok", string(got))
		}
	})
}

// j) Per-user active task cap (5 -> 6th 429) and per-user running concurrency cap (<=2)
func TestCloudDownloadConcurrencyLimits(t *testing.T) {
	fetcher := &fakeCloudFetcher{}
	env := newCloudDownloadTestEnv(t, fetcher)

	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
		b := newBlockingBody(ctx, []byte("part-"), []byte("done"), release)
		return newCloudRespWithBody(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, b, 9), nil
	})

	taskIDs := make([]string, 0, 5)
	for i := 1; i <= 5; i++ {
		task := createCloudTask(t, env, env.adminToken, map[string]any{
			"url":        fmt.Sprintf("http://files.example.test/c%d.txt", i),
			"parentPath": "/",
			"fileName":   fmt.Sprintf("c%d.txt", i),
		})
		taskIDs = append(taskIDs, task.ID)
	}

	// Poll until exactly 2 downloading and 3 queued; assert downloading+saving <= 2 at all times.
	countStates := func() (downloading, saving, queued int, total int64) {
		items, tot := listCloudDownloads(t, env, env.adminToken, "status=active&limit=50")
		for _, it := range items {
			switch it.State {
			case store.CloudDownloadStateDownloading:
				downloading++
			case store.CloudDownloadStateSaving:
				saving++
			case store.CloudDownloadStateQueued:
				queued++
			}
		}
		return downloading, saving, queued, tot
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		downloading, saving, queued, total := countStates()
		if downloading+saving > 2 {
			t.Fatalf("per-user running concurrency exceeded 2: downloading=%d saving=%d queued=%d", downloading, saving, queued)
		}
		if downloading == 2 && saving == 0 && queued == 3 && total == 5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for 2 downloading + 3 queued; got downloading=%d saving=%d queued=%d total=%d", downloading, saving, queued, total)
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Hold briefly to verify concurrency stays capped at 2 downloading / 3 queued
	time.Sleep(150 * time.Millisecond)
	if downloading, saving, queued, total := countStates(); downloading != 2 || saving != 0 || queued != 3 || total != 5 {
		t.Fatalf("unstable concurrency counts: downloading=%d saving=%d queued=%d total=%d", downloading, saving, queued, total)
	}

	// 6th active task -> HTTP 429 too_many_requests
	code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download", env.adminToken, map[string]any{
		"url":        "http://files.example.test/c6.txt",
		"parentPath": "/",
		"fileName":   "c6.txt",
	})
	if code != http.StatusTooManyRequests || res.OK || res.Error == nil {
		t.Fatalf("6th task expected 429, got status=%d res=%+v", code, res)
	}
	if res.Error.Code != "too_many_requests" || !strings.Contains(res.Error.Message, "云下载任务数量已达上限") {
		t.Fatalf("6th task unexpected error: %+v", res.Error)
	}

	// Release all blocking bodies -> all 5 tasks complete with attempts=1 and nodes created
	releaseOnce.Do(func() { close(release) })
	for i, id := range taskIDs {
		done := waitCloudTaskDone(t, env, env.adminToken, id)
		if done.Attempts != 1 {
			t.Fatalf("task %d (%s) attempts = %d, want 1", i+1, id, done.Attempts)
		}
		wantPath := fmt.Sprintf("/c%d.txt", i+1)
		if done.ResultPath != wantPath {
			t.Fatalf("task %d (%s) resultPath = %q, want %q", i+1, id, done.ResultPath, wantPath)
		}
	}

	nodes := listFSNodes(t, env, env.adminToken, "/")
	if len(nodes) != 5 {
		t.Fatalf("expected 5 created nodes, got %d: %+v", len(nodes), nodes)
	}
	assertNoCloudTempFiles(t, env.tempDir)
}

// k) Authentication, tenant isolation, permissions, API key scopes, and workspace isolation
func TestCloudDownloadAuthPermissionsScopesAndWorkspace(t *testing.T) {
	okPayload := []byte("auth-scope-ok")
	fetcher := &fakeCloudFetcher{
		fn: func(ctx context.Context, rawURL string) (*http.Response, error) {
			return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, okPayload, int64(len(okPayload))), nil
		},
	}
	env := newCloudDownloadTestEnv(t, fetcher)

	// 1. Unauthenticated requests -> 401
	t.Run("unauthenticated_401", func(t *testing.T) {
		unauthCases := []struct {
			method string
			path   string
			body   any
		}{
			{http.MethodGet, "/api/cloud-download", nil},
			{http.MethodPost, "/api/cloud-download", map[string]any{"url": "http://files.example.test/a.txt"}},
			{http.MethodGet, "/api/cloud-download/cdl-any", nil},
			{http.MethodPost, "/api/cloud-download/cdl-any/cancel", nil},
			{http.MethodPost, "/api/cloud-download/cdl-any/retry", nil},
			{http.MethodDelete, "/api/cloud-download/cdl-any", nil},
		}
		for _, tc := range unauthCases {
			code, _ := doReq(t, tc.method, env.srv.URL+tc.path, "", tc.body)
			if code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated %s %s expected 401, got %d", tc.method, tc.path, code)
			}
		}
	})

	// 2. Tenant isolation: User B cannot view/cancel/retry/delete User A's task
	t.Run("tenant_isolation", func(t *testing.T) {
		_, tokA := createUserAndLogin(t, env, "tenantA", perm.GroupNormal)
		_, tokB := createUserAndLogin(t, env, "tenantB", perm.GroupNormal)

		taskA := createCloudTask(t, env, tokA, map[string]any{
			"url": "http://files.example.test/a.txt", "parentPath": "/", "fileName": "a.txt",
		})
		waitCloudTaskDone(t, env, tokA, taskA.ID)

		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/api/cloud-download/" + taskA.ID},
			{http.MethodPost, "/api/cloud-download/" + taskA.ID + "/cancel"},
			{http.MethodPost, "/api/cloud-download/" + taskA.ID + "/retry"},
			{http.MethodDelete, "/api/cloud-download/" + taskA.ID},
		} {
			code, _ := doReq(t, tc.method, env.srv.URL+tc.path, tokB, nil)
			if code != http.StatusNotFound {
				t.Fatalf("user B %s %s expected 404, got %d", tc.method, tc.path, code)
			}
		}

		itemsB, totalB := listCloudDownloads(t, env, tokB, "")
		if len(itemsB) != 0 || totalB != 0 {
			t.Fatalf("user B list expected empty/0, got len=%d total=%d items=%+v", len(itemsB), totalB, itemsB)
		}
	})

	// 3. Read-only user (without perm.Upload): POST/cancel/retry/DELETE -> 403, GET list & detail -> 200
	t.Run("readonly_user_without_upload_perm", func(t *testing.T) {
		upsertGroup(t, env, "ro_group", "Read Only", perm.Of(perm.Download, perm.Preview), 50, nil)
		roUserID, roTok := createUserAndLogin(t, env, "rouser", "ro_group")

		// Seed a historical task owned by rouser so we can verify GET detail -> 200 and write ops -> 403
		seeded, err := env.db.CreateCloudDownloadTask(context.Background(), store.CloudDownloadTask{
			UserID:           roUserID,
			SourceURL:        "http://files.example.test/hist.txt",
			TargetParentPath: "/",
			ResolvedName:     "hist.txt",
			ConflictAction:   "rename",
			State:            store.CloudDownloadStateDone,
			TotalBytes:       10,
			DownloadedBytes:  10,
			FinishedAt:       time.Now().Unix(),
		}, 0, 0)
		if err != nil {
			t.Fatalf("seed rouser task: %v", err)
		}

		code, _ := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download", roTok, map[string]any{
			"url": "http://files.example.test/new.txt", "parentPath": "/",
		})
		if code != http.StatusForbidden {
			t.Fatalf("readonly POST create expected 403, got %d", code)
		}

		items, total := listCloudDownloads(t, env, roTok, "")
		if total != 1 || len(items) != 1 || items[0].ID != seeded.ID {
			t.Fatalf("readonly GET list expected 1 seeded task, got total=%d items=%+v", total, items)
		}
		detail := getCloudTask(t, env, roTok, seeded.ID)
		if detail.ID != seeded.ID {
			t.Fatalf("readonly GET detail id = %q, want %q", detail.ID, seeded.ID)
		}

		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodPost, "/api/cloud-download/" + seeded.ID + "/cancel"},
			{http.MethodPost, "/api/cloud-download/" + seeded.ID + "/retry"},
			{http.MethodDelete, "/api/cloud-download/" + seeded.ID},
		} {
			code, _ := doReq(t, tc.method, env.srv.URL+tc.path, roTok, nil)
			if code != http.StatusForbidden {
				t.Fatalf("readonly %s %s expected 403, got %d", tc.method, tc.path, code)
			}
		}
	})

	// 4. API Key scopes: fs:read only, fs:write only, fs:read+fs:write
	t.Run("api_key_scopes", func(t *testing.T) {
		upsertGroup(t, env, "api_uploader", "API Uploader", perm.Of(perm.Upload, perm.Download, perm.ManageOwnNodes, perm.API), 150, nil)
		_, apiUserTok := createUserAndLogin(t, env, "apiuser", "api_uploader")

		// Seed a completed task via session for read/write checks
		baseTask := createCloudTask(t, env, apiUserTok, map[string]any{
			"url": "http://files.example.test/base.txt", "parentPath": "/", "fileName": "base.txt",
		})
		waitCloudTaskDone(t, env, apiUserTok, baseTask.ID)

		readKey := createAPIKeyForTest(t, env, apiUserTok, "k-read", []string{"fs:read"}, "")
		writeKey := createAPIKeyForTest(t, env, apiUserTok, "k-write", []string{"fs:write"}, "")
		rwKey := createAPIKeyForTest(t, env, apiUserTok, "k-rw", []string{"fs:read", "fs:write"}, "")

		// fs:read key: GET list/detail -> 200; POST create / cancel / retry / DELETE -> 403
		if code, _ := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download", readKey, map[string]any{
			"url": "http://files.example.test/r.txt",
		}); code != http.StatusForbidden {
			t.Fatalf("fs:read POST create expected 403, got %d", code)
		}
		if items, total := listCloudDownloads(t, env, readKey, ""); total < 1 || len(items) < 1 {
			t.Fatalf("fs:read GET list unexpected: total=%d len=%d", total, len(items))
		}
		if detail := getCloudTask(t, env, readKey, baseTask.ID); detail.ID != baseTask.ID {
			t.Fatalf("fs:read GET detail unexpected: %+v", detail)
		}
		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodPost, "/api/cloud-download/" + baseTask.ID + "/cancel"},
			{http.MethodPost, "/api/cloud-download/" + baseTask.ID + "/retry"},
			{http.MethodDelete, "/api/cloud-download/" + baseTask.ID},
		} {
			if code, _ := doReq(t, tc.method, env.srv.URL+tc.path, readKey, nil); code != http.StatusForbidden {
				t.Fatalf("fs:read %s %s expected 403, got %d", tc.method, tc.path, code)
			}
		}

		// fs:write key: GET list/detail -> 403; POST create -> 200
		if code, _ := doReq(t, http.MethodGet, env.srv.URL+"/api/cloud-download", writeKey, nil); code != http.StatusForbidden {
			t.Fatalf("fs:write GET list expected 403, got %d", code)
		}
		if code, _ := doReq(t, http.MethodGet, env.srv.URL+"/api/cloud-download/"+baseTask.ID, writeKey, nil); code != http.StatusForbidden {
			t.Fatalf("fs:write GET detail expected 403, got %d", code)
		}
		writeCreated := createCloudTask(t, env, writeKey, map[string]any{
			"url": "http://files.example.test/w.txt", "parentPath": "/", "fileName": "w.txt",
		})
		waitCloudTaskDone(t, env, apiUserTok, writeCreated.ID)

		// fs:read,fs:write key: full lifecycle (create, list, detail, cancel, retry, delete)
		release := make(chan struct{})
		var releaseOnce sync.Once
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
		startedCh := make(chan struct{})
		var startedOnce sync.Once
		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			b := newBlockingBody(ctx, []byte("rw-"), []byte("ok"), release)
			b.onFirstRead = func() { startedOnce.Do(func() { close(startedCh) }) }
			return newCloudRespWithBody(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, b, 5), nil
		})

		rwTask := createCloudTask(t, env, rwKey, map[string]any{
			"url": "http://files.example.test/rw.txt", "parentPath": "/", "fileName": "rw.txt",
		})
		select {
		case <-startedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for rwKey task to start")
		}
		waitCloudTaskState(t, env, rwKey, rwTask.ID, store.CloudDownloadStateDownloading)

		if items, total := listCloudDownloads(t, env, rwKey, ""); total < 3 || len(items) < 3 {
			t.Fatalf("rwKey GET list unexpected: total=%d len=%d", total, len(items))
		}
		if code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+rwTask.ID+"/cancel", rwKey, nil); code != http.StatusOK || !res.OK {
			t.Fatalf("rwKey cancel failed: status=%d err=%+v", code, res.Error)
		}

		// Restore normal fetcher, retry via rwKey, wait done, then delete via rwKey
		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, okPayload, int64(len(okPayload))), nil
		})
		if code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/cloud-download/"+rwTask.ID+"/retry", rwKey, nil); code != http.StatusOK || !res.OK {
			t.Fatalf("rwKey retry failed: status=%d err=%+v", code, res.Error)
		}
		waitCloudTaskDone(t, env, rwKey, rwTask.ID)
		if code, res := doReq(t, http.MethodDelete, env.srv.URL+"/api/cloud-download/"+rwTask.ID, rwKey, nil); code != http.StatusOK || !res.OK {
			t.Fatalf("rwKey delete failed: status=%d err=%+v", code, res.Error)
		}
	})

	// 5. Workspace isolation for scoped API keys
	t.Run("workspace_isolation", func(t *testing.T) {
		fetcher.Set(func(ctx context.Context, rawURL string) (*http.Response, error) {
			return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, okPayload, int64(len(okPayload))), nil
		})

		upsertGroup(t, env, "ws_uploader", "WS Uploader", perm.Of(perm.Upload, perm.Download, perm.ManageOwnNodes, perm.API), 150, nil)
		_, wsTok := createUserAndLogin(t, env, "wsuser", "ws_uploader")

		for _, dir := range []string{"/wsA", "/wsB"} {
			code, res := doReq(t, http.MethodPost, env.srv.URL+"/api/fs/mkdir", wsTok, map[string]any{"path": dir})
			if code != http.StatusOK || !res.OK {
				t.Fatalf("mkdir %s failed: status=%d err=%+v", dir, code, res.Error)
			}
		}

		taskA := createCloudTask(t, env, wsTok, map[string]any{
			"url": "http://files.example.test/a.txt", "parentPath": "/wsA", "fileName": "a.txt",
		})
		doneA := waitCloudTaskDone(t, env, wsTok, taskA.ID)
		if doneA.ResultPath != "/wsA/a.txt" {
			t.Fatalf("taskA resultPath = %q, want /wsA/a.txt", doneA.ResultPath)
		}

		taskB := createCloudTask(t, env, wsTok, map[string]any{
			"url": "http://files.example.test/b.txt", "parentPath": "/wsB", "fileName": "b.txt",
		})
		doneB := waitCloudTaskDone(t, env, wsTok, taskB.ID)
		if doneB.ResultPath != "/wsB/b.txt" {
			t.Fatalf("taskB resultPath = %q, want /wsB/b.txt", doneB.ResultPath)
		}

		keyA := createAPIKeyForTest(t, env, wsTok, "key-wsA", []string{"fs:read", "fs:write"}, "/wsA")
		keyB := createAPIKeyForTest(t, env, wsTok, "key-wsB", []string{"fs:read", "fs:write"}, "/wsB")

		// keyA list sees only /wsA task with workspace-relative paths
		itemsA, totalA := listCloudDownloads(t, env, keyA, "")
		if totalA != 1 || len(itemsA) != 1 {
			t.Fatalf("keyA list expected 1 item, got total=%d items=%+v", totalA, itemsA)
		}
		if itemsA[0].ID != taskA.ID || itemsA[0].ParentPath != "/" || itemsA[0].ResultPath != "/a.txt" {
			t.Fatalf("keyA mapped task unexpected: %+v", itemsA[0])
		}

		// keyA accessing /wsB task -> 404 across GET/cancel/retry/DELETE
		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/api/cloud-download/" + taskB.ID},
			{http.MethodPost, "/api/cloud-download/" + taskB.ID + "/cancel"},
			{http.MethodPost, "/api/cloud-download/" + taskB.ID + "/retry"},
			{http.MethodDelete, "/api/cloud-download/" + taskB.ID},
		} {
			code, _ := doReq(t, tc.method, env.srv.URL+tc.path, keyA, nil)
			if code != http.StatusNotFound {
				t.Fatalf("keyA %s %s expected 404, got %d", tc.method, tc.path, code)
			}
		}

		// keyA creating parentPath "/" writes under /wsA/...
		taskFromKeyA := createCloudTask(t, env, keyA, map[string]any{
			"url": "http://files.example.test/from-a.txt", "parentPath": "/", "fileName": "from-a.txt",
		})
		doneByKeyA := waitCloudTaskDone(t, env, keyA, taskFromKeyA.ID)
		if doneByKeyA.ParentPath != "/" || doneByKeyA.ResultPath != "/from-a.txt" {
			t.Fatalf("keyA view of created task unexpected: parent=%q result=%q", doneByKeyA.ParentPath, doneByKeyA.ResultPath)
		}
		if doneByKeyA.Node == nil || doneByKeyA.Node.LogicalPath != "/from-a.txt" {
			t.Fatalf("keyA view node unexpected: %+v", doneByKeyA.Node)
		}

		doneBySession := getCloudTask(t, env, wsTok, taskFromKeyA.ID)
		if doneBySession.ParentPath != "/wsA" || doneBySession.ResultPath != "/wsA/from-a.txt" {
			t.Fatalf("session view of keyA task unexpected: parent=%q result=%q", doneBySession.ParentPath, doneBySession.ResultPath)
		}
		if doneBySession.Node == nil || doneBySession.Node.LogicalPath != "/wsA/from-a.txt" {
			t.Fatalf("session view node unexpected: %+v", doneBySession.Node)
		}

		// keyB list sees only /wsB task
		itemsB, totalB := listCloudDownloads(t, env, keyB, "")
		if totalB != 1 || len(itemsB) != 1 || itemsB[0].ID != taskB.ID || itemsB[0].ParentPath != "/" || itemsB[0].ResultPath != "/b.txt" {
			t.Fatalf("keyB list unexpected: total=%d items=%+v", totalB, itemsB)
		}
	})
}

// l) Startup recovery (stuck downloading -> interrupted, queued -> processed) and maintenance cleanup
func TestCloudDownloadStartupRecoveryAndMaintenance(t *testing.T) {
	t.Run("startup_recovery", func(t *testing.T) {
		ctx := context.Background()
		payload := []byte("recovered-queued-body")
		fetcher := &fakeCloudFetcher{
			fn: func(ctx context.Context, rawURL string) (*http.Response, error) {
				return newCloudResp(rawURL, http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, payload, int64(len(payload))), nil
			},
		}
		// Start environment WITHOUT worker so we can seed pre-restart DB rows and temp files
		env := newCloudDownloadTestEnvWithWorker(t, fetcher, false)

		now := time.Now().Unix()
		stuckTask, err := env.db.CreateCloudDownloadTask(ctx, store.CloudDownloadTask{
			UserID:           env.adminUserID,
			SourceURL:        "http://files.example.test/stuck.bin",
			TargetParentPath: "/",
			ResolvedName:     "stuck.bin",
			ConflictAction:   "rename",
			State:            store.CloudDownloadStateDownloading,
			Attempts:         1,
			ResultPath:       "/stuck.bin",
			StartedAt:        now,
		}, 0, 0)
		if err != nil {
			t.Fatalf("seed stuck downloading task: %v", err)
		}

		queuedTask, err := env.db.CreateCloudDownloadTask(ctx, store.CloudDownloadTask{
			UserID:           env.adminUserID,
			SourceURL:        "http://files.example.test/queued.txt",
			TargetParentPath: "/",
			RequestedName:    "queued.txt",
			ConflictAction:   "rename",
			State:            store.CloudDownloadStateQueued,
			TotalBytes:       -1,
		}, 0, 0)
		if err != nil {
			t.Fatalf("seed queued task: %v", err)
		}

		// Also seed stale temp files to verify StartCloudDownloadWorker only prunes cdl-* files
		if err := os.MkdirAll(env.tempDir, 0o700); err != nil {
			t.Fatalf("mkdir tempDir: %v", err)
		}
		oldTime := time.Now().Add(-2 * time.Hour)
		cdlBootStale := filepath.Join(env.tempDir, "cdl-boot-stale")
		mailBootOld := filepath.Join(env.tempDir, "mail-boot-old")
		for _, p := range []string{cdlBootStale, mailBootOld} {
			if err := os.WriteFile(p, []byte("tmp"), 0o600); err != nil {
				t.Fatalf("write %s: %v", p, err)
			}
			if err := os.Chtimes(p, oldTime, oldTime); err != nil {
				t.Fatalf("chtimes %s: %v", p, err)
			}
		}

		// Now start cloud download worker
		workerCtx, workerCancel := context.WithCancel(context.Background())
		waitWorker := env.svc.StartCloudDownloadWorker(workerCtx)
		t.Cleanup(func() {
			workerCancel()
			waitWorker()
		})

		// Stuck downloading task should immediately be failed/interrupted with empty result_path
		gotStuck := getCloudTask(t, env, env.adminToken, stuckTask.ID)
		if gotStuck.State != store.CloudDownloadStateFailed ||
			gotStuck.ErrorCode != "interrupted" ||
			gotStuck.Error != "服务重启，任务已中断" ||
			gotStuck.ResultPath != "" {
			t.Fatalf("stuck task not recovered as expected: %+v", gotStuck)
		}

		// Queued task should be claimed and completed normally
		doneQueued := waitCloudTaskDone(t, env, env.adminToken, queuedTask.ID)
		if doneQueued.ResultPath != "/queued.txt" || doneQueued.Attempts != 1 {
			t.Fatalf("queued task unexpected result: %+v", doneQueued)
		}
		if got := downloadFilePlain(t, env, env.adminToken, "/queued.txt"); !bytes.Equal(got, payload) {
			t.Fatalf("/queued.txt content = %q, want %q", string(got), string(payload))
		}

		// Startup temp cleanup removed cdl-boot-stale but did not touch mail-boot-old
		if _, err := os.Stat(cdlBootStale); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed on startup, stat err=%v", cdlBootStale, err)
		}
		if _, err := os.Stat(mailBootOld); err != nil {
			t.Fatalf("expected %s untouched by StartCloudDownloadWorker, stat err=%v", mailBootOld, err)
		}
	})

	t.Run("maintenance_cleanup", func(t *testing.T) {
		ctx := context.Background()
		env := newCloudDownloadTestEnvWithWorker(t, &fakeCloudFetcher{}, false)

		now := time.Now().Unix()
		oldDone, err := env.db.CreateCloudDownloadTask(ctx, store.CloudDownloadTask{
			UserID:           env.adminUserID,
			SourceURL:        "http://files.example.test/old.txt",
			TargetParentPath: "/",
			ResolvedName:     "old.txt",
			ConflictAction:   "rename",
			State:            store.CloudDownloadStateDone,
			FinishedAt:       now - 8*86400,
			CreatedAt:        now - 8*86400,
		}, 0, 0)
		if err != nil {
			t.Fatalf("seed 8d-old task: %v", err)
		}

		recentDone, err := env.db.CreateCloudDownloadTask(ctx, store.CloudDownloadTask{
			UserID:           env.adminUserID,
			SourceURL:        "http://files.example.test/recent.txt",
			TargetParentPath: "/",
			ResolvedName:     "recent.txt",
			ConflictAction:   "rename",
			State:            store.CloudDownloadStateDone,
			FinishedAt:       now - 1*86400,
			CreatedAt:        now - 1*86400,
		}, 0, 0)
		if err != nil {
			t.Fatalf("seed 1d-old task: %v", err)
		}

		if err := os.MkdirAll(env.tempDir, 0o700); err != nil {
			t.Fatalf("mkdir tempDir: %v", err)
		}
		oldTime := time.Now().Add(-2 * time.Hour)
		cdlStale := filepath.Join(env.tempDir, "cdl-stale-xxx")
		cdlFresh := filepath.Join(env.tempDir, "cdl-fresh-xxx")
		otherOld := filepath.Join(env.tempDir, "other-old-xxx")
		mailOld := filepath.Join(env.tempDir, "mail-old-xxx")

		for _, p := range []string{cdlStale, cdlFresh, otherOld, mailOld} {
			if err := os.WriteFile(p, []byte("tmp"), 0o600); err != nil {
				t.Fatalf("write %s: %v", p, err)
			}
		}
		for _, p := range []string{cdlStale, otherOld, mailOld} {
			if err := os.Chtimes(p, oldTime, oldTime); err != nil {
				t.Fatalf("chtimes %s: %v", p, err)
			}
		}

		env.svc.RunMaintenanceTick(ctx)

		// 8-day-old terminal task purged; 1-day-old task kept
		if _, err := env.db.GetCloudDownloadTaskByID(ctx, oldDone.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("expected 8d-old task purged (ErrNotFound), got err=%v", err)
		}
		if _, err := env.db.GetCloudDownloadTaskByID(ctx, recentDone.ID); err != nil {
			t.Fatalf("expected 1d-old task retained, got err=%v", err)
		}

		// cdl-stale deleted; cdl-fresh kept; unrelated other-old kept
		if _, err := os.Stat(cdlStale); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted by RunMaintenanceTick, stat err=%v", cdlStale, err)
		}
		if _, err := os.Stat(cdlFresh); err != nil {
			t.Fatalf("expected %s retained by RunMaintenanceTick, stat err=%v", cdlFresh, err)
		}
		if _, err := os.Stat(otherOld); err != nil {
			t.Fatalf("expected unrelated %s retained by RunMaintenanceTick, stat err=%v", otherOld, err)
		}
		// RunMaintenanceTick also invokes cleanupStaleMailTempFiles(now-3600), which prunes mail-* in TempDir
		if _, err := os.Stat(mailOld); !os.IsNotExist(err) {
			t.Fatalf("expected %s pruned by RunMaintenanceTick's cleanupStaleMailTempFiles, stat err=%v", mailOld, err)
		}
	})
}

// m) List status filtering, ordering (created_at DESC), pagination, limit clamping, invalid status
func TestCloudDownloadListFilterAndPagination(t *testing.T) {
	t.Run("filter_order_and_pagination", func(t *testing.T) {
		ctx := context.Background()
		env := newCloudDownloadTestEnvWithWorker(t, &fakeCloudFetcher{}, false)

		baseTS := time.Now().Unix() - 100
		seed := func(idx int, state string) store.CloudDownloadTask {
			t.Helper()
			ts := baseTS + int64(idx)
			task := store.CloudDownloadTask{
				UserID:           env.adminUserID,
				SourceURL:        fmt.Sprintf("http://files.example.test/f%d.txt", idx),
				TargetParentPath: "/",
				RequestedName:    fmt.Sprintf("f%d.txt", idx),
				ConflictAction:   "rename",
				State:            state,
				TotalBytes:       -1,
				CreatedAt:        ts,
				UpdatedAt:        ts,
			}
			if state == store.CloudDownloadStateDone || state == store.CloudDownloadStateFailed || state == store.CloudDownloadStateCanceled {
				task.FinishedAt = ts
			}
			created, err := env.db.CreateCloudDownloadTask(ctx, task, 0, 0)
			if err != nil {
				t.Fatalf("seed task %d (%s): %v", idx, state, err)
			}
			return created
		}

		t1Done := seed(1, store.CloudDownloadStateDone)
		t2Failed := seed(2, store.CloudDownloadStateFailed)
		t3Canceled := seed(3, store.CloudDownloadStateCanceled)
		t4Done := seed(4, store.CloudDownloadStateDone)
		t5Queued := seed(5, store.CloudDownloadStateQueued)
		t6Downloading := seed(6, store.CloudDownloadStateDownloading)

		assertIDs := func(name string, got []service.CloudDownloadTaskView, total int64, wantTotal int64, wantIDs ...string) {
			t.Helper()
			if total != wantTotal {
				t.Fatalf("%s: total = %d, want %d", name, total, wantTotal)
			}
			if len(got) != len(wantIDs) {
				t.Fatalf("%s: len(items) = %d, want %d (items=%+v)", name, len(got), len(wantIDs), got)
			}
			for i, wantID := range wantIDs {
				if got[i].ID != wantID {
					t.Fatalf("%s: items[%d].ID = %q, want %q", name, i, got[i].ID, wantID)
				}
			}
		}

		items, total := listCloudDownloads(t, env, env.adminToken, "status=all")
		assertIDs("all", items, total, 6, t6Downloading.ID, t5Queued.ID, t4Done.ID, t3Canceled.ID, t2Failed.ID, t1Done.ID)

		items, total = listCloudDownloads(t, env, env.adminToken, "status=active")
		assertIDs("active", items, total, 2, t6Downloading.ID, t5Queued.ID)

		items, total = listCloudDownloads(t, env, env.adminToken, "status=finished")
		assertIDs("finished", items, total, 4, t4Done.ID, t3Canceled.ID, t2Failed.ID, t1Done.ID)

		items, total = listCloudDownloads(t, env, env.adminToken, "status=done")
		assertIDs("done", items, total, 2, t4Done.ID, t1Done.ID)

		items, total = listCloudDownloads(t, env, env.adminToken, "status=failed")
		assertIDs("failed", items, total, 1, t2Failed.ID)

		items, total = listCloudDownloads(t, env, env.adminToken, "status=canceled")
		assertIDs("canceled", items, total, 1, t3Canceled.ID)

		items, total = listCloudDownloads(t, env, env.adminToken, "status=queued")
		assertIDs("queued", items, total, 1, t5Queued.ID)

		// Pagination with limit=2 and offset=0,2,4,6
		p0, tot0 := listCloudDownloads(t, env, env.adminToken, "status=all&limit=2&offset=0")
		assertIDs("page0", p0, tot0, 6, t6Downloading.ID, t5Queued.ID)

		p1, tot1 := listCloudDownloads(t, env, env.adminToken, "status=all&limit=2&offset=2")
		assertIDs("page1", p1, tot1, 6, t4Done.ID, t3Canceled.ID)

		p2, tot2 := listCloudDownloads(t, env, env.adminToken, "status=all&limit=2&offset=4")
		assertIDs("page2", p2, tot2, 6, t2Failed.ID, t1Done.ID)

		p3, tot3 := listCloudDownloads(t, env, env.adminToken, "status=all&limit=2&offset=6")
		assertIDs("page3", p3, tot3, 6)

		// Invalid status -> 400
		code, res := doReq(t, http.MethodGet, env.srv.URL+"/api/cloud-download?status=bogus", env.adminToken, nil)
		if code != http.StatusBadRequest || res.OK || res.Error == nil || res.Error.Code != "bad_request" {
			t.Fatalf("GET ?status=bogus expected 400 bad_request, got status=%d res=%+v", code, res)
		}
	})

	t.Run("limit_clamped_to_200", func(t *testing.T) {
		ctx := context.Background()
		env := newCloudDownloadTestEnvWithWorker(t, &fakeCloudFetcher{}, false)

		baseTS := time.Now().Unix() - 500
		const totalTasks = 205
		for i := 0; i < totalTasks; i++ {
			ts := baseTS + int64(i)
			_, err := env.db.CreateCloudDownloadTask(ctx, store.CloudDownloadTask{
				UserID:           env.adminUserID,
				SourceURL:        fmt.Sprintf("http://files.example.test/bulk-%d.txt", i),
				TargetParentPath: "/",
				ResolvedName:     fmt.Sprintf("bulk-%d.txt", i),
				ConflictAction:   "rename",
				State:            store.CloudDownloadStateDone,
				CreatedAt:        ts,
				FinishedAt:       ts,
				UpdatedAt:        ts,
			}, 0, 0)
			if err != nil {
				t.Fatalf("seed bulk task %d: %v", i, err)
			}
		}

		items, total := listCloudDownloads(t, env, env.adminToken, "status=all&limit=500&offset=0")
		if total != totalTasks {
			t.Fatalf("total = %d, want %d", total, totalTasks)
		}
		if len(items) != 200 {
			t.Fatalf("clamped len(items) = %d, want 200", len(items))
		}
		// Verify descending created_at order on page boundary
		if items[0].CreatedAt < items[len(items)-1].CreatedAt {
			t.Fatalf("expected DESC created_at order, first=%d last=%d", items[0].CreatedAt, items[len(items)-1].CreatedAt)
		}

		tail, tailTotal := listCloudDownloads(t, env, env.adminToken, "status=all&limit=50&offset=200")
		if tailTotal != totalTasks || len(tail) != 5 {
			t.Fatalf("tail page expected total=%d len=5, got total=%d len=%d", totalTasks, tailTotal, len(tail))
		}
	})
}
