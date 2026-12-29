package service

import (
	"context"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func selectDeliveryMode(req DeliveryRequest, config storage.BackendConfig, localDecryptMaxBytes int64) store.DeliveryMode {
	policy := config.EffectiveDeliveryPolicy()
	overDownloadLimit := req.Purpose == store.PurposeDownload &&
		localDecryptMaxBytes > 0 && req.File.SizePlain > localDecryptMaxBytes
	if req.PreferMode == store.DeliveryProxyDecrypt ||
		policy == storage.DeliveryProxyDecryptOnly ||
		strings.TrimSpace(req.ClientPublicKey) == "" ||
		overDownloadLimit {
		return store.DeliveryProxyDecrypt
	}

	canDirect := config.CanPresign() && req.File.SyncState != store.FileSyncCached
	wantsDirect := req.PreferMode == store.DeliveryDirect ||
		(req.PreferMode != store.DeliveryProxy && policy == storage.DeliveryDirectPreferred)
	if canDirect && wantsDirect {
		return store.DeliveryDirect
	}
	return store.DeliveryProxy
}

func presignDeliveryURL(ctx context.Context, managed *storage.ManagedStore, objectKey string, ttl time.Duration) string {
	presigner, ok := managed.Store.(storage.Presigner)
	if !ok {
		return ""
	}
	if config := managed.Config.Object; config != nil && config.PresignTTLSeconds > 0 {
		ttl = time.Duration(config.PresignTTLSeconds) * time.Second
	}
	url, err := presigner.PresignGet(ctx, objectKey, ttl, storage.PresignOptions{
		ContentType: "application/octet-stream",
	})
	if err != nil {
		return ""
	}
	return url
}
