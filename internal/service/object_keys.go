package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

const objectKeyAttempts = 12
const uploadObjectPrefix = "_uploads/"

func (s *Service) newObjectKey(checksum string) (string, error) {
	_, _, nameKey, err := s.randomKEK()
	if err != nil {
		return "", err
	}
	prefix, err := xph.ObjectNamePrefix(nameKey, checksum)
	if err != nil {
		return "", err
	}
	return nextObjectKey("objects/" + prefix + "-.xph")
}

func nextObjectKey(previous string) (string, error) {
	suffix, err := xph.RandomToken(8)
	if err != nil {
		return "", err
	}
	return previous[:strings.LastIndexByte(previous, '-')+1] + suffix + ".xph", nil
}

func (s *Service) reserveObjectKey(ctx context.Context, managed *storage.ManagedStore, candidate string) (string, error) {
	for range objectKeyAttempts {
		reserved, err := s.DB.ReserveObjectKey(ctx, managed.Config.ID, candidate)
		if err != nil {
			return "", err
		}
		if reserved {
			_, err := managed.Store.Stat(ctx, candidate)
			if errors.Is(err, storage.ErrNotFound) {
				return candidate, nil
			}
			if err != nil {
				return "", err
			}
		}
		candidate, err = nextObjectKey(candidate)
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("分配物理对象键: %w", storage.ErrObjectExists)
}

// The source is reopened on a late conflict, including when the storage driver consumed it.
func (s *Service) putNewObject(ctx context.Context, managed *storage.ManagedStore, candidate string, size int64, open func() (io.ReadCloser, error)) (string, error) {
	return s.writeNewObject(ctx, managed, candidate, func(key string) error {
		source, err := open()
		if err != nil {
			return err
		}
		defer source.Close()
		return managed.Store.Put(ctx, key, source, size, storage.PutOptions{ForbidOverwrite: true})
	})
}

func (s *Service) writeNewObject(ctx context.Context, managed *storage.ManagedStore, candidate string, write func(string) error) (string, error) {
	for range objectKeyAttempts {
		key, err := s.reserveObjectKey(ctx, managed, candidate)
		if err != nil {
			return "", err
		}
		err = write(key)
		if err == nil {
			return key, nil
		}
		if !errors.Is(err, storage.ErrObjectExists) {
			return "", err
		}
		candidate, err = nextObjectKey(key)
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("写入物理对象: %w", storage.ErrObjectExists)
}

func openWholeObject(ctx context.Context, backing storage.BlobStore, key string, size int64) (io.ReadCloser, error) {
	body, total, err := backing.OpenRange(ctx, key, 0, size)
	if err != nil {
		return nil, err
	}
	if total != size {
		_ = body.Close()
		return nil, fmt.Errorf("对象大小不符: %d，预期 %d", total, size)
	}
	return body, nil
}

func (s *Service) publishUploadObject(ctx context.Context, managed *storage.ManagedStore, candidate string, task store.UploadTask) (string, error) {
	release, err := managed.AcquireUpload(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	if local, ok := managed.Store.(*storage.LocalStore); ok {
		return s.writeNewObject(ctx, managed, candidate, func(key string) error {
			return local.CopyNewObject(ctx, task.ObjectKey, key)
		})
	}
	return s.putNewObject(ctx, managed, candidate, task.SizeWire, func() (io.ReadCloser, error) {
		return openStagedUpload(ctx, managed.Store, task)
	})
}

func openStagedUpload(ctx context.Context, backing storage.BlobStore, task store.UploadTask) (io.ReadCloser, error) {
	if task.HasStoredParts() {
		return openUploadParts(ctx, backing, task)
	}
	return openWholeObject(ctx, backing, task.ObjectKey, task.SizeWire)
}

func (s *Service) completeUploadParts(ctx context.Context, managed *storage.ManagedStore, task *store.UploadTask) error {
	for range objectKeyAttempts {
		err := managed.Store.CompleteMultipart(ctx, task.ObjectKey, task.UploadID, task.Parts, storage.PutOptions{ForbidOverwrite: true})
		if !errors.Is(err, storage.ErrObjectExists) && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		if checksum, verifyErr := s.verifyAndHashObject(ctx, managed.Store, *task); verifyErr == nil &&
			(task.Checksum == "" || strings.EqualFold(checksum, task.Checksum)) {
			// The previous completion may have succeeded before its response was lost.
			return nil
		}
		if managed.Store.Kind() != storage.DriverLocal || !errors.Is(err, storage.ErrObjectExists) {
			return err
		}
		// Local parts belong to the upload ID and can be merged under another key.
		candidate, err := nextObjectKey(task.ObjectKey)
		if err != nil {
			return err
		}
		key, err := s.reserveObjectKey(ctx, managed, candidate)
		if err != nil {
			return err
		}
		if err := s.DB.RekeyFinalizingUpload(ctx, task.ID, task.ObjectKey, key); err != nil {
			return err
		}
		task.ObjectKey = key
	}
	return storage.ErrObjectExists
}

func (s *Service) putSingleUploadChunk(ctx context.Context, managed *storage.ManagedStore, task store.UploadTask, wire []byte) error {
	for range objectKeyAttempts {
		_, err := managed.Store.Stat(ctx, task.ObjectKey)
		switch {
		case err == nil:
			err = storage.ErrObjectExists
		case errors.Is(err, storage.ErrNotFound):
			err = managed.Store.Put(ctx, task.ObjectKey, bytes.NewReader(wire), int64(len(wire)), storage.PutOptions{ForbidOverwrite: true})
		}
		if !errors.Is(err, storage.ErrObjectExists) {
			return err
		}
		// A chunk may have reached storage before the client received its acknowledgement.
		if body, err := openWholeObject(ctx, managed.Store, task.ObjectKey, int64(len(wire))); err == nil {
			got, readErr := io.ReadAll(io.LimitReader(body, int64(len(wire))+1))
			_ = body.Close()
			if readErr == nil && bytes.Equal(got, wire) {
				return nil
			}
		}
		if len(task.ReceivedChunks()) > 0 {
			return ErrConflict
		}
		candidate, err := nextObjectKey(task.ObjectKey)
		if err != nil {
			return err
		}
		key, err := s.reserveObjectKey(ctx, managed, candidate)
		if err != nil {
			return err
		}
		if err := s.DB.RekeySingleUpload(ctx, task.ID, task.ObjectKey, key); err != nil {
			return err
		}
		task.ObjectKey = key
	}
	return storage.ErrObjectExists
}

// An aborted upload may point at an occupied key it never wrote. Only remove
// the object if its header belongs to this upload.
func deleteUploadObject(ctx context.Context, backing storage.BlobStore, task store.UploadTask) error {
	if task.HasStoredParts() {
		return deleteStoredUploadParts(ctx, backing, task)
	}
	if task.ObjectKey == "" {
		return nil
	}
	body, _, err := backing.OpenRange(ctx, task.ObjectKey, 0, xph.HeaderSize)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	headerBytes, err := io.ReadAll(io.LimitReader(body, xph.HeaderSize))
	_ = body.Close()
	if err != nil {
		return err
	}
	header, err := xph.ParseHeader(headerBytes)
	if err != nil || header.PlainSize != task.SizePlain || header.NoncePrefix != uint32(task.EncNoncePrefix) ||
		!bytes.Equal(header.FileSalt[:], task.EncSalt) {
		return nil
	}
	return backing.Delete(ctx, task.ObjectKey)
}

func deleteFileObject(ctx context.Context, backing storage.BlobStore, file store.File) error {
	if file.SyncState == store.FileSyncCached {
		return deleteUploadObject(ctx, backing, store.UploadTask{
			ObjectKey: file.ObjectKey, SizePlain: file.SizePlain,
			EncNoncePrefix: file.EncNoncePrefix, EncSalt: file.EncSalt,
		})
	}
	return backing.Delete(ctx, file.ObjectKey)
}
