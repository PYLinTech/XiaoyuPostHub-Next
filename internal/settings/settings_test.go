package settings

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func TestSettingsSecretEncryptionAndHotHooks(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	box, err := secretbox.New([]byte("super-secret-master-key-for-testing-v2"))
	if err != nil {
		t.Fatal(err)
	}
	st := NewStore(db, box)

	var hookFired bool
	st.OnChange(func(_ context.Context, changed []Key) {
		for _, k := range changed {
			if k == KeySiteName {
				hookFired = true
			}
		}
	})

	if err := st.Set(ctx, KeySiteName, "MyPan", 1); err != nil {
		t.Fatal(err)
	}
	if !hookFired || st.Get(ctx, KeySiteName) != "MyPan" {
		t.Fatalf("hookFired=%v site=%q", hookFired, st.Get(ctx, KeySiteName))
	}

	// Secret key must be sealed in DB, never stored in plaintext.
	const rawSecret = `{"nextId":2,"keys":[{"id":1,"key":"abc123"}]}`
	if err := st.Set(ctx, KeyCryptoKeys, rawSecret, 1); err != nil {
		t.Fatal(err)
	}
	var dbVal string
	if err := db.R().QueryRowContext(ctx, `SELECT value FROM system_config WHERE key = ?`, string(KeyCryptoKeys)).Scan(&dbVal); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dbVal, "abc123") {
		t.Fatalf("plaintext secret leaked to DB: %s", dbVal)
	}
	if got := st.Runtime(ctx).Crypto.KeysJSON; got != rawSecret {
		t.Fatalf("decrypted secret mismatch: %q", got)
	}

	// Export omits secrets, Reset restores default.
	exported := st.Export(ctx)
	if _, has := exported[string(KeyCryptoKeys)]; has {
		t.Fatalf("export must omit secret keys")
	}
	if err := st.Reset(ctx, KeySiteName); err != nil {
		t.Fatal(err)
	}
	if st.Get(ctx, KeySiteName) != "XiaoyuPostHub" {
		t.Fatalf("expected default after reset, got %q", st.Get(ctx, KeySiteName))
	}
}

func TestDeliveryLocalDecryptMaxBytes(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	box, err := secretbox.New([]byte("super-secret-master-key-for-testing-v2"))
	if err != nil {
		t.Fatal(err)
	}
	st := NewStore(db, box)

	// 默认值检查
	if got := st.Runtime(ctx).Delivery.LocalDecryptMaxBytes; got != DefaultLocalDecryptMaxBytes {
		t.Fatalf("default LocalDecryptMaxBytes = %d, want %d", got, DefaultLocalDecryptMaxBytes)
	}
	if got := st.Get(ctx, KeyDeliveryLocalDecryptMaxBytes); got != "314572800" {
		t.Fatalf("default raw = %q, want 314572800", got)
	}
	if got := st.Export(ctx)[string(KeyDeliveryLocalDecryptMaxBytes)]; got != "314572800" {
		t.Fatalf("default exported = %q, want 314572800", got)
	}

	// 设置最小/最大合法边界值并验证立即生效与 Get/Export 一致
	validCases := []struct {
		raw  string
		want int64
	}{
		{"1048576", MinLocalDecryptMaxBytes},
		{"2147483648", MaxLocalDecryptMaxBytes},
	}
	for _, tc := range validCases {
		if err := st.Set(ctx, KeyDeliveryLocalDecryptMaxBytes, tc.raw, 1); err != nil {
			t.Fatalf("Set(%q) unexpected error: %v", tc.raw, err)
		}
		if got := st.Runtime(ctx).Delivery.LocalDecryptMaxBytes; got != tc.want {
			t.Fatalf("after Set(%q), Runtime = %d, want %d", tc.raw, got, tc.want)
		}
		if got := st.Get(ctx, KeyDeliveryLocalDecryptMaxBytes); got != tc.raw {
			t.Fatalf("after Set(%q), Get = %q, want %q", tc.raw, got, tc.raw)
		}
		if got := st.Export(ctx)[string(KeyDeliveryLocalDecryptMaxBytes)]; got != tc.raw {
			t.Fatalf("after Set(%q), Export = %q, want %q", tc.raw, got, tc.raw)
		}
	}

	// 非法值必须返回错误且不改变已有值（当前为 2147483648）
	for _, bad := range []string{"", "0", "-1", "1048575", "2147483649", "abc", "1.5", "unlimited"} {
		if err := st.Set(ctx, KeyDeliveryLocalDecryptMaxBytes, bad, 1); err == nil {
			t.Fatalf("Set(%q) expected error, got nil", bad)
		}
		if got := st.Runtime(ctx).Delivery.LocalDecryptMaxBytes; got != MaxLocalDecryptMaxBytes {
			t.Fatalf("after rejected Set(%q), Runtime changed to %d", bad, got)
		}
		if got := st.Get(ctx, KeyDeliveryLocalDecryptMaxBytes); got != "2147483648" {
			t.Fatalf("after rejected Set(%q), Get changed to %q", bad, got)
		}
	}

	// buildRuntime 在原始值损坏或越界时回退默认值
	for _, corrupt := range []string{"", "abc", "0", "-5", "1048575", "2147483649"} {
		m := Defaults()
		m[KeyDeliveryLocalDecryptMaxBytes] = corrupt
		rt := buildRuntime(m)
		if rt.Delivery.LocalDecryptMaxBytes != DefaultLocalDecryptMaxBytes {
			t.Fatalf("buildRuntime(%q) = %d, want default %d", corrupt, rt.Delivery.LocalDecryptMaxBytes, DefaultLocalDecryptMaxBytes)
		}
	}

	// Reset 恢复默认
	if err := st.Reset(ctx, KeyDeliveryLocalDecryptMaxBytes); err != nil {
		t.Fatalf("Reset unexpected error: %v", err)
	}
	if got := st.Runtime(ctx).Delivery.LocalDecryptMaxBytes; got != DefaultLocalDecryptMaxBytes {
		t.Fatalf("after Reset, Runtime = %d, want %d", got, DefaultLocalDecryptMaxBytes)
	}
	if got := st.Get(ctx, KeyDeliveryLocalDecryptMaxBytes); got != "314572800" {
		t.Fatalf("after Reset, Get = %q, want 314572800", got)
	}
}
