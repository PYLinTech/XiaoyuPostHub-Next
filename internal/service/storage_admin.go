package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

const maskedSecret = "***"

type storageSecretPayload struct {
	Local *storage.LocalConfig `json:"local,omitempty"`
	COS   *storage.COSConfig   `json:"cos,omitempty"`
}

// StoragePoolView 是返回给管理员前端的脱敏存储池详情（附带当前已用容量与对象数）。
type StoragePoolView struct {
	storage.BackendConfig
	HasCOSSecretID  bool  `json:"hasCosSecretId"`
	HasCOSSecretKey bool  `json:"hasCosSecretKey"`
	ObjectCount     int64 `json:"objectCount"`
	UsedBytes       int64 `json:"usedBytes"`
	CreatedAt       int64 `json:"createdAt"`
	UpdatedAt       int64 `json:"updatedAt"`
}

func (s *Service) sealStorageConfig(cfg storage.BackendConfig) (string, error) {
	raw, err := json.Marshal(storageSecretPayload{Local: cfg.Local, COS: cfg.COS})
	if err != nil {
		return "", err
	}
	return s.Box.Seal(string(raw), storageSecretAAD)
}

func (s *Service) openStorageConfig(rec store.StorageBackendRecord) (storage.BackendConfig, error) {
	plain, err := s.Box.Open(rec.ConfigEncJSON, storageSecretAAD)
	if err != nil {
		return storage.BackendConfig{}, fmt.Errorf("解密存储池 %s 配置失败: %w", rec.ID, err)
	}
	var payload storageSecretPayload
	if err := json.Unmarshal([]byte(plain), &payload); err != nil {
		return storage.BackendConfig{}, fmt.Errorf("解析存储池 %s 配置失败: %w", rec.ID, err)
	}
	cfg := storage.BackendConfig{
		ID:                  rec.ID,
		Name:                rec.Name,
		Driver:              rec.Driver,
		Status:              rec.Status,
		IsDefault:           rec.IsDefault,
		Priority:            rec.Priority,
		QuotaBytes:          rec.QuotaBytes,
		MaxFileBytes:        rec.MaxFileBytes,
		UploadChunkBytes:    rec.UploadChunkBytes,
		UploadConcurrency:   rec.UploadConcurrency,
		DownloadConcurrency: rec.DownloadConcurrency,
		DeliveryPolicy:      rec.DeliveryPolicy,
		Local:               payload.Local,
		COS:                 payload.COS,
	}
	cfg.NormalizeDefaults()
	return cfg, nil
}

// ReloadStorageRegistry 从数据库全量重载存储池到内存 Registry。
func (s *Service) ReloadStorageRegistry(ctx context.Context) error {
	recs, err := store.ListStorageBackends(ctx, s.DB)
	if err != nil {
		return err
	}
	cfgs := make([]storage.BackendConfig, 0, len(recs))
	for _, rec := range recs {
		cfg, err := s.openStorageConfig(rec)
		if err != nil {
			return err
		}
		cfgs = append(cfgs, cfg)
	}
	return s.Storage.ReplaceAll(cfgs)
}

func maskStorageView(cfg storage.BackendConfig, rec store.StorageBackendRecord, st store.StorageUsageStat) StoragePoolView {
	v := StoragePoolView{
		BackendConfig: cfg,
		ObjectCount:   st.ObjectCount,
		UsedBytes:     st.UsedBytes,
		CreatedAt:     rec.CreatedAt,
		UpdatedAt:     rec.UpdatedAt,
	}
	if cfg.COS != nil {
		cosCopy := *cfg.COS
		v.HasCOSSecretID = cosCopy.SecretID != ""
		v.HasCOSSecretKey = cosCopy.SecretKey != ""
		if v.HasCOSSecretID {
			cosCopy.SecretID = maskedSecret
		}
		if v.HasCOSSecretKey {
			cosCopy.SecretKey = maskedSecret
		}
		v.COS = &cosCopy
	}
	return v
}

// ListStoragePools 返回所有存储池（密钥脱敏）及用量聚合。
func (s *Service) ListStoragePools(ctx context.Context) ([]StoragePoolView, error) {
	recs, err := store.ListStorageBackends(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	usageMap, err := store.StorageUsageMap(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	out := make([]StoragePoolView, 0, len(recs))
	for _, rec := range recs {
		cfg, err := s.openStorageConfig(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, maskStorageView(cfg, rec, usageMap[rec.ID]))
	}
	return out, nil
}

// CreateStoragePool 由管理员创建一个新存储池并热加载到 Registry。
func (s *Service) CreateStoragePool(ctx context.Context, admin Principal, cfg storage.BackendConfig, verify bool) (StoragePoolView, error) {
	if cfg.ID == "" {
		cfg.ID = store.NewID("st")
	}
	cfg.NormalizeDefaults()
	if err := cfg.Validate(); err != nil {
		return StoragePoolView{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if verify {
		st, err := storage.NewStore(cfg)
		if err != nil {
			return StoragePoolView{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		probe, err := storage.Probe(ctx, st, cfg.CanPresign())
		if err != nil || !probe.OK {
			return StoragePoolView{}, fmt.Errorf("%w: 存储自检未通过: %v", ErrBadRequest, err)
		}
	}

	encJSON, err := s.sealStorageConfig(cfg)
	if err != nil {
		return StoragePoolView{}, err
	}

	// 若尚未有任何存储池，则首个池自动设为默认，避免无默认池状态。
	existing, err := store.ListStorageBackends(ctx, s.DB)
	if err != nil {
		return StoragePoolView{}, err
	}
	if len(existing) == 0 {
		cfg.IsDefault = true
	}

	rec, err := store.CreateStorageBackend(ctx, s.DB, store.StorageBackendRecord{
		ID:                  cfg.ID,
		Name:                cfg.Name,
		Driver:              cfg.Driver,
		Status:              cfg.Status,
		IsDefault:           cfg.IsDefault,
		Priority:            cfg.Priority,
		QuotaBytes:          cfg.QuotaBytes,
		MaxFileBytes:        cfg.MaxFileBytes,
		UploadChunkBytes:    cfg.UploadChunkBytes,
		UploadConcurrency:   cfg.UploadConcurrency,
		DownloadConcurrency: cfg.DownloadConcurrency,
		DeliveryPolicy:      cfg.DeliveryPolicy,
		ConfigEncJSON:       encJSON,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return StoragePoolView{}, fmt.Errorf("%w: 存储池名称或 ID 已存在", ErrConflict)
		}
		return StoragePoolView{}, err
	}
	if err := s.ReloadStorageRegistry(ctx); err != nil {
		return StoragePoolView{}, err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "storage.create", Target: rec.ID,
		Detail: fmt.Sprintf("name=%s driver=%s quota=%d", rec.Name, rec.Driver, rec.QuotaBytes),
		IP:     admin.IP,
	})
	return maskStorageView(cfg, rec, store.StorageUsageStat{}), nil
}

// UpdateStoragePool 修改存储池配置。保留未重新提交的 SecretID/SecretKey，并对有对象的池锁定底层标识。
func (s *Service) UpdateStoragePool(ctx context.Context, admin Principal, id string, patch storage.BackendConfig) (StoragePoolView, error) {
	oldRec, err := store.GetStorageBackend(ctx, s.DB, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return StoragePoolView{}, ErrNotFound
		}
		return StoragePoolView{}, err
	}
	oldCfg, err := s.openStorageConfig(oldRec)
	if err != nil {
		return StoragePoolView{}, err
	}

	patch.ID = id
	if patch.Driver == "" {
		patch.Driver = oldCfg.Driver
	}
	if patch.Driver == storage.DriverCOS && patch.COS != nil && oldCfg.COS != nil {
		if patch.COS.SecretID == "" || patch.COS.SecretID == maskedSecret {
			patch.COS.SecretID = oldCfg.COS.SecretID
		}
		if patch.COS.SecretKey == "" || patch.COS.SecretKey == maskedSecret {
			patch.COS.SecretKey = oldCfg.COS.SecretKey
		}
	} else if patch.Driver == storage.DriverCOS && patch.COS == nil {
		patch.COS = oldCfg.COS
	}
	if patch.Driver == storage.DriverLocal && patch.Local == nil {
		patch.Local = oldCfg.Local
	}
	patch.NormalizeDefaults()
	if err := patch.Validate(); err != nil {
		return StoragePoolView{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}

	cnt, err := store.StorageObjectCount(ctx, s.DB, id)
	if err != nil {
		return StoragePoolView{}, err
	}
	if cnt > 0 {
		if patch.Driver != oldCfg.Driver {
			return StoragePoolView{}, fmt.Errorf("%w: %v", ErrConflict, store.ErrStorageImmutable)
		}
		if oldCfg.Driver == storage.DriverLocal && patch.Local.RootDir != oldCfg.Local.RootDir {
			return StoragePoolView{}, fmt.Errorf("%w: %v", ErrConflict, store.ErrStorageImmutable)
		}
		if oldCfg.Driver == storage.DriverCOS && (patch.COS.Bucket != oldCfg.COS.Bucket || patch.COS.Region != oldCfg.COS.Region || patch.COS.Prefix != oldCfg.COS.Prefix) {
			return StoragePoolView{}, fmt.Errorf("%w: %v", ErrConflict, store.ErrStorageImmutable)
		}
	}

	encJSON, err := s.sealStorageConfig(patch)
	if err != nil {
		return StoragePoolView{}, err
	}
	rec, err := store.UpdateStorageBackend(ctx, s.DB, store.StorageBackendRecord{
		ID:                  id,
		Name:                patch.Name,
		Driver:              patch.Driver,
		Status:              patch.Status,
		IsDefault:           patch.IsDefault,
		Priority:            patch.Priority,
		QuotaBytes:          patch.QuotaBytes,
		MaxFileBytes:        patch.MaxFileBytes,
		UploadChunkBytes:    patch.UploadChunkBytes,
		UploadConcurrency:   patch.UploadConcurrency,
		DownloadConcurrency: patch.DownloadConcurrency,
		DeliveryPolicy:      patch.DeliveryPolicy,
		ConfigEncJSON:       encJSON,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return StoragePoolView{}, fmt.Errorf("%w: 存储池名称冲突", ErrConflict)
		}
		return StoragePoolView{}, err
	}
	if err := s.ReloadStorageRegistry(ctx); err != nil {
		return StoragePoolView{}, err
	}
	usageMap, _ := store.StorageUsageMap(ctx, s.DB)
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "storage.update", Target: rec.ID,
		Detail: fmt.Sprintf("status=%s quota=%d chunk=%d delivery=%s", rec.Status, rec.QuotaBytes, rec.UploadChunkBytes, rec.DeliveryPolicy),
		IP:     admin.IP,
	})
	return maskStorageView(patch, rec, usageMap[id]), nil
}

func (s *Service) SetDefaultStoragePool(ctx context.Context, admin Principal, id string) error {
	if err := store.SetDefaultStorageBackend(ctx, s.DB, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if err := s.ReloadStorageRegistry(ctx); err != nil {
		return err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "storage.set_default", Target: id, IP: admin.IP,
	})
	return nil
}

func (s *Service) DeleteStoragePool(ctx context.Context, admin Principal, id string) error {
	err := store.DeleteStorageBackend(ctx, s.DB, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		if errors.Is(err, store.ErrStorageInUse) {
			return fmt.Errorf("%w: %v", ErrConflict, err)
		}
		return err
	}
	if err := s.ReloadStorageRegistry(ctx); err != nil {
		return err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "storage.delete", Target: id, IP: admin.IP,
	})
	return nil
}

func (s *Service) ProbeStoragePool(ctx context.Context, id string, inlineCfg *storage.BackendConfig) (storage.ProbeResult, error) {
	if inlineCfg != nil {
		cfg := *inlineCfg
		if cfg.ID == "" && strings.TrimSpace(id) != "" && id != "new" {
			cfg.ID = id
			if oldRec, err := store.GetStorageBackend(ctx, s.DB, id); err == nil {
				if oldCfg, err := s.openStorageConfig(oldRec); err == nil && cfg.COS != nil && oldCfg.COS != nil {
					if cfg.COS.SecretID == "" || cfg.COS.SecretID == maskedSecret {
						cfg.COS.SecretID = oldCfg.COS.SecretID
					}
					if cfg.COS.SecretKey == "" || cfg.COS.SecretKey == maskedSecret {
						cfg.COS.SecretKey = oldCfg.COS.SecretKey
					}
				}
			}
		}
		cfg.NormalizeDefaults()
		if err := cfg.Validate(); err != nil {
			return storage.ProbeResult{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		st, err := storage.NewStore(cfg)
		if err != nil {
			return storage.ProbeResult{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		return storage.Probe(ctx, st, cfg.CanPresign())
	}
	m, err := s.Storage.Get(id)
	if err != nil {
		return storage.ProbeResult{}, ErrNotFound
	}
	return storage.Probe(ctx, m.Store, m.Config.CanPresign())
}
