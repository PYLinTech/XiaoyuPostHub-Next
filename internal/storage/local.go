package storage

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// LocalStore 把加密对象存放在本地文件系统或已挂载目录（如 /lhcos-data）。
type LocalStore struct {
	cfg LocalConfig
}

// NewLocalStore 构造本地目录存储驱动。
func NewLocalStore(cfg LocalConfig) (*LocalStore, error) {
	cfg.RootDir = strings.TrimSpace(cfg.RootDir)
	if cfg.RootDir == "" {
		return nil, fmt.Errorf("%w: rootDir 不能为空", ErrInvalidConfig)
	}
	abs, err := filepath.Abs(cfg.RootDir)
	if err != nil {
		return nil, fmt.Errorf("%w: 解析 rootDir 失败: %v", ErrInvalidConfig, err)
	}
	cfg.RootDir = abs
	if err := os.MkdirAll(cfg.RootDir, 0o755); err != nil {
		return nil, fmt.Errorf("初始化存储目录失败: %w", err)
	}
	return &LocalStore{cfg: cfg}, nil
}

func (s *LocalStore) Kind() Driver { return DriverLocal }

func (s *LocalStore) objectPath(key string) (string, error) {
	rel, err := cleanObjectKey(key)
	if err != nil {
		return "", err
	}
	full := filepath.Join(s.cfg.RootDir, filepath.FromSlash(rel))
	if !strings.HasPrefix(full, s.cfg.RootDir+string(filepath.Separator)) {
		return "", ErrInvalidObjectKey
	}
	return full, nil
}

func (s *LocalStore) multipartDir(uploadID string) (string, error) {
	id := strings.TrimSpace(uploadID)
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return "", fmt.Errorf("%w: 非法 uploadID", ErrInvalidConfig)
	}
	return filepath.Join(s.cfg.RootDir, ".multipart", id), nil
}

func (s *LocalStore) checkFreeSpace(needed int64) error {
	if s.cfg.ReserveFreeBytes <= 0 && needed <= 0 {
		return nil
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.cfg.RootDir, &st); err != nil {
		return nil
	}
	avail := int64(st.Bavail) * int64(st.Bsize)
	need := s.cfg.ReserveFreeBytes
	if needed > 0 {
		need += needed
	}
	if avail < need {
		return fmt.Errorf("%w: 磁盘可用 %d 字节低于保留与写入要求 %d 字节", ErrStorageQuotaExceeded, avail, need)
	}
	return nil
}

func (s *LocalStore) Put(ctx context.Context, key string, r io.Reader, size int64, opts PutOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil {
		return fmt.Errorf("%w: 上传流为空", ErrInvalidConfig)
	}
	if err := s.checkFreeSpace(size); err != nil {
		return err
	}
	dst, err := s.objectPath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	writeTo := dst
	atomic := s.cfg.AtomicWrite || opts.ForbidOverwrite
	if atomic {
		var rnd [6]byte
		_, _ = rand.Read(rnd[:])
		writeTo = dst + ".tmp." + hex.EncodeToString(rnd[:])
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if atomic {
		flags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
	}
	f, err := os.OpenFile(writeTo, flags, 0o644)
	if err != nil {
		return err
	}
	written, copyErr := copyWithContext(ctx, f, r)
	if copyErr == nil && atomic {
		copyErr = f.Sync()
	}
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(writeTo)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(writeTo)
		return closeErr
	}
	if size >= 0 && written != size {
		_ = os.Remove(writeTo)
		return fmt.Errorf("写入长度不匹配: got=%d want=%d", written, size)
	}
	if atomic {
		if err := publishLocalObject(ctx, writeTo, dst, opts.ForbidOverwrite); err != nil {
			_ = os.Remove(writeTo)
			return err
		}
		syncDir(filepath.Dir(dst))
	}
	return nil
}

func (s *LocalStore) InitMultipart(ctx context.Context, key string, _ string, _ ...PutOptions) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := s.objectPath(key); err != nil {
		return "", err
	}
	var rnd [12]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	uploadID := "mpu_" + hex.EncodeToString(rnd[:])
	dir, err := s.multipartDir(uploadID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return uploadID, nil
}

func (s *LocalStore) UploadPart(ctx context.Context, key, uploadID string, partNo int, r io.Reader, size int64) (UploadedPart, error) {
	if err := ctx.Err(); err != nil {
		return UploadedPart{}, err
	}
	if partNo <= 0 {
		return UploadedPart{}, fmt.Errorf("%w: partNo 必须大于 0", ErrInvalidConfig)
	}
	if _, err := s.objectPath(key); err != nil {
		return UploadedPart{}, err
	}
	if err := s.checkFreeSpace(size); err != nil {
		return UploadedPart{}, err
	}
	dir, err := s.multipartDir(uploadID)
	if err != nil {
		return UploadedPart{}, err
	}
	partPath := filepath.Join(dir, fmt.Sprintf("part-%05d", partNo))
	writeTo := partPath
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if s.cfg.AtomicWrite {
		var rnd [6]byte
		_, _ = rand.Read(rnd[:])
		writeTo = partPath + ".tmp." + hex.EncodeToString(rnd[:])
		flags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
	}
	f, err := os.OpenFile(writeTo, flags, 0o600)
	if err != nil {
		return UploadedPart{}, err
	}
	h := md5.New()
	written, copyErr := copyWithContext(ctx, io.MultiWriter(f, h), r)
	if copyErr == nil && s.cfg.AtomicWrite {
		copyErr = f.Sync()
	}
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(writeTo)
		return UploadedPart{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(writeTo)
		return UploadedPart{}, closeErr
	}
	if size >= 0 && written != size {
		_ = os.Remove(writeTo)
		return UploadedPart{}, fmt.Errorf("分片长度不匹配: got=%d want=%d", written, size)
	}
	if s.cfg.AtomicWrite {
		if err := os.Rename(writeTo, partPath); err != nil {
			_ = os.Remove(writeTo)
			return UploadedPart{}, err
		}
	}
	return UploadedPart{
		PartNumber: partNo,
		ETag:       hex.EncodeToString(h.Sum(nil)),
		Size:       written,
	}, nil
}

func (s *LocalStore) CompleteMultipart(ctx context.Context, key, uploadID string, parts []UploadedPart, opts ...PutOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(parts) == 0 {
		return fmt.Errorf("%w: 分片列表不能为空", ErrInvalidConfig)
	}
	dst, err := s.objectPath(key)
	if err != nil {
		return err
	}
	dir, err := s.multipartDir(uploadID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	sorted := append([]UploadedPart(nil), parts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].PartNumber < sorted[j].PartNumber })
	var totalSize int64
	for i, p := range sorted {
		if p.PartNumber <= 0 {
			return fmt.Errorf("%w: 非法分片序号 %d", ErrInvalidConfig, p.PartNumber)
		}
		if i > 0 && p.PartNumber == sorted[i-1].PartNumber {
			return fmt.Errorf("%w: 重复分片序号 %d", ErrInvalidConfig, p.PartNumber)
		}
		partPath := filepath.Join(dir, fmt.Sprintf("part-%05d", p.PartNumber))
		if fi, serr := os.Stat(partPath); serr == nil {
			totalSize += fi.Size()
		}
	}
	if err := s.checkFreeSpace(totalSize); err != nil {
		return err
	}

	writeTo := dst
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	forbidOverwrite := len(opts) > 0 && opts[0].ForbidOverwrite
	atomic := s.cfg.AtomicWrite || forbidOverwrite
	if atomic {
		var rnd [6]byte
		_, _ = rand.Read(rnd[:])
		writeTo = dst + ".tmp." + hex.EncodeToString(rnd[:])
		flags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
	}

	out, err := os.OpenFile(writeTo, flags, 0o644)
	if err != nil {
		return err
	}
	var copyErr error
	for _, p := range sorted {
		partPath := filepath.Join(dir, fmt.Sprintf("part-%05d", p.PartNumber))
		pf, perr := os.Open(partPath)
		if perr != nil {
			copyErr = perr
			break
		}
		_, perr = copyWithContext(ctx, out, pf)
		_ = pf.Close()
		if perr != nil {
			copyErr = perr
			break
		}
	}
	if copyErr == nil && s.cfg.AtomicWrite {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(writeTo)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(writeTo)
		return closeErr
	}
	if atomic {
		if err := publishLocalObject(ctx, writeTo, dst, forbidOverwrite); err != nil {
			_ = os.Remove(writeTo)
			return err
		}
		syncDir(filepath.Dir(dst))
	}
	_ = os.RemoveAll(dir)
	return nil
}

func publishLocalObject(ctx context.Context, temp, dst string, forbidOverwrite bool) error {
	if !forbidOverwrite {
		return os.Rename(temp, dst)
	}
	if err := linkLocalObject(temp, dst); err != nil {
		if !linkUnsupported(err) {
			return err
		}
		if err := copyLocalObjectExclusive(ctx, temp, dst); err != nil {
			return err
		}
	}
	_ = os.Remove(temp)
	return nil
}

func linkUnsupported(err error) bool {
	return errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.ENOSYS) ||
		errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EXDEV)
}

func linkLocalObject(src, dst string) error {
	err := os.Link(src, dst)
	if errors.Is(err, os.ErrExist) {
		return ErrObjectExists
	}
	return err
}

func copyLocalObjectExclusive(ctx context.Context, src, dst string) error {
	source, err := os.Open(src)
	if err != nil {
		return err
	}
	defer source.Close()
	destination, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, os.ErrExist) {
		return ErrObjectExists
	}
	if err != nil {
		return err
	}
	_, copyErr := copyWithContext(ctx, destination, source)
	err = errors.Join(copyErr, destination.Sync(), destination.Close())
	if err != nil {
		_ = os.Remove(dst)
	}
	return err
}

// CopyNewObject publishes a verified staged object without replacing another object.
func (s *LocalStore) CopyNewObject(ctx context.Context, from, to string) error {
	src, err := s.objectPath(from)
	if err != nil {
		return err
	}
	dst, err := s.objectPath(to)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	err = linkLocalObject(src, dst)
	if linkUnsupported(err) {
		err = copyLocalObjectExclusive(ctx, src, dst)
	}
	if err == nil {
		syncDir(filepath.Dir(dst))
	}
	return err
}

func syncDir(dir string) {
	if df, err := os.Open(dir); err == nil {
		_ = df.Sync()
		_ = df.Close()
	}
}

func (s *LocalStore) AbortMultipart(_ context.Context, _ string, uploadID string) error {
	dir, err := s.multipartDir(uploadID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (s *LocalStore) OpenRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if offset < 0 || length < 0 {
		return nil, 0, fmt.Errorf("%w: 非法 Range 偏移", ErrInvalidConfig)
	}
	p, err := s.objectPath(key)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	if st.IsDir() {
		_ = f.Close()
		return nil, 0, ErrNotFound
	}
	total := st.Size()
	if offset > total {
		_ = f.Close()
		return nil, total, fmt.Errorf("%w: offset=%d 越界 total=%d", ErrInvalidConfig, offset, total)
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
	return &limitedFileReader{f: f, r: io.LimitReader(f, length)}, total, nil
}

func (s *LocalStore) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	p, err := s.objectPath(key)
	if err != nil {
		return ObjectInfo{}, err
	}
	st, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return ObjectInfo{}, ErrNotFound
		}
		return ObjectInfo{}, err
	}
	if st.IsDir() {
		return ObjectInfo{}, ErrNotFound
	}
	return ObjectInfo{
		Size:         st.Size(),
		LastModified: st.ModTime().UTC(),
	}, nil
}

func (s *LocalStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := s.objectPath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *LocalStore) Health(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := os.Stat(s.cfg.RootDir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s 不是目录", s.cfg.RootDir)
	}
	out := map[string]any{
		"rootDir":     s.cfg.RootDir,
		"atomicWrite": s.cfg.AtomicWrite,
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(s.cfg.RootDir, &fs); err == nil {
		out["fsAvailBytes"] = int64(fs.Bavail) * int64(fs.Bsize)
	}
	return out, nil
}

type limitedFileReader struct {
	f *os.File
	r io.Reader
}

func (l *limitedFileReader) Read(p []byte) (int, error) { return l.r.Read(p) }
func (l *limitedFileReader) Close() error               { return l.f.Close() }

func cleanObjectKey(key string) (string, error) {
	norm := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(key), "\\", "/"), "/")
	if norm == "" {
		return "", ErrInvalidObjectKey
	}
	parts := strings.Split(norm, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", ErrInvalidObjectKey
		}
	}
	if parts[0] == ".multipart" {
		return "", ErrInvalidObjectKey
	}
	return strings.Join(parts, "/"), nil
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 256*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := src.Read(buf)
		if n > 0 {
			wn, werr := dst.Write(buf[:n])
			total += int64(wn)
			if werr != nil {
				return total, werr
			}
			if wn != n {
				return total, io.ErrShortWrite
			}
		}
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}
