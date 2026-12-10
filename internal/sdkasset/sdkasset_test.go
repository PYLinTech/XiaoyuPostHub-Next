package sdkasset

import (
	"archive/zip"
	"bytes"
	"io"
	"path"
	"strings"
	"testing"
)

func TestZipContainsCleanUserOnlySDK(t *testing.T) {
	if Version != "v5" {
		t.Fatalf("Version = %q, want v5", Version)
	}
	raw, err := Zip()
	if err != nil {
		t.Fatalf("Zip() error: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("zip.NewReader error: %v", err)
	}

	required := map[string]bool{
		"README.md":                           false,
		"config.json":                         false,
		"curl/README.md":                      false,
		"go/go.mod":                           false,
		"go/main.go":                          false,
		"node/xiaoyuposthub-next-sdk-v5.mjs":  false,
		"python/xiaoyuposthub_next_sdk_v5.py": false,
		"web/browser-delivery.mjs":            false,
	}
	forbiddenTokens := []string{
		"123pan",
		"向 123",
		"123 地址",
		"123 回源",
		"123 直链",
		"/api/cdn/auth",
		"code 1051",
		"ph.pylin.cn",
		"xph_",
		"/api/admin",
	}

	for _, f := range zr.File {
		if strings.Contains(f.Name, "__pycache__") || isJunkAsset(path.Base(f.Name)) {
			t.Fatalf("unexpected junk entry in zip: %s", f.Name)
		}
		if _, ok := required[f.Name]; ok {
			required[f.Name] = true
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		body, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		text := string(body)
		for _, tok := range forbiddenTokens {
			if strings.Contains(text, tok) {
				t.Fatalf("forbidden token %q found in %s", tok, f.Name)
			}
		}
	}

	for name, seen := range required {
		if !seen {
			t.Fatalf("required entry missing from zip: %s", name)
		}
	}
}
