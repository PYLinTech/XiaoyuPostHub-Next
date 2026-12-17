package httpapi_test

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/httpapi"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func TestClientStreamNamespace(t *testing.T) {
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
		TempDir: filepath.Join(tmp, "tmp"),
	})
	if err != nil {
		t.Fatal(err)
	}

	const fakeSPAHTML = "<!DOCTYPE html><html><head><title>XiaoyuPostHub</title></head><body><div id=\"app\"></div></body></html>"
	fakeSPA := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(fakeSPAHTML))
		}
	})

	appSrv := httptest.NewServer(httpapi.New(svc, fakeSPA))
	defer appSrv.Close()

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Sanity check: ordinary SPA route still reaches fakeSPA and returns HTML.
	spaResp, err := client.Get(appSrv.URL + "/files")
	if err != nil {
		t.Fatalf("GET /files failed: %v", err)
	}
	spaBody, err := io.ReadAll(spaResp.Body)
	_ = spaResp.Body.Close()
	if err != nil {
		t.Fatalf("read /files body failed: %v", err)
	}
	if spaResp.StatusCode != http.StatusOK || !strings.Contains(string(spaBody), "<!DOCTYPE html>") {
		t.Fatalf("expected SPA fallback 200 HTML for /files, got status=%d body=%q", spaResp.StatusCode, string(spaBody))
	}

	cases := []struct {
		name   string
		method string
		path   string
	}{
		{name: "GET uuid", method: http.MethodGet, path: "/__xph_stream/550e8400-e29b-41d4-a716-446655440000"},
		{name: "HEAD uuid", method: http.MethodHead, path: "/__xph_stream/550e8400-e29b-41d4-a716-446655440000"},
		{name: "GET exact root", method: http.MethodGet, path: "/__xph_stream"},
		{name: "HEAD exact root", method: http.MethodHead, path: "/__xph_stream"},
		{name: "GET trailing slash", method: http.MethodGet, path: "/__xph_stream/"},
		{name: "GET with query", method: http.MethodGet, path: "/__xph_stream/abc?x=1"},
		{name: "HEAD with query", method: http.MethodHead, path: "/__xph_stream/abc?x=1"},
		{name: "POST uuid", method: http.MethodPost, path: "/__xph_stream/550e8400-e29b-41d4-a716-446655440000"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, appSrv.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s %s failed: %v", tc.method, tc.path, err)
			}
			bodyBytes, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil {
				t.Fatalf("read body failed: %v", readErr)
			}

			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusNotFound)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
				t.Fatalf("Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
			}
			if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("Cache-Control = %q, want %q", cc, "no-store")
			}
			if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want %q", nosniff, "nosniff")
			}
			if cd := resp.Header.Get("Content-Disposition"); cd != "" {
				t.Fatalf("Content-Disposition = %q, want empty", cd)
			}

			bodyStr := string(bodyBytes)
			if strings.Contains(bodyStr, "<!DOCTYPE html>") || strings.Contains(bodyStr, "XiaoyuPostHub") {
				t.Fatalf("unexpected SPA HTML in response body: %q", bodyStr)
			}
			if tc.method == http.MethodHead {
				if len(bodyBytes) != 0 {
					t.Fatalf("HEAD body len = %d, want 0", len(bodyBytes))
				}
			} else if bodyStr != "Not Found" {
				t.Fatalf("body = %q, want %q", bodyStr, "Not Found")
			}
		})
	}
}
