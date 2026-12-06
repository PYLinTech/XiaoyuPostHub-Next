package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
)

func TestStoreSchemaMultiStorageAndSafetyGuards(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "xph.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}
	// Idempotent second call.
	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}

	// Create two storage backends; setting second as default atomically clears first.
	s1, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name:                "本地存储1",
		Driver:              storage.DriverLocal,
		Status:              storage.StatusActive,
		IsDefault:           true,
		Priority:            10,
		QuotaBytes:          1024 * 1024 * 1024,
		MaxFileBytes:        100 * 1024 * 1024,
		UploadChunkBytes:    8 << 20,
		UploadConcurrency:   4,
		DownloadConcurrency: 16,
		DeliveryPolicy:      storage.DeliveryProxyPreferred,
		ConfigEncJSON:       `{"enc":"1"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name:                "上海COS主桶",
		Driver:              storage.DriverCOS,
		Status:              storage.StatusActive,
		IsDefault:           true,
		Priority:            5,
		QuotaBytes:          10 * 1024 * 1024 * 1024,
		UploadChunkBytes:    16 << 20,
		UploadConcurrency:   6,
		DownloadConcurrency: 32,
		DeliveryPolicy:      storage.DeliveryDirectPreferred,
		ConfigEncJSON:       `{"enc":"2"}`,
	})
	if err != nil {
		t.Fatal(err)
	}

	list, err := ListStorageBackends(ctx, db)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListStorageBackends len=%d err=%v", len(list), err)
	}
	if !list[0].IsDefault || list[0].ID != s2.ID {
		t.Fatalf("expected s2 to be sole default, got %+v", list)
	}
	if list[1].IsDefault {
		t.Fatalf("expected s1 default cleared, got %+v", list[1])
	}

	// Switch default back to s1.
	if err := SetDefaultStorageBackend(ctx, db, s1.ID); err != nil {
		t.Fatal(err)
	}
	got1, err := GetStorageBackend(ctx, db, s1.ID)
	if err != nil || !got1.IsDefault {
		t.Fatalf("expected s1 default after switch, got %+v err=%v", got1, err)
	}

	// Update quota/chunk/concurrency on s2.
	s2.QuotaBytes = 20 * 1024 * 1024 * 1024
	s2.UploadChunkBytes = 32 << 20
	s2.UploadConcurrency = 8
	s2.IsDefault = false
	if _, err := UpdateStorageBackend(ctx, db, s2); err != nil {
		t.Fatal(err)
	}

	// Insert a file bound to s2 and verify usage aggregation + non-empty deletion guard.
	now := time.Now().Unix()
	_, err = db.W().ExecContext(ctx, `
		INSERT INTO files (
			checksum, storage_id, object_key, size_plain, size_wire,
			enc_algo, enc_chunk_log2, enc_nonce_prefix, enc_salt, dek_envelope, kek_key_id,
			status, ref_count, created_at, updated_at
		) VALUES ('abc123', ?, '2026/12/06/obj.xph', 1000, 1080, 'AES-256-GCM', 20, 1, X'00', X'01', 'primary', 1, 1, ?, ?)`,
		s2.ID, now, now)
	if err != nil {
		t.Fatal(err)
	}

	usage, err := StorageUsageMap(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if usage[s2.ID].ObjectCount != 1 || usage[s2.ID].UsedBytes != 1080 {
		t.Fatalf("unexpected usage map: %+v", usage[s2.ID])
	}

	if err := DeleteStorageBackend(ctx, db, s2.ID); !errors.Is(err, ErrStorageInUse) {
		t.Fatalf("expected ErrStorageInUse, got %v", err)
	}
	if err := DeleteStorageBackend(ctx, db, s1.ID); err != nil {
		t.Fatalf("expected empty s1 deletion to succeed, got %v", err)
	}

	// IntegrityCheck + BackupTo.
	checks, err := db.IntegrityCheck(ctx)
	if err != nil || len(checks) != 1 || checks[0] != "ok" {
		t.Fatalf("IntegrityCheck failed: %v %v", checks, err)
	}
	backupPath := filepath.Join(tmp, "backup.db")
	if err := db.BackupTo(ctx, backupPath); err != nil {
		t.Fatalf("BackupTo failed: %v", err)
	}
	bdb, err := Open(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	bChecks, err := bdb.IntegrityCheck(ctx)
	_ = bdb.Close()
	if err != nil || len(bChecks) != 1 || bChecks[0] != "ok" {
		t.Fatalf("backup IntegrityCheck failed: %v %v", bChecks, err)
	}
}

func TestRepositoriesCRUD(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "repo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}
	sb, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name: "default-local", Driver: storage.DriverLocal, Status: storage.StatusActive,
		IsDefault: true, UploadChunkBytes: 8 << 20, UploadConcurrency: 4, DownloadConcurrency: 8,
		DeliveryPolicy: storage.DeliveryProxyPreferred, ConfigEncJSON: `{}`,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Users, sessions, invites, API keys
	u, err := db.CreateUser(ctx, User{Account: "alice", DisplayName: "Alice", PasswordHash: "hash", GroupName: "admin", Status: UserEnabled})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(ctx, Session{TokenHash: "th1", UserID: u.ID, IP: "127.0.0.1", ExpiresAt: time.Now().Unix() + 3600}); err != nil {
		t.Fatal(err)
	}
	inv, err := db.CreateInviteCode(ctx, InviteCode{Code: "INV-01", GroupName: "normal", MaxUses: 1, Status: 1, CreatedBy: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	u2, err := db.CreateUser(ctx, User{Account: "bob", PasswordHash: "hash", GroupName: "normal", Status: UserEnabled})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ConsumeInviteCode(ctx, inv.ID, u2.ID, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateAPIKey(ctx, APIKey{UserID: u.ID, Name: "cli", KeyPrefix: "xph_1", KeyHash: "kh1", Scopes: "files:read"}); err != nil {
		t.Fatal(err)
	}

	// Files, nodes, move, archive & restore
	err = db.InsertFile(ctx, File{
		Checksum: "sha-1", StorageID: sb.ID, ObjectKey: "obj/sha-1", SizePlain: 100, SizeWire: 180,
		EncAlgo: "XPH1", EncChunkLog2: 20, EncNoncePrefix: 1, EncSalt: []byte{1}, DEKEnvelope: []byte{2}, KEKKeyID: "k1",
		Status: FileNormal, CreatedBy: u.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PutFileNode(ctx, u.ID, "/docs/hello.txt", "sha-1", 100, false, 7); err != nil {
		t.Fatal(err)
	}
	if err := db.MoveNode(ctx, u.ID, "/docs/hello.txt", "/docs/world.txt"); err != nil {
		t.Fatal(err)
	}
	batch, err := db.ArchiveAndDeleteNode(ctx, u.ID, u.Account, "/docs/world.txt", 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RestoreArchiveBatch(ctx, u.ID, batch.ID, false); err != nil {
		t.Fatal(err)
	}

	// Upload task bitmap
	up, err := db.CreateUploadTask(ctx, UploadTask{
		UserID: u.ID, StorageID: sb.ID, ObjectKey: "obj/up", Checksum: "sha-2",
		SizePlain: 200, SizeWire: 280, ChunkSize: 100, ChunkTotal: 2,
		EncNoncePrefix: 2, EncSalt: []byte{1}, DEKEnvelope: []byte{2}, KEKKeyID: "k1",
		TargetParentPath: "/", TargetName: "a.bin", ExpiresAt: time.Now().Unix() + 600,
	})
	if err != nil {
		t.Fatal(err)
	}
	up, err = db.MarkUploadChunkReceived(ctx, up.ID, 0, &storage.UploadedPart{PartNumber: 1, ETag: "e1", Size: 100})
	if err != nil || up.HasAllChunks() {
		t.Fatalf("unexpected chunk state: %+v err=%v", up, err)
	}
	up, err = db.MarkUploadChunkReceived(ctx, up.ID, 1, &storage.UploadedPart{PartNumber: 2, ETag: "e2", Size: 100})
	if err != nil || !up.HasAllChunks() {
		t.Fatalf("expected all chunks: %+v err=%v", up, err)
	}

	// Shares, pickup codes, direct links, tickets
	sh, err := db.CreateShare(ctx, Share{UserID: u.ID, Kind: "file", RootPath: "/docs/world.txt", Name: "world.txt", AccessMode: "public", Status: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreatePickupCode(ctx, PickupCode{Code: "123456", ShareID: sh.ID, UserID: u.ID, MaxUses: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ConsumePickupCode(ctx, "123456", time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateDirectLink(ctx, DirectLink{Token: "tok1", UserID: u.ID, LogicalPath: "/docs/world.txt", FileChecksum: "sha-1", FileName: "world.txt", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	tkt, err := db.CreateDownloadTicket(ctx, DownloadTicket{
		FileChecksum: "sha-1", StorageID: sb.ID, ActorType: ActorUser, ActorID: "1", OwnerUserID: u.ID,
		Purpose: PurposeDownload, Mode: DeliveryProxyDecrypt, FileName: "world.txt", MimeType: "text/plain",
		ExpiresAt: time.Now().Unix() + 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.MarkTicketSettled(ctx, tkt.ID); err != nil {
		t.Fatal(err)
	}

	// Mail repositories
	if err := db.CreateMailDomain(ctx, "pylin.cn"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetGroupMailDomain(ctx, "admin", "pylin.cn", true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BindMailAddress(ctx, u.ID, "alice", "pylin.cn"); err != nil {
		t.Fatal(err)
	}
	msg, err := db.StoreInboundMailTx(ctx, MailMessage{
		MessageID: "rfc-1@ext", FromAddress: "sender@ext", Subject: "Hi", Snippet: "hello", SentAt: time.Now().Unix(), SizePlain: 100, SPFResult: "pass",
	}, []MailRecipient{{Kind: "to", Address: "alice@pylin.cn", Seq: 0}}, []MailPart{{Seq: 0, Kind: "body", FileName: "body.txt", ContentType: "text/plain", SizePlain: 100, FileChecksum: "sha-1"}}, []int64{u.ID})
	if err != nil {
		t.Fatal(err)
	}
	items, total, err := db.ListMailboxMessages(ctx, u.ID, "normal", false, false, "", 10, 0)
	if err != nil || total != 1 || len(items) != 1 || items[0].MessageID != msg.ID {
		t.Fatalf("ListMailboxMessages total=%d items=%+v err=%v", total, items, err)
	}

	// Announcements, traffic, overview
	if _, err := db.CreateAnnouncement(ctx, Announcement{Kind: "announcement", Audience: "all", Title: "Welcome", Body: "v2", Status: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordTraffic(ctx, TrafficLog{ActorType: "user", ActorID: "1", OwnerUserID: u.ID, Purpose: "download", Mode: "proxy_decrypt", FileChecksum: "sha-1", Bytes: 100}); err != nil {
		t.Fatal(err)
	}
	if ov, err := db.GetOverviewStats(ctx); err != nil || ov.Users != 2 || ov.MailMessages != 1 {
		t.Fatalf("GetOverviewStats=%+v err=%v", ov, err)
	}
}
