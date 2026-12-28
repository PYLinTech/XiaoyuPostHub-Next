package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

type lateCollisionStore struct {
	storage.BlobStore
	collisionKey string
}

func (s *lateCollisionStore) Put(ctx context.Context, key string, body io.Reader, size int64, opts storage.PutOptions) error {
	if key == s.collisionKey {
		// Materialize a competing writer after the allocation's existence check.
		if err := s.BlobStore.Put(ctx, key, bytes.NewReader([]byte("old")), 3, opts); err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, body)
		return storage.ErrObjectExists
	}
	return s.BlobStore.Put(ctx, key, body, size, opts)
}

func TestNewObjectRetriesLateCollision(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "xph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	local, err := storage.NewLocalStore(storage.LocalConfig{RootDir: filepath.Join(dir, "pool")})
	if err != nil {
		t.Fatal(err)
	}
	key := "objects/ABC-ORIGINAL.xph"
	backend := &lateCollisionStore{BlobStore: local, collisionKey: key}
	managed := &storage.ManagedStore{Config: storage.BackendConfig{ID: "pool"}, Store: backend}
	svc := &Service{DB: db}
	got, err := svc.putNewObject(ctx, managed, key, 3, func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader([]byte("new"))), nil
	})
	if err != nil || got == key {
		t.Fatalf("expected a different key, got %q: %v", got, err)
	}
	for object, want := range map[string]string{key: "old", got: "new"} {
		body, err := openWholeObject(ctx, local, object, 3)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(body)
		_ = body.Close()
		if readErr != nil || string(data) != want {
			t.Fatalf("%s: got %q, want %q: %v", object, data, want, readErr)
		}
	}
	if err := deleteUploadObject(ctx, local, store.UploadTask{ObjectKey: key}); err != nil && !errors.Is(err, storage.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := local.Stat(ctx, key); err != nil {
		t.Fatalf("cleanup removed the competing object: %v", err)
	}
}
