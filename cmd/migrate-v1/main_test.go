package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/httpapi"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/webui"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
	"golang.org/x/crypto/argon2"
	_ "modernc.org/sqlite"
)

const testV1DDL = `
CREATE TABLE system_config (key TEXT PRIMARY KEY, value TEXT NOT NULL, value_type TEXT NOT NULL DEFAULT 'string', updated_at INTEGER NOT NULL, updated_by INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE user_groups (name TEXT PRIMARY KEY, display_name TEXT NOT NULL, is_builtin INTEGER NOT NULL DEFAULT 0, permissions INTEGER NOT NULL DEFAULT 0, priority INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL) STRICT;
CREATE TABLE group_quotas (group_name TEXT NOT NULL, quota_key TEXT NOT NULL, limit_value INTEGER NOT NULL, PRIMARY KEY (group_name, quota_key)) STRICT, WITHOUT ROWID;
CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, account TEXT NOT NULL UNIQUE, display_name TEXT NOT NULL DEFAULT '', password_hash TEXT NOT NULL, group_name TEXT NOT NULL, status INTEGER NOT NULL DEFAULT 1, last_action_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL) STRICT;
CREATE TABLE api_keys (id TEXT PRIMARY KEY, user_id INTEGER NOT NULL, name TEXT NOT NULL, key_hash TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL, expires_at INTEGER NOT NULL DEFAULT 0, last_used_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, workspace_path TEXT NOT NULL DEFAULT '/', scopes INTEGER NOT NULL DEFAULT 63) STRICT;
CREATE TABLE invite_codes (id INTEGER PRIMARY KEY AUTOINCREMENT, code_hash TEXT NOT NULL UNIQUE) STRICT;
CREATE TABLE files (checksum TEXT PRIMARY KEY, size_plain INTEGER NOT NULL, pan_file_id TEXT NOT NULL DEFAULT '', pan_object_name TEXT NOT NULL, pan_size_wire INTEGER NOT NULL, enc_algo TEXT NOT NULL, enc_chunk_log2 INTEGER NOT NULL, enc_nonce_prefix INTEGER NOT NULL, enc_salt BLOB NOT NULL, dek_envelope BLOB NOT NULL, kek_key_id TEXT NOT NULL, status INTEGER NOT NULL DEFAULT 1, disable_reason TEXT NOT NULL DEFAULT '', disabled_by INTEGER NOT NULL DEFAULT 0, disabled_at INTEGER NOT NULL DEFAULT 0, ref_count INTEGER NOT NULL DEFAULT 1, archive_purge_at INTEGER NOT NULL DEFAULT 0, created_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL) STRICT;
CREATE TABLE user_nodes (user_id INTEGER NOT NULL, logical_path TEXT NOT NULL, node_type INTEGER NOT NULL, file_checksum TEXT, name TEXT NOT NULL, parent_path TEXT NOT NULL, size_plain INTEGER NOT NULL DEFAULT 0, mtime INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, PRIMARY KEY (user_id, logical_path)) STRICT;
CREATE TABLE archive_batches (id TEXT PRIMARY KEY, user_id INTEGER NOT NULL, user_account TEXT NOT NULL, root_name TEXT NOT NULL, root_path TEXT NOT NULL, node_type INTEGER NOT NULL, size_total INTEGER NOT NULL DEFAULT 0, deleted_at INTEGER NOT NULL, state INTEGER NOT NULL DEFAULT 1, purge_at INTEGER NOT NULL DEFAULT 0, purged_at INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE archive_nodes (id INTEGER PRIMARY KEY AUTOINCREMENT, batch_id TEXT NOT NULL, original_path TEXT NOT NULL, name TEXT NOT NULL, node_type INTEGER NOT NULL, file_checksum TEXT, size_plain INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE shares (id TEXT PRIMARY KEY, owner_id INTEGER NOT NULL, root_path TEXT NOT NULL, kind TEXT NOT NULL, access_mode TEXT NOT NULL, pwd_hash TEXT NOT NULL DEFAULT '', pwd_salt TEXT NOT NULL DEFAULT '', allow_download INTEGER NOT NULL DEFAULT 1, allow_preview INTEGER NOT NULL DEFAULT 1, allow_subpath INTEGER NOT NULL DEFAULT 1, expires_at INTEGER NOT NULL DEFAULT 0, max_deliveries INTEGER NOT NULL DEFAULT 0, visits INTEGER NOT NULL DEFAULT 0, disabled INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL DEFAULT 0, show_sharer_name INTEGER NOT NULL DEFAULT 1, custom_markdown TEXT NOT NULL DEFAULT '', delivery_count INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE pickup_codes (code TEXT PRIMARY KEY, share_id TEXT NOT NULL, max_uses INTEGER NOT NULL DEFAULT 1, used_count INTEGER NOT NULL DEFAULT 0, disabled INTEGER NOT NULL DEFAULT 0, created_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL) STRICT;
CREATE TABLE direct_links (id TEXT PRIMARY KEY, owner_id INTEGER NOT NULL, file_checksum TEXT NOT NULL, source_path TEXT NOT NULL DEFAULT '', source_name TEXT NOT NULL DEFAULT '', mime_type TEXT NOT NULL DEFAULT '', size_plain INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL DEFAULT 0, max_hits INTEGER NOT NULL DEFAULT 0, hits INTEGER NOT NULL DEFAULT 0, disabled INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE TABLE mail_domains (domain TEXT PRIMARY KEY, created_at INTEGER NOT NULL) STRICT;
CREATE TABLE group_mail_domains (group_name TEXT NOT NULL, domain TEXT NOT NULL, receive_enabled INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY (group_name, domain)) STRICT, WITHOUT ROWID;
CREATE TABLE mail_addresses (address TEXT PRIMARY KEY, local_part TEXT NOT NULL, domain TEXT NOT NULL, user_id INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'active', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL) STRICT;
CREATE TABLE mail_unbind_requests (id INTEGER PRIMARY KEY AUTOINCREMENT, address TEXT NOT NULL, user_id INTEGER NOT NULL, status TEXT NOT NULL, reason TEXT NOT NULL, note TEXT NOT NULL, reviewed_by INTEGER NOT NULL, created_at INTEGER NOT NULL, reviewed_at INTEGER NOT NULL) STRICT;
CREATE TABLE mail_messages (id TEXT PRIMARY KEY, message_id TEXT NOT NULL, from_name TEXT NOT NULL, from_address TEXT NOT NULL, subject TEXT NOT NULL, snippet TEXT NOT NULL, sent_at INTEGER NOT NULL, created_at INTEGER NOT NULL, thread_root TEXT NOT NULL, in_reply_to TEXT NOT NULL, size_plain INTEGER NOT NULL, attachment_count INTEGER NOT NULL, spf_result TEXT NOT NULL) STRICT;
CREATE TABLE mail_message_recipients (id INTEGER PRIMARY KEY AUTOINCREMENT, message_id TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL, address TEXT NOT NULL, seq INTEGER NOT NULL) STRICT;
CREATE TABLE mail_parts (id INTEGER PRIMARY KEY AUTOINCREMENT, message_id TEXT NOT NULL, seq INTEGER NOT NULL, kind TEXT NOT NULL, file_name TEXT NOT NULL, content_type TEXT NOT NULL, content_id TEXT NOT NULL, size_plain INTEGER NOT NULL, file_checksum TEXT NOT NULL) STRICT;
CREATE TABLE mailboxes (id INTEGER PRIMARY KEY AUTOINCREMENT, message_id TEXT NOT NULL, user_id INTEGER NOT NULL, role TEXT NOT NULL, is_read INTEGER NOT NULL, is_starred INTEGER NOT NULL, status TEXT NOT NULL, charged_bytes INTEGER NOT NULL, archived_at INTEGER NOT NULL, purge_at INTEGER NOT NULL, created_at INTEGER NOT NULL) STRICT;
CREATE TABLE announcements (id TEXT PRIMARY KEY, kind TEXT NOT NULL, audience TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, enabled INTEGER NOT NULL, pinned INTEGER NOT NULL, expire_at INTEGER NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL) STRICT;
`

func TestMigrateV1UploadAndBootV2(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	srcDBPath := filepath.Join(tmp, "v1.db")
	srcKeyPath := filepath.Join(tmp, "v1-master.key")
	upstreamDir := filepath.Join(tmp, "upstream")
	dstDir := filepath.Join(tmp, "v2-data")

	// v1 master.key (64-char hex like original v1)
	rawMasterHex := []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n")
	if err := os.WriteFile(srcKeyPath, rawMasterHex, 0o600); err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(bytes.TrimSpace(rawMasterHex))
	if err != nil {
		t.Fatal(err)
	}

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	v1SealedCrypto, err := box.Seal(base64.RawURLEncoding.EncodeToString(kek), "crypto.keys")
	if err != nil {
		t.Fatal(err)
	}

	plainFile := []byte("Hello XiaoyuPostHub v1 -> v2 migrated binary payload!")
	sum := sha256.Sum256(plainFile)
	checksum := hex.EncodeToString(sum[:])
	dek, _ := xph.NewDEK()
	hdr, _ := xph.NewHeaderRandom(int64(len(plainFile)), xph.DefaultBlockLog2)
	env, _ := xph.WrapDEK(kek, dek)
	cipherBytes, err := xph.EncryptAll(plainFile, dek, hdr)
	if err != nil {
		t.Fatal(err)
	}
	objRel := "2026/10/06/TESTOBJ-123456.xph"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(upstreamDir, objRel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(upstreamDir, objRel), cipherBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	srcDB, err := sql.Open("sqlite", "file:"+srcDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcDB.Exec(testV1DDL); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	salt := []byte("1234567890abcdef")
	dk := argon2.IDKey([]byte("v1-pass-999"), salt, 3, 64*1024, 4, 32)
	argonHash := fmt.Sprintf("$argon2id$v=%d$m=65536,t=3,p=4$%s$%s",
		argon2.Version, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(dk))

	legacyAPIKey := "xph_test_legacy_api_token_value"
	legacyKeyHash := auth.HashToken(legacyAPIKey)

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := srcDB.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO system_config VALUES ('crypto.keys', ?, 'secret', ?, 1), ('pan123.client_id', 'drop-me', 'string', ?, 1), ('site.direct_link_enabled', 'true', 'bool', ?, 1)`, v1SealedCrypto, now, now, now)
	mustExec(`INSERT INTO user_groups VALUES ('admin', '管理员', 1, ?, 0, ?)`, int64(perm.All), now)
	mustExec(`INSERT INTO group_quotas VALUES ('admin', 'storage.total', 1073741824), ('admin', 'count.pending_uploads', 5)`)
	mustExec(`INSERT INTO users (id, account, display_name, password_hash, group_name, status, last_action_at, created_at, updated_at) VALUES (5, 'pylin', '小雨', ?, 'admin', 1, ?, ?, ?)`, argonHash, now, now, now)
	mustExec(`INSERT INTO api_keys (id, user_id, name, key_hash, prefix, workspace_path, scopes, created_at) VALUES ('key_1', 5, 'legacy-sdk', ?, 'xph_test_leg', '/docs', 11, ?)`, legacyKeyHash, now)
	mustExec(`INSERT INTO files VALUES (?, ?, '', ?, ?, 'AES-256-GCM', 20, ?, ?, ?, 'primary', 1, '', 0, 0, 2, 0, 5, ?, ?)`, checksum, len(plainFile), objRel, len(cipherBytes), int64(hdr.NoncePrefix), hdr.FileSalt[:], env, now, now)
	mustExec(`INSERT INTO files VALUES ('purged_dead', 100, '', 'gone/dead.xph', 180, 'AES-256-GCM', 20, 1, x'01', x'02', 'primary', 4, '', 0, 0, 0, 0, 5, ?, ?)`, now, now)
	mustExec(`INSERT INTO files VALUES ('released_mail_file', 50, '', 'gone/mail3.xph', 130, 'AES-256-GCM', 20, 1, x'01', x'02', 'primary', 3, '', 0, 0, 0, ?, 5, ?, ?)`, now+3600, now, now)
	mustExec(`INSERT INTO user_nodes VALUES (5, '/docs', 1, NULL, 'docs', '/', 0, ?, ?)`, now, now)
	mustExec(`INSERT INTO user_nodes VALUES (5, '/docs/readme.txt', 0, ?, 'readme.txt', '/docs', ?, ?, ?)`, checksum, len(plainFile), now, now)
	mustExec(`INSERT INTO archive_batches VALUES ('arc_live', 5, 'pylin', 'live.txt', '/live.txt', 0, ?, ?, 1, 0, 0)`, len(plainFile), now)
	mustExec(`INSERT INTO archive_nodes (batch_id, original_path, name, node_type, file_checksum, size_plain) VALUES ('arc_live', '/live.txt', 'live.txt', 0, ?, ?)`, checksum, len(plainFile))
	mustExec(`INSERT INTO archive_batches VALUES ('arc_purged', 5, 'pylin', 'old.txt', '/old.txt', 0, 10, ?, 3, 0, ?)`, now, now)
	mustExec(`INSERT INTO archive_nodes (batch_id, original_path, name, node_type, file_checksum, size_plain) VALUES ('arc_purged', '/old.txt', 'old.txt', 0, 'purged_dead', 10)`)
	mustExec(`INSERT INTO shares (id, owner_id, root_path, kind, access_mode, disabled, created_at, updated_at) VALUES ('sh_dead', 5, '/missing', 'folder', 'public', 1, ?, ?)`, now, now)
	mustExec(`INSERT INTO shares (id, owner_id, root_path, kind, access_mode, disabled, created_at, updated_at) VALUES ('sh_live', 5, '/docs', 'folder', 'public', 0, ?, ?)`, now, now)
	mustExec(`INSERT INTO pickup_codes VALUES ('PCUSED', 'sh_live', 1, 1, 0, 5, ?)`, now)
	mustExec(`INSERT INTO pickup_codes VALUES ('PCLIVE', 'sh_live', 2, 0, 0, 5, ?)`, now)
	mustExec(`INSERT INTO direct_links (id, owner_id, file_checksum, source_path, source_name, mime_type, size_plain, created_at, updated_at) VALUES ('dlv1tok', 5, ?, '/docs/readme.txt', 'readme.txt', 'text/plain', ?, ?, ?)`, checksum, len(plainFile), now, now)
	mustExec(`INSERT INTO direct_links (id, owner_id, file_checksum, source_path, source_name, mime_type, size_plain, disabled, created_at, updated_at) VALUES ('dl_dead', 5, 'released_mail_file', '/x', 'x', 'text/plain', 50, 1, ?, ?)`, now, now)
	mustExec(`INSERT INTO mail_domains VALUES ('pylin.cn', ?)`, now)
	mustExec(`INSERT INTO mail_addresses VALUES ('hi@pylin.cn', 'hi', 'pylin.cn', 5, 'active', ?, ?)`, now, now)
	mustExec(`INSERT INTO mail_messages VALUES ('mm_1', '<m1@ext>', 'Ext', 'ext@example.com', 'Hello', 'snippet', ?, ?, '', '', ?, 0, 'pass')`, now, now, len(plainFile))
	mustExec(`INSERT INTO mail_parts (message_id, seq, kind, file_name, content_type, content_id, size_plain, file_checksum) VALUES ('mm_1', 0, 'body', 'body.txt', 'text/plain', '', ?, ?)`, len(plainFile), checksum)
	mustExec(`INSERT INTO mailboxes (message_id, user_id, role, is_read, is_starred, status, charged_bytes, archived_at, purge_at, created_at) VALUES ('mm_1', 5, 'inbox', 0, 0, 'normal', ?, 0, 0, ?)`, len(plainFile), now)
	mustExec(`INSERT INTO mail_messages VALUES ('mm_rel', '<m2@ext>', 'Ext', 'ext@example.com', 'Released', 'snippet', ?, ?, '', '', 50, 0, 'pass')`, now, now)
	mustExec(`INSERT INTO mail_parts (message_id, seq, kind, file_name, content_type, content_id, size_plain, file_checksum) VALUES ('mm_rel', 0, 'body', 'body.json', 'application/json', '', 50, 'released_mail_file')`)
	mustExec(`INSERT INTO mailboxes (message_id, user_id, role, is_read, is_starred, status, charged_bytes, archived_at, purge_at, created_at) VALUES ('mm_rel', 5, 'inbox', 0, 0, 'released', 50, 0, 0, ?)`, now)
	mustExec(`INSERT INTO mail_unbind_requests (address, user_id, status, reason, note, reviewed_by, created_at, reviewed_at) VALUES ('hi@pylin.cn', 5, 'approved', '', '', 1, ?, ?)`, now, now)
	_ = srcDB.Close()

	rep, err := RunMigration(ctx, Config{
		SrcDBPath:        srcDBPath,
		SrcMasterKeyPath: srcKeyPath,
		UpstreamDir:      upstreamDir,
		DstDir:           dstDir,
		CopyMode:         CopyUpload,
		VerifyDecrypt:    true,
		Workers:          2,
		TrustedProxies:   "172.19.0.0/16",
		Storage: storage.BackendConfig{
			ID:     "stg_test_local",
			Name:   "测试迁移本地池",
			Driver: storage.DriverLocal,
			Local:  &storage.LocalConfig{RootDir: filepath.Join(dstDir, "objects"), AtomicWrite: false},
		},
	})
	if err != nil {
		t.Fatalf("RunMigration failed: %v", err)
	}
	if rep.FilesMigrated != 1 || rep.FilesSkippedGone != 2 || rep.ArchiveBatches != 1 || rep.Shares != 1 || rep.PickupCodes != 1 || rep.DirectLinks != 1 || rep.MailMessages != 1 || rep.ObjectsUploaded != 1 || rep.ObjectsVerified != 1 || rep.DBIntegrity != "ok" || rep.ForeignKeyErrors != 0 {
		t.Fatalf("unexpected migration report: %+v", rep)
	}

	// Boot v2 service against migrated dstDir and verify login, API key, webmail & direct link!
	mKey, err := os.ReadFile(filepath.Join(dstDir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	v2Box, _ := secretbox.New(bytes.TrimSpace(mKey))
	v2DB, err := store.Open(filepath.Join(dstDir, "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer v2DB.Close()

	v2Settings := settings.NewStore(v2DB, v2Box)
	if tp := v2Settings.Get(ctx, settings.KeyAuthTrustedProxies); tp != "172.19.0.0/16" {
		t.Fatalf("expected trusted_proxies=172.19.0.0/16, got %q", tp)
	}
	rawCrypto := v2Settings.Get(ctx, settings.KeyCryptoKeys)
	var v2Ring struct {
		NextID int64 `json:"nextId"`
		Keys   []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"keys"`
	}
	if err := json.Unmarshal([]byte(rawCrypto), &v2Ring); err != nil || v2Ring.NextID != 2 || len(v2Ring.Keys) != 1 || v2Ring.Keys[0].ID != 1 {
		t.Fatalf("unexpected v2 crypto.keys: %q err=%v", rawCrypto, err)
	}
	var dbKEKID int64
	if err := v2DB.R().QueryRowContext(ctx, `SELECT kek_key_id FROM files WHERE checksum = ?`, checksum).Scan(&dbKEKID); err != nil || dbKEKID != 1 {
		t.Fatalf("expected migrated file kek_key_id=1, got %d err=%v", dbKEKID, err)
	}

	v2Svc, err := service.NewService(ctx, v2DB, v2Settings, v2Box, service.Options{})
	if err != nil {
		t.Fatalf("v2 NewService failed: %v", err)
	}

	// Verify Argon2id password login
	loginRes, err := v2Svc.Login(ctx, "pylin", "v1-pass-999", "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("migrated Argon2id user login failed: %v", err)
	}
	userP, err := v2Svc.Authenticate(ctx, loginRes.Token, "127.0.0.1", "web")
	if err != nil {
		t.Fatal(err)
	}

	// Verify legacy xph_ API Key authentication & relative workspace /docs
	ap, err := v2Svc.Authenticate(ctx, legacyAPIKey, "127.0.0.1", "sdk")
	if err != nil || ap.User.ID != 5 {
		t.Fatalf("legacy API key auth failed: %+v err=%v", ap, err)
	}
	if list, err := v2Svc.ListNodes(ctx, ap, "/"); err != nil || len(list) != 1 || list[0].LogicalPath != "/readme.txt" {
		t.Fatalf("legacy API key ListNodes(/) failed: %v %+v", err, list)
	}

	// Verify mail body decryption from migrated file using user session
	md, err := v2Svc.GetMyMailDetail(ctx, userP, "mm_1")
	if err != nil || md.TextBody != string(plainFile) {
		t.Fatalf("migrated mail decrypt failed: body=%q err=%v", md.TextBody, err)
	}

	// Verify /d/dlv1tok via HTTP server
	appSrv := httptest.NewServer(httpapi.New(v2Svc, webui.Handler()))
	defer appSrv.Close()
	dlResp, err := http.Get(appSrv.URL + "/d/dlv1tok")
	if err != nil || dlResp.StatusCode != 200 {
		t.Fatalf("migrated direct link failed: err=%v resp=%v", err, dlResp)
	}
	var gotBuf bytes.Buffer
	_, _ = gotBuf.ReadFrom(dlResp.Body)
	_ = dlResp.Body.Close()
	if !bytes.Equal(gotBuf.Bytes(), plainFile) {
		t.Fatalf("migrated direct link content mismatch: %q", gotBuf.String())
	}
}

func TestMigrateV1MultiKeyJSONMapsPrimaryToOne(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	srcDBPath := filepath.Join(tmp, "v1-multi.db")
	srcKeyPath := filepath.Join(tmp, "v1-master.key")
	upstreamDir := filepath.Join(tmp, "upstream")
	dstDir := filepath.Join(tmp, "v2-data")

	rawMasterHex := []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n")
	if err := os.WriteFile(srcKeyPath, rawMasterHex, 0o600); err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(bytes.TrimSpace(rawMasterHex))
	if err != nil {
		t.Fatal(err)
	}

	kekPrimary := make([]byte, 32)
	kekLegacy := make([]byte, 32)
	_, _ = rand.Read(kekPrimary)
	_, _ = rand.Read(kekLegacy)
	multiJSON, _ := json.Marshal(map[string]any{
		"primary": "primary",
		"keys": map[string]string{
			"primary": base64.StdEncoding.EncodeToString(kekPrimary),
			"legacy":  base64.StdEncoding.EncodeToString(kekLegacy),
		},
	})
	v1SealedCrypto, err := box.Seal(string(multiJSON), "crypto.keys")
	if err != nil {
		t.Fatal(err)
	}

	makeObj := func(objRel string, content []byte, kek []byte) (string, []byte, int64, [xph.SaltSize]byte, []byte, int64) {
		sum := sha256.Sum256(content)
		cs := hex.EncodeToString(sum[:])
		dek, _ := xph.NewDEK()
		hdr, _ := xph.NewHeaderRandom(int64(len(content)), xph.DefaultBlockLog2)
		env, _ := xph.WrapDEK(kek, dek)
		cipherBytes, encErr := xph.EncryptAll(content, dek, hdr)
		if encErr != nil {
			t.Fatal(encErr)
		}
		fullPath := filepath.Join(upstreamDir, objRel)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, cipherBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		return cs, env, int64(hdr.NoncePrefix), hdr.FileSalt, cipherBytes, int64(len(cipherBytes))
	}

	plainPrimary := []byte("payload encrypted with v1 primary key")
	plainLegacy := []byte("payload encrypted with v1 legacy key")
	cs1, env1, np1, salt1, _, wire1 := makeObj("2026/10/06/p.xph", plainPrimary, kekPrimary)
	cs2, env2, np2, salt2, _, wire2 := makeObj("2026/10/06/l.xph", plainLegacy, kekLegacy)

	srcDB, err := sql.Open("sqlite", "file:"+srcDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcDB.Exec(testV1DDL); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := srcDB.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO system_config VALUES ('crypto.keys', ?, 'secret', ?, 1)`, v1SealedCrypto, now)
	mustExec(`INSERT INTO user_groups VALUES ('admin', '管理员', 1, ?, 0, ?)`, int64(perm.All), now)
	mustExec(`INSERT INTO users (id, account, display_name, password_hash, group_name, status, last_action_at, created_at, updated_at) VALUES (1, 'pylin', '小雨', 'hash', 'admin', 1, ?, ?, ?)`, now, now, now)
	mustExec(`INSERT INTO files VALUES (?, ?, '', '2026/10/06/p.xph', ?, 'AES-256-GCM', 20, ?, ?, ?, 'primary', 1, '', 0, 0, 1, 0, 1, ?, ?)`, cs1, len(plainPrimary), wire1, np1, salt1[:], env1, now, now)
	mustExec(`INSERT INTO files VALUES (?, ?, '', '2026/10/06/l.xph', ?, 'AES-256-GCM', 20, ?, ?, ?, 'legacy', 1, '', 0, 0, 1, 0, 1, ?, ?)`, cs2, len(plainLegacy), wire2, np2, salt2[:], env2, now, now)
	mustExec(`INSERT INTO user_nodes VALUES (1, '/p.txt', 0, ?, 'p.txt', '/', ?, ?, ?)`, cs1, len(plainPrimary), now, now)
	mustExec(`INSERT INTO user_nodes VALUES (1, '/l.txt', 0, ?, 'l.txt', '/', ?, ?, ?)`, cs2, len(plainLegacy), now, now)
	mustExec(`INSERT INTO direct_links (id, owner_id, file_checksum, source_path, source_name, mime_type, size_plain, created_at, updated_at) VALUES ('dlp', 1, ?, '/p.txt', 'p.txt', 'text/plain', ?, ?, ?)`, cs1, len(plainPrimary), now, now)
	mustExec(`INSERT INTO direct_links (id, owner_id, file_checksum, source_path, source_name, mime_type, size_plain, created_at, updated_at) VALUES ('dll', 1, ?, '/l.txt', 'l.txt', 'text/plain', ?, ?, ?)`, cs2, len(plainLegacy), now, now)
	_ = srcDB.Close()

	rep, err := RunMigration(ctx, Config{
		SrcDBPath:        srcDBPath,
		SrcMasterKeyPath: srcKeyPath,
		UpstreamDir:      upstreamDir,
		DstDir:           dstDir,
		CopyMode:         CopyUpload,
		VerifyDecrypt:    true,
		Workers:          2,
		Storage: storage.BackendConfig{
			ID:     "stg_test_local",
			Name:   "测试多密钥迁移",
			Driver: storage.DriverLocal,
			Local:  &storage.LocalConfig{RootDir: filepath.Join(dstDir, "objects"), AtomicWrite: true},
		},
	})
	if err != nil {
		t.Fatalf("RunMigration failed: %v", err)
	}
	if rep.FilesMigrated != 2 || rep.ObjectsVerified != 2 {
		t.Fatalf("unexpected report: %+v", rep)
	}

	mKey, _ := os.ReadFile(filepath.Join(dstDir, "master.key"))
	v2Box, _ := secretbox.New(bytes.TrimSpace(mKey))
	v2DB, err := store.Open(filepath.Join(dstDir, "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer v2DB.Close()

	var id1, id2 int64
	if err := v2DB.R().QueryRowContext(ctx, `SELECT kek_key_id FROM files WHERE checksum = ?`, cs1).Scan(&id1); err != nil || id1 != 1 {
		t.Fatalf("expected primary -> 1, got %d err=%v", id1, err)
	}
	if err := v2DB.R().QueryRowContext(ctx, `SELECT kek_key_id FROM files WHERE checksum = ?`, cs2).Scan(&id2); err != nil || id2 != 2 {
		t.Fatalf("expected legacy -> 2, got %d err=%v", id2, err)
	}

	v2Settings := settings.NewStore(v2DB, v2Box)
	v2Svc, err := service.NewService(ctx, v2DB, v2Settings, v2Box, service.Options{})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	appSrv := httptest.NewServer(httpapi.New(v2Svc, nil))
	defer appSrv.Close()

	for token, want := range map[string][]byte{"dlp": plainPrimary, "dll": plainLegacy} {
		resp, err := http.Get(appSrv.URL + "/d/" + token)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("direct link %s failed: %v %v", token, err, resp)
		}
		got, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !bytes.Equal(got, want) {
			t.Fatalf("direct link %s mismatch: got=%q want=%q", token, got, want)
		}
	}
}
