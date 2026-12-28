package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

const (
	defaultCacheReserveFreeBytes int64 = 256 << 20
	syncWorkerCount                    = 2
	syncSinglePutLimit           int64 = 32 << 20
	syncPollInterval                   = 15 * time.Second
)

// UploadCacheStatusView 返回给管理端的本地上传缓存配置与实时同步队列状态。
type UploadCacheStatusView struct {
	Enabled          bool                 `json:"enabled"`
	Dir              string               `json:"dir"`
	MaxBytes         int64                `json:"maxBytes"`
	Healthy          bool                 `json:"healthy"`
	HealthNote       string               `json:"healthNote,omitempty"`
	DiskFreeBytes    *int64               `json:"diskFreeBytes"`
	StagingBytes     int64                `json:"stagingBytes"`
	PendingSyncBytes int64                `json:"pendingSyncBytes"`
	UsedBytes        int64                `json:"usedBytes"`
	Queue            store.SyncQueueStats `json:"queue"`
}

func (s *Service) reserveFreeBytes() int64 {
	if s.cacheReserveFree > 0 {
		return s.cacheReserveFree
	}
	return defaultCacheReserveFreeBytes
}

func cacheStagingDir(cacheDir, taskID string) string {
	return filepath.Join(cacheDir, "staging", taskID)
}

func cacheStagingPartPath(cacheDir, taskID string, partNumber int) string {
	return filepath.Join(cacheStagingDir(cacheDir, taskID), fmt.Sprintf("part-%05d", partNumber))
}

func cacheReadyDir(cacheDir string) string {
	return filepath.Join(cacheDir, "ready")
}

func cacheReadyPath(cacheDir, name string) string {
	return filepath.Join(cacheReadyDir(cacheDir), name)
}

func cleanupCacheStaging(task store.UploadTask) {
	if task.CacheDir == "" || task.ID == "" {
		return
	}
	_ = os.RemoveAll(cacheStagingDir(task.CacheDir, task.ID))
}

func (s *Service) notifySyncWorker() {
	if s.syncWake == nil {
		return
	}
	select {
	case s.syncWake <- struct{}{}:
	default:
	}
}

// shouldUseUploadCache 判断本次面向目标存储池的写入是否应当进入本地上传缓存；命中时返回暂存空间释放函数。
func (s *Service) shouldUseUploadCache(ctx context.Context, managed *storage.ManagedStore, wireSize int64) (cacheDir string, release func(), ok bool) {
	if managed == nil || managed.Config.Driver != storage.DriverObject || wireSize <= 0 {
		return "", nil, false
	}
	rt := s.Settings.Runtime(ctx)
	if !rt.Upload.CacheEnabled || rt.Upload.CacheDir == "" || rt.Upload.CacheMaxBytes <= 0 {
		return "", nil, false
	}
	dir := filepath.Clean(rt.Upload.CacheDir)
	if !filepath.IsAbs(dir) {
		return "", nil, false
	}
	if err := s.validateUploadCacheDirWithPools(dir, s.Storage.List(), false); err != nil {
		return "", nil, false
	}

	s.cacheAdmitMu.Lock()
	defer s.cacheAdmitMu.Unlock()

	stagingBytes, pendingBytes, err := s.DB.UploadCacheUsage(ctx)
	if err != nil {
		return "", nil, false
	}
	if stagingBytes+pendingBytes+s.cachePendingAdmitBytes+wireSize > rt.Upload.CacheMaxBytes {
		return "", nil, false
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", nil, false
	}
	avail, err := diskAvailableBytes(dir)
	if err != nil || avail < wireSize+s.reserveFreeBytes() {
		return "", nil, false
	}
	s.cachePendingAdmitBytes += wireSize
	released := false
	return dir, func() {
		s.cacheAdmitMu.Lock()
		if !released {
			s.cachePendingAdmitBytes -= wireSize
			if s.cachePendingAdmitBytes < 0 {
				s.cachePendingAdmitBytes = 0
			}
			released = true
		}
		s.cacheAdmitMu.Unlock()
	}, true
}

func writeCachedFileAtomic(path string, r io.Reader, expectedSize int64) (int64, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return 0, err
	}
	tmpF, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return 0, err
	}
	tmpPath := tmpF.Name()
	cleanup := func() {
		_ = tmpF.Close()
		_ = os.Remove(tmpPath)
	}
	n, copyErr := io.Copy(tmpF, r)
	if copyErr != nil {
		cleanup()
		return n, copyErr
	}
	if expectedSize >= 0 && n != expectedSize {
		cleanup()
		return n, fmt.Errorf("写入本地缓存长度不符: got=%d want=%d", n, expectedSize)
	}
	if err := tmpF.Sync(); err != nil {
		cleanup()
		return n, err
	}
	if err := tmpF.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return n, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return n, err
	}
	return n, nil
}

// mergeAndVerifyCachedUpload 将本地暂存分片顺序合并为一个 XPH1 文件并执行全量 AEAD 解密与 SHA-256 校验。
func (s *Service) mergeAndVerifyCachedUpload(ctx context.Context, task store.UploadTask) (readyPath, computedChecksum string, err error) {
	if task.CacheDir == "" {
		return "", "", fmt.Errorf("upload task cache_dir empty")
	}
	readyDir := cacheReadyDir(task.CacheDir)
	if err := os.MkdirAll(readyDir, 0o750); err != nil {
		return "", "", err
	}
	tmpF, err := os.CreateTemp(readyDir, task.ID+"-*.xph.tmp")
	if err != nil {
		return "", "", err
	}
	tmpPath := tmpF.Name()
	cleanupTmp := func() {
		_ = tmpF.Close()
		_ = os.Remove(tmpPath)
	}

	var totalWire int64
	buf := make([]byte, 256<<10)
	for i := 1; i <= task.ChunkTotal; i++ {
		if err := ctx.Err(); err != nil {
			cleanupTmp()
			return "", "", err
		}
		partPath := cacheStagingPartPath(task.CacheDir, task.ID, i)
		pf, perr := os.Open(partPath)
		if perr != nil {
			cleanupTmp()
			return "", "", perr
		}
		n, cerr := io.CopyBuffer(tmpF, pf, buf)
		_ = pf.Close()
		if cerr != nil {
			cleanupTmp()
			return "", "", cerr
		}
		totalWire += n
	}
	if totalWire != task.SizeWire {
		cleanupTmp()
		return "", "", fmt.Errorf("本地缓存合并密文大小不符: got=%d want=%d", totalWire, task.SizeWire)
	}
	if _, err := tmpF.Seek(0, io.SeekStart); err != nil {
		cleanupTmp()
		return "", "", err
	}

	checksum, plainN, err := s.decryptAndHashUpload(tmpF, task, buf)
	if err != nil {
		cleanupTmp()
		return "", "", err
	}
	if plainN != task.SizePlain {
		cleanupTmp()
		return "", "", fmt.Errorf("本地缓存解密明文大小不符: got=%d want=%d", plainN, task.SizePlain)
	}
	if err := tmpF.Sync(); err != nil {
		cleanupTmp()
		return "", "", err
	}
	if err := tmpF.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", err
	}

	finalPath := cacheReadyPath(task.CacheDir, task.ID+".xph")
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", err
	}
	return finalPath, checksum, nil
}

type localRangeReadCloser struct {
	f *os.File
	r io.Reader
}

func (l *localRangeReadCloser) Read(p []byte) (int, error) { return l.r.Read(p) }
func (l *localRangeReadCloser) Close() error               { return l.f.Close() }

func openLocalRange(path string, offset, length int64) (io.ReadCloser, int64, error) {
	if offset < 0 || length < 0 {
		return nil, 0, fmt.Errorf("%w: 非法 Range 偏移", ErrBadRequest)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	if st.IsDir() {
		_ = f.Close()
		return nil, 0, os.ErrNotExist
	}
	total := st.Size()
	if offset > total {
		_ = f.Close()
		return nil, total, fmt.Errorf("%w: offset=%d 越界 total=%d", ErrBadRequest, offset, total)
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, 0, err
		}
	}
	if length == 0 {
		return f, total, nil
	}
	return &localRangeReadCloser{f: f, r: io.LimitReader(f, length)}, total, nil
}

// openFileRange 统一读取文件密文区间：当文件仍在本地上传缓存中时直接读本地盘，若本地刚同步完成并被清理则重查 DB 回落远端对象存储。
func (s *Service) openFileRange(ctx context.Context, managed *storage.ManagedStore, f store.File, offset, length int64) (io.ReadCloser, int64, error) {
	if f.SyncState == store.FileSyncCached {
		job, err := s.DB.GetSyncJob(ctx, f.Checksum)
		if err == nil && job.LocalPath != "" {
			rc, total, lerr := openLocalRange(job.LocalPath, offset, length)
			if lerr == nil {
				return rc, total, nil
			}
			if !errors.Is(lerr, os.ErrNotExist) {
				return nil, 0, lerr
			}
		}
		// 若本地缓存已随同步完成被删或队列行已被移除，刷新 files 行并回落到远端存储。
		latest, gerr := s.DB.GetFile(ctx, f.Checksum)
		if gerr == nil {
			if latest.Status == store.FilePurged || latest.Status == store.FileDisabled {
				return nil, 0, ErrDisabled
			}
			f = latest
			if managed == nil || managed.Config.ID != f.StorageID {
				if nextM, merr := s.Storage.Get(f.StorageID); merr == nil {
					managed = nextM
				}
			}
		}
	}
	if managed == nil {
		return nil, 0, ErrNoStorage
	}
	return managed.Store.OpenRange(ctx, f.ObjectKey, offset, length)
}

func (s *Service) removeSyncLocalAndJob(ctx context.Context, checksum string) {
	if job, err := s.DB.GetSyncJob(ctx, checksum); err == nil && job.LocalPath != "" {
		_ = os.Remove(job.LocalPath)
	}
	_ = s.DB.DeleteSyncJob(ctx, checksum)
}

// StartUploadCacheSyncer 启动后台异步同步 worker，将本地上传缓存中的加密对象可靠推送到目标对象存储池，并返回等待函数用于优雅停机。
func (s *Service) StartUploadCacheSyncer(ctx context.Context) func() {
	if err := s.DB.ResetStuckSyncJobs(ctx); err != nil {
		log.Printf("[WARN] 重置卡住的上传缓存同步任务失败: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < syncWorkerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.runSyncWorker(ctx)
		}()
	}
	s.notifySyncWorker()
	return wg.Wait
}

func (s *Service) runSyncWorker(ctx context.Context) {
	ticker := time.NewTicker(syncPollInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}
		processedAny := false
		for {
			if ctx.Err() != nil {
				return
			}
			job, err := s.DB.ClaimNextSyncJob(ctx, time.Now().Unix())
			if err != nil {
				if !errors.Is(err, store.ErrNotFound) {
					log.Printf("[WARN] 领取上传缓存同步任务失败: %v", err)
				}
				break
			}
			processedAny = true
			s.syncOneCacheJob(ctx, job)
		}
		if processedAny {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.syncWake:
		case <-ticker.C:
		}
	}
}

func nextSyncBackoffSeconds(attemptsBefore int) int64 {
	delays := []int64{10, 30, 120, 300, 900}
	idx := attemptsBefore
	if idx < 0 {
		idx = 0
	}
	if idx >= len(delays) {
		idx = len(delays) - 1
	}
	return delays[idx]
}

func (s *Service) syncOneCacheJob(ctx context.Context, job store.FileSyncJob) {
	failJob := func(err error) {
		if ctx.Err() != nil {
			return
		}
		nextRetry := time.Now().Unix() + nextSyncBackoffSeconds(job.Attempts)
		_ = s.DB.FailSyncJob(ctx, job.Checksum, err.Error(), nextRetry)
	}

	f, err := s.DB.GetFile(ctx, job.Checksum)
	if err != nil || f.Status == store.FilePurged || f.ObjectKey != job.ObjectKey || f.SyncState != store.FileSyncCached {
		if job.LocalPath != "" {
			_ = os.Remove(job.LocalPath)
		}
		_ = s.DB.DeleteSyncJob(ctx, job.Checksum)
		return
	}

	managed, err := s.Storage.Get(job.StorageID)
	if err != nil || managed.Config.Status == storage.StatusDisabled {
		if err == nil {
			err = fmt.Errorf("目标存储池 %s 已停用", job.StorageID)
		}
		failJob(err)
		return
	}

	if err := s.writeCachedObject(ctx, managed, &job); err != nil {
		failJob(err)
		return
	}

	info, err := managed.Store.Stat(ctx, job.ObjectKey)
	if err != nil {
		failJob(fmt.Errorf("校验远端对象失败: %w", err))
		return
	}
	if info.Size != job.SizeWire {
		failJob(fmt.Errorf("远端对象大小不符: got=%d want=%d", info.Size, job.SizeWire))
		return
	}

	if err := s.DB.CompleteSyncJob(ctx, job.Checksum, job.ObjectKey); err != nil {
		if errors.Is(err, store.ErrConflict) {
			_ = managed.Store.Delete(ctx, job.ObjectKey)
			if job.LocalPath != "" {
				_ = os.Remove(job.LocalPath)
			}
			return
		}
		failJob(err)
		return
	}
	if job.LocalPath != "" {
		_ = os.Remove(job.LocalPath)
	}
}

func (s *Service) writeCachedObject(ctx context.Context, managed *storage.ManagedStore, job *store.FileSyncJob) error {
	for range objectKeyAttempts {
		err := checkCachedObjectDestination(ctx, managed.Store, *job)
		if errors.Is(err, storage.ErrNotFound) {
			err = s.uploadCachedFileToStore(ctx, managed, *job)
		}
		if !errors.Is(err, storage.ErrObjectExists) {
			return err
		}
		candidate, err := nextObjectKey(job.ObjectKey)
		if err != nil {
			return err
		}
		key, err := s.reserveObjectKey(ctx, managed, candidate)
		if err != nil {
			return err
		}
		if err := s.DB.RekeyCachedObject(ctx, *job, key); err != nil {
			return err
		}
		job.ObjectKey = key
	}
	return storage.ErrObjectExists
}

// A sync may have finished writing before a restart interrupted its DB commit.
func checkCachedObjectDestination(ctx context.Context, backing storage.BlobStore, job store.FileSyncJob) error {
	info, err := backing.Stat(ctx, job.ObjectKey)
	if err != nil {
		return err
	}
	if info.Size != job.SizeWire {
		return storage.ErrObjectExists
	}
	local, err := os.Open(job.LocalPath)
	if err != nil {
		return err
	}
	defer local.Close()
	remote, err := openWholeObject(ctx, backing, job.ObjectKey, job.SizeWire)
	if err != nil {
		return err
	}
	defer remote.Close()

	localHash := sha256.New()
	if n, err := io.Copy(localHash, local); err != nil {
		return err
	} else if n != job.SizeWire {
		return fmt.Errorf("本地缓存文件大小异常: got=%d want=%d", n, job.SizeWire)
	}
	remoteHash := sha256.New()
	if n, err := io.Copy(remoteHash, remote); err != nil {
		return err
	} else if n != job.SizeWire || !bytes.Equal(localHash.Sum(nil), remoteHash.Sum(nil)) {
		return storage.ErrObjectExists
	}
	return nil
}

func (s *Service) uploadCachedFileToStore(ctx context.Context, managed *storage.ManagedStore, job store.FileSyncJob) error {
	f, err := os.Open(job.LocalPath)
	if err != nil {
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() != job.SizeWire {
		return fmt.Errorf("本地缓存文件大小异常: got=%d want=%d", st.Size(), job.SizeWire)
	}

	release, err := managed.AcquireUpload(ctx)
	if err != nil {
		return err
	}
	defer release()

	if job.SizeWire <= syncSinglePutLimit {
		return managed.Store.Put(ctx, job.ObjectKey, f, job.SizeWire, storage.PutOptions{ForbidOverwrite: true})
	}

	partSize := managed.Config.UploadChunkBytes
	if partSize < 5<<20 {
		partSize = 5 << 20
	}
	uploadID, err := managed.Store.InitMultipart(ctx, job.ObjectKey, "application/octet-stream", storage.PutOptions{ForbidOverwrite: true})
	if err != nil {
		return err
	}
	partCount := int((job.SizeWire + partSize - 1) / partSize)
	parts := make([]storage.UploadedPart, 0, partCount)
	var offset int64
	for partNum := 1; offset < job.SizeWire; partNum++ {
		n := partSize
		if offset+n > job.SizeWire {
			n = job.SizeWire - offset
		}
		sr := io.NewSectionReader(f, offset, n)
		up, uerr := managed.Store.UploadPart(ctx, job.ObjectKey, uploadID, partNum, sr, n)
		if uerr != nil {
			_ = managed.Store.AbortMultipart(ctx, job.ObjectKey, uploadID)
			return uerr
		}
		parts = append(parts, up)
		offset += n
	}
	if err := managed.Store.CompleteMultipart(ctx, job.ObjectKey, uploadID, parts, storage.PutOptions{ForbidOverwrite: true}); err != nil {
		_ = managed.Store.AbortMultipart(ctx, job.ObjectKey, uploadID)
		return err
	}
	return nil
}

func pathsOverlap(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ra, err := filepath.Rel(ca, cb); err == nil && (ra == "." || (ra != ".." && !strings.HasPrefix(ra, ".."+string(filepath.Separator)))) {
		return true
	}
	if rb, err := filepath.Rel(cb, ca); err == nil && (rb == "." || (rb != ".." && !strings.HasPrefix(rb, ".."+string(filepath.Separator)))) {
		return true
	}
	return false
}

func (s *Service) validateUploadCacheDirWithPools(dir string, pools []storage.BackendConfig, checkWritable bool) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return fmt.Errorf("%w: 缓存目录不能为空", ErrBadRequest)
	}
	if !filepath.IsAbs(clean) {
		return fmt.Errorf("%w: 缓存目录必须是绝对路径", ErrBadRequest)
	}
	if clean == string(filepath.Separator) {
		return fmt.Errorf("%w: 不能将根目录用作上传缓存目录", ErrBadRequest)
	}
	dbPath := s.DB.Path()
	if dbPath != "" && !strings.HasPrefix(dbPath, ":") {
		if clean == filepath.Clean(filepath.Dir(dbPath)) {
			return fmt.Errorf("%w: 缓存目录不能直接设为数据根目录本身（请使用独立子目录如 /data/upload-cache）", ErrBadRequest)
		}
	}
	for _, p := range pools {
		if p.Driver == storage.DriverLocal && p.Local != nil && strings.TrimSpace(p.Local.RootDir) != "" {
			if pathsOverlap(clean, p.Local.RootDir) {
				return fmt.Errorf("%w: 缓存目录与本地存储池 %q (%s) 目录重叠", ErrBadRequest, p.Name, p.Local.RootDir)
			}
		}
	}
	if checkWritable {
		if err := os.MkdirAll(clean, 0o750); err != nil {
			return fmt.Errorf("%w: 无法创建缓存目录: %v", ErrBadRequest, err)
		}
		probe, err := os.CreateTemp(clean, ".xph-cache-probe-*")
		if err != nil {
			return fmt.Errorf("%w: 缓存目录不可写: %v", ErrBadRequest, err)
		}
		probePath := probe.Name()
		_, werr := probe.WriteString("ok")
		cerr := probe.Close()
		_ = os.Remove(probePath)
		if werr != nil || cerr != nil {
			return fmt.Errorf("%w: 缓存目录读写校验失败", ErrBadRequest)
		}
	}
	return nil
}

func (s *Service) validateLocalPoolDirNoCacheOverlap(ctx context.Context, cfg storage.BackendConfig) error {
	if cfg.Driver != storage.DriverLocal || cfg.Local == nil || strings.TrimSpace(cfg.Local.RootDir) == "" {
		return nil
	}
	rt := s.Settings.Runtime(ctx)
	cacheDir := strings.TrimSpace(rt.Upload.CacheDir)
	if cacheDir == "" {
		return nil
	}
	if pathsOverlap(cacheDir, cfg.Local.RootDir) {
		return fmt.Errorf("%w: 本地存储池目录与系统本地上传缓存目录 %s 重叠", ErrBadRequest, cacheDir)
	}
	return nil
}

func (s *Service) buildUploadCacheStatus(ctx context.Context) (UploadCacheStatusView, error) {
	rt := s.Settings.Runtime(ctx)
	staging, pending, err := s.DB.UploadCacheUsage(ctx)
	if err != nil {
		return UploadCacheStatusView{}, err
	}
	queue, err := s.DB.SyncQueueStats(ctx, 20)
	if err != nil {
		return UploadCacheStatusView{}, err
	}
	view := UploadCacheStatusView{
		Enabled:          rt.Upload.CacheEnabled,
		Dir:              rt.Upload.CacheDir,
		MaxBytes:         rt.Upload.CacheMaxBytes,
		StagingBytes:     staging,
		PendingSyncBytes: pending,
		UsedBytes:        staging + pending,
		Queue:            queue,
	}
	if view.Dir != "" {
		if err := s.validateUploadCacheDirWithPools(view.Dir, s.Storage.List(), view.Enabled); err != nil {
			view.HealthNote = err.Error()
		} else {
			if free, ferr := diskAvailableBytes(filepath.Clean(view.Dir)); ferr == nil {
				view.DiskFreeBytes = &free
				view.Healthy = true
			} else if !view.Enabled {
				view.HealthNote = "目录尚未初始化或暂不可访问"
			} else {
				view.HealthNote = ferr.Error()
			}
		}
	} else if !view.Enabled {
		view.Healthy = true
	}
	return view, nil
}

func requireUploadCacheAdmin(admin Principal) error {
	if admin.IsGuest {
		return ErrUnauthorized
	}
	if admin.HasPerm(perm.AdminSystem) || admin.HasPerm(perm.AdminStorage) {
		return nil
	}
	return ErrForbidden
}

// AdminGetUploadCacheStatus 查询本地上传缓存配置、目录健康度、空间占用及异步同步队列状态。
func (s *Service) AdminGetUploadCacheStatus(ctx context.Context, admin Principal) (UploadCacheStatusView, error) {
	if err := requireUploadCacheAdmin(admin); err != nil {
		return UploadCacheStatusView{}, err
	}
	return s.buildUploadCacheStatus(ctx)
}

// AdminUpdateUploadCache 更新本地上传缓存开关、目录和容量上限。
func (s *Service) AdminUpdateUploadCache(ctx context.Context, admin Principal, enabled bool, dir string, maxBytes int64) (UploadCacheStatusView, error) {
	if err := requireUploadCacheAdmin(admin); err != nil {
		return UploadCacheStatusView{}, err
	}
	cleanDir := strings.TrimSpace(dir)
	if cleanDir != "" {
		cleanDir = filepath.Clean(cleanDir)
	}
	if maxBytes < 0 {
		return UploadCacheStatusView{}, fmt.Errorf("%w: 缓存容量上限不能为负数", ErrBadRequest)
	}
	if enabled {
		if cleanDir == "" {
			return UploadCacheStatusView{}, fmt.Errorf("%w: 启用本地上传缓存必须填写缓存目录", ErrBadRequest)
		}
		if maxBytes < 1<<20 {
			return UploadCacheStatusView{}, fmt.Errorf("%w: 启用本地上传缓存时容量上限至少为 1 MiB", ErrBadRequest)
		}
		if err := s.validateUploadCacheDirWithPools(cleanDir, s.Storage.List(), true); err != nil {
			return UploadCacheStatusView{}, err
		}
	} else if cleanDir != "" {
		if err := s.validateUploadCacheDirWithPools(cleanDir, s.Storage.List(), false); err != nil {
			return UploadCacheStatusView{}, err
		}
	}

	patch := map[settings.Key]string{
		settings.KeyUploadCacheEnabled:  strconv.FormatBool(enabled),
		settings.KeyUploadCacheDir:      cleanDir,
		settings.KeyUploadCacheMaxBytes: strconv.FormatInt(maxBytes, 10),
	}
	if err := s.Settings.SetMany(ctx, patch, admin.User.ID); err != nil {
		return UploadCacheStatusView{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.upload_cache.update", Target: "upload_cache",
		Detail: fmt.Sprintf("enabled=%v dir=%s maxBytes=%d", enabled, cleanDir, maxBytes),
		IP:     admin.IP,
	})
	return s.buildUploadCacheStatus(ctx)
}

// AdminRetryUploadCacheSync 立即重试全部失败的本地缓存异步同步任务。
func (s *Service) AdminRetryUploadCacheSync(ctx context.Context, admin Principal) (int64, UploadCacheStatusView, error) {
	if err := requireUploadCacheAdmin(admin); err != nil {
		return 0, UploadCacheStatusView{}, err
	}
	n, err := s.DB.RetryFailedSyncJobs(ctx)
	if err != nil {
		return 0, UploadCacheStatusView{}, err
	}
	s.notifySyncWorker()
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.upload_cache.retry", Target: "upload_cache",
		Detail: fmt.Sprintf("retried=%d", n),
		IP:     admin.IP,
	})
	st, err := s.buildUploadCacheStatus(ctx)
	return n, st, err
}
