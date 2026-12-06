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
