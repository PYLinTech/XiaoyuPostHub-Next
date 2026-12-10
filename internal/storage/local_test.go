package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
)

func TestLocalStorePutRangeStatDeleteAndProbe(t *testing.T) {
	ctx := context.Background()
	for _, atomicWrite := range []bool{true, false} {
		dir := t.TempDir()
		store, err := NewLocalStore(LocalConfig{
			RootDir:     dir,
			AtomicWrite: atomicWrite,
		})
		if err != nil {
			t.Fatalf("atomic=%v NewLocalStore: %v", atomicWrite, err)
		}

		data := bytes.Repeat([]byte("0123456789abcdef"), 1024)
		key := "2026/12/06/test-object.xph"
		if err := store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), PutOptions{}); err != nil {
			t.Fatalf("Put: %v", err)
		}

		info, err := store.Stat(ctx, key)
		if err != nil || info.Size != int64(len(data)) {
			t.Fatalf("Stat got=(%+v, %v) wantSize=%d", info, err, len(data))
		}

		rc, total, err := store.OpenRange(ctx, key, 10, 25)
		if err != nil {
			t.Fatalf("OpenRange: %v", err)
		}
		got, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil || total != int64(len(data)) || !bytes.Equal(got, data[10:35]) {
			t.Fatalf("OpenRange mismatch total=%d got=%q err=%v", total, got, err)
		}

		if err := store.Delete(ctx, key); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if err := store.Delete(ctx, key); err != nil {
			t.Fatalf("idempotent Delete: %v", err)
		}
		if _, err := store.Stat(ctx, key); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound after delete, got %v", err)
		}

		probe, err := Probe(ctx, store, true)
		if err != nil || !probe.OK || probe.PresignOK {
			t.Fatalf("Probe failed: %+v err=%v", probe, err)
		}
	}
}

func TestLocalStoreMultipartAndKeyValidation(t *testing.T) {
	ctx := context.Background()
	for _, atomicWrite := range []bool{true, false} {
		dir := t.TempDir()
		store, err := NewLocalStore(LocalConfig{RootDir: dir, AtomicWrite: atomicWrite})
		if err != nil {
			t.Fatal(err)
		}

		if atomicWrite {
			for _, bad := range []string{"", "../escape.xph", "a/../../b", ".multipart/hack"} {
				if err := store.Put(ctx, bad, bytes.NewReader([]byte("x")), 1, PutOptions{}); !errors.Is(err, ErrInvalidObjectKey) {
					t.Fatalf("bad key %q expected ErrInvalidObjectKey, got %v", bad, err)
				}
			}
		}

		key := "2026/12/06/multi.xph"
		uid, err := store.InitMultipart(ctx, key, "application/octet-stream")
		if err != nil {
			t.Fatal(err)
		}
		p1, err := store.UploadPart(ctx, key, uid, 1, bytes.NewReader([]byte("hello-")), 6)
		if err != nil {
			t.Fatal(err)
		}
		p2, err := store.UploadPart(ctx, key, uid, 2, bytes.NewReader([]byte("world!")), 6)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.CompleteMultipart(ctx, key, uid, []UploadedPart{p2, p1}); err != nil {
			t.Fatal(err)
		}

		rc, total, err := store.OpenRange(ctx, key, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(rc)
		_ = rc.Close()
		if total != 12 || string(got) != "hello-world!" {
			t.Fatalf("atomic=%v multipart content mismatch: total=%d got=%q", atomicWrite, total, got)
		}
		if _, err := filepath.Abs(dir); err != nil {
			t.Fatal(err)
		}
	}
}
