package auth

import (
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

func TestPasswordTokensScopesAndThrottle(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected error for short password")
	}
	hash, err := HashPassword("strong-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(hash, "strong-pass-123") || VerifyPassword(hash, "wrong") {
		t.Fatal("password verify failed")
	}

	raw, pfx, khash, err := GenerateAPIKey()
	if err != nil || pfx == "" || khash != HashToken(raw) {
		t.Fatalf("GenerateAPIKey invalid: raw=%q pfx=%q err=%v", raw, pfx, err)
	}

	csv, err := NormalizeScopes([]string{"fs:read", "delivery:plan", "fs:read"})
	if err != nil || csv != "fs:read,delivery:plan" {
		t.Fatalf("NormalizeScopes got=(%q, %v)", csv, err)
	}
	if !HasScope(csv, ScopeDeliveryPlan) || HasScope(csv, ScopeMailWrite) {
		t.Fatalf("HasScope mismatch")
	}
	if _, err := NormalizeScopes([]string{"unknown:scope"}); err == nil {
		t.Fatal("expected ErrBadScope")
	}

	th := NewLoginThrottle(10 * time.Second)
	now := time.Now()
	th.RecordFailure("ip:1.2.3.4", now)
	th.RecordFailure("ip:1.2.3.4", now)
	if wait := th.RecordFailure("ip:1.2.3.4", now); wait <= 0 {
		t.Fatalf("expected backoff after 3rd failure, got %v", wait)
	}
	if rem := th.Check("ip:1.2.3.4", now.Add(100*time.Millisecond)); rem <= 0 {
		t.Fatalf("expected active block, got %v", rem)
	}
	th.Reset("ip:1.2.3.4")
	if rem := th.Check("ip:1.2.3.4", now); rem != 0 {
		t.Fatalf("expected 0 after reset, got %v", rem)
	}
}

func TestV1Argon2idAndAPIKeyCompat(t *testing.T) {
	salt := []byte("0123456789abcdef")
	dk := argon2.IDKey([]byte("legacy-pass-123"), salt, 3, 64*1024, 4, 32)
	v1Hash := fmt.Sprintf("$argon2id$v=%d$m=65536,t=3,p=4$%s$%s",
		argon2.Version,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	)
	if !VerifyPassword(v1Hash, "legacy-pass-123") || VerifyPassword(v1Hash, "wrong-pass") {
		t.Fatalf("v1 argon2id password verify failed")
	}
	if !IsAPIKeyToken("xphk_abc") || !IsAPIKeyToken("xph_legacy123") || IsAPIKeyToken("sess_tok") {
		t.Fatalf("IsAPIKeyToken failed")
	}
}
