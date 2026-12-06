package storage

import (
	"context"
	"errors"
	"testing"
)

func TestRegistrySelectForWriteAndHotReload(t *testing.T) {
	reg := NewRegistry()

	// Empty registry rejects writes.
	if _, err := reg.SelectForWrite("", 100, nil); !errors.Is(err, ErrNoAvailableStorage) {
		t.Fatalf("expected ErrNoAvailableStorage, got %v", err)
	}

	dir1 := t.TempDir()
	dir2 := t.TempDir()
	dir3 := t.TempDir()

	cfg1 := BackendConfig{
		ID:                  "stg_1",
		Name:                "主存储",
		Driver:              DriverLocal,
		Status:              StatusActive,
		IsDefault:           true,
		Priority:            10,
		QuotaBytes:          1000,
		UploadChunkBytes:    2 << 20,
		UploadConcurrency:   2,
		DownloadConcurrency: 4,
		DeliveryPolicy:      DeliveryProxyPreferred,
		Local:               &LocalConfig{RootDir: dir1, AtomicWrite: true},
	}
	cfg2 := BackendConfig{
		ID:                  "stg_2",
		Name:                "备用存储",
		Driver:              DriverLocal,
		Status:              StatusActive,
		IsDefault:           false,
		Priority:            20,
		QuotaBytes:          5000,
		UploadChunkBytes:    4 << 20,
		UploadConcurrency:   4,
		DownloadConcurrency: 8,
		DeliveryPolicy:      DeliveryProxyDecryptOnly,
		Local:               &LocalConfig{RootDir: dir2, AtomicWrite: true},
	}
	cfg3 := BackendConfig{
		ID:             "stg_3",
		Name:           "只读存储",
		Driver:         DriverLocal,
		Status:         StatusReadOnly,
		IsDefault:      false,
		Priority:       5,
		QuotaBytes:     5000,
		DeliveryPolicy: DeliveryProxyPreferred,
		Local:          &LocalConfig{RootDir: dir3, AtomicWrite: true},
	}

	if err := reg.ReplaceAll([]BackendConfig{cfg1, cfg2, cfg3}); err != nil {
		t.Fatal(err)
	}

	// Default storage selected when quota permits.
	m, err := reg.SelectForWrite("", 400, map[string]int64{"stg_1": 500})
	if err != nil || m.Config.ID != "stg_1" {
		t.Fatalf("expected stg_1, got %v %v", m, err)
	}

	// Overflow to priority-next active storage when default quota is full (skips readonly stg_3).
	m, err = reg.SelectForWrite("", 600, map[string]int64{"stg_1": 500, "stg_2": 100})
	if err != nil || m.Config.ID != "stg_2" {
		t.Fatalf("expected overflow to stg_2, got %v %v", m, err)
	}

	// Preferred group storage honored when writable and within quota.
	m, err = reg.SelectForWrite("stg_2", 100, map[string]int64{"stg_1": 0, "stg_2": 0})
	if err != nil || m.Config.ID != "stg_2" {
		t.Fatalf("expected preferred stg_2, got %v %v", m, err)
	}

	// All full returns ErrStorageQuotaExceeded.
	if _, err := reg.SelectForWrite("", 6000, map[string]int64{"stg_1": 0, "stg_2": 0}); !errors.Is(err, ErrStorageQuotaExceeded) {
		t.Fatalf("expected ErrStorageQuotaExceeded, got %v", err)
	}

	// Readonly still readable via Get, Disabled rejected via Get.
	if _, err := reg.Get("stg_3"); err != nil {
		t.Fatalf("readonly storage should still be readable: %v", err)
	}
	cfg3.Status = StatusDisabled
	if err := reg.Upsert(cfg3); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Get("stg_3"); !errors.Is(err, ErrStorageDisabled) {
		t.Fatalf("expected ErrStorageDisabled, got %v", err)
	}

	// Concurrency slot acquire/release.
	rel, err := m.AcquireUpload(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rel()
}
