// Package storage 提供统一的多存储池抽象、本地目录驱动、可扩展对象存储驱动注册表及热更新池注册表。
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
	DriverLocal  Driver = "local"
	DriverObject Driver = "object"
)

// ObjectProvider 标识具体的对象存储服务商实现。
type ObjectProvider string

const (
	ProviderCOS ObjectProvider = "cos"
)

// ObjectProviderInfo 描述一个已注册的对象存储实现元数据（供前端/运维动态渲染下拉）。
type ObjectProviderInfo struct {
	ID          ObjectProvider `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
}

var staticObjectProviders = []ObjectProviderInfo{
	{
		ID:          ProviderCOS,
		Name:        "腾讯云 COS",
		Description: "腾讯云对象存储（支持内网直连与公网预签名直发）",
	},
}

// ListObjectProviders 返回内置支持的所有对象存储实现。
func ListObjectProviders() []ObjectProviderInfo {
	out := make([]ObjectProviderInfo, len(staticObjectProviders))
	copy(out, staticObjectProviders)
	return out
}

// HasObjectProvider 检查指定对象存储实现是否受支持。
func HasObjectProvider(id ObjectProvider) bool {
	return ObjectProvider(strings.ToLower(strings.TrimSpace(string(id)))) == ProviderCOS
}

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
	ErrObjectExists         = errors.New("storage: 对象已存在")
	ErrNoAvailableStorage   = errors.New("storage: 没有可用的写入存储池")
	ErrStorageQuotaExceeded = errors.New("storage: 存储池剩余空间不足")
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

// ObjectConfig 描述通用对象存储配置，并通过 Provider 指定具体实现。
type ObjectConfig struct {
	Provider              ObjectProvider  `json:"provider"`
	AccessKeyID           string          `json:"accessKeyId"`
	AccessKeySecret       string          `json:"accessKeySecret"`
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
	QuotaBytes          *int64         `json:"quotaBytes"`
	MaxFileBytes        *int64         `json:"maxFileBytes"`
	UploadChunkBytes    int64          `json:"uploadChunkBytes"`
	UploadConcurrency   int            `json:"uploadConcurrency"`
	DownloadConcurrency int            `json:"downloadConcurrency"`
	DeliveryPolicy      DeliveryPolicy `json:"deliveryPolicy"`
	Local               *LocalConfig   `json:"local,omitempty"`
	Object              *ObjectConfig  `json:"object,omitempty"`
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
	if c.Object != nil {
		c.Object.Provider = ObjectProvider(strings.ToLower(strings.TrimSpace(string(c.Object.Provider))))
		if c.Object.Provider == "" {
			c.Object.Provider = ProviderCOS
		}
		c.Object.AccessKeyID = strings.TrimSpace(c.Object.AccessKeyID)
		c.Object.AccessKeySecret = strings.TrimSpace(c.Object.AccessKeySecret)
		c.Object.Bucket = strings.TrimSpace(c.Object.Bucket)
		c.Object.Region = strings.TrimSpace(c.Object.Region)
		c.Object.Prefix = strings.Trim(strings.TrimSpace(c.Object.Prefix), "/")
		c.Object.EndpointInternal = strings.TrimRight(strings.TrimSpace(c.Object.EndpointInternal), "/")
		c.Object.EndpointPublic = strings.TrimRight(strings.TrimSpace(c.Object.EndpointPublic), "/")
		if c.Object.ServerFetchMode == "" {
			if c.Object.EndpointInternal != "" {
				c.Object.ServerFetchMode = FetchInternal
			} else {
				c.Object.ServerFetchMode = FetchPublic
			}
		}
		if c.Object.PresignTTLSeconds <= 0 {
			c.Object.PresignTTLSeconds = DefaultPresignTTLSeconds
		}
	}
}

// Clone 返回深拷贝，避免调用方修改配置指针影响运行时存储实例。
func (c BackendConfig) Clone() BackendConfig {
	cp := c
	if c.QuotaBytes != nil {
		v := *c.QuotaBytes
		cp.QuotaBytes = &v
	}
	if c.MaxFileBytes != nil {
		v := *c.MaxFileBytes
		cp.MaxFileBytes = &v
	}
	if c.Local != nil {
		lv := *c.Local
		cp.Local = &lv
	}
	if c.Object != nil {
		ov := *c.Object
		cp.Object = &ov
	}
	return cp
}

// Validate 校验存储池配置合法性。
func (c BackendConfig) Validate() error {
	c = c.Clone()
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
	if c.QuotaBytes != nil && *c.QuotaBytes <= 0 {
		return fmt.Errorf("%w: 存储容量上限必须大于 0，不限制请留空(null)", ErrInvalidConfig)
	}
	if c.MaxFileBytes != nil && *c.MaxFileBytes <= 0 {
		return fmt.Errorf("%w: 单文件大小上限必须大于 0，不限制请留空(null)", ErrInvalidConfig)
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
	case DriverObject:
		if c.Object == nil {
			return fmt.Errorf("%w: object 驱动缺少配置块", ErrInvalidConfig)
		}
		if !HasObjectProvider(c.Object.Provider) {
			return fmt.Errorf("%w: 不支持的对象存储实现 %q", ErrInvalidConfig, c.Object.Provider)
		}
		if c.Object.AccessKeyID == "" || c.Object.AccessKeySecret == "" {
			return fmt.Errorf("%w: object 驱动必须填写 accessKeyId 与 accessKeySecret", ErrInvalidConfig)
		}
		if c.Object.Bucket == "" || c.Object.Region == "" {
			return fmt.Errorf("%w: object 驱动必须填写 bucket 与 region", ErrInvalidConfig)
		}
		if c.Object.EndpointInternal == "" && c.Object.EndpointPublic == "" {
			return fmt.Errorf("%w: object 驱动至少需要配置内网或公网端点之一", ErrInvalidConfig)
		}
		switch c.Object.ServerFetchMode {
		case FetchInternal:
			if c.Object.EndpointInternal == "" {
				return fmt.Errorf("%w: serverFetchMode=internal 时必须填写 endpointInternal", ErrInvalidConfig)
			}
		case FetchPublic:
			if c.Object.EndpointPublic == "" {
				return fmt.Errorf("%w: serverFetchMode=public 时必须填写 endpointPublic", ErrInvalidConfig)
			}
		default:
			return fmt.Errorf("%w: 无效的 serverFetchMode %q", ErrInvalidConfig, c.Object.ServerFetchMode)
		}
		if c.Object.DirectDownloadEnabled && c.Object.EndpointPublic == "" {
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
	return c.Driver == DriverObject && c.Object != nil && c.Object.DirectDownloadEnabled && strings.TrimSpace(c.Object.EndpointPublic) != ""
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
	case DriverObject:
		switch ObjectProvider(strings.ToLower(strings.TrimSpace(string(cfg.Object.Provider)))) {
		case ProviderCOS:
			return NewCOSStore(*cfg.Object, cfg.UploadChunkBytes, cfg.UploadConcurrency)
		default:
			return nil, fmt.Errorf("%w: 不支持的对象存储实现 %q", ErrInvalidConfig, cfg.Object.Provider)
		}
	default:
		return nil, fmt.Errorf("%w: %s", ErrInvalidConfig, cfg.Driver)
	}
}

// PutOptions 控制整对象上传参数。
type PutOptions struct {
	ContentType     string
	ForbidOverwrite bool
}

// UploadedPart 表示已完成上传的一个分片凭证。
type UploadedPart struct {
	PartNumber int    `json:"partNumber"`
	ETag       string `json:"etag"`
	Size       int64  `json:"size"`
	StagedKey  string `json:"stagedKey,omitempty"`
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
}

// BlobStore 是全系统统一的存储后端接口。
type BlobStore interface {
	Kind() Driver
	Put(ctx context.Context, key string, r io.Reader, size int64, opts PutOptions) error
	InitMultipart(ctx context.Context, key string, contentType string, opts ...PutOptions) (string, error)
	UploadPart(ctx context.Context, key, uploadID string, partNo int, r io.Reader, size int64) (UploadedPart, error)
	CompleteMultipart(ctx context.Context, key, uploadID string, parts []UploadedPart, opts ...PutOptions) error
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
