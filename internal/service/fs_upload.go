package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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

func (p Principal) resolveWorkspacePath(raw string) (string, error) {
	norm, err := vpath.Normalize(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if p.APIKeyID != "" && p.Workspace != "" && p.Workspace != "/" {
		if !vpath.IsAncestor(p.Workspace, norm) {
			return "", fmt.Errorf("%w: 路径超出 API Key 工作区 %s", ErrForbidden, p.Workspace)
		}
	}
	return norm, nil
}

func (s *Service) checkUserStorageQuota(ctx context.Context, p Principal, addedBytes int64) error {
	if addedBytes <= 0 || p.HasPerm(perm.BypassQuota) {
		return nil
	}
	limit, ok := p.Quotas["storage"]
	if !ok || limit < 0 {
		return nil
	}
	used, err := s.DB.UserStorageUsed(ctx, p.User.ID)
	if err != nil {
		return err
	}
	if used+addedBytes > limit {
		return fmt.Errorf("%w: 存储空间配额不足", ErrQuotaExceeded)
	}
	return nil
}

func (s *Service) ListNodes(ctx context.Context, p Principal, parentPath string) ([]store.UserNode, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	norm, err := p.resolveWorkspacePath(parentPath)
	if err != nil {
		return nil, err
	}
	return s.DB.ListNodes(ctx, p.User.ID, norm)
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
	if n.NodeType == store.NodeFile && n.FileChecksum != "" {
		f, err := s.DB.GetFile(ctx, n.FileChecksum)
		if err == nil {
			return n, &f, nil
		}
	}
	return n, nil, nil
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
	n, err := s.DB.CreateFolder(ctx, p.User.ID, norm)
	if errors.Is(err, store.ErrConflict) {
		return store.UserNode{}, ErrConflict
	}
	return n, err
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
	dst, err := p.resolveWorkspacePath(dstPath)
	if err != nil {
		return err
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
	retention := s.Settings.Runtime(ctx).Archive.RetentionDays
	b, err := s.DB.ArchiveAndDeleteNode(ctx, p.User.ID, p.User.Account, norm, retention)
	if errors.Is(err, store.ErrNotFound) {
		return store.ArchiveBatch{}, ErrNotFound
	}
	return b, err
}

func (s *Service) RestoreArchiveBatch(ctx context.Context, p Principal, batchID string, asAdmin bool) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	err := s.DB.RestoreArchiveBatch(ctx, p.User.ID, batchID, asAdmin && p.HasPerm(perm.AdminFiles))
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
	StorageID    string            `json:"storageId,omitempty"`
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
			candPath, _ := vpath.Join(parentPath, candidate)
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

// ingestEncryptedBlob 把明文流按 xph 格式流式加密写入选定的存储池，支持秒传去重。
func (s *Service) ingestEncryptedBlob(ctx context.Context, creatorUserID int64, preferredStorageID, checksum string, plainSize int64, src io.Reader) (store.File, error) {
	if checksum != "" {
		if existing, err := s.DB.GetFile(ctx, checksum); err == nil && existing.Status != store.FilePurged {
			if existing.Status == store.FileDisabled {
				return store.File{}, ErrDisabled
			}
			_, _ = io.Copy(io.Discard, src)
			return existing, nil
		}
	}

	// 读取全部并计算真实 sha256（若调用方未传 checksum，或需二次校验）。
	rawBytes, err := io.ReadAll(io.LimitReader(src, plainSize+1))
	if err != nil {
		return store.File{}, err
	}
	if plainSize >= 0 && int64(len(rawBytes)) != plainSize {
		return store.File{}, fmt.Errorf("%w: 文件大小与声明不符", ErrBadRequest)
	}
	plainSize = int64(len(rawBytes))
	sum := sha256.Sum256(rawBytes)
	computedHex := hex.EncodeToString(sum[:])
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

	keyID, kek, nameKey, err := s.primaryKEK()
	if err != nil {
		return store.File{}, err
	}
	dek, err := xph.NewDEK()
	if err != nil {
		return store.File{}, err
	}
	hdr, err := xph.NewHeaderRandom(plainSize, xph.DefaultBlockLog2)
	if err != nil {
		return store.File{}, err
	}
	envelope, err := xph.WrapDEK(kek, dek)
	if err != nil {
		return store.File{}, err
	}
	namePrefix, err := xph.ObjectNamePrefix(nameKey, checksum)
	if err != nil {
		return store.File{}, err
	}
	randSuffix, err := xph.RandomToken(8)
	if err != nil {
		return store.File{}, err
	}
	objectKey := fmt.Sprintf("objects/%s-%s.xph", namePrefix, randSuffix)

	enc, err := xph.NewEncryptor(bytes.NewReader(rawBytes), dek, hdr)
	if err != nil {
		return store.File{}, err
	}
	release, err := managed.AcquireUpload(ctx)
	if err != nil {
		return store.File{}, err
	}
	defer release()

	if err := managed.Store.Put(ctx, objectKey, enc, wireSize, storage.PutOptions{ContentType: "application/octet-stream"}); err != nil {
		return store.File{}, err
	}

	f := store.File{
		Checksum:       checksum,
		StorageID:      managed.Config.ID,
		ObjectKey:      objectKey,
		SizePlain:      plainSize,
		SizeWire:       wireSize,
		EncAlgo:        "XPH1",
		EncChunkLog2:   int(hdr.BlockLog2),
		EncNoncePrefix: int64(hdr.NoncePrefix),
		EncSalt:        append([]byte(nil), hdr.FileSalt[:]...),
		DEKEnvelope:    envelope,
		KEKKeyID:       keyID,
		Status:         store.FileNormal,
		CreatedBy:      creatorUserID,
	}
	if err := s.DB.InsertFile(ctx, f); err != nil {
		if errors.Is(err, store.ErrConflict) {
			_ = managed.Store.Delete(ctx, objectKey)
			return s.DB.GetFile(ctx, checksum)
		}
		_ = managed.Store.Delete(ctx, objectKey)
		return store.File{}, err
	}
	return f, nil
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
	parent, err := p.resolveWorkspacePath(parentPath)
	if err != nil {
		return store.UserNode{}, err
	}
	rt := s.Settings.Runtime(ctx)
	if rt.Upload.MaxFileBytes > 0 && plainSize > rt.Upload.MaxFileBytes {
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
	return s.DB.PutFileNode(ctx, p.User.ID, target, f.Checksum, f.SizePlain, overwrite, rt.Archive.RetentionDays)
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
	rt := s.Settings.Runtime(ctx)
	if rt.Upload.MaxFileBytes > 0 && req.Size > rt.Upload.MaxFileBytes {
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

	// 全局秒传检查（即使不传也可正常分片）
	if req.Checksum != "" {
		if existing, err := s.DB.GetFile(ctx, req.Checksum); err == nil && existing.Status != store.FilePurged {
			if existing.Status == store.FileDisabled {
				return InitUploadResponse{}, ErrDisabled
			}
			target, overwrite, err := s.resolveUniqueTargetPath(ctx, p.User.ID, parent, req.FileName, req.ConflictAction)
			if err != nil {
				return InitUploadResponse{}, err
			}
			node, err := s.DB.PutFileNode(ctx, p.User.ID, target, existing.Checksum, existing.SizePlain, overwrite, rt.Archive.RetentionDays)
			if err != nil {
				return InitUploadResponse{}, err
			}
			return InitUploadResponse{Deduplicated: true, Node: &node}, nil
		}
	}

	preferred := strings.TrimSpace(req.PreferredStorageID)
	if preferred == "" {
		preferred = p.Group.DefaultStorageID
	}
	wireSize := xph.CipherSizeOf(req.Size, xph.DefaultBlockLog2)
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
	// 对齐 xph 1 MiB 块边界，确保各分片密文区间可无缓冲独立加密并直拼。
	const block = int64(1) << xph.DefaultBlockLog2
	if chunkSize < block {
		chunkSize = block
	} else {
		chunkSize = (chunkSize / block) * block
	}
	chunkTotal := 1
	if req.Size > chunkSize {
		chunkTotal = int((req.Size + chunkSize - 1) / chunkSize)
	}

	keyID, kek, nameKey, err := s.primaryKEK()
	if err != nil {
		return InitUploadResponse{}, err
	}
	dek, err := xph.NewDEK()
	if err != nil {
		return InitUploadResponse{}, err
	}
	hdr, err := xph.NewHeaderRandom(req.Size, xph.DefaultBlockLog2)
	if err != nil {
		return InitUploadResponse{}, err
	}
	envelope, err := xph.WrapDEK(kek, dek)
	if err != nil {
		return InitUploadResponse{}, err
	}
	prefixHint := req.Checksum
	if prefixHint == "" {
		prefixHint, _ = xph.RandomToken(16)
	}
	namePrefix, err := xph.ObjectNamePrefix(nameKey, prefixHint)
	if err != nil {
		return InitUploadResponse{}, err
	}
	randSuffix, _ := xph.RandomToken(8)
	objectKey := fmt.Sprintf("objects/%s-%s.xph", namePrefix, randSuffix)

	uploadID := ""
	if chunkTotal > 1 {
		uploadID, err = managed.Store.InitMultipart(ctx, objectKey, "application/octet-stream")
		if err != nil {
			return InitUploadResponse{}, err
		}
	}

	conflict := req.ConflictAction
	if conflict == "" {
		conflict = "rename"
	}
	task, err := s.DB.CreateUploadTask(ctx, store.UploadTask{
		UserID:           p.User.ID,
		StorageID:        managed.Config.ID,
		ObjectKey:        objectKey,
		UploadID:         uploadID,
		Checksum:         req.Checksum,
		SizePlain:        req.Size,
		SizeWire:         wireSize,
		ChunkSize:        chunkSize,
		ChunkTotal:       chunkTotal,
		EncNoncePrefix:   int64(hdr.NoncePrefix),
		EncSalt:          append([]byte(nil), hdr.FileSalt[:]...),
		DEKEnvelope:      envelope,
		KEKKeyID:         keyID,
		TargetParentPath: parent,
		TargetName:       name,
		ConflictAction:   conflict,
		State:            "receiving",
		ExpiresAt:        time.Now().Add(rt.Upload.SessionTTL).Unix(),
	})
	if err != nil {
		if uploadID != "" {
			_ = managed.Store.AbortMultipart(ctx, objectKey, uploadID)
		}
		return InitUploadResponse{}, err
	}

	return InitUploadResponse{
		Deduplicated: false,
		Task:         &task,
		StorageID:    managed.Config.ID,
		ChunkSize:    chunkSize,
		ChunkTotal:   chunkTotal,
		Concurrency:  managed.Config.UploadConcurrency,
	}, nil
}

func (s *Service) UploadChunk(ctx context.Context, p Principal, taskID string, index int, r io.Reader) (store.UploadTask, error) {
	if p.IsGuest {
		return store.UploadTask{}, ErrUnauthorized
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
	plainChunk, err := io.ReadAll(io.LimitReader(r, expectedPlain+1))
	if err != nil {
		return store.UploadTask{}, err
	}
	if int64(len(plainChunk)) != expectedPlain {
		return store.UploadTask{}, fmt.Errorf("%w: 分片长度不符（期望 %d，实际 %d）", ErrBadRequest, expectedPlain, len(plainChunk))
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

	var cipherBuf bytes.Buffer
	if index == 0 {
		cipherBuf.Write(hdr.Marshal())
	}
	blocksPerChunk := task.ChunkSize / hdr.BlockSize()
	startBlock := int64(index) * blocksPerChunk
	off := 0
	for blk := startBlock; off < len(plainChunk); blk++ {
		end := off + int(hdr.BlockSize())
		if end > len(plainChunk) {
			end = len(plainChunk)
		}
		nonce := xph.BlockNonce(hdr.NoncePrefix, blk)
		sealed, err := xph.ChunkEncrypt(dek, aad, nonce, plainChunk[off:end])
		if err != nil {
			return store.UploadTask{}, err
		}
		cipherBuf.Write(sealed)
		off = end
	}

	managed, err := s.Storage.Get(task.StorageID)
	if err != nil {
		return store.UploadTask{}, ErrNoStorage
	}
	release, err := managed.AcquireUpload(ctx)
	if err != nil {
		return store.UploadTask{}, err
	}
	defer release()

	wireBytes := cipherBuf.Bytes()
	var partPtr *storage.UploadedPart
	if task.ChunkTotal == 1 {
		if err := managed.Store.Put(ctx, task.ObjectKey, bytes.NewReader(wireBytes), int64(len(wireBytes)), storage.PutOptions{ContentType: "application/octet-stream"}); err != nil {
			return store.UploadTask{}, err
		}
	} else {
		part, err := managed.Store.UploadPart(ctx, task.ObjectKey, task.UploadID, index+1, bytes.NewReader(wireBytes), int64(len(wireBytes)))
		if err != nil {
			return store.UploadTask{}, err
		}
		partPtr = &part
	}

	return s.DB.MarkUploadChunkReceived(ctx, task.ID, index, partPtr)
}

func (s *Service) CompleteUpload(ctx context.Context, p Principal, taskID string) (store.UserNode, error) {
	if p.IsGuest {
		return store.UserNode{}, ErrUnauthorized
	}
	task, err := s.DB.GetUploadTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.UserNode{}, ErrNotFound
		}
		return store.UserNode{}, err
	}
	if task.UserID != p.User.ID {
		return store.UserNode{}, ErrForbidden
	}
	if !task.HasAllChunks() {
		return store.UserNode{}, fmt.Errorf("%w: 仍有未上传的分片 %v", ErrBadRequest, task.MissingChunks())
	}
	_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "finalizing", "")

	managed, err := s.Storage.Get(task.StorageID)
	if err != nil {
		return store.UserNode{}, ErrNoStorage
	}
	if task.ChunkTotal > 1 {
		if err := managed.Store.CompleteMultipart(ctx, task.ObjectKey, task.UploadID, task.Parts); err != nil {
			_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", err.Error())
			return store.UserNode{}, err
		}
	}

	// 验证全密文与加密头完整性并校验明文真实 SHA-256，防止伪造 checksum 污染全局秒传库。
	computedChecksum, err := s.verifyAndHashObject(ctx, managed.Store, task)
	if err != nil {
		_ = managed.Store.Delete(ctx, task.ObjectKey)
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", err.Error())
		return store.UserNode{}, err
	}
	if task.Checksum != "" && !strings.EqualFold(computedChecksum, task.Checksum) {
		_ = managed.Store.Delete(ctx, task.ObjectKey)
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "error", "checksum mismatch")
		return store.UserNode{}, fmt.Errorf("%w: 文件校验和与声明不一致", ErrBadRequest)
	}

	rt := s.Settings.Runtime(ctx)
	target, overwrite, err := s.resolveUniqueTargetPath(ctx, p.User.ID, task.TargetParentPath, task.TargetName, task.ConflictAction)
	if err != nil {
		return store.UserNode{}, err
	}

	// 若在并发上传期间同校验和文件已完成落库，直接复用并清理重复对象。
	if existing, err := s.DB.GetFile(ctx, computedChecksum); err == nil && existing.Status == store.FileNormal {
		_ = managed.Store.Delete(ctx, task.ObjectKey)
		_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "done", "")
		return s.DB.PutFileNode(ctx, p.User.ID, target, existing.Checksum, existing.SizePlain, overwrite, rt.Archive.RetentionDays)
	}

	err = s.DB.InsertFile(ctx, store.File{
		Checksum:       computedChecksum,
		StorageID:      task.StorageID,
		ObjectKey:      task.ObjectKey,
		SizePlain:      task.SizePlain,
		SizeWire:       task.SizeWire,
		EncAlgo:        "XPH1",
		EncChunkLog2:   int(xph.DefaultBlockLog2),
		EncNoncePrefix: task.EncNoncePrefix,
		EncSalt:        task.EncSalt,
		DEKEnvelope:    task.DEKEnvelope,
		KEKKeyID:       task.KEKKeyID,
		Status:         store.FileNormal,
		CreatedBy:      p.User.ID,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			_ = managed.Store.Delete(ctx, task.ObjectKey)
		} else {
			return store.UserNode{}, err
		}
	}
	_ = s.DB.UpdateUploadTaskState(ctx, task.ID, "done", "")
	return s.DB.PutFileNode(ctx, p.User.ID, target, computedChecksum, task.SizePlain, overwrite, rt.Archive.RetentionDays)
}

func (s *Service) verifyAndHashObject(ctx context.Context, st storage.BlobStore, task store.UploadTask) (string, error) {
	rc, _, err := st.OpenRange(ctx, task.ObjectKey, 0, task.SizeWire)
	if err != nil {
		return "", err
	}
	defer rc.Close()

	hdrBuf := make([]byte, xph.HeaderSize)
	if _, err := io.ReadFull(rc, hdrBuf); err != nil {
		return "", err
	}
	hdr, err := xph.ParseHeader(hdrBuf)
	if err != nil {
		return "", err
	}
	kek, err := s.kekByID(task.KEKKeyID)
	if err != nil {
		return "", err
	}
	dek, err := xph.UnwrapDEK(kek, task.DEKEnvelope)
	if err != nil {
		return "", err
	}
	dec, err := xph.NewDecryptor(rc, dek, hdr)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, dec); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Service) AbortUpload(ctx context.Context, p Principal, taskID string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	task, err := s.DB.GetUploadTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if task.UserID != p.User.ID && !p.HasPerm(perm.AdminFiles) {
		return ErrForbidden
	}
	if managed, err := s.Storage.Get(task.StorageID); err == nil {
		if task.UploadID != "" {
			_ = managed.Store.AbortMultipart(ctx, task.ObjectKey, task.UploadID)
		}
		_ = managed.Store.Delete(ctx, task.ObjectKey)
	}
	return s.DB.UpdateUploadTaskState(ctx, task.ID, "cancelled", "user cancelled")
}

func (s *Service) SearchNodes(ctx context.Context, p Principal, query string) ([]store.UserNode, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	nodes, err := s.DB.ListTreeNodes(ctx, p.User.ID, "/")
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nodes, nil
	}
	var out []store.UserNode
	for _, n := range nodes {
		if p.APIKeyID != "" && p.Workspace != "" && p.Workspace != "/" && !vpath.IsAncestor(p.Workspace, n.LogicalPath) {
			continue
		}
		if strings.Contains(strings.ToLower(n.Name), q) {
			out = append(out, n)
		}
	}
	return out, nil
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
