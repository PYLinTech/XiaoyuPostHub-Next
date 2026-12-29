package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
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
		QuotaBytes:          Int64Ptr(1024 * 1024 * 1024),
		MaxFileBytes:        Int64Ptr(100 * 1024 * 1024),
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
		Name:                "对象存储主桶",
		Driver:              storage.DriverObject,
		Status:              storage.StatusActive,
		IsDefault:           true,
		Priority:            5,
		QuotaBytes:          Int64Ptr(10 * 1024 * 1024 * 1024),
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
	s2.QuotaBytes = Int64Ptr(20 * 1024 * 1024 * 1024)
	s2.UploadChunkBytes = 32 << 20
	s2.UploadConcurrency = 8
	s2.IsDefault = false
	if _, err := UpdateStorageBackend(ctx, db, s2); err != nil {
		t.Fatal(err)
	}

	// Zero quota is rejected by DB CHECK constraint (unlimited must be nil/NULL).
	if _, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name:                "零限制失败",
		Driver:              storage.DriverLocal,
		Status:              storage.StatusActive,
		QuotaBytes:          Int64Ptr(0),
		UploadChunkBytes:    8 << 20,
		UploadConcurrency:   4,
		DownloadConcurrency: 16,
		DeliveryPolicy:      storage.DeliveryProxyPreferred,
		ConfigEncJSON:       `{}`,
	}); err == nil {
		t.Fatalf("expected DB CHECK failure for quota_bytes=0")
	}

	// Insert a file bound to s2 and verify usage aggregation + non-empty deletion guard.
	now := time.Now().Unix()
	_, err = db.W().ExecContext(ctx, `
		INSERT INTO files (
			checksum, storage_id, object_key, size_plain, size_wire,
			enc_algo, enc_chunk_log2, enc_nonce_prefix, enc_salt, dek_envelope, kek_key_id,
			status, ref_count, created_at, updated_at
		) VALUES ('abc123', ?, '2026/12/06/obj.xph', 1000, 1080, 'AES-256-GCM', 20, 1, X'00', X'01', 1, 1, 1, ?, ?)`,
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
	invMax := 1
	inv, err := db.CreateInviteCode(ctx, InviteCode{Code: "INV-01", GroupName: "normal", MaxUses: &invMax, Status: 1, CreatedBy: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.CreateUserWithInvite(ctx, User{Account: "bob", PasswordHash: "hash", Status: UserEnabled}, inv.Code, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateAPIKey(ctx, APIKey{UserID: u.ID, Name: "cli", KeyPrefix: "xph_1", KeyHash: "kh1", Scopes: "files:read"}); err != nil {
		t.Fatal(err)
	}

	// Files, nodes, move, archive & restore
	if _, _, err := db.UpsertFileForIngest(ctx, File{
		Checksum: "sha-1", StorageID: sb.ID, ObjectKey: "obj/sha-1", SizePlain: 100, SizeWire: 180,
		EncAlgo: "XPH1", EncChunkLog2: 20, EncNoncePrefix: 1, EncSalt: []byte{1}, DEKEnvelope: []byte{2}, KEKKeyID: 1,
		Status: FileNormal, CreatedBy: u.ID,
	}); err != nil {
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
	if fMid, ferr := db.GetFile(ctx, "sha-1"); ferr != nil || fMid.RefCount != 1 || fMid.Status != FileNormal {
		t.Fatalf("staged recycle bin must keep ref_count=1 and FileNormal, got %+v err=%v", fMid, ferr)
	}
	if err := db.RestoreArchiveBatch(ctx, u.ID, batch.ID); err != nil {
		t.Fatal(err)
	}
	if fRestored, ferr := db.GetFile(ctx, "sha-1"); ferr != nil || fRestored.RefCount != 1 || fRestored.Status != FileNormal {
		t.Fatalf("restored file must keep ref_count=1 and FileNormal, got %+v err=%v", fRestored, ferr)
	}

	// Upload task bitmap
	up, err := db.CreateUploadTask(ctx, UploadTask{
		UserID: u.ID, StorageID: sb.ID, ObjectKey: "obj/up", Checksum: "sha-2",
		SizePlain: 200, SizeWire: 280, ChunkSize: 100, ChunkTotal: 2,
		EncNoncePrefix: 2, EncSalt: []byte{1}, DEKEnvelope: []byte{2}, KEKKeyID: 1,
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
	if err := db.CreatePickupCode(ctx, PickupCode{Code: "123456", ShareID: sh.ID, UserID: u.ID, MaxUses: Int64Ptr(1)}); err != nil {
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
	if newly, err := db.MarkTicketSettled(ctx, tkt.ID); err != nil || !newly {
		t.Fatalf("expected newly settled ticket, got newly=%v err=%v", newly, err)
	}
	if newly, err := db.MarkTicketSettled(ctx, tkt.ID); err != nil || newly {
		t.Fatalf("expected second MarkTicketSettled to be idempotent, got newly=%v err=%v", newly, err)
	}

	t.Run("ticket issuance rolls back counters on insert failure", func(t *testing.T) {
		const code = "123457"
		if err := db.CreatePickupCode(ctx, PickupCode{Code: code, ShareID: sh.ID, UserID: u.ID, MaxUses: Int64Ptr(1)}); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		ticket := DownloadTicket{
			ID: tkt.ID, FileChecksum: tkt.FileChecksum, StorageID: tkt.StorageID,
			ActorType: ActorGuest, ActorID: "guest:test", OwnerUserID: u.ID,
			Purpose: PurposeDownload, Mode: DeliveryProxyDecrypt, FileName: tkt.FileName,
			ShareID: sh.ID, PickupCode: code, ReservedBytes: 100,
			CreatedAt: now.Unix(), ExpiresAt: now.Add(time.Minute).Unix(),
		}
		if _, err := db.IssueDownloadTicket(ctx, ticket, Int64Ptr(100), Int64Ptr(100)); err == nil {
			t.Fatal("expected duplicate ticket ID to fail")
		}
		getCounts := func(expected int64) {
			t.Helper()
			pickup, err := db.GetPickupCode(ctx, code)
			if err != nil || pickup.Uses != expected {
				t.Fatalf("pickup uses = %d, want %d, err = %v", pickup.Uses, expected, err)
			}
			share, err := db.GetShare(ctx, sh.ID)
			if err != nil || share.Downloads != expected {
				t.Fatalf("share downloads = %d, want %d, err = %v", share.Downloads, expected, err)
			}
		}
		getCounts(0)

		// The same limits permit a retry only if both reservations were rolled back.
		ticket.ID = ""
		if _, err := db.IssueDownloadTicket(ctx, ticket, Int64Ptr(100), Int64Ptr(100)); err != nil {
			t.Fatalf("retry after failed issuance: %v", err)
		}
		getCounts(1)
		for _, quota := range []struct{ metric, period string }{
			{"traffic_daily", now.Format("2006-01-02")},
			{"traffic_monthly", now.Format("2006-01")},
		} {
			used, err := db.GetQuotaUsage(ctx, ticket.ActorType, ticket.ActorID, quota.metric, quota.period)
			if err != nil || used != ticket.ReservedBytes {
				t.Fatalf("%s usage = %d, want %d, err = %v", quota.metric, used, ticket.ReservedBytes, err)
			}
		}
	})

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
	items, total, err := db.ListMailboxMessages(ctx, u.ID, "normal", false, false, "", "", 10, 0)
	if err != nil || total != 1 || len(items) != 1 || items[0].MessageID != msg.ID {
		t.Fatalf("ListMailboxMessages total=%d items=%+v err=%v", total, items, err)
	}
	if _, matched, err := db.ListMailboxMessages(ctx, u.ID, "normal", false, false, "ALICE@pylin.cn", "", 10, 0); err != nil || matched != 1 {
		t.Fatalf("ListMailboxMessages match address total=%d err=%v", matched, err)
	}
	if _, miss, err := db.ListMailboxMessages(ctx, u.ID, "normal", false, false, "other@pylin.cn", "", 10, 0); err != nil || miss != 0 {
		t.Fatalf("ListMailboxMessages miss address total=%d err=%v", miss, err)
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

func TestLikeWildcardAndCaseSensitivity(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "like.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}
	sb, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name: "local", Driver: storage.DriverLocal, Status: storage.StatusActive,
		IsDefault: true, Priority: 1, UploadChunkBytes: 8 << 20, UploadConcurrency: 2, DownloadConcurrency: 4,
		DeliveryPolicy: storage.DeliveryProxyPreferred, ConfigEncJSON: `{}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.CreateUser(ctx, User{Account: "user_%1", DisplayName: "U1", PasswordHash: "h", GroupName: "normal", Status: UserEnabled})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateUser(ctx, User{Account: "userXX1", DisplayName: "UX", PasswordHash: "h", GroupName: "normal", Status: UserEnabled}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cs   string
		obj  string
		path string
	}{
		{"cs_wild_1", "obj_100%", "/report_100%.txt"},
		{"cs_wild_2", "objX100Y", "/reportX100Y.txt"},
	} {
		if _, _, err := db.UpsertFileForIngest(ctx, File{
			Checksum: tc.cs, StorageID: sb.ID, ObjectKey: tc.obj, SizePlain: 10, SizeWire: 20,
			EncAlgo: "XPH1", EncChunkLog2: 20, EncNoncePrefix: 1, EncSalt: []byte{1}, DEKEnvelope: []byte{2}, KEKKeyID: 1,
			Status: FileNormal, CreatedBy: u.ID,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.PutFileNode(ctx, u.ID, tc.path, tc.cs, 10, false, 7); err != nil {
			t.Fatal(err)
		}
	}

	tree, err := db.ListTreeNodes(ctx, u.ID, "/")
	if err != nil || len(tree) != 2 {
		t.Fatalf("ListTreeNodes expected 2 nodes, got=%+v err=%v", tree, err)
	}
	files, total, err := db.ListFiles(ctx, "", -1, "100%", 50, 0)
	if err != nil || total != 1 || len(files) != 1 || files[0].Checksum != "cs_wild_1" {
		t.Fatalf("ListFiles should escape LIKE wildcards: total=%d files=%+v err=%v", total, files, err)
	}
	users, utotal, err := db.ListUsers(ctx, "user_%", 50, 0)
	if err != nil || utotal != 1 || len(users) != 1 || users[0].Account != "user_%1" {
		t.Fatalf("ListUsers should escape LIKE wildcards: total=%d users=%+v err=%v", utotal, users, err)
	}
	// Verify ListMailboxMessages LIKE wildcard escaping & case-insensitivity
	if err := db.CreateMailDomain(ctx, "wild.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BindMailAddress(ctx, u.ID, "alice", "wild.example"); err != nil {
		t.Fatal(err)
	}
	var msg1ID string
	for _, tc := range []struct {
		id   string
		subj string
	}{
		{"m-wild-1", "Bonus 100% ready"},
		{"m-wild-2", "Bonus 1000 ready"},
	} {
		msg, err := db.StoreInboundMailTx(ctx, MailMessage{
			MessageID: tc.id, FromAddress: "s@ext", Subject: tc.subj, Snippet: "x", SentAt: time.Now().Unix(), SizePlain: 10, SPFResult: "pass",
		}, []MailRecipient{{Kind: "to", Address: "alice@wild.example", Seq: 0}}, nil, []int64{u.ID})
		if err != nil {
			t.Fatal(err)
		}
		if tc.id == "m-wild-1" {
			msg1ID = msg.ID
		}
	}
	mbItems, mbTotal, err := db.ListMailboxMessages(ctx, u.ID, "normal", false, false, "ALICE@wild.example", "100%", 50, 0)
	if err != nil || mbTotal != 1 || len(mbItems) != 1 || mbItems[0].MessageID != msg1ID {
		t.Fatalf("ListMailboxMessages should escape LIKE wildcards: total=%d items=%+v err=%v", mbTotal, mbItems, err)
	}
}

func TestRound3StoreGuards(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "r3.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}

	// 1. Case-insensitive unique account index & targeted profile/password updates.
	u, err := db.CreateUser(ctx, User{
		Account: "AliceCase", DisplayName: "Alice", PasswordHash: "hash1", GroupName: "normal", Status: UserEnabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateUser(ctx, User{
		Account: "alicecase", DisplayName: "Dup", PasswordHash: "hash2", GroupName: "normal", Status: UserEnabled,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for case-insensitive duplicate account, got %v", err)
	}
	if err := db.UpdateUserDisplayName(ctx, u.ID, "Alice Renamed"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateUserPasswordHash(ctx, u.ID, "hash2"); err != nil {
		t.Fatal(err)
	}
	gotU, err := db.GetUserByID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotU.DisplayName != "Alice Renamed" || gotU.PasswordHash != "hash2" || gotU.GroupName != "normal" || gotU.Status != UserEnabled {
		t.Fatalf("unexpected user after targeted updates: %+v", gotU)
	}

	// 2. DeleteStorageBackend succeeds with only finished upload_tasks and expired download_tickets.
	sDel, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name: "TempPool", Driver: storage.DriverLocal, Status: storage.StatusActive, Priority: 10,
		UploadChunkBytes: 8388608, UploadConcurrency: 4, DownloadConcurrency: 16,
		DeliveryPolicy: storage.DeliveryProxyPreferred, ConfigEncJSON: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	doneTask, err := db.CreateUploadTask(ctx, UploadTask{
		ID: "up_done_1", UserID: u.ID, StorageID: sDel.ID, ObjectKey: "objects/done1",
		SizePlain: 10, SizeWire: 74, ChunkSize: 1048576, ChunkTotal: 1,
		ReceivedMask: []byte{0}, EncSalt: []byte{1}, DEKEnvelope: []byte{1}, KEKKeyID: 1,
		TargetParentPath: "/", TargetName: "a.bin", ConflictAction: "rename", State: "done", ExpiresAt: now + 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	recvTask, err := db.CreateUploadTask(ctx, UploadTask{
		ID: "up_recv_1", UserID: u.ID, StorageID: sDel.ID, ObjectKey: "objects/recv1",
		SizePlain: 10, SizeWire: 74, ChunkSize: 1048576, ChunkTotal: 1,
		ReceivedMask: []byte{0}, EncSalt: []byte{1}, DEKEnvelope: []byte{1}, KEKKeyID: 1,
		TargetParentPath: "/", TargetName: "b.bin", ConflictAction: "rename", State: "receiving", ExpiresAt: now + 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateUploadTaskState(ctx, doneTask.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if err := DeleteStorageBackend(ctx, db, sDel.ID); !errors.Is(err, ErrStorageInUse) {
		t.Fatalf("expected ErrStorageInUse while receiving task exists, got %v", err)
	}
	if err := db.UpdateUploadTaskState(ctx, recvTask.ID, "cancelled", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpsertFileForIngest(ctx, File{
		Checksum: "cs1", StorageID: sDel.ID, ObjectKey: "objects/cs1",
		SizePlain: 10, SizeWire: 74, EncAlgo: "XPH1", EncChunkLog2: 20,
		EncSalt: []byte{1}, DEKEnvelope: []byte{1}, KEKKeyID: 1,
		Status: FileNormal, CreatedBy: u.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimFileForPurge(ctx, "cs1", false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateDownloadTicket(ctx, DownloadTicket{
		ID: "tk_exp_1", FileChecksum: "cs1", StorageID: sDel.ID, ActorType: ActorUser, ActorID: "1",
		OwnerUserID: u.ID, BillingUserID: u.ID, Purpose: PurposeDownload, Mode: DeliveryProxy,
		FileName: "a.bin", ReservedBytes: 10, MaxUses: 1, ExpiresAt: now - 10, CreatedAt: now - 20,
	}); err != nil {
		t.Fatal(err)
	}
	if purged, err := db.PurgeFinishedUploadTasks(ctx, now+10, 10); err != nil || purged != 1 {
		t.Fatalf("expected 1 purged done upload task, got %d err=%v", purged, err)
	}
	if err := DeleteStorageBackend(ctx, db, sDel.ID); err != nil {
		t.Fatalf("expected empty storage pool deletion with cancelled tasks and expired tickets to succeed: %v", err)
	}

	// 3. UpdateFileStatus guards: 0-ref FileDisabled -> FileArchive on re-enable, and FilePurged -> ErrConflict.
	sKeep, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name: "KeepPool", Driver: storage.DriverLocal, Status: storage.StatusActive, Priority: 1,
		UploadChunkBytes: 8388608, UploadConcurrency: 4, DownloadConcurrency: 16,
		DeliveryPolicy: storage.DeliveryProxyPreferred, ConfigEncJSON: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpsertFileForIngest(ctx, File{
		Checksum: "0refcs", StorageID: sKeep.ID, ObjectKey: "objects/0ref",
		SizePlain: 10, SizeWire: 74, EncAlgo: "XPH1", EncChunkLog2: 20,
		EncSalt: []byte{1}, DEKEnvelope: []byte{1}, KEKKeyID: 1,
		Status: FileNormal, CreatedBy: u.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateFileStatus(ctx, "0refcs", FileDisabled, "test", u.ID, 7); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateFileStatus(ctx, "0refcs", FileNormal, "", u.ID, 7); err != nil {
		t.Fatal(err)
	}
	gotF, err := db.GetFile(ctx, "0refcs")
	if err != nil {
		t.Fatal(err)
	}
	if gotF.Status != FileArchive || gotF.ArchivePurgeAt <= 0 {
		t.Fatalf("expected 0-ref re-enabled file to become FileArchive with purge time, got %+v", gotF)
	}
	if err := db.UpdateFileStatus(ctx, "0refcs", FileDisabled, "ban", u.ID, 7); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict when changing status of FileArchive file, got %v", err)
	}
	if _, err := db.ClaimFileForPurge(ctx, "0refcs", false); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateFileStatus(ctx, "0refcs", FileNormal, "", u.ID, 7); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict when updating FilePurged status, got %v", err)
	}

	// 4. PurgeExpiredTickets must NOT refund quota for expired unsettled tickets with uses > 0.
	ts := time.Unix(now, 0).UTC()
	if err := db.AddQuotaUsage(ctx, ActorUser, "77", "traffic_daily", ts.Format("2006-01-02"), 1024); err != nil {
		t.Fatalf("AddQuotaUsage failed: %v", err)
	}
	if _, err := db.CreateDownloadTicket(ctx, DownloadTicket{
		ID: "tk_used_exp", FileChecksum: "0refcs", StorageID: sKeep.ID, ActorType: ActorUser, ActorID: "77",
		OwnerUserID: u.ID, BillingUserID: 77, Purpose: PurposeDownload, Mode: DeliveryProxy,
		FileName: "used.bin", ReservedBytes: 1024, MaxUses: 5, ExpiresAt: now - 5, CreatedAt: now - 10,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.W().ExecContext(ctx, `UPDATE download_tickets SET uses = 1 WHERE id = ?`, "tk_used_exp"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PurgeExpiredTickets(ctx, now); err != nil {
		t.Fatal(err)
	}
	usedDay, err := db.GetQuotaUsage(ctx, ActorUser, "77", "traffic_daily", ts.Format("2006-01-02"))
	if err != nil {
		t.Fatal(err)
	}
	if usedDay != 1024 {
		t.Fatalf("expected PurgeExpiredTickets NOT to refund uses>0 ticket, got used=%d", usedDay)
	}

	// 5. DeleteStorageBackend removes direct_links referencing FilePurged files and refunds unused expired tickets.
	sPurge, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name: "PurgePool", Driver: storage.DriverLocal, Status: storage.StatusActive, Priority: 2,
		UploadChunkBytes: 8388608, UploadConcurrency: 4, DownloadConcurrency: 16,
		DeliveryPolicy: storage.DeliveryProxyPreferred, ConfigEncJSON: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpsertFileForIngest(ctx, File{
		Checksum: "purgeddl", StorageID: sPurge.ID, ObjectKey: "objects/purgeddl",
		SizePlain: 10, SizeWire: 74, EncAlgo: "XPH1", EncChunkLog2: 20,
		EncSalt: []byte{1}, DEKEnvelope: []byte{1}, KEKKeyID: 1,
		Status: FileNormal, CreatedBy: u.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimFileForPurge(ctx, "purgeddl", false); err != nil {
		t.Fatal(err)
	}
	dl, err := db.CreateDirectLink(ctx, DirectLink{
		Token: "dlpurgedtok1", UserID: u.ID, LogicalPath: "/old.bin",
		FileChecksum: "purgeddl", FileName: "old.bin", MimeType: "application/octet-stream", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddQuotaUsage(ctx, ActorUser, "88", "traffic_daily", ts.Format("2006-01-02"), 512); err != nil {
		t.Fatalf("AddQuotaUsage failed: %v", err)
	}
	if _, err := db.CreateDownloadTicket(ctx, DownloadTicket{
		ID: "tk_purge_refund", FileChecksum: "purgeddl", StorageID: sPurge.ID, ActorType: ActorUser, ActorID: "88",
		OwnerUserID: u.ID, BillingUserID: 88, Purpose: PurposeDownload, Mode: DeliveryProxy,
		FileName: "old.bin", ReservedBytes: 512, MaxUses: 1, ExpiresAt: now - 5, CreatedAt: now - 10,
	}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteStorageBackend(ctx, db, sPurge.ID); err != nil {
		t.Fatalf("expected DeleteStorageBackend with FilePurged direct_link & expired unused ticket to succeed: %v", err)
	}
	if _, err := db.GetDirectLinkByToken(ctx, dl.Token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected direct link removed on purged file pool deletion, got %v", err)
	}
	if gotUsed, err := db.GetQuotaUsage(ctx, ActorUser, "88", "traffic_daily", ts.Format("2006-01-02")); err != nil || gotUsed != 0 {
		t.Fatalf("expected unused expired ticket quota refunded to 0 on pool delete, got %d err=%v", gotUsed, err)
	}
}

func TestMailInboundLogsAndLegacyMailMessagesUpgrade(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy-mail.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}
	// 模拟老版本数据库只有原始 13 列的 mail_messages 表
	_, err = db.W().ExecContext(ctx, `
		DROP TABLE mail_parts;
		DROP TABLE mail_message_recipients;
		DROP TABLE mailboxes;
		DROP TABLE mail_messages;
		CREATE TABLE mail_messages (
			id TEXT PRIMARY KEY,
			message_id TEXT NOT NULL,
			from_name TEXT NOT NULL DEFAULT '',
			from_address TEXT NOT NULL DEFAULT '',
			subject TEXT NOT NULL DEFAULT '',
			snippet TEXT NOT NULL DEFAULT '',
			sent_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			thread_root TEXT NOT NULL DEFAULT '',
			in_reply_to TEXT NOT NULL DEFAULT '',
			size_plain INTEGER NOT NULL DEFAULT 0,
			attachment_count INTEGER NOT NULL DEFAULT 0,
			spf_result TEXT NOT NULL DEFAULT ''
		) STRICT;`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// 重新 Open 应自动迁移出新列与 mail_inbound_logs 表
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen upgraded DB failed: %v", err)
	}
	defer db2.Close()

	u, err := db2.CreateUser(ctx, User{Account: "muser", PasswordHash: "h", GroupName: "normal", Status: UserEnabled})
	if err != nil {
		t.Fatal(err)
	}
	if err := db2.CreateMailDomain(ctx, "pylin.cn"); err != nil {
		t.Fatal(err)
	}
	msg, err := db2.StoreInboundMailTx(ctx, MailMessage{
		MessageID: "<up@ext>", FromAddress: "a@ext", Subject: "Upgraded", SentAt: 1000,
		SPFResult: "pass", DKIMResult: "pass", DMARCResult: "pass", TLSUsed: true, RemoteIP: "1.2.3.4",
	}, []MailRecipient{{Kind: "to", Address: "u@pylin.cn"}}, nil, []int64{u.ID})
	if err != nil {
		t.Fatal(err)
	}
	mb, _, _, err := db2.GetMailboxDetail(ctx, u.ID, msg.ID)
	if err != nil || mb.Message.DKIMResult != "pass" || mb.Message.DMARCResult != "pass" || !mb.Message.TLSUsed || mb.Message.RemoteIP != "1.2.3.4" {
		t.Fatalf("upgraded mail detail mismatch: mb=%+v err=%v", mb, err)
	}

	now := time.Now().Unix()
	_ = db2.InsertMailInboundLog(ctx, MailInboundLog{
		ConnID: "c1", RemoteIP: "101.226.139.15", Helo: "qq.com", TLSUsed: true,
		MailFrom: "a@qq.com", Recipients: "pylin@pylin.cn", Stage: "data_ok", Code: 250,
		Outcome: "delivered", SPFResult: "pass", DKIMResult: "pass", DMARCResult: "pass",
		CreatedAt: now,
	})
	_ = db2.InsertMailInboundLog(ctx, MailInboundLog{
		ConnID: "c2", RemoteIP: "50.31.205.6", Helo: "mta.net",
		MailFrom: "b@bad.com", Recipients: "none@pylin.cn", Stage: "rcpt_reject", Code: 550,
		Outcome: "rejected", Detail: "no such user here", CreatedAt: now - 40*86400,
	})

	logs, total, err := db2.ListMailInboundLogs(ctx, "delivered", "101.226", 10, 0)
	if err != nil || total != 1 || len(logs) != 1 || !logs[0].TLSUsed {
		t.Fatalf("ListMailInboundLogs failed: total=%d logs=%+v err=%v", total, logs, err)
	}
	purged, err := db2.PurgeOldMailInboundLogs(ctx, now-30*86400)
	if err != nil || purged != 1 {
		t.Fatalf("PurgeOldMailInboundLogs = %d err=%v, want 1", purged, err)
	}
}

func TestTwoTierRecycleBinQuotaAndMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "twotier.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}
	sb, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name: "Local", Driver: storage.DriverLocal, Status: storage.StatusActive, IsDefault: true,
		Priority: 1, UploadChunkBytes: 8388608, UploadConcurrency: 4, DownloadConcurrency: 16,
		DeliveryPolicy: storage.DeliveryProxyPreferred, ConfigEncJSON: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	u1, err := db.CreateUser(ctx, User{Account: "u1", PasswordHash: "h", GroupName: "normal", Status: UserEnabled})
	if err != nil {
		t.Fatal(err)
	}
	u2, err := db.CreateUser(ctx, User{Account: "u2", PasswordHash: "h", GroupName: "normal", Status: UserEnabled})
	if err != nil {
		t.Fatal(err)
	}

	insertFile := func(cs string, plain int64) {
		if _, _, err := db.UpsertFileForIngest(ctx, File{
			Checksum: cs, StorageID: sb.ID, ObjectKey: "obj/" + cs, SizePlain: plain, SizeWire: plain + 80,
			EncAlgo: "XPH1", EncChunkLog2: 20, EncSalt: []byte{1}, DEKEnvelope: []byte{2}, KEKKeyID: 1,
			Status: FileNormal, CreatedBy: u1.ID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	insertFile("cs-solo", 500)
	insertFile("cs-shared", 300)
	insertFile("cs-expire", 400)

	if _, err := db.PutFileNode(ctx, u1.ID, "/solo.bin", "cs-solo", 500, false, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PutFileNode(ctx, u1.ID, "/shared.bin", "cs-shared", 300, false, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PutFileNode(ctx, u2.ID, "/shared-copy.bin", "cs-shared", 300, false, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PutFileNode(ctx, u1.ID, "/expire.bin", "cs-expire", 400, false, 5); err != nil {
		t.Fatal(err)
	}

	// 用户删除到个人回收站：配额仍保留，底层物理文件 ref_count 与 FileNormal 均保持不变
	bSolo, err := db.ArchiveAndDeleteNode(ctx, u1.ID, u1.Account, "/solo.bin", 7)
	if err != nil {
		t.Fatal(err)
	}
	bShared, err := db.ArchiveAndDeleteNode(ctx, u1.ID, u1.Account, "/shared.bin", 7)
	if err != nil {
		t.Fatal(err)
	}
	bExpire, err := db.ArchiveAndDeleteNode(ctx, u1.ID, u1.Account, "/expire.bin", 0)
	if err != nil {
		t.Fatal(err)
	}

	if used, err := db.UserStorageUsed(ctx, u1.ID); err != nil || used != 1200 {
		t.Fatalf("expected user recycle bin to count toward quota (1200), got %d err=%v", used, err)
	}
	if usedMap, err := db.UsersStorageUsed(ctx, []int64{u1.ID, u2.ID}); err != nil || usedMap[u1.ID] != 1200 || usedMap[u2.ID] != 300 {
		t.Fatalf("UsersStorageUsed mismatch: %+v err=%v", usedMap, err)
	}
	if f, _ := db.GetFile(ctx, "cs-solo"); f.RefCount != 1 || f.Status != FileNormal {
		t.Fatalf("expected cs-solo still FileNormal/ref=1 while in user recycle bin, got %+v", f)
	}
	if _, err := db.ClaimFileForPurge(ctx, "cs-solo", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict purging file still in user recycle bin, got %v", err)
	}

	// 用户从回收站单条删除 solo.bin -> 配额释放 500，ref_count=0 进入系统级回收站 (FileArchive)
	if err := db.ClearArchiveBatch(ctx, u1.ID, bSolo.ID, 5); err != nil {
		t.Fatal(err)
	}
	if used, _ := db.UserStorageUsed(ctx, u1.ID); used != 700 {
		t.Fatalf("expected quota 700 after clearing solo.bin, got %d", used)
	}
	if f, _ := db.GetFile(ctx, "cs-solo"); f.RefCount != 0 || f.Status != FileArchive || f.ArchivePurgeAt <= 0 {
		t.Fatalf("expected cs-solo in FileArchive with purge time, got %+v", f)
	}

	// 用户从回收站删除 shared.bin -> u1 配额释放，但 u2 仍引用，物理文件保持 FileNormal
	if err := db.ClearArchiveBatch(ctx, u1.ID, bShared.ID, 5); err != nil {
		t.Fatal(err)
	}
	if f, _ := db.GetFile(ctx, "cs-shared"); f.RefCount != 1 || f.Status != FileNormal {
		t.Fatalf("expected cs-shared still FileNormal/ref=1, got %+v", f)
	}

	// 用户回收站到期自动清理 (bExpire) -> 释放引用并进入系统级回收站
	if _, err := db.PurgeExpiredArchiveBatches(ctx, bExpire.PurgeAt+1, 3); err != nil {
		t.Fatal(err)
	}
	if used, _ := db.UserStorageUsed(ctx, u1.ID); used != 0 {
		t.Fatalf("expected quota 0 after expiry purge, got %d", used)
	}
	if f, _ := db.GetFile(ctx, "cs-expire"); f.RefCount != 0 || f.Status != FileArchive || f.ArchivePurgeAt <= 0 {
		t.Fatalf("expected cs-expire in FileArchive after user recycle expiry, got %+v", f)
	}

	// 校验系统级回收站查询统计
	sysItems, sysTotal, sysPlain, sysWire, err := db.ListSystemArchiveFiles(ctx, "", 50, 0)
	if err != nil || sysTotal != 2 || len(sysItems) != 2 || sysPlain != 900 || sysWire != 1060 {
		t.Fatalf("ListSystemArchiveFiles mismatch: total=%d plain=%d wire=%d items=%+v err=%v", sysTotal, sysPlain, sysWire, sysItems, err)
	}

	// 模拟历史旧库（user_version=0，用户回收站里的文件错误地被减成 ref=0 & FileArchive），验证重启自动校准
	if _, err := db.PutFileNode(ctx, u2.ID, "/legacy.bin", "cs-solo", 500, false, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ArchiveAndDeleteNode(ctx, u2.ID, u2.Account, "/legacy.bin", 7); err != nil {
		t.Fatal(err)
	}
	if _, err := db.W().ExecContext(ctx, `UPDATE files SET ref_count = 0, status = ?, archive_purge_at = 9999999999 WHERE checksum = 'cs-solo'`, FileArchive); err != nil {
		t.Fatal(err)
	}
	if _, err := db.W().ExecContext(ctx, `PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	dbReopen, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen for reconcile failed: %v", err)
	}
	defer dbReopen.Close()
	if f, ferr := dbReopen.GetFile(ctx, "cs-solo"); ferr != nil || f.RefCount != 1 || f.Status != FileNormal || f.ArchivePurgeAt != 0 {
		t.Fatalf("expected startup reconciliation to restore staged recycle bin file ref=1/FileNormal, got %+v err=%v", f, ferr)
	}
}

func TestGroupLevelReconciliationAndOrdering(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}

	// 模拟历史旧库异常数据：
	// 1. admin 被改成 priority=500 且少了 AdminSystem 和 DirectLink
	// 2. guest 被误加 priority=50 和 AdminUsers
	// 3. svip 历史 priority=0，overtop 历史 priority=1500
	now := time.Now().Unix()
	adminDegraded := int64(perm.All) &^ int64(perm.AdminSystem|perm.DirectLink)
	if _, err := db.W().ExecContext(ctx, `UPDATE user_groups SET priority = 500, permissions = ? WHERE name = 'admin'`, adminDegraded); err != nil {
		t.Fatal(err)
	}
	if _, err := db.W().ExecContext(ctx, `UPDATE user_groups SET priority = 50, permissions = ? WHERE name = 'guest'`, perm.Of(perm.Download, perm.AdminUsers)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.W().ExecContext(ctx, `
		INSERT INTO user_groups (name, display_name, permissions, permission_ext, priority, created_at, updated_at)
		VALUES ('svip', 'SVIP', ?, '', 0, ?, ?), ('overtop', 'OverTop', ?, '', 1500, ?, ?)`,
		perm.Of(perm.Upload, perm.DirectLink, perm.API), now, now,
		perm.Of(perm.Upload), now, now); err != nil {
		t.Fatal(err)
	}

	// 启动校准
	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatal(err)
	}

	// admin: priority=1000, 补齐 AdminAll（AdminSystem 恢复），但保留用户关掉的业务位 DirectLink
	adminG, err := db.GetUserGroup(ctx, perm.GroupAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if adminG.Priority != perm.LevelAdmin {
		t.Fatalf("admin priority = %d, want %d", adminG.Priority, perm.LevelAdmin)
	}
	if perm.AdminBits(adminG.Permissions) != int64(perm.AdminAll) {
		t.Fatalf("admin should have full AdminAll bits, got %d", adminG.Permissions)
	}
	if perm.Has(adminG.Permissions, perm.DirectLink) {
		t.Fatal("admin optional business bit DirectLink should remain off if previously disabled")
	}

	// guest: priority=0, 清除 AdminUsers，保留 Download
	guestG, err := db.GetUserGroup(ctx, perm.GroupGuest)
	if err != nil {
		t.Fatal(err)
	}
	if guestG.Priority != perm.LevelGuest || perm.AdminBits(guestG.Permissions) != 0 || !perm.Has(guestG.Permissions, perm.Download) {
		t.Fatalf("guest reconcile failed: %+v", guestG)
	}

	// svip: priority 0 -> 100; overtop: priority 1500 -> 999
	svipG, _ := db.GetUserGroup(ctx, "svip")
	overG, _ := db.GetUserGroup(ctx, "overtop")
	if svipG.Priority != perm.LevelNormal {
		t.Fatalf("svip priority = %d, want %d", svipG.Priority, perm.LevelNormal)
	}
	if overG.Priority != perm.LevelMaxCustom {
		t.Fatalf("overtop priority = %d, want %d", overG.Priority, perm.LevelMaxCustom)
	}

	// 列表按级别降序排列：admin(1000) 排最前，overtop(999) 次之，guest(0) 排最后
	listed, err := db.ListUserGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) < 5 || listed[0].Name != perm.GroupAdmin || listed[1].Name != "overtop" || listed[len(listed)-1].Name != perm.GroupGuest {
		t.Fatalf("unexpected group order (want DESC by priority): %+v", listed)
	}
}
