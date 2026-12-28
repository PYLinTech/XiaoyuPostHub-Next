package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

// Independent encrypted part objects can be read again if publishing the
// final key conflicts. A native COS upload ID is bound to its original key.
func (s *Service) putStoredUploadPart(ctx context.Context, managed *storage.ManagedStore, task store.UploadTask, index int, wire []byte) (store.UploadTask, error) {
	for _, part := range task.Parts {
		if part.PartNumber == index+1 {
			return task, nil
		}
	}
	candidate, err := nextObjectKey(task.ObjectKey)
	if err != nil {
		return store.UploadTask{}, err
	}
	size := int64(len(wire))
	key, err := s.putNewObject(ctx, managed, candidate, size, func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(wire)), nil
	})
	if err != nil {
		return store.UploadTask{}, err
	}
	updated, err := s.DB.MarkUploadChunkReceived(ctx, task.ID, index, &storage.UploadedPart{
		PartNumber: index + 1, Size: size, StagedKey: key,
	})
	if err == nil {
		for _, part := range updated.Parts {
			if part.StagedKey == key {
				return updated, nil
			}
		}
	}
	if err == nil || errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		_ = managed.Store.Delete(ctx, key)
	}
	if errors.Is(err, store.ErrConflict) {
		return store.UploadTask{}, ErrConflict
	}
	if errors.Is(err, store.ErrNotFound) {
		return store.UploadTask{}, ErrNotFound
	}
	return updated, err
}

type uploadPartsReader struct {
	ctx     context.Context
	backing storage.BlobStore
	parts   []storage.UploadedPart
	current io.ReadCloser
}

func openUploadParts(ctx context.Context, backing storage.BlobStore, task store.UploadTask) (io.ReadCloser, error) {
	parts := slices.Clone(task.Parts)
	slices.SortFunc(parts, func(a, b storage.UploadedPart) int { return a.PartNumber - b.PartNumber })
	var total int64
	for index, part := range parts {
		if part.PartNumber != index+1 || !strings.HasPrefix(part.StagedKey, uploadObjectPrefix) ||
			part.Size <= 0 || part.Size > task.SizeWire-total {
			return nil, errors.New("暂存分片记录不完整")
		}
		total += part.Size
	}
	if len(parts) != task.ChunkTotal || total != task.SizeWire {
		return nil, errors.New("暂存分片大小不符")
	}
	return &uploadPartsReader{ctx: ctx, backing: backing, parts: parts}, nil
}

func (r *uploadPartsReader) Read(p []byte) (int, error) {
	for {
		if r.current == nil {
			if len(r.parts) == 0 {
				return 0, io.EOF
			}
			part := r.parts[0]
			body, err := openWholeObject(r.ctx, r.backing, part.StagedKey, part.Size)
			if err != nil {
				return 0, err
			}
			r.current = body
			r.parts = r.parts[1:]
		}
		n, err := r.current.Read(p)
		if err != io.EOF {
			return n, err
		}
		_ = r.Close()
		if n > 0 {
			return n, nil
		}
	}
}

func (r *uploadPartsReader) Close() error {
	if r.current == nil {
		return nil
	}
	err := r.current.Close()
	r.current = nil
	return err
}

func deleteStoredUploadParts(ctx context.Context, backing storage.BlobStore, task store.UploadTask) error {
	var failed error
	for _, part := range task.Parts {
		if !strings.HasPrefix(part.StagedKey, uploadObjectPrefix) {
			continue
		}
		if err := backing.Delete(ctx, part.StagedKey); err != nil && !errors.Is(err, storage.ErrNotFound) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}
