// Package storage 提供统一的多存储池抽象、本地目录驱动、纯标准库腾讯云 COS 驱动及热更新注册表。
package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Driver 标识存储引擎类型。
type Driver string

const (
	DriverLocal Driver = "local"
	DriverCOS   Driver = "cos"
)

// Status 标识存储池的运行状态。
type Status string

const (
	// StatusActive 允许正常读写与删除。
	StatusActive Status = "active"
	// StatusReadOnly 只读排空：不再接收新写入，但已有对象可正常读取与删除。
	StatusReadOnly Status = "readonly"
	// StatusDisabled 停用：拒绝读写，仅保留元信息供管理端排障。
	StatusDisabled Status = "disabled"
)

// DeliveryPolicy 定义该存储池的交付策略。
type DeliveryPolicy string

const (
	// DeliveryDirectPreferred 优先走存储端预签名直链（前端解密），不支持时回退中转。
	DeliveryDirectPreferred DeliveryPolicy = "direct_preferred"
	// DeliveryProxyPreferred 优先走服务端中转密文（前端解密），不兼容 SW/直链时走服务端解密。
	DeliveryProxyPreferred DeliveryPolicy = "proxy_preferred"
	// DeliveryProxyDecryptOnly 全部走服务端实时流式解密下发原文。
	DeliveryProxyDecryptOnly DeliveryPolicy = "proxy_decrypt_only"
)

// ServerFetchMode 定义服务端读写 COS 时选择的网络路径。
type ServerFetchMode string

const (
	FetchInternal ServerFetchMode = "internal"
	FetchPublic   ServerFetchMode = "public"
)

const (
	DefaultUploadChunkBytes    int64 = 8 << 20 // 8 MiB
	MinUploadChunkBytes        int64 = 1 << 20 // 1 MiB
	MaxUploadChunkBytes        int64 = 128 << 20
	DefaultUploadConcurrency   int   = 4
	DefaultDownloadConcurrency int   = 16
	DefaultPresignTTLSeconds   int64 = 900 // 15m
)

var (
	ErrNotFound             = errors.New("storage: 对象不存在")
	ErrNoAvailableStorage   = errors.New("storage: 没有可用的写入存储池")
	ErrStorageQuotaExceeded = errors.New("storage: 存储池剩余空间不足")
	ErrStorageNotWritable   = errors.New("storage: 存储池当前不可写入")
	ErrStorageDisabled      = errors.New("storage: 存储池已停用")
	ErrPresignUnsupported   = errors.New("storage: 该存储池未启用公网预签名直链")
	ErrInvalidConfig        = errors.New("storage: 存储配置无效")
	ErrInvalidObjectKey     = errors.New("storage: 非法对象键")
)

// LocalConfig 是本地目录（或已挂载 FUSE 目录）驱动配置。
type LocalConfig struct {
	RootDir          string `json:"rootDir"`
	AtomicWrite      bool   `json:"atomicWrite"`
	ReserveFreeBytes int64  `json:"reserveFreeBytes,omitempty"`
}

// COSConfig 是腾讯云 COS 原生驱动配置。
type COSConfig struct {
	SecretID              string          `json:"secretId"`
	SecretKey             string          `json:"secretKey"`
	Bucket                string          `json:"bucket"`
	Region                string          `json:"region"`
	Prefix                string          `json:"prefix,omitempty"`
	EndpointInternal      string          `json:"endpointInternal,omitempty"`
	EndpointPublic        string          `json:"endpointPublic,omitempty"`
	ServerFetchMode       ServerFetchMode `json:"serverFetchMode"`
	DirectDownloadEnabled bool            `json:"directDownloadEnabled"`
	PresignTTLSeconds     int64           `json:"presignTtlSeconds,omitempty"`
}

// BackendConfig 描述一个完整存储池的运行配置。
type BackendConfig struct {
	ID                  string         `json:"id"`
	Name                string         `json:"name"`
	Driver              Driver         `json:"driver"`
	Status              Status         `json:"status"`
	IsDefault           bool           `json:"isDefault"`
	Priority            int            `json:"priority"`
	QuotaBytes          int64          `json:"quotaBytes"`
	MaxFileBytes        int64          `json:"maxFileBytes"`
	UploadChunkBytes    int64          `json:"uploadChunkBytes"`
	UploadConcurrency   int            `json:"uploadConcurrency"`
	DownloadConcurrency int            `json:"downloadConcurrency"`
	DeliveryPolicy      DeliveryPolicy `json:"deliveryPolicy"`
	Local               *LocalConfig   `json:"local,omitempty"`
	COS                 *COSConfig     `json:"cos,omitempty"`
}

// NormalizeDefaults 填充缺省参数并裁剪空白。
func (c *BackendConfig) NormalizeDefaults() {
	c.ID = strings.TrimSpace(c.ID)
	c.Name = strings.TrimSpace(c.Name)
	if c.Status == "" {
		c.Status = StatusActive
	}
	if c.UploadChunkBytes <= 0 {
		c.UploadChunkBytes = DefaultUploadChunkBytes
	}
	if c.UploadConcurrency <= 0 {
		c.UploadConcurrency = DefaultUploadConcurrency
	}
	if c.DownloadConcurrency <= 0 {
		c.DownloadConcurrency = DefaultDownloadConcurrency
	}
	if c.DeliveryPolicy == "" {
		c.DeliveryPolicy = DeliveryProxyPreferred
	}
	if c.Local != nil {
		c.Local.RootDir = strings.TrimSpace(c.Local.RootDir)
	}
	if c.COS != nil {
		c.COS.SecretID = strings.TrimSpace(c.COS.SecretID)
		c.COS.SecretKey = strings.TrimSpace(c.COS.SecretKey)
		c.COS.Bucket = strings.TrimSpace(c.COS.Bucket)
		c.COS.Region = strings.TrimSpace(c.COS.Region)
		c.COS.Prefix = strings.Trim(strings.TrimSpace(c.COS.Prefix), "/")
		c.COS.EndpointInternal = strings.TrimRight(strings.TrimSpace(c.COS.EndpointInternal), "/")
		c.COS.EndpointPublic = strings.TrimRight(strings.TrimSpace(c.COS.EndpointPublic), "/")
		if c.COS.ServerFetchMode == "" {
			if c.COS.EndpointInternal != "" {
				c.COS.ServerFetchMode = FetchInternal
			} else {
				c.COS.ServerFetchMode = FetchPublic
			}
		}
		if c.COS.PresignTTLSeconds <= 0 {
			c.COS.PresignTTLSeconds = DefaultPresignTTLSeconds
		}
	}
}

// Validate 校验存储池配置合法性。
func (c BackendConfig) Validate() error {
	c.NormalizeDefaults()
	if c.Name == "" {
		return fmt.Errorf("%w: 存储池名称不能为空", ErrInvalidConfig)
	}
	switch c.Status {
	case StatusActive, StatusReadOnly, StatusDisabled:
	default:
		return fmt.Errorf("%w: 不支持的存储状态 %q", ErrInvalidConfig, c.Status)
	}
	switch c.DeliveryPolicy {
	case DeliveryDirectPreferred, DeliveryProxyPreferred, DeliveryProxyDecryptOnly:
	default:
		return fmt.Errorf("%w: 不支持的交付策略 %q", ErrInvalidConfig, c.DeliveryPolicy)
	}
	if c.QuotaBytes < 0 || c.MaxFileBytes < 0 {
		return fmt.Errorf("%w: 容量上限不得为负", ErrInvalidConfig)
	}
	if c.UploadChunkBytes < MinUploadChunkBytes || c.UploadChunkBytes > MaxUploadChunkBytes {
		return fmt.Errorf("%w: 分片大小必须在 1 MiB 到 128 MiB 之间", ErrInvalidConfig)
	}
	if c.UploadConcurrency < 1 || c.UploadConcurrency > 64 {
		return fmt.Errorf("%w: 上传并发数必须在 1 到 64 之间", ErrInvalidConfig)
	}
	if c.DownloadConcurrency < 1 || c.DownloadConcurrency > 256 {
		return fmt.Errorf("%w: 下载并发数必须在 1 到 256 之间", ErrInvalidConfig)
	}

	switch c.Driver {
	case DriverLocal:
		if c.Local == nil || c.Local.RootDir == "" {
			return fmt.Errorf("%w: local 驱动必须填写 rootDir", ErrInvalidConfig)
		}
		if c.Local.ReserveFreeBytes < 0 {
			return fmt.Errorf("%w: reserveFreeBytes 不得为负", ErrInvalidConfig)
		}
	case DriverCOS:
		if c.COS == nil {
			return fmt.Errorf("%w: cos 驱动缺少配置块", ErrInvalidConfig)
		}
		if c.COS.SecretID == "" || c.COS.SecretKey == "" {
			return fmt.Errorf("%w: cos 驱动必须填写 secretId 与 secretKey", ErrInvalidConfig)
		}
		if c.COS.Bucket == "" || c.COS.Region == "" {
			return fmt.Errorf("%w: cos 驱动必须填写 bucket 与 region", ErrInvalidConfig)
		}
		if c.COS.EndpointInternal == "" && c.COS.EndpointPublic == "" {
			return fmt.Errorf("%w: cos 驱动至少需要配置内网或公网端点之一", ErrInvalidConfig)
		}
		switch c.COS.ServerFetchMode {
		case FetchInternal:
			if c.COS.EndpointInternal == "" {
				return fmt.Errorf("%w: serverFetchMode=internal 时必须填写 endpointInternal", ErrInvalidConfig)
			}
		case FetchPublic:
			if c.COS.EndpointPublic == "" {
				return fmt.Errorf("%w: serverFetchMode=public 时必须填写 endpointPublic", ErrInvalidConfig)
			}
		default:
			return fmt.Errorf("%w: 无效的 serverFetchMode %q", ErrInvalidConfig, c.COS.ServerFetchMode)
		}
		if c.COS.DirectDownloadEnabled && c.COS.EndpointPublic == "" {
			return fmt.Errorf("%w: 启用公网直连下载必须配置 endpointPublic", ErrInvalidConfig)
		}
	default:
		return fmt.Errorf("%w: 不支持的存储驱动 %q", ErrInvalidConfig, c.Driver)
	}
	return nil
}

// EffectiveDeliveryPolicy 返回结合驱动能力后的实际交付策略。
func (c BackendConfig) EffectiveDeliveryPolicy() DeliveryPolicy {
	if c.DeliveryPolicy == DeliveryDirectPreferred && !c.CanPresign() {
		return DeliveryProxyPreferred
	}
	if c.DeliveryPolicy == "" {
		return DeliveryProxyPreferred
	}
	return c.DeliveryPolicy
}

// CanPresign 判断该存储池是否支持签发浏览器直连下载 URL。
func (c BackendConfig) CanPresign() bool {
	return c.Driver == DriverCOS && c.COS != nil && c.COS.DirectDownloadEnabled && strings.TrimSpace(c.COS.EndpointPublic) != ""
}

// NewStore 根据配置构造具体的 BlobStore 实例。
func NewStore(cfg BackendConfig) (BlobStore, error) {
	cfg.NormalizeDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	switch cfg.Driver {
	case DriverLocal:
		return NewLocalStore(*cfg.Local)
	case DriverCOS:
		return NewCOSStore(*cfg.COS, cfg.UploadChunkBytes, cfg.UploadConcurrency)
	default:
		return nil, fmt.Errorf("%w: %s", ErrInvalidConfig, cfg.Driver)
	}
}

// PutOptions 控制整对象上传参数。
type PutOptions struct {
	ContentType string
}

// UploadedPart 表示已完成上传的一个分片凭证。
type UploadedPart struct {
	PartNumber int    `json:"partNumber"`
	ETag       string `json:"etag"`
	Size       int64  `json:"size"`
}

// ObjectInfo 是存储对象的元信息。
type ObjectInfo struct {
	Size         int64
	ETag         string
	LastModified time.Time
}

// PresignOptions 控制预签名下载参数。
type PresignOptions struct {
	FileName    string
	ContentType string
	Inline      bool
}

// BlobStore 是全系统统一的存储后端接口。
type BlobStore interface {
	Kind() Driver
	Put(ctx context.Context, key string, r io.Reader, size int64, opts PutOptions) error
	InitMultipart(ctx context.Context, key string, contentType string) (string, error)
	UploadPart(ctx context.Context, key, uploadID string, partNo int, r io.Reader, size int64) (UploadedPart, error)
	CompleteMultipart(ctx context.Context, key, uploadID string, parts []UploadedPart) error
	AbortMultipart(ctx context.Context, key, uploadID string) error
	OpenRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, int64, error)
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	Delete(ctx context.Context, key string) error
	Health(ctx context.Context) (map[string]any, error)
}

// Presigner 由支持浏览器预签名直链的存储驱动实现。
type Presigner interface {
	PresignGet(ctx context.Context, key string, ttl time.Duration, opts PresignOptions) (string, error)
}

// ProbeResult 描述在线探针的各环节结果。
type ProbeResult struct {
	OK          bool           `json:"ok"`
	LatencyMS   int64          `json:"latencyMs"`
	PresignOK   bool           `json:"presignOk"`
	PresignNote string         `json:"presignNote,omitempty"`
	Detail      map[string]any `json:"detail,omitempty"`
}

// Probe 执行端到端读写删校验（Put -> Stat -> OpenRange -> PresignGet -> Delete）。
func Probe(ctx context.Context, store BlobStore, includePresign bool) (ProbeResult, error) {
	if store == nil {
		return ProbeResult{}, fmt.Errorf("%w: 存储实例为空", ErrInvalidConfig)
	}
	start := time.Now()
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return ProbeResult{}, err
	}
	probeKey := "_probe/" + hex.EncodeToString(nonce[:]) + ".bin"
	payload := []byte("XiaoyuPostHub-Next-v2-storage-probe-payload")

	cleanup := func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = store.Delete(cleanCtx, probeKey)
	}

	if err := store.Put(ctx, probeKey, bytes.NewReader(payload), int64(len(payload)), PutOptions{ContentType: "application/octet-stream"}); err != nil {
		return ProbeResult{}, fmt.Errorf("探针写入失败: %w", err)
	}
	defer cleanup()

	info, err := store.Stat(ctx, probeKey)
	if err != nil {
		return ProbeResult{}, fmt.Errorf("探针 Stat 失败: %w", err)
	}
	if info.Size != int64(len(payload)) {
		return ProbeResult{}, fmt.Errorf("探针 Stat 大小不一致: got=%d want=%d", info.Size, len(payload))
	}

	rc, total, err := store.OpenRange(ctx, probeKey, 6, 10)
	if err != nil {
		return ProbeResult{}, fmt.Errorf("探针 Range 读取失败: %w", err)
	}
	got, readErr := io.ReadAll(rc)
	_ = rc.Close()
	if readErr != nil {
		return ProbeResult{}, fmt.Errorf("探针读取响应失败: %w", readErr)
	}
	if total != int64(len(payload)) || !bytes.Equal(got, payload[6:16]) {
		return ProbeResult{}, fmt.Errorf("探针 Range 内容不匹配")
	}

	res := ProbeResult{
		OK:     true,
		Detail: map[string]any{"driver": store.Kind()},
	}
	if health, err := store.Health(ctx); err == nil {
		for k, v := range health {
			res.Detail[k] = v
		}
	}

	if includePresign {
		if p, ok := store.(Presigner); ok {
			u, perr := p.PresignGet(ctx, probeKey, 2*time.Minute, PresignOptions{FileName: "probe.bin"})
			if perr != nil {
				res.PresignNote = perr.Error()
			} else if u != "" {
				res.PresignOK = true
			}
		} else {
			res.PresignNote = "当前驱动不支持预签名直链"
		}
	}

	if err := store.Delete(ctx, probeKey); err != nil {
		return ProbeResult{}, fmt.Errorf("探针清理失败: %w", err)
	}
	res.LatencyMS = time.Since(start).Milliseconds()
	return res, nil
}
