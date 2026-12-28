package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/vpath"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

func (p Principal) requirePerm(bit perm.Bit) error {
	if !p.HasPerm(bit) {
		return ErrForbidden
	}
	return nil
}

func (p Principal) requireScope(scope auth.Scope) error {
	if p.APIKeyID == "" {
		return nil
	}
	if !auth.HasScope(p.Scopes, scope) {
		return fmt.Errorf("%w: API Key 缺少作用域 %s", ErrForbidden, scope)
	}
	return nil
}

func (p Principal) hasScopedWorkspace() bool {
	return p.APIKeyID != "" && p.Workspace != "" && p.Workspace != "/"
}

func (p Principal) resolveWorkspacePath(raw string) (string, error) {
	norm, err := vpath.Normalize(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if p.hasScopedWorkspace() {
		if norm == "/" {
			return p.Workspace, nil
		}
		abs, err := vpath.Normalize(p.Workspace + norm)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		if !vpath.IsAncestor(p.Workspace, abs) {
			return "", fmt.Errorf("%w: 路径超出 API Key 工作区 %s", ErrForbidden, p.Workspace)
		}
		return abs, nil
	}
	return norm, nil
}

func (p Principal) allowsAbsolutePath(abs string) error {
	if !p.hasScopedWorkspace() {
		return nil
	}
	if !vpath.IsAncestor(p.Workspace, abs) {
		return fmt.Errorf("%w: 路径超出 API Key 工作区 %s", ErrForbidden, p.Workspace)
	}
	return nil
}

func (p Principal) RelativeWorkspacePath(abs string) string {
	if !p.hasScopedWorkspace() {
		return abs
	}
	if abs == p.Workspace {
		return "/"
	}
	if vpath.IsWithin(p.Workspace, abs) {
		return strings.TrimPrefix(abs, p.Workspace)
	}
	return abs
}

func (p Principal) mapNodeForCaller(n store.UserNode) store.UserNode {
	if !p.hasScopedWorkspace() {
		return n
	}
	n.LogicalPath = p.RelativeWorkspacePath(n.LogicalPath)
	if n.LogicalPath == "/" {
		n.ParentPath = ""
	} else {
		n.ParentPath = p.RelativeWorkspacePath(n.ParentPath)
	}
	return n
}

func (p Principal) mapNodesForCaller(items []store.UserNode) []store.UserNode {
	if !p.hasScopedWorkspace() || len(items) == 0 {
		return items
	}
	out := make([]store.UserNode, len(items))
	for i, it := range items {
		out[i] = p.mapNodeForCaller(it)
	}
	return out
}

func (s *Service) checkUserStorageQuota(ctx context.Context, p Principal, addedBytes int64) error {
	if addedBytes <= 0 || p.HasPerm(perm.BypassQuota) {
		return nil
	}
	limit, ok := p.Quotas["storage"]
	if !ok || limit == nil {
		return nil
	}
	used, err := s.DB.UserStorageUsed(ctx, p.User.ID)
	if err != nil {
		return err
	}
	if used+addedBytes > *limit {
		return fmt.Errorf("%w: 存储空间配额不足", ErrQuotaExceeded)
	}
	return nil
}

func (s *Service) ListNodes(ctx context.Context, p Principal, parentPath string) ([]store.UserNode, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	norm, err := p.resolveWorkspacePath(parentPath)
	if err != nil {
		return nil, err
	}
	nodes, err := s.DB.ListNodes(ctx, p.User.ID, norm)
	if err != nil {
		return nil, err
	}
	return p.mapNodesForCaller(nodes), nil
}

func (s *Service) StatNode(ctx context.Context, p Principal, logicalPath string) (store.UserNode, *store.File, error) {
	if p.IsGuest {
		return store.UserNode{}, nil, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return store.UserNode{}, nil, err
	}
	norm, err := p.resolveWorkspacePath(logicalPath)
	if err != nil {
		return store.UserNode{}, nil, err
	}
	n, err := s.DB.GetNode(ctx, p.User.ID, norm)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.UserNode{}, nil, ErrNotFound
		}
		return store.UserNode{}, nil, err
	}
	mapped := p.mapNodeForCaller(n)
	if n.NodeType == store.NodeFile && n.FileChecksum != "" {
		f, err := s.DB.GetFile(ctx, n.FileChecksum)
		if err == nil {
			return mapped, &f, nil
		}
	}
	return mapped, nil, nil
}

func (s *Service) NodeStats(ctx context.Context, p Principal, logicalPath string) (files, folders, totalBytes int64, err error) {
	if p.IsGuest {
		return 0, 0, 0, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return 0, 0, 0, err
	}
	norm, err := p.resolveWorkspacePath(logicalPath)
	if err != nil {
		return 0, 0, 0, err
	}
	if norm != "/" {
		n, err := s.DB.GetNode(ctx, p.User.ID, norm)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return 0, 0, 0, ErrNotFound
			}
			return 0, 0, 0, err
		}
		if n.NodeType == store.NodeFile {
			return 1, 0, n.SizePlain, nil
		}
	}
	return s.DB.SubtreeStats(ctx, p.User.ID, norm)
}

func (s *Service) CreateFolder(ctx context.Context, p Principal, folderPath string) (store.UserNode, error) {
	if p.IsGuest {
		return store.UserNode{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return store.UserNode{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return store.UserNode{}, err
	}
	norm, err := p.resolveWorkspacePath(folderPath)
	if err != nil {
		return store.UserNode{}, err
	}
	if p.hasScopedWorkspace() && norm == p.Workspace {
		return store.UserNode{}, fmt.Errorf("%w: 工作区根目录无需重复创建", ErrConflict)
	}
	n, err := s.DB.CreateFolder(ctx, p.User.ID, norm)
	if errors.Is(err, store.ErrConflict) {
		return store.UserNode{}, ErrConflict
	}
	return p.mapNodeForCaller(n), err
}

func (s *Service) MoveNode(ctx context.Context, p Principal, srcPath, dstPath string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return err
	}
	src, err := p.resolveWorkspacePath(srcPath)
	if err != nil {
		return err
	}
	if p.hasScopedWorkspace() && src == p.Workspace {
		return fmt.Errorf("%w: 不能移动或重命名工作区根目录", ErrBadRequest)
	}
	dst, err := p.resolveWorkspacePath(dstPath)
	if err != nil {
		return err
	}
	if p.hasScopedWorkspace() && dst == p.Workspace {
		return fmt.Errorf("%w: 不能覆盖工作区根目录", ErrBadRequest)
	}
	err = s.DB.MoveNode(ctx, p.User.ID, src, dst)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if errors.Is(err, store.ErrConflict) {
		return ErrConflict
	}
	return err
}

func (s *Service) DeleteNode(ctx context.Context, p Principal, targetPath string) (store.ArchiveBatch, error) {
	if p.IsGuest {
		return store.ArchiveBatch{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return store.ArchiveBatch{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return store.ArchiveBatch{}, err
	}
	norm, err := p.resolveWorkspacePath(targetPath)
	if err != nil {
		return store.ArchiveBatch{}, err
	}
	if p.hasScopedWorkspace() && norm == p.Workspace {
		return store.ArchiveBatch{}, fmt.Errorf("%w: 不能删除工作区根目录", ErrBadRequest)
	}
	retention := s.Settings.Runtime(ctx).Archive.RetentionDays
	b, err := s.DB.ArchiveAndDeleteNode(ctx, p.User.ID, p.User.Account, norm, retention)
	if errors.Is(err, store.ErrNotFound) {
		return store.ArchiveBatch{}, ErrNotFound
	}
	if err == nil && p.hasScopedWorkspace() {
		b.RootPath = p.RelativeWorkspacePath(b.RootPath)
	}
	return b, err
}

func (s *Service) ListArchiveBatches(ctx context.Context, p Principal) ([]store.ArchiveBatch, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	items, err := s.DB.ListArchiveBatches(ctx, p.User.ID, store.ArchiveStaged)
	if err != nil {
		return nil, err
	}
	if p.hasScopedWorkspace() {
		filtered := make([]store.ArchiveBatch, 0, len(items))
		for _, it := range items {
			if vpath.IsAncestor(p.Workspace, it.RootPath) {
				it.RootPath = p.RelativeWorkspacePath(it.RootPath)
				filtered = append(filtered, it)
			}
		}
		return filtered, nil
	}
	return items, nil
}

func (s *Service) ClearArchiveBatch(ctx context.Context, p Principal, batchID string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return err
	}
	if p.hasScopedWorkspace() {
		b, err := s.DB.GetArchiveBatch(ctx, batchID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return ErrNotFound
			}
			return err
		}
		if b.UserID != p.User.ID || b.State != store.ArchiveStaged {
			return ErrNotFound
		}
		if err := p.allowsAbsolutePath(b.RootPath); err != nil {
			return err
		}
	}
	systemPurgeDays := s.Settings.Runtime(ctx).Archive.SystemPurgeDays
	err := s.DB.ClearArchiveBatch(ctx, p.User.ID, batchID, systemPurgeDays)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

func (s *Service) ClearAllArchive(ctx context.Context, p Principal) (int64, error) {
	if p.IsGuest {
		return 0, ErrUnauthorized
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return 0, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return 0, err
	}
	systemPurgeDays := s.Settings.Runtime(ctx).Archive.SystemPurgeDays
	if p.hasScopedWorkspace() {
		batches, err := s.DB.ListArchiveBatches(ctx, p.User.ID, store.ArchiveStaged)
		if err != nil {
			return 0, err
		}
		var cleared int64
		for _, b := range batches {
			if vpath.IsAncestor(p.Workspace, b.RootPath) {
				if cErr := s.DB.ClearArchiveBatch(ctx, p.User.ID, b.ID, systemPurgeDays); cErr == nil {
					cleared++
				}
			}
		}
		return cleared, nil
	}
	return s.DB.ClearAllArchiveBatches(ctx, p.User.ID, systemPurgeDays)
}

func (s *Service) RestoreArchiveBatch(ctx context.Context, p Principal, batchID string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return err
	}
	targetBatch, err := s.DB.GetArchiveBatch(ctx, batchID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if targetBatch.UserID != p.User.ID || targetBatch.State != store.ArchiveStaged {
		return ErrNotFound
	}
	if err := p.allowsAbsolutePath(targetBatch.RootPath); err != nil {
		return err
	}
	// 个人回收站中的暂存文件已计入用户存储配额，还原回原目录不新增占用，无需重复校验配额。
	err = s.DB.RestoreArchiveBatch(ctx, p.User.ID, batchID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if errors.Is(err, store.ErrConflict) {
		return ErrConflict
	}
	return err
}

type InitUploadRequest struct {
	ParentPath         string `json:"parentPath"`
	FileName           string `json:"fileName"`
	Size               int64  `json:"size"`
	Checksum           string `json:"checksum"`
	ConflictAction     string `json:"conflictAction"`
	PreferredStorageID string `json:"preferredStorageId"`
}

type InitUploadResponse struct {
	Deduplicated bool              `json:"deduplicated"`
	Node         *store.UserNode   `json:"node,omitempty"`
	Task         *store.UploadTask `json:"task,omitempty"`
	ChunkSize    int64             `json:"chunkSize,omitempty"`
	ChunkTotal   int               `json:"chunkTotal,omitempty"`
	Concurrency  int               `json:"concurrency,omitempty"`
}

func (s *Service) resolveUniqueTargetPath(ctx context.Context, userID int64, parentPath, fileName, conflict string) (string, bool, error) {
	name, err := vpath.ValidateName(fileName)
	if err != nil {
		return "", false, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	target, err := vpath.Join(parentPath, name)
	if err != nil {
		return "", false, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	_, err = s.DB.GetNode(ctx, userID, target)
	if errors.Is(err, store.ErrNotFound) {
		return target, false, nil
	}
	if err != nil {
		return "", false, err
	}
	switch conflict {
	case "overwrite":
		return target, true, nil
	case "skip":
		return "", false, fmt.Errorf("%w: 目标文件已存在", ErrConflict)
	default: // "rename"
		ext := path.Ext(name)
		base := strings.TrimSuffix(name, ext)
		for i := 1; i <= 1000; i++ {
			candidate := fmt.Sprintf("%s (%d)%s", base, i, ext)
			candPath, jerr := vpath.Join(parentPath, candidate)
			if jerr != nil {
				return "", false, fmt.Errorf("%w: %v", ErrBadRequest, jerr)
			}
			if _, e := s.DB.GetNode(ctx, userID, candPath); errors.Is(e, store.ErrNotFound) {
				return candPath, false, nil
			}
		}
		return "", false, ErrConflict
	}
}

func (s *Service) selectWritePool(ctx context.Context, preferredID string, wireSize int64) (*storage.ManagedStore, error) {
	usageMap, err := store.StorageUsageMap(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	usedByID := make(map[string]int64, len(usageMap))
	for k, v := range usageMap {
		usedByID[k] = v.UsedBytes
	}
	m, err := s.Storage.SelectForWrite(preferredID, wireSize, usedByID)
	if err != nil {
		if errors.Is(err, storage.ErrNoAvailableStorage) {
			return nil, ErrNoStorage
		}
		if errors.Is(err, storage.ErrStorageQuotaExceeded) {
			return nil, fmt.Errorf("%w: 存储池可用额度不足或文件超过单池限制", ErrQuotaExceeded)
		}
		return nil, err
	}
	return m, nil
}

const directMemSpoolLimit int64 = 16 << 20

type newFileCrypto struct {
	keyID     int64
	dek       []byte
	hdr       xph.Header
	envelope  []byte
	objectKey string
}

func (s *Service) newFileCrypto(plainSize int64, prefixHint string) (newFileCrypto, error) {
	keyID, kek, nameKey, err := s.randomKEK()
	if err != nil {
		return newFileCrypto{}, err
	}
	dek, err := xph.NewDEK()
	if err != nil {
		return newFileCrypto{}, err
	}
	hdr, err := xph.NewHeaderRandom(plainSize, xph.DefaultBlockLog2)
	if err != nil {
		return newFileCrypto{}, err
	}
	envelope, err := xph.WrapDEK(kek, dek)
	if err != nil {
		return newFileCrypto{}, err
	}
	if prefixHint == "" {
		prefixHint, err = xph.RandomToken(16)
		if err != nil {
			return newFileCrypto{}, err
		}
	}
	namePrefix, err := xph.ObjectNamePrefix(nameKey, prefixHint)
	if err != nil {
		return newFileCrypto{}, err
	}
	randSuffix, err := xph.RandomToken(8)
	if err != nil {
		return newFileCrypto{}, err
	}
	return newFileCrypto{
		keyID:     keyID,
		dek:       dek,
		hdr:       hdr,
		envelope:  envelope,
		objectKey: fmt.Sprintf("objects/%s-%s.xph", namePrefix, randSuffix),
	}, nil
}

func (s *Service) placeExistingFileNode(ctx context.Context, p Principal, parent, fileName, conflict, checksum string, size int64) (store.UserNode, error) {
	rt := s.Settings.Runtime(ctx)
	target, overwrite, err := s.resolveUniqueTargetPath(ctx, p.User.ID, parent, fileName, conflict)
	if err != nil {
		return store.UserNode{}, err
	}
	node, err := s.DB.PutFileNode(ctx, p.User.ID, target, checksum, size, overwrite, rt.Archive.SystemPurgeDays)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return store.UserNode{}, ErrConflict
		}
		return store.UserNode{}, err
	}
	return node, nil
}

func mapUploadFinalizeError(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if errors.Is(err, store.ErrForbidden) {
		return ErrForbidden
	}
	if errors.Is(err, store.ErrConflict) {
		return ErrConflict
	}
	return err
}

// ingestEncryptedBlob 把明文流按 xph 格式流式加密写入选定的存储池，支持秒传去重。
func (s *Service) ingestEncryptedBlob(ctx context.Context, creatorUserID int64, preferredStorageID, checksum string, plainSize int64, src io.Reader) (store.File, error) {
	if checksum != "" {
		if existing, err := s.DB.GetFile(ctx, checksum); err == nil && existing.Status != store.FilePurged {
			if existing.Status == store.FileDisabled {
				return store.File{}, ErrDisabled
			}
			if plainSize >= 0 && existing.SizePlain != plainSize {
				return store.File{}, fmt.Errorf("%w: 文件大小与已有对象不一致", ErrBadRequest)
			}
			_, _ = io.Copy(io.Discard, src)
			return existing, nil
		}
	}

	var (
		computedHex  string
		plainReader  io.ReadSeeker
		cleanupSpool func()
	)
	if plainSize >= 0 && plainSize <= directMemSpoolLimit {
		rawBytes, err := io.ReadAll(io.LimitReader(src, plainSize+1))
		if err != nil {
			return store.File{}, err
		}
		if int64(len(rawBytes)) != plainSize {
			return store.File{}, fmt.Errorf("%w: 文件大小与声明不符", ErrBadRequest)
		}
		sum := sha256.Sum256(rawBytes)
		computedHex = hex.EncodeToString(sum[:])
		plainReader = bytes.NewReader(rawBytes)
	} else {
		// 大直传流或未知长度流先落地临时文件，避免 io.ReadAll 造成内存 OOM。
		tmpF, err := os.CreateTemp(s.TempDir, "ingest-*")
		if err != nil {
			return store.File{}, err
		}
		tmpPath := tmpF.Name()
		cleanupSpool = func() {
			_ = tmpF.Close()
			_ = os.Remove(tmpPath)
		}
		defer cleanupSpool()

		h := sha256.New()
		var limited io.Reader = src
		if plainSize >= 0 {
			limited = io.LimitReader(src, plainSize+1)
		}
		n, cerr := io.Copy(io.MultiWriter(tmpF, h), limited)
		if cerr != nil {
			return store.File{}, cerr
		}
		if plainSize >= 0 && n != plainSize {
			return store.File{}, fmt.Errorf("%w: 文件大小与声明不符", ErrBadRequest)
		}
		plainSize = n
		if _, serr := tmpF.Seek(0, io.SeekStart); serr != nil {
			return store.File{}, serr
		}
		computedHex = hex.EncodeToString(h.Sum(nil))
		plainReader = tmpF
	}

	if checksum != "" && !strings.EqualFold(checksum, computedHex) {
		return store.File{}, fmt.Errorf("%w: 校验和不匹配", ErrBadRequest)
	}
	checksum = computedHex

	if existing, err := s.DB.GetFile(ctx, checksum); err == nil && existing.Status != store.FilePurged {
		if existing.Status == store.FileDisabled {
			return store.File{}, ErrDisabled
		}
		return existing, nil
	}

	wireSize := xph.CipherSizeOf(plainSize, xph.DefaultBlockLog2)
	managed, err := s.selectWritePool(ctx, preferredStorageID, wireSize)
	if err != nil {
		return store.File{}, err
	}

	fc, err := s.newFileCrypto(plainSize, checksum)
	if err != nil {
		return store.File{}, err
	}

	f := store.File{
		Checksum:       checksum,
		StorageID:      managed.Config.ID,
		ObjectKey:      fc.objectKey,
		SizePlain:      plainSize,
		SizeWire:       wireSize,
		EncAlgo:        "XPH1",
		EncChunkLog2:   int(fc.hdr.BlockLog2),
		EncNoncePrefix: int64(fc.hdr.NoncePrefix),
		EncSalt:        append([]byte(nil), fc.hdr.FileSalt[:]...),
		DEKEnvelope:    fc.envelope,
		KEKKeyID:       fc.keyID,
		Status:         store.FileNormal,
		CreatedBy:      creatorUserID,
	}

	if cacheDir, releaseReserve, useCache := s.shouldUseUploadCache(ctx, managed, wireSize); useCache {
		objectKey, err := s.reserveObjectKey(ctx, managed, fc.objectKey)
		if err != nil {
			releaseReserve()
			return store.File{}, err
		}
		f.ObjectKey = objectKey
		enc, err := xph.NewEncryptor(plainReader, fc.dek, fc.hdr)
		if err != nil {
			releaseReserve()
			return store.File{}, err
		}
		readyPath := cacheReadyPath(cacheDir, store.NewID("blob")+".xph")
		var (
			stored  store.File
			cerr    error
			deduped bool
		)
		func() {
			defer releaseReserve()
			if _, werr := writeCachedFileAtomic(readyPath, enc, wireSize); werr != nil {
				cerr = werr
				return
			}
			f.SyncState = store.FileSyncCached
			job := &store.FileSyncJob{
				Checksum:  checksum,
				StorageID: managed.Config.ID,
				ObjectKey: f.ObjectKey,
				LocalPath: readyPath,
				SizeWire:  wireSize,
			}
			stored, _, cerr = s.DB.UpsertFileWithSyncJob(ctx, f, job)
			if cerr != nil {
				_ = os.Remove(readyPath)
				deduped = errors.Is(cerr, store.ErrConflict)
			}
		}()
		if cerr != nil {
			if deduped && stored.Checksum != "" {
				if stored.Status == store.FileDisabled {
					return store.File{}, ErrDisabled
				}
				return stored, nil
			}
			return store.File{}, cerr
		}
		s.notifySyncWorker()
		return stored, nil
	}

	release, err := managed.AcquireUpload(ctx)
	if err != nil {
		return store.File{}, err
	}
	defer release()

	f.ObjectKey, err = s.putNewObject(ctx, managed, fc.objectKey, wireSize, func() (io.ReadCloser, error) {
		if _, err := plainReader.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		reader, err := xph.NewEncryptor(plainReader, fc.dek, fc.hdr)
		if err != nil {
			return nil, err
		}
		return io.NopCloser(reader), nil
	})
	if err != nil {
		return store.File{}, err
	}

	stored, _, err := s.DB.UpsertFileForIngest(ctx, f)
	if err != nil {
		_ = managed.Store.Delete(ctx, f.ObjectKey)
		if errors.Is(err, store.ErrConflict) && stored.Checksum != "" {
			if stored.Status == store.FileDisabled {
				return store.File{}, ErrDisabled
			}
			return stored, nil
		}
		return store.File{}, err
	}
	return stored, nil
}

// UploadDirect 一次性流式上传小文件或表单直传。
func (s *Service) UploadDirect(ctx context.Context, p Principal, parentPath, fileName string, plainSize int64, conflict, preferredStorage string, src io.Reader) (store.UserNode, error) {
	if p.IsGuest {
		return store.UserNode{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return store.UserNode{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return store.UserNode{}, err
	}
	if plainSize < 0 {
		return store.UserNode{}, fmt.Errorf("%w: 文件大小缺失或为负", ErrBadRequest)
	}
	parent, err := p.resolveWorkspacePath(parentPath)
	if err != nil {
		return store.UserNode{}, err
	}
	rt := s.Settings.Runtime(ctx)
	if rt.Upload.MaxFileBytes != nil && plainSize > *rt.Upload.MaxFileBytes {
		return store.UserNode{}, fmt.Errorf("%w: 超过系统单文件上限", ErrBadRequest)
	}
	if err := s.checkUserStorageQuota(ctx, p, plainSize); err != nil {
		return store.UserNode{}, err
	}
	target, overwrite, err := s.resolveUniqueTargetPath(ctx, p.User.ID, parent, fileName, conflict)
	if err != nil {
		return store.UserNode{}, err
	}
	if preferredStorage == "" {
		preferredStorage = p.Group.DefaultStorageID
	}
	f, err := s.ingestEncryptedBlob(ctx, p.User.ID, preferredStorage, "", plainSize, src)
	if err != nil {
		return store.UserNode{}, err
	}
	node, err := s.DB.PutFileNode(ctx, p.User.ID, target, f.Checksum, f.SizePlain, overwrite, rt.Archive.SystemPurgeDays)
	if err != nil {
		s.cleanupUnreferencedFile(ctx, f.Checksum)
		if errors.Is(err, store.ErrConflict) {
			return store.UserNode{}, ErrConflict
		}
		return store.UserNode{}, err
	}
	return p.mapNodeForCaller(node), nil
}

func (s *Service) cleanupUnreferencedFile(ctx context.Context, checksum string) {
	claimed, cerr := s.DB.ClaimFileForPurge(ctx, checksum, false)
	if cerr != nil {
		return
	}
	s.removeSyncLocalAndJob(ctx, claimed.Checksum)
	if m, merr := s.Storage.Get(claimed.StorageID); merr == nil {
		if derr := deleteFileObject(ctx, m.Store, claimed); derr != nil && !errors.Is(derr, storage.ErrNotFound) {
			_ = s.DB.RevertClaimedPurge(ctx, claimed.Checksum, claimed.Status, claimed.ArchivePurgeAt)
		}
	} else if claimed.SyncState != store.FileSyncCached {
		_ = s.DB.RevertClaimedPurge(ctx, claimed.Checksum, claimed.Status, claimed.ArchivePurgeAt)
	}
}

func (s *Service) InitUpload(ctx context.Context, p Principal, req InitUploadRequest) (InitUploadResponse, error) {
	if p.IsGuest {
		return InitUploadResponse{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return InitUploadResponse{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return InitUploadResponse{}, err
	}
	if req.Size < 0 {
		return InitUploadResponse{}, fmt.Errorf("%w: 文件大小不能为负", ErrBadRequest)
	}
	switch req.ConflictAction {
	case "", "rename", "overwrite", "skip":
	default:
		return InitUploadResponse{}, fmt.Errorf("%w: 不支持的冲突处理方式", ErrBadRequest)
	}
	rt := s.Settings.Runtime(ctx)
	if rt.Upload.MaxFileBytes != nil && req.Size > *rt.Upload.MaxFileBytes {
		return InitUploadResponse{}, fmt.Errorf("%w: 超过系统单文件上限", ErrBadRequest)
	}
	parent, err := p.resolveWorkspacePath(req.ParentPath)
	if err != nil {
		return InitUploadResponse{}, err
	}
	if err := s.checkUserStorageQuota(ctx, p, req.Size); err != nil {
		return InitUploadResponse{}, err
	}
	req.Checksum = strings.ToLower(strings.TrimSpace(req.Checksum))

	// 全局秒传检查（必须同时匹配已存在对象的明文大小，防止伪造 size:0 绕过上限与配额）。
	if req.Checksum != "" {
		if existing, err := s.DB.GetFile(ctx, req.Checksum); err == nil && existing.Status != store.FilePurged {
			if existing.Status == store.FileDisabled {
				return InitUploadResponse{}, ErrDisabled
			}
			if req.Size != existing.SizePlain {
				return InitUploadResponse{}, fmt.Errorf("%w: 声明大小与校验和对应的文件不一致", ErrBadRequest)
			}
			node, err := s.placeExistingFileNode(ctx, p, parent, req.FileName, req.ConflictAction, existing.Checksum, existing.SizePlain)
			if err != nil {
				return InitUploadResponse{}, err
			}
			mapped := p.mapNodeForCaller(node)
			return InitUploadResponse{Deduplicated: true, Node: &mapped}, nil
		}
	}

	preferred := strings.TrimSpace(req.PreferredStorageID)
	if preferred == "" {
		preferred = p.Group.DefaultStorageID
	}
	wireSize := xph.CipherSizeOf(req.Size, xph.DefaultBlockLog2)
	if wireSize < 0 {
		return InitUploadResponse{}, fmt.Errorf("%w: 文件大小超出限制", ErrBadRequest)
	}
	managed, err := s.selectWritePool(ctx, preferred, wireSize)
	if err != nil {
		return InitUploadResponse{}, err
	}

	name, err := vpath.ValidateName(req.FileName)
	if err != nil {
		return InitUploadResponse{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if _, _, err := s.resolveUniqueTargetPath(ctx, p.User.ID, parent, name, req.ConflictAction); err != nil {
		return InitUploadResponse{}, err
	}

	chunkSize := managed.Config.UploadChunkBytes
	if chunkSize <= 0 {
		chunkSize = storage.DefaultUploadChunkBytes
	}
	// 对齐 xph 1 MiB 块边界，确保各分片密文区间可无缓冲独立加密并直拼，同时确保分片总数不超过 10000。
	const block = int64(1) << xph.DefaultBlockLog2
	const maxChunks = 10000
	if chunkSize < block {
		chunkSize = block
	} else {
		chunkSize = (chunkSize / block) * block
	}
	if req.Size > chunkSize*maxChunks {
		minChunk := (req.Size + maxChunks - 1) / maxChunks
		chunkSize = ((minChunk + block - 1) / block) * block
		if chunkSize > storage.MaxUploadChunkBytes {
			return InitUploadResponse{}, fmt.Errorf("%w: 文件过大，分片数超过 %d 上限", ErrBadRequest, maxChunks)
		}
	}
	chunkTotal := 1
	if req.Size > chunkSize {
		chunkTotal = int((req.Size + chunkSize - 1) / chunkSize)
	}

	fc, err := s.newFileCrypto(req.Size, req.Checksum)
	if err != nil {
		return InitUploadResponse{}, err
	}

	taskID := store.NewID("up")
	uploadID := ""
	cacheDir, releaseCacheReserve, useCache := s.shouldUseUploadCache(ctx, managed, wireSize)
	if useCache {
		defer releaseCacheReserve()
		if err := os.MkdirAll(cacheStagingDir(cacheDir, taskID), 0o750); err != nil {
			useCache = false
			cacheDir = ""
		}
	}
	candidate := fc.objectKey
	if !useCache {
		candidate = uploadObjectPrefix + strings.TrimPrefix(candidate, "objects/")
	}
	if !useCache && chunkTotal > 1 && managed.Store.Kind() == storage.DriverObject {
		uploadID = store.StoredPartsUploadID
		fc.objectKey, err = s.reserveObjectKey(ctx, managed, candidate)
	} else if !useCache && chunkTotal > 1 {
		fc.objectKey, err = s.writeNewObject(ctx, managed, candidate, func(key string) error {
			var initErr error
			uploadID, initErr = managed.Store.InitMultipart(ctx, key, "application/octet-stream", storage.PutOptions{ForbidOverwrite: true})
			return initErr
		})
	} else {
		fc.objectKey, err = s.reserveObjectKey(ctx, managed, candidate)
	}
	if err != nil {
		if cacheDir != "" {
			_ = os.RemoveAll(cacheStagingDir(cacheDir, taskID))
		}
		return InitUploadResponse{}, err
	}
	conflict := req.ConflictAction
	if conflict == "" {
		conflict = "rename"
	}
	task, err := s.DB.CreateUploadTask(ctx, store.UploadTask{
		ID:               taskID,
		UserID:           p.User.ID,
		StorageID:        managed.Config.ID,
		ObjectKey:        fc.objectKey,
		UploadID:         uploadID,
		CacheDir:         cacheDir,
		Checksum:         req.Checksum,
		SizePlain:        req.Size,
		SizeWire:         wireSize,
		ChunkSize:        chunkSize,
		ChunkTotal:       chunkTotal,
		EncNoncePrefix:   int64(fc.hdr.NoncePrefix),
		EncSalt:          append([]byte(nil), fc.hdr.FileSalt[:]...),
		DEKEnvelope:      fc.envelope,
		KEKKeyID:         fc.keyID,
		TargetParentPath: parent,
		TargetName:       name,
		ConflictAction:   conflict,
		State:            "receiving",
		ExpiresAt:        time.Now().Add(rt.Upload.SessionTTL).Unix(),
	})
	if err != nil {
		if cacheDir != "" {
			_ = os.RemoveAll(cacheStagingDir(cacheDir, taskID))
		} else if uploadID != "" && uploadID != store.StoredPartsUploadID {
			_ = managed.Store.AbortMultipart(ctx, fc.objectKey, uploadID)
		}
		return InitUploadResponse{}, err
	}

	return InitUploadResponse{
		Deduplicated: false,
		Task:         &task,
		ChunkSize:    chunkSize,
		ChunkTotal:   chunkTotal,
		Concurrency:  managed.Config.UploadConcurrency,
	}, nil
}

func (s *Service) UploadChunk(ctx context.Context, p Principal, taskID string, index int, r io.Reader) (store.UploadTask, error) {
	if p.IsGuest {
		return store.UploadTask{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return store.UploadTask{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return store.UploadTask{}, err
	}
	task, err := s.DB.GetUploadTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.UploadTask{}, ErrNotFound
		}
		return store.UploadTask{}, err
	}
	if task.UserID != p.User.ID {
		return store.UploadTask{}, ErrForbidden
	}
	if err := p.allowsAbsolutePath(task.TargetParentPath); err != nil {
		return store.UploadTask{}, err
	}
	if task.State != "receiving" || task.ExpiresAt <= time.Now().Unix() {
		return store.UploadTask{}, ErrConflict
	}
	if index < 0 || index >= task.ChunkTotal {
		return store.UploadTask{}, fmt.Errorf("%w: 分片序号越界", ErrBadRequest)
	}

	expectedPlain := task.ChunkSize
	if index == task.ChunkTotal-1 {
		expectedPlain = task.SizePlain - int64(index)*task.ChunkSize
	}
	plainChunk := make([]byte, expectedPlain)
	if expectedPlain > 0 {
		if _, err := io.ReadFull(r, plainChunk); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
				return store.UploadTask{}, fmt.Errorf("%w: 分片长度不符（期望 %d）", ErrBadRequest, expectedPlain)
			}
			return store.UploadTask{}, err
		}
		var extra [1]byte
		if n, _ := r.Read(extra[:]); n > 0 {
			return store.UploadTask{}, fmt.Errorf("%w: 分片长度超出期望 %d", ErrBadRequest, expectedPlain)
		}
	} else {
		var extra [1]byte
		if n, _ := r.Read(extra[:]); n > 0 {
			return store.UploadTask{}, fmt.Errorf("%w: 分片长度超出期望 0", ErrBadRequest)
		}
	}

	kek, err := s.kekByID(task.KEKKeyID)
	if err != nil {
		return store.UploadTask{}, err
	}
	dek, err := xph.UnwrapDEK(kek, task.DEKEnvelope)
	if err != nil {
		return store.UploadTask{}, err
	}
	hdr := xph.NewHeader(task.SizePlain, xph.DefaultBlockLog2)
	copy(hdr.FileSalt[:], task.EncSalt)
	hdr.NoncePrefix = uint32(task.EncNoncePrefix)
	aad := hdr.AAD()

	aead, err := xph.NewBlockAEAD(dek)
	if err != nil {
		return store.UploadTask{}, err
	}
	var nonce [xph.NonceSize]byte
	binary.BigEndian.PutUint32(nonce[:4], hdr.NoncePrefix)

	blockSize := hdr.BlockSize()
	var cipherBuf bytes.Buffer
	expectedWire := expectedPlain
	if expectedPlain > 0 {
		expectedWire += ((expectedPlain + blockSize - 1) / blockSize) * int64(xph.TagSize)
	}
	if index == 0 {
		expectedWire += int64(xph.HeaderSize)
	}
	cipherBuf.Grow(int(expectedWire))
	if index == 0 {
		cipherBuf.Write(hdr.Marshal())
	}
	blocksPerChunk := task.ChunkSize / blockSize
	startBlock := int64(index) * blocksPerChunk
	blkBuf := make([]byte, 0, int(blockSize)+xph.TagSize)
	off := 0
	for blk := startBlock; off < len(plainChunk); blk++ {
		end := off + int(blockSize)
		if end > len(plainChunk) {
			end = len(plainChunk)
		}
		binary.BigEndian.PutUint64(nonce[4:], uint64(blk))
		sealed := aead.Seal(blkBuf[:0], nonce[:], plainChunk[off:end], aad)
		cipherBuf.Write(sealed)
		off = end
	}

	wireBytes := cipherBuf.Bytes()
	var partPtr *storage.UploadedPart
	if task.CacheDir != "" {
		partPath := cacheStagingPartPath(task.CacheDir, task.ID, index+1)
		n, werr := writeCachedFileAtomic(partPath, bytes.NewReader(wireBytes), int64(len(wireBytes)))
		if werr != nil {
			return store.UploadTask{}, werr
		}
		partPtr = &storage.UploadedPart{PartNumber: index + 1, Size: n}
	} else {
		managed, err := s.Storage.Get(task.StorageID)
		if err != nil {
			return store.UploadTask{}, ErrNoStorage
		}
		release, err := managed.AcquireUpload(ctx)
		if err != nil {
			return store.UploadTask{}, err
		}
		defer release()

		if task.HasStoredParts() {
			return s.putStoredUploadPart(ctx, managed, task, index, wireBytes)
		}
		if task.ChunkTotal == 1 {
			if err := s.putSingleUploadChunk(ctx, managed, task, wireBytes); err != nil {
				return store.UploadTask{}, err
			}
		} else {
			part, err := managed.Store.UploadPart(ctx, task.ObjectKey, task.UploadID, index+1, bytes.NewReader(wireBytes), int64(len(wireBytes)))
			if err != nil {
				return store.UploadTask{}, err
			}
			partPtr = &part
		}
	}

	updated, err := s.DB.MarkUploadChunkReceived(ctx, task.ID, index, partPtr)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.UploadTask{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return store.UploadTask{}, ErrConflict
		}
		return store.UploadTask{}, err
	}
	return updated, nil
}

func (s *Service) CompleteUpload(ctx context.Context, p Principal, taskID string) (store.UserNode, error) {
	if p.IsGuest {
		return store.UserNode{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return store.UserNode{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return store.UserNode{}, err
	}
	task, err := s.DB.ClaimUploadTaskForFinalize(ctx, taskID, p.User.ID, time.Now().Unix())
	if err != nil {
		return store.UserNode{}, mapUploadFinalizeError(err)
	}
	if err := p.allowsAbsolutePath(task.TargetParentPath); err != nil {
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "receiving", "")
		return store.UserNode{}, err
	}
	if !task.HasAllChunks() {
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "receiving", "")
		return store.UserNode{}, fmt.Errorf("%w: 仍有未上传的分片 %v", ErrBadRequest, task.MissingChunks())
	}
	if err := s.checkUserStorageQuota(ctx, p, task.SizePlain); err != nil {
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "receiving", "")
		return store.UserNode{}, err
	}

	managed, err := s.Storage.Get(task.StorageID)
	if err != nil {
		cleanupCacheStaging(task)
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", "storage unavailable")
		return store.UserNode{}, ErrNoStorage
	}

	var (
		computedChecksum string
		cachedReadyPath  string
		syncJob          *store.FileSyncJob
	)
	if task.CacheDir != "" {
		cachedReadyPath, computedChecksum, err = s.mergeAndVerifyCachedUpload(ctx, task)
		if err != nil {
			cleanupCacheStaging(task)
			_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", err.Error())
			return store.UserNode{}, err
		}
	} else {
		if task.ChunkTotal > 1 && !task.HasStoredParts() {
			if err := s.completeUploadParts(ctx, managed, &task); err != nil {
				if errors.Is(err, storage.ErrObjectExists) {
					_ = managed.Store.AbortMultipart(ctx, task.ObjectKey, task.UploadID)
					_ = s.DB.AbandonUploadObject(ctx, task.ID, task.ObjectKey)
				}
				_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", err.Error())
				return store.UserNode{}, err
			}
		}

		// 验证全密文与加密头完整性并校验明文真实 SHA-256，防止伪造 checksum 污染全局秒传库。
		computedChecksum, err = s.verifyAndHashObject(ctx, managed.Store, task)
		if err != nil {
			_ = deleteUploadObject(ctx, managed.Store, task)
			_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", err.Error())
			return store.UserNode{}, err
		}
	}

	cleanupTaskArtifacts := func() {
		if cachedReadyPath != "" {
			_ = os.Remove(cachedReadyPath)
		} else if task.CacheDir == "" {
			_ = deleteUploadObject(ctx, managed.Store, task)
		}
		cleanupCacheStaging(task)
	}

	if task.Checksum != "" && !strings.EqualFold(computedChecksum, task.Checksum) {
		cleanupTaskArtifacts()
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", "checksum mismatch")
		return store.UserNode{}, fmt.Errorf("%w: 文件校验和与声明不一致", ErrBadRequest)
	}

	rt := s.Settings.Runtime(ctx)
	target, overwrite, err := s.resolveUniqueTargetPath(ctx, p.User.ID, task.TargetParentPath, task.TargetName, task.ConflictAction)
	if err != nil {
		cleanupTaskArtifacts()
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", err.Error())
		return store.UserNode{}, err
	}

	finalKey := task.ObjectKey
	staged := strings.HasPrefix(task.ObjectKey, uploadObjectPrefix)
	if staged {
		candidate, err := s.newObjectKey(computedChecksum)
		if err == nil {
			finalKey, err = s.publishUploadObject(ctx, managed, candidate, task)
		}
		if err != nil {
			cleanupTaskArtifacts()
			_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", err.Error())
			return store.UserNode{}, err
		}
	}

	syncState := store.FileSyncSynced
	if cachedReadyPath != "" {
		syncState = store.FileSyncCached
		syncJob = &store.FileSyncJob{
			Checksum:  computedChecksum,
			StorageID: task.StorageID,
			ObjectKey: task.ObjectKey,
			LocalPath: cachedReadyPath,
			SizeWire:  task.SizeWire,
		}
	}

	stored, _, err := s.DB.UpsertFileWithSyncJob(ctx, store.File{
		Checksum:       computedChecksum,
		StorageID:      task.StorageID,
		ObjectKey:      finalKey,
		SizePlain:      task.SizePlain,
		SizeWire:       task.SizeWire,
		EncAlgo:        "XPH1",
		EncChunkLog2:   int(xph.DefaultBlockLog2),
		EncNoncePrefix: task.EncNoncePrefix,
		EncSalt:        task.EncSalt,
		DEKEnvelope:    task.DEKEnvelope,
		KEKKeyID:       task.KEKKeyID,
		Status:         store.FileNormal,
		SyncState:      syncState,
		CreatedBy:      p.User.ID,
	}, syncJob)
	if staged {
		if err := deleteUploadObject(ctx, managed.Store, task); err == nil && task.HasStoredParts() {
			_ = s.DB.ClearStoredUploadParts(ctx, task.ID)
		}
	}
	dedupHit := errors.Is(err, store.ErrConflict) && stored.Checksum != ""
	if err != nil {
		if stored.ObjectKey != finalKey {
			if cachedReadyPath != "" {
				_ = os.Remove(cachedReadyPath)
			} else {
				_ = managed.Store.Delete(ctx, finalKey)
			}
		}
		if !dedupHit {
			cleanupCacheStaging(task)
			_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", err.Error())
			return store.UserNode{}, err
		}
		if stored.Status == store.FileDisabled {
			cleanupCacheStaging(task)
			_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", "file disabled")
			return store.UserNode{}, ErrDisabled
		}
	}
	node, nerr := s.DB.PutFileNode(ctx, p.User.ID, target, stored.Checksum, stored.SizePlain, overwrite, rt.Archive.SystemPurgeDays)
	if nerr != nil {
		cleanupCacheStaging(task)
		if !dedupHit {
			s.cleanupUnreferencedFile(ctx, stored.Checksum)
		}
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", nerr.Error())
		if errors.Is(nerr, store.ErrConflict) {
			return store.UserNode{}, ErrConflict
		}
		return store.UserNode{}, nerr
	}
	cleanupCacheStaging(task)
	_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "done", "")
	if syncJob != nil && !dedupHit {
		s.notifySyncWorker()
	}
	return p.mapNodeForCaller(node), nil
}

func (s *Service) decryptAndHashUpload(r io.Reader, task store.UploadTask, buf []byte) (checksum string, plainN int64, err error) {
	hdrBuf := make([]byte, xph.HeaderSize)
	if _, err := io.ReadFull(r, hdrBuf); err != nil {
		return "", 0, err
	}
	hdr, err := xph.ParseHeader(hdrBuf)
	if err != nil {
		return "", 0, err
	}
	kek, err := s.kekByID(task.KEKKeyID)
	if err != nil {
		return "", 0, err
	}
	dek, err := xph.UnwrapDEK(kek, task.DEKEnvelope)
	if err != nil {
		return "", 0, err
	}
	dec, err := xph.NewDecryptor(r, dek, hdr)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	if buf != nil {
		plainN, err = io.CopyBuffer(h, dec, buf)
	} else {
		plainN, err = io.Copy(h, dec)
	}
	if err != nil {
		return "", plainN, err
	}
	return hex.EncodeToString(h.Sum(nil)), plainN, nil
}

func (s *Service) verifyAndHashObject(ctx context.Context, st storage.BlobStore, task store.UploadTask) (string, error) {
	rc, err := openStagedUpload(ctx, st, task)
	if err != nil {
		return "", err
	}
	defer rc.Close()

	checksum, _, err := s.decryptAndHashUpload(rc, task, nil)
	return checksum, err
}

func (s *Service) AbortUpload(ctx context.Context, p Principal, taskID string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return err
	}
	isAdminOverride := p.APIKeyID == "" && p.HasPerm(perm.AdminFiles)
	if !isAdminOverride && p.hasScopedWorkspace() {
		pre, err := s.DB.GetUploadTask(ctx, taskID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return ErrNotFound
			}
			return err
		}
		if pre.UserID != p.User.ID {
			return ErrForbidden
		}
		if err := p.allowsAbsolutePath(pre.TargetParentPath); err != nil {
			return err
		}
	}
	task, err := s.DB.ClaimUploadTaskForCancel(ctx, taskID, p.User.ID, isAdminOverride)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		if errors.Is(err, store.ErrForbidden) {
			return ErrForbidden
		}
		if errors.Is(err, store.ErrConflict) {
			return ErrConflict
		}
		return err
	}
	if task.CacheDir != "" {
		cleanupCacheStaging(task)
	} else if managed, err := s.Storage.Get(task.StorageID); err == nil {
		if task.UploadID != "" && !task.HasStoredParts() {
			_ = managed.Store.AbortMultipart(ctx, task.ObjectKey, task.UploadID)
		}
		_ = deleteUploadObject(ctx, managed.Store, task)
	}
	return nil
}

func (s *Service) GetUploadTaskForUser(ctx context.Context, p Principal, taskID string) (store.UploadTask, error) {
	if p.IsGuest {
		return store.UploadTask{}, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return store.UploadTask{}, err
	}
	task, err := s.DB.GetUploadTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.UploadTask{}, ErrNotFound
		}
		return store.UploadTask{}, err
	}
	if task.UserID != p.User.ID {
		return store.UploadTask{}, ErrForbidden
	}
	if err := p.allowsAbsolutePath(task.TargetParentPath); err != nil {
		return store.UploadTask{}, err
	}
	if p.hasScopedWorkspace() {
		task.TargetParentPath = p.RelativeWorkspacePath(task.TargetParentPath)
	}
	return task, nil
}

func (s *Service) ListActiveUploadTasks(ctx context.Context, p Principal) ([]store.UploadTask, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	items, err := s.DB.ListActiveUploadTasksByUser(ctx, p.User.ID)
	if err != nil {
		return nil, err
	}
	out := make([]store.UploadTask, 0, len(items))
	for _, it := range items {
		if p.hasScopedWorkspace() {
			if !vpath.IsAncestor(p.Workspace, it.TargetParentPath) {
				continue
			}
			it.TargetParentPath = p.RelativeWorkspacePath(it.TargetParentPath)
		}
		out = append(out, it)
	}
	return out, nil
}

func (s *Service) ResolveUploadChecksum(ctx context.Context, p Principal, taskID, checksum string) (*store.UserNode, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return nil, err
	}
	normSum := strings.ToLower(strings.TrimSpace(checksum))
	if normSum == "" {
		return nil, fmt.Errorf("%w: checksum 不能为空", ErrBadRequest)
	}
	task, err := s.DB.GetUploadTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if task.UserID != p.User.ID {
		return nil, ErrForbidden
	}
	if err := p.allowsAbsolutePath(task.TargetParentPath); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	if task.ExpiresAt <= now {
		return nil, ErrNotFound
	}
	if task.State != "receiving" {
		return nil, ErrConflict
	}
	existing, err := s.DB.GetFile(ctx, normSum)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if existing.Status == store.FilePurged {
		return nil, nil
	}
	if existing.Status == store.FileDisabled {
		return nil, ErrDisabled
	}
	if existing.SizePlain != task.SizePlain {
		return nil, fmt.Errorf("%w: 校验和对应的文件大小与任务不符", ErrBadRequest)
	}
	claimed, err := s.DB.ClaimUploadTaskForFinalize(ctx, taskID, p.User.ID, now)
	if err != nil {
		return nil, mapUploadFinalizeError(err)
	}
	if err := s.checkUserStorageQuota(ctx, p, existing.SizePlain); err != nil {
		_ = s.DB.UpdateUploadTaskState(ctx, claimed.ID, "receiving", "")
		return nil, err
	}
	node, err := s.placeExistingFileNode(ctx, p, claimed.TargetParentPath, claimed.TargetName, claimed.ConflictAction, existing.Checksum, existing.SizePlain)
	if err != nil {
		_ = s.DB.UpdateUploadTaskState(ctx, claimed.ID, "receiving", "")
		return nil, err
	}
	if claimed.CacheDir != "" {
		cleanupCacheStaging(claimed)
	} else if managed, merr := s.Storage.Get(claimed.StorageID); merr == nil {
		if claimed.UploadID != "" && !claimed.HasStoredParts() {
			_ = managed.Store.AbortMultipart(ctx, claimed.ObjectKey, claimed.UploadID)
		}
		if err := deleteUploadObject(ctx, managed.Store, claimed); err == nil && claimed.HasStoredParts() {
			_ = s.DB.ClearStoredUploadParts(ctx, claimed.ID)
		}
	}
	_ = s.DB.UpdateUploadTaskState(ctx, claimed.ID, "done", "")
	mapped := p.mapNodeForCaller(node)
	return &mapped, nil
}

func (s *Service) SearchNodes(ctx context.Context, p Principal, query string) ([]store.UserNode, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	root := "/"
	if p.hasScopedWorkspace() {
		root = p.Workspace
	}
	nodes, err := s.DB.SearchNodes(ctx, p.User.ID, root, query)
	if err != nil {
		return nil, err
	}
	return p.mapNodesForCaller(nodes), nil
}

// buildFileHeader 从 files 行还原 XPH 文件头。
func buildFileHeader(f store.File) xph.Header {
	log2 := byte(f.EncChunkLog2)
	if log2 == 0 {
		log2 = xph.DefaultBlockLog2
	}
	hdr := xph.NewHeader(f.SizePlain, log2)
	copy(hdr.FileSalt[:], f.EncSalt)
	hdr.NoncePrefix = uint32(f.EncNoncePrefix)
	return hdr
}
