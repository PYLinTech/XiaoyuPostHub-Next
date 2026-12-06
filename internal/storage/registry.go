package storage

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// ManagedStore 把存储实例与其并发控制信号量打包在一起，支持运行时热替换。
type ManagedStore struct {
	Config      BackendConfig
	Store       BlobStore
	uploadSem   chan struct{}
	downloadSem chan struct{}
}

// AcquireUpload 占用一个该存储池的上传并发槽位。
func (m *ManagedStore) AcquireUpload(ctx context.Context) (func(), error) {
	return acquireSem(ctx, m.uploadSem)
}

// AcquireDownload 占用一个该存储池的下载/取流并发槽位。
func (m *ManagedStore) AcquireDownload(ctx context.Context) (func(), error) {
	return acquireSem(ctx, m.downloadSem)
}

func acquireSem(ctx context.Context, sem chan struct{}) (func(), error) {
	select {
	case sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-sem })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Registry 是多存储池的线程安全运行时注册表。
type Registry struct {
	mu     sync.RWMutex
	stores map[string]*ManagedStore
}

// NewRegistry 创建空存储注册表。
func NewRegistry() *Registry {
	return &Registry{
		stores: make(map[string]*ManagedStore),
	}
}

// ReplaceAll 用全量配置列表原子替换内存中的所有存储实例。
func (r *Registry) ReplaceAll(cfgs []BackendConfig) error {
	next := make(map[string]*ManagedStore, len(cfgs))
	for _, cfg := range cfgs {
		m, err := buildManaged(cfg)
		if err != nil {
			return err
		}
		next[cfg.ID] = m
	}
	r.mu.Lock()
	r.stores = next
	r.mu.Unlock()
	return nil
}

// Upsert 新增或热更新单个存储池实例。
func (r *Registry) Upsert(cfg BackendConfig) error {
	m, err := buildManaged(cfg)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if cfg.IsDefault {
		for id, cur := range r.stores {
			if id != cfg.ID && cur.Config.IsDefault {
				cur.Config.IsDefault = false
			}
		}
	}
	r.stores[cfg.ID] = m
	r.mu.Unlock()
	return nil
}

// Remove 从注册表中移除指定存储池。
func (r *Registry) Remove(id string) {
	r.mu.Lock()
	delete(r.stores, id)
	r.mu.Unlock()
}

// Get 按 ID 返回已注册的存储池（用于读/删现有对象，即使处于 readonly 也允许读取）。
func (r *Registry) Get(id string) (*ManagedStore, error) {
	r.mu.RLock()
	m := r.stores[id]
	r.mu.RUnlock()
	if m == nil {
		return nil, fmt.Errorf("%w: 未找到存储池 %s", ErrNotFound, id)
	}
	if m.Config.Status == StatusDisabled {
		return nil, fmt.Errorf("%w: 存储池 %s 已停用", ErrStorageDisabled, m.Config.Name)
	}
	return m, nil
}

// List 返回按优先级与名称排序后的配置快照。
func (r *Registry) List() []BackendConfig {
	r.mu.RLock()
	out := make([]BackendConfig, 0, len(r.stores))
	for _, m := range r.stores {
		out = append(out, m.Config)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDefault != out[j].IsDefault {
			return out[i].IsDefault
		}
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// SelectForWrite 按「用户组指定存储 -> 默认存储 -> 按 priority 溢出」选出可写且余量足够的 active 存储池。
func (r *Registry) SelectForWrite(preferredID string, neededBytes int64, usedByID map[string]int64) (*ManagedStore, error) {
	r.mu.RLock()
	all := make([]*ManagedStore, 0, len(r.stores))
	for _, m := range r.stores {
		all = append(all, m)
	}
	r.mu.RUnlock()

	if len(all) == 0 {
		return nil, ErrNoAvailableStorage
	}

	sort.Slice(all, func(i, j int) bool {
		if all[i].Config.IsDefault != all[j].Config.IsDefault {
			return all[i].Config.IsDefault
		}
		if all[i].Config.Priority != all[j].Config.Priority {
			return all[i].Config.Priority < all[j].Config.Priority
		}
		return all[i].Config.ID < all[j].Config.ID
	})

	ordered := make([]*ManagedStore, 0, len(all))
	if preferredID != "" {
		for _, m := range all {
			if m.Config.ID == preferredID {
				ordered = append(ordered, m)
				break
			}
		}
	}
	for _, m := range all {
		if m.Config.ID != preferredID {
			ordered = append(ordered, m)
		}
	}

	hasActive := false
	quotaBlocked := false
	for _, m := range ordered {
		if m.Config.Status != StatusActive {
			continue
		}
		hasActive = true
		if m.Config.MaxFileBytes > 0 && neededBytes > m.Config.MaxFileBytes {
			quotaBlocked = true
			continue
		}
		if m.Config.QuotaBytes > 0 {
			used := usedByID[m.Config.ID]
			if used+neededBytes > m.Config.QuotaBytes {
				quotaBlocked = true
				continue
			}
		}
		return m, nil
	}

	if !hasActive {
		return nil, ErrNoAvailableStorage
	}
	if quotaBlocked {
		return nil, ErrStorageQuotaExceeded
	}
	return nil, ErrNoAvailableStorage
}

func buildManaged(cfg BackendConfig) (*ManagedStore, error) {
	cfg.NormalizeDefaults()
	store, err := NewStore(cfg)
	if err != nil {
		return nil, err
	}
	return &ManagedStore{
		Config:      cfg,
		Store:       store,
		uploadSem:   make(chan struct{}, cfg.UploadConcurrency),
		downloadSem: make(chan struct{}, cfg.DownloadConcurrency),
	}, nil
}
