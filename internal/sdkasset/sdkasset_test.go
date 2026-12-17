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
	if Version != "v6" {
		t.Fatalf("Version = %q, want v6", Version)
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
		"node/xiaoyuposthub-next-sdk-v6.mjs":  false,
		"python/xiaoyuposthub_next_sdk_v6.py": false,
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
		"showSaveFilePicker",
		"tryOpenDiskSink",
		"File System Access",
		"createWritable",
		"savedAs",
		"DEFAULT_STREAM_THRESHOLD",
		"streamToDiskAbove",
		"openDiskSink",
		"MAX_LOCAL_DECRYPT_BYTES",
		"300 * 1024 * 1024",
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
		if f.Name == "web/browser-delivery.mjs" {
			for _, want := range []string{"localDecryptMaxBytes", "resolveLocalDecryptLimit"} {
				if !strings.Contains(text, want) {
					t.Fatalf("expected token %q missing from %s", want, f.Name)
				}
			}
		}
	}

	for name, seen := range required {
		if !seen {
			t.Fatalf("required entry missing from zip: %s", name)
		}
	}
}
