package storage

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockCOSServer struct {
	mu        sync.Mutex
	objects   map[string][]byte
	uploads   map[string]map[int][]byte
	seq       int
	lastAuth  string
	lastQuery url.Values
}

func newMockCOSServer() *mockCOSServer {
	return &mockCOSServer{
		objects: make(map[string][]byte),
		uploads: make(map[string]map[int][]byte),
	}
}

func (m *mockCOSServer) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.lastAuth = r.Header.Get("Authorization")
		m.lastQuery = r.URL.Query()
		m.mu.Unlock()

		key := strings.TrimPrefix(r.URL.Path, "/")
		q := r.URL.Query()

		if key == "" && r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}

		// Presign verification check
		if q.Get("q-signature") != "" {
			if q.Get("q-ak") == "" || q.Get("q-sign-algorithm") != "sha1" {
				http.Error(w, "invalid presign", http.StatusForbidden)
				return
			}
		} else if !strings.Contains(r.Header.Get("Authorization"), "q-signature=") {
			http.Error(w, "missing auth", http.StatusForbidden)
			return
		}

		if r.Method == http.MethodPost && q.Has("uploads") {
			m.mu.Lock()
			m.seq++
			uid := fmt.Sprintf("upload-%d", m.seq)
			m.uploads[uid] = make(map[int][]byte)
			m.mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, uid)
			return
		}

		if r.Method == http.MethodPost && q.Has("uploadId") {
			uid := q.Get("uploadId")
			var req cosCompleteMultipartReq
			if err := xml.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			m.mu.Lock()
			parts := m.uploads[uid]
			if parts == nil {
				m.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			sort.Slice(req.Parts, func(i, j int) bool { return req.Parts[i].PartNumber < req.Parts[j].PartNumber })
			var buf bytes.Buffer
			for _, p := range req.Parts {
				buf.Write(parts[p.PartNumber])
			}
			m.objects[key] = buf.Bytes()
			delete(m.uploads, uid)
			m.mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<CompleteMultipartUploadResult/>`))
			return
		}

		if r.Method == http.MethodPut && q.Has("uploadId") {
			uid := q.Get("uploadId")
			pno, _ := strconv.Atoi(q.Get("partNumber"))
			body, _ := io.ReadAll(r.Body)
			sum := md5.Sum(body)
			etag := hex.EncodeToString(sum[:])
			m.mu.Lock()
			if m.uploads[uid] == nil {
				m.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			m.uploads[uid][pno] = body
			m.mu.Unlock()
			w.Header().Set("ETag", `"`+etag+`"`)
			w.WriteHeader(http.StatusOK)
			return
		}

		if r.Method == http.MethodDelete && q.Has("uploadId") {
			uid := q.Get("uploadId")
			m.mu.Lock()
			delete(m.uploads, uid)
			m.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}

		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			sum := md5.Sum(body)
			m.mu.Lock()
			m.objects[key] = body
			m.mu.Unlock()
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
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
			w.Header().Set("ETag", `"mock-etag"`)
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			m.mu.Lock()
			data, ok := m.objects[key]
			m.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			if rng := r.Header.Get("Range"); strings.HasPrefix(rng, "bytes=") {
				spec := strings.TrimPrefix(rng, "bytes=")
				parts := strings.SplitN(spec, "-", 2)
				start, _ := strconv.Atoi(parts[0])
				end := len(data) - 1
				if parts[1] != "" {
					end, _ = strconv.Atoi(parts[1])
				}
				if end >= len(data) {
					end = len(data) - 1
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
			_, ok := m.objects[key]
			delete(m.objects, key)
			m.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

func TestCOSStoreDualEndpointMultipartRangeAndPresign(t *testing.T) {
	internalMock := newMockCOSServer()
	publicMock := newMockCOSServer()
	internalSrv := httptest.NewServer(internalMock.handler())
	defer internalSrv.Close()
	publicSrv := httptest.NewServer(publicMock.handler())
	defer publicSrv.Close()

	// Share object map so uploads to internal endpoint are visible on public presign endpoint.
	publicMock.objects = internalMock.objects

	ctx := context.Background()
	store, err := NewCOSStore(ObjectConfig{
		Provider:              ProviderCOS,
		AccessKeyID:           "AKIDtest123456",
		AccessKeySecret:       "SecretKeytest123456",
		Bucket:                "cos-sh-1334714800",
		Region:                "ap-shanghai",
		Prefix:                "xph-v2",
		EndpointInternal:      internalSrv.URL,
		EndpointPublic:        publicSrv.URL,
		ServerFetchMode:       FetchInternal,
		DirectDownloadEnabled: true,
		PresignTTLSeconds:     600,
	}, 8<<20, 4)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Multipart upload -> Stat -> Range -> PresignGet (hits public endpoint) -> Delete
	key := "2026/12/06/video.xph"
	uid, err := store.InitMultipart(ctx, key, "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	p1, err := store.UploadPart(ctx, key, uid, 1, bytes.NewReader([]byte("PART1-DATA-")), 11)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := store.UploadPart(ctx, key, uid, 2, bytes.NewReader([]byte("PART2-DATA")), 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteMultipart(ctx, key, uid, []UploadedPart{p2, p1}); err != nil {
		t.Fatal(err)
	}

	info, err := store.Stat(ctx, key)
	if err != nil || info.Size != 21 {
		t.Fatalf("Stat got=(%+v, %v)", info, err)
	}

	rc, total, err := store.OpenRange(ctx, key, 6, 9)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if total != 21 || string(got) != "DATA-PART" {
		t.Fatalf("Range mismatch: total=%d got=%q", total, got)
	}

	presigned, err := store.PresignGet(ctx, key, 5*time.Minute, PresignOptions{FileName: "测试.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(presigned, publicSrv.URL+"/xph-v2/2026/12/06/video.xph?") {
		t.Fatalf("expected presigned URL on public endpoint, got %s", presigned)
	}
	res, err := http.Get(presigned)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != 200 || string(body) != "PART1-DATA-PART2-DATA" {
		t.Fatalf("presigned GET failed: status=%d body=%q", res.StatusCode, body)
	}

	probe, err := Probe(ctx, store, true)
	if err != nil || !probe.OK || !probe.PresignOK {
		t.Fatalf("Probe failed: %+v err=%v", probe, err)
	}

	if err := store.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
}

func TestResolveCOSBaseURL(t *testing.T) {
	u1, err := resolveCOSBaseURL("http://cos.ap-shanghai.myqcloud.com", "cos-sh-1334714800")
	if err != nil || u1.Host != "cos-sh-1334714800.cos.ap-shanghai.myqcloud.com" {
		t.Fatalf("unexpected bare endpoint resolution: %v %v", u1, err)
	}
	u2, err := resolveCOSBaseURL("https://cos.pylin.cn", "cos-sh-1334714800")
	if err != nil || u2.Host != "cos.pylin.cn" {
		t.Fatalf("unexpected custom CDN endpoint resolution: %v %v", u2, err)
	}
	u3, err := resolveCOSBaseURL("https://cos-sh-1334714800.cos.ap-shanghai.myqcloud.com", "cos-sh-1334714800")
	if err != nil || u3.Host != "cos-sh-1334714800.cos.ap-shanghai.myqcloud.com" {
		t.Fatalf("unexpected already-bucket-prefixed resolution: %v %v", u3, err)
	}
}

func TestCOSNoOverwriteRequestsRecognizeExistingObject(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-cos-forbid-overwrite") != "true" {
			http.Error(w, "missing overwrite guard", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusConflict)
	}))
	defer server.Close()

	backing, err := NewCOSStore(ObjectConfig{
		Provider: ProviderCOS, AccessKeyID: "test-access-key", AccessKeySecret: "test-secret",
		Bucket: "test-bucket-1000000000", Region: "ap-shanghai",
		EndpointPublic: server.URL, ServerFetchMode: FetchPublic,
	}, 8<<20, 2)
	if err != nil {
		t.Fatal(err)
	}
	const key = "objects/existing.xph"
	safe := PutOptions{ForbidOverwrite: true}
	if err := backing.Put(ctx, key, bytes.NewBufferString("new"), 3, safe); !errors.Is(err, ErrObjectExists) {
		t.Fatalf("put: %v", err)
	}
	if _, err := backing.InitMultipart(ctx, key, "application/octet-stream", safe); !errors.Is(err, ErrObjectExists) {
		t.Fatalf("init multipart: %v", err)
	}
	if err := backing.CompleteMultipart(ctx, key, "test-upload", []UploadedPart{{PartNumber: 1, ETag: "test"}}, safe); !errors.Is(err, ErrObjectExists) {
		t.Fatalf("complete multipart: %v", err)
	}
}
