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
