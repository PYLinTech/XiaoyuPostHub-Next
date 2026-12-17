package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/safenet"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/vpath"
)

func TestSanitizeCloudFileName(t *testing.T) {
	longChinese := strings.Repeat("中文报告", 40) + ".pdf" // 480 + 4 = 484 bytes
	longNoExt := strings.Repeat("测试", 100)             // 600 bytes

	tests := []struct {
		name      string
		raw       string
		want      string
		checkFunc func(t *testing.T, got string)
	}{
		{
			name: "normal filename",
			raw:  "archive.tar.gz",
			want: "archive.tar.gz",
		},
		{
			name: "posix path traversal",
			raw:  "../../evil.txt",
			want: "evil.txt",
		},
		{
			name: "windows backslash path traversal",
			raw:  `..\..\a.txt`,
			want: "a.txt",
		},
		{
			name: "mixed slashes",
			raw:  `foo/bar\baz.bin`,
			want: "baz.bin",
		},
		{
			name: "control characters stripped",
			raw:  "re\x00po\r\nrt\t\x7f.pdf",
			want: "report.pdf",
		},
		{
			name: "leading spaces and trailing dots spaces",
			raw:  "   report.txt . ..  ",
			want: "report.txt",
		},
		{
			name: "only dots and spaces rejected",
			raw:  "  . . ..  ",
			want: "",
		},
		{
			name: "dot and dotdot rejected",
			raw:  "..",
			want: "",
		},
		{
			name: "single dot rejected",
			raw:  ".",
			want: "",
		},
		{
			name: "empty rejected",
			raw:  "   ",
			want: "",
		},
		{
			name: "reserved __xph exact lowercase",
			raw:  "__xph",
			want: "file___xph",
		},
		{
			name: "reserved __XPH prefix case-insensitive",
			raw:  "__XPH_backup.zip",
			want: "file___XPH_backup.zip",
		},
		{
			name: "overlong chinese name preserves extension and valid utf8",
			raw:  longChinese,
			checkFunc: func(t *testing.T, got string) {
				t.Helper()
				if got == "" {
					t.Fatal("expected non-empty truncated name")
				}
				if len(got) > vpath.MaxNameBytes {
					t.Fatalf("len=%d exceeds MaxNameBytes=%d", len(got), vpath.MaxNameBytes)
				}
				if !utf8.ValidString(got) {
					t.Fatalf("truncated name is not valid UTF-8: %q", got)
				}
				if !strings.HasSuffix(got, ".pdf") {
					t.Fatalf("expected .pdf extension preserved, got %q", got)
				}
				if _, err := vpath.ValidateName(got); err != nil {
					t.Fatalf("vpath.ValidateName(%q) failed: %v", got, err)
				}
			},
		},
		{
			name: "overlong chinese name without extension stays valid utf8",
			raw:  longNoExt,
			checkFunc: func(t *testing.T, got string) {
				t.Helper()
				if got == "" || len(got) > vpath.MaxNameBytes || !utf8.ValidString(got) {
					t.Fatalf("invalid truncated name: len=%d valid=%v got=%q", len(got), utf8.ValidString(got), got)
				}
				if _, err := vpath.ValidateName(got); err != nil {
					t.Fatalf("vpath.ValidateName(%q) failed: %v", got, err)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeCloudFileName(tc.raw)
			if tc.checkFunc != nil {
				tc.checkFunc(t, got)
				return
			}
			if got != tc.want {
				t.Fatalf("sanitizeCloudFileName(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestResolveCloudDownloadName(t *testing.T) {
	tests := []struct {
		name        string
		requested   string
		disposition string
		finalURL    string
		contentType string
		want        string
	}{
		{
			name:        "explicit requested name wins",
			requested:   "custom.pdf",
			disposition: `attachment; filename="ignored.txt"`,
			finalURL:    "https://example.com/files/other.zip?token=secret",
			contentType: "application/zip",
			want:        "custom.pdf",
		},
		{
			name:        "content disposition traversal sanitized",
			disposition: `attachment; filename="../../evil.txt"`,
			finalURL:    "https://example.com/download",
			contentType: "text/plain",
			want:        "evil.txt",
		},
		{
			name:        "content disposition backslash sanitized",
			disposition: `attachment; filename="..\\..\\a.txt"`,
			finalURL:    "https://example.com/download",
			contentType: "text/plain",
			want:        "a.txt",
		},
		{
			name:        "invalid content disposition falls back to url basename without query",
			disposition: `attachment; filename="..."`,
			finalURL:    "https://cdn.example.com/dl/hello%20world.zip?token=supersecret&sig=123",
			contentType: "application/octet-stream",
			want:        "hello world.zip",
		},
		{
			name:        "url with trailing slash falls back to content type pdf",
			disposition: "",
			finalURL:    "https://cdn.example.com/files/?download=1",
			contentType: "application/pdf; charset=utf-8",
			want:        "download.pdf",
		},
		{
			name:        "url root falls back to content type unknown bin",
			disposition: "",
			finalURL:    "https://cdn.example.com/?a=1",
			contentType: "application/x-custom-blob",
			want:        "download.bin",
		},
		{
			name:        "url dotdot falls back to content type image",
			disposition: "",
			finalURL:    "https://cdn.example.com/files/..",
			contentType: "IMAGE/PNG",
			want:        "download.png",
		},
		{
			name:        "reserved __xph in url prefixed",
			disposition: "",
			finalURL:    "https://cdn.example.com/__xph?x=1",
			contentType: "application/octet-stream",
			want:        "file___xph",
		},
		{
			name:        "content type mappings",
			disposition: "",
			finalURL:    "https://cdn.example.com/",
			contentType: "video/mp4",
			want:        "download.mp4",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveCloudDownloadName(tc.requested, tc.disposition, tc.finalURL, tc.contentType)
			if got != tc.want {
				t.Fatalf("resolveCloudDownloadName(%q, %q, %q, %q) = %q, want %q",
					tc.requested, tc.disposition, tc.finalURL, tc.contentType, got, tc.want)
			}
		})
	}
}

func TestClassifyCloudDownloadError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode string
		wantMsg  string
	}{
		{
			name:     "invalid url",
			err:      fmt.Errorf("%w: bad scheme ftp://127.0.0.1", safenet.ErrInvalidURL),
			wantCode: "invalid_url",
			wantMsg:  "下载链接格式无效",
		},
		{
			name:     "blocked host",
			err:      fmt.Errorf("%w: metadata.google.internal", safenet.ErrBlockedHost),
			wantCode: "ssrf_blocked",
			wantMsg:  "下载链接指向不被允许的网络地址",
		},
		{
			name:     "blocked ip",
			err:      fmt.Errorf("%w: 127.0.0.1", safenet.ErrBlockedIP),
			wantCode: "ssrf_blocked",
			wantMsg:  "下载链接指向不被允许的网络地址",
		},
		{
			name:     "invalid redirect wrapping invalid url",
			err:      fmt.Errorf("%w: %w", safenet.ErrInvalidRedirect, safenet.ErrInvalidURL),
			wantCode: "ssrf_blocked",
			wantMsg:  "下载链接指向不被允许的网络地址",
		},
		{
			name:     "protocol downgrade",
			err:      fmt.Errorf("%w: https to http", safenet.ErrProtocolDowngrade),
			wantCode: "protocol_downgrade",
			wantMsg:  "重定向不允许从 https 降级到 http",
		},
		{
			name:     "too many redirects",
			err:      fmt.Errorf("%w: 6 hops", safenet.ErrTooManyRedirects),
			wantCode: "too_many_redirects",
			wantMsg:  "重定向次数过多",
		},
		{
			name:     "deadline exceeded",
			err:      fmt.Errorf("read failed: %w", context.DeadlineExceeded),
			wantCode: "timeout",
			wantMsg:  "下载超时",
		},
		{
			name:     "canceled",
			err:      fmt.Errorf("stopped: %w", context.Canceled),
			wantCode: "interrupted",
			wantMsg:  "任务已中断或已取消",
		},
		{
			name:     "generic network error strips sensitive details",
			err:      errors.New("dial tcp 127.0.0.1:8080: secret-upstream-body connection refused"),
			wantCode: "network_error",
			wantMsg:  "无法连接下载地址或连接中断",
		},
	}

	sensitiveFragments := []string{"127.0.0.1", "secret-upstream-body", "dial tcp", "metadata.google.internal"}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := classifyCloudDownloadError(tc.err)
			if code != tc.wantCode || msg != tc.wantMsg {
				t.Fatalf("classifyCloudDownloadError(%v) = (%q, %q), want (%q, %q)",
					tc.err, code, msg, tc.wantCode, tc.wantMsg)
			}
			for _, frag := range sensitiveFragments {
				if strings.Contains(code, frag) || strings.Contains(msg, frag) {
					t.Fatalf("sensitive fragment %q leaked in (%q, %q)", frag, code, msg)
				}
			}
		})
	}
}

func TestCloudDownloadURLRedactionAndView(t *testing.T) {
	raw := "https://user:pass@Example.COM/files/doc.pdf?token=secret-token&sig=xyz#frag"
	redacted := safenet.RedactURL(raw)
	if strings.Contains(redacted, "secret-token") || strings.Contains(redacted, "user:pass") || strings.Contains(redacted, "frag") {
		t.Fatalf("redacted URL leaked sensitive content: %q", redacted)
	}
	if redacted != "https://example.com/files/doc.pdf?<redacted>" {
		t.Fatalf("unexpected redacted URL: %q", redacted)
	}

	svc := &Service{}
	p := Principal{
		APIKeyID:  "ak_1",
		Workspace: "/ws",
		User:      store.User{ID: 7},
	}
	view := svc.cloudDownloadView(context.Background(), p, store.CloudDownloadTask{
		ID:               "cdl_1",
		UserID:           7,
		SourceURL:        raw,
		FinalURL:         "https://cdn.example.com/doc.pdf?<redacted>",
		TargetParentPath: "/ws/sub",
		RequestedName:    "req.pdf",
		ResolvedName:     "resolved.pdf",
		ConflictAction:   "rename",
		State:            store.CloudDownloadStateDownloading,
		ResultPath:       "/ws/sub/resolved.pdf",
	}, false)

	if view.URL != "https://example.com/files/doc.pdf?<redacted>" {
		t.Fatalf("view.URL leaked or unexpected: %q", view.URL)
	}
	if view.ParentPath != "/sub" || view.ResultPath != "/sub/resolved.pdf" {
		t.Fatalf("workspace paths not mapped: parent=%q result=%q", view.ParentPath, view.ResultPath)
	}
	if view.FileName != "resolved.pdf" || view.RequestedFileName != "req.pdf" {
		t.Fatalf("file names mismatch: file=%q req=%q", view.FileName, view.RequestedFileName)
	}
}

func TestCleanupStaleCloudDownloadTempFiles(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	oldTime := now.Add(-2 * time.Hour)
	newTime := now.Add(-10 * time.Minute)

	staleCDL := filepath.Join(dir, "cdl-task1-old")
	freshCDL := filepath.Join(dir, "cdl-task2-new")
	staleOther := filepath.Join(dir, "ingest-other-old")
	for _, p := range []string{staleCDL, freshCDL, staleOther} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(staleCDL, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(freshCDL, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(staleOther, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	svc := &Service{TempDir: dir}
	svc.cleanupStaleCloudDownloadTempFiles(now.Add(-1 * time.Hour).Unix())

	if _, err := os.Stat(staleCDL); !os.IsNotExist(err) {
		t.Fatalf("expected stale cdl file removed, err=%v", err)
	}
	if _, err := os.Stat(freshCDL); err != nil {
		t.Fatalf("expected fresh cdl file kept, err=%v", err)
	}
	if _, err := os.Stat(staleOther); err != nil {
		t.Fatalf("expected non-cdl file kept, err=%v", err)
	}
}
