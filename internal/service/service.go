package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/smtpd"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

const storageSecretAAD = "storage_backend_config_v2"

type cryptoKeyringJSON struct {
	Primary string            `json:"primary"`
	Keys    map[string]string `json:"keys"`
}

// Service 是 XiaoyuPostHub-Next v2 的核心业务编排层。
type Service struct {
	DB       *store.DB
	Settings *settings.Store
	Box      *secretbox.Box
	Storage  *storage.Registry
	Throttle *auth.LoginThrottle
	TempDir  string
	SMTP     *smtpd.Supervisor

	kekMu        sync.RWMutex
	primaryKEKID string
	keks         map[string][]byte
	nameKeys     map[string][]byte
}

// Options 配置 Service 初始化参数。
type Options struct {
	TempDir string
}

// NewService 初始化核心服务：初始化内置用户组、加载加密密钥环、装载全部持久化存储池。
func NewService(ctx context.Context, db *store.DB, st *settings.Store, box *secretbox.Box, opts Options) (*Service, error) {
	if err := store.EnsureBuiltinGroups(ctx, db.W()); err != nil {
		return nil, fmt.Errorf("初始化内置用户组失败: %w", err)
	}
	tempDir := strings.TrimSpace(opts.TempDir)
	if tempDir == "" {
		tempDir = filepath.Join(filepath.Dir(db.Path()), "tmp")
	}
	if strings.HasPrefix(db.Path(), ":") {
		tempDir = os.TempDir()
	}
	_ = os.MkdirAll(tempDir, 0o700)

	rt := st.Runtime(ctx)
	svc := &Service{
		DB:       db,
		Settings: st,
		Box:      box,
		Storage:  storage.NewRegistry(),
		Throttle: auth.NewLoginThrottle(rt.Auth.MaxFailDelay),
		TempDir:  tempDir,
		keks:     make(map[string][]byte),
		nameKeys: make(map[string][]byte),
	}

	if err := svc.ensurePrimaryKEK(ctx); err != nil {
		return nil, err
	}
	if err := svc.reloadKeyring(ctx); err != nil {
		return nil, err
	}
	if err := svc.ReloadStorageRegistry(ctx); err != nil {
		return nil, err
	}

	st.OnChange(func(changeCtx context.Context, _ []settings.Key) {
		_ = svc.reloadKeyring(changeCtx)
		nextRT := st.Runtime(changeCtx)
		svc.Throttle.SetMaxWait(nextRT.Auth.MaxFailDelay)
	})
	return svc, nil
}

func (s *Service) ensurePrimaryKEK(ctx context.Context) error {
	raw := strings.TrimSpace(s.Settings.Get(ctx, settings.KeyCryptoKeys))
	if raw != "" {
		return nil
	}
	kek := make([]byte, xph.KeySize)
	if _, err := rand.Read(kek); err != nil {
		return fmt.Errorf("生成初始主密钥失败: %w", err)
	}
	payload := cryptoKeyringJSON{
		Primary: "k1",
		Keys: map[string]string{
			"k1": base64.StdEncoding.EncodeToString(kek),
		},
	}
	encoded, _ := json.Marshal(payload)
	return s.Settings.Set(ctx, settings.KeyCryptoKeys, string(encoded), 0)
}

func (s *Service) reloadKeyring(ctx context.Context) error {
	raw := strings.TrimSpace(s.Settings.Get(ctx, settings.KeyCryptoKeys))
	if raw == "" {
		return nil
	}
	var parsed cryptoKeyringJSON
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return fmt.Errorf("解析 crypto.keys 失败: %w", err)
	}
	if parsed.Primary == "" || len(parsed.Keys) == 0 {
		return fmt.Errorf("crypto.keys 缺少主密钥")
	}
	keks := make(map[string][]byte, len(parsed.Keys))
	names := make(map[string][]byte, len(parsed.Keys))
	for id, b64 := range parsed.Keys {
		rawKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return fmt.Errorf("密钥 %s Base64 无效: %w", id, err)
		}
		if len(rawKey) != xph.KeySize {
			return fmt.Errorf("密钥 %s 长度必须为 32 字节", id)
		}
		nk, err := xph.DeriveObjectNameKey(rawKey)
		if err != nil {
			return err
		}
		keks[id] = rawKey
		names[id] = nk
	}
	if _, ok := keks[parsed.Primary]; !ok {
		return fmt.Errorf("主密钥 %s 不在密钥列表中", parsed.Primary)
	}
	s.kekMu.Lock()
	s.primaryKEKID = parsed.Primary
	s.keks = keks
	s.nameKeys = names
	s.kekMu.Unlock()
	return nil
}

func (s *Service) primaryKEK() (keyID string, kek, nameKey []byte, err error) {
	s.kekMu.RLock()
	defer s.kekMu.RUnlock()
	keyID = s.primaryKEKID
	kek = s.keks[keyID]
	nameKey = s.nameKeys[keyID]
	if keyID == "" || len(kek) != xph.KeySize {
		return "", nil, nil, fmt.Errorf("主 KEK 未就绪")
	}
	return keyID, kek, nameKey, nil
}

func (s *Service) kekByID(keyID string) ([]byte, error) {
	s.kekMu.RLock()
	defer s.kekMu.RUnlock()
	kek := s.keks[keyID]
	if len(kek) != xph.KeySize {
		return nil, fmt.Errorf("未知的 KEK: %s", keyID)
	}
	return kek, nil
}

func (s *Service) decryptFileDEK(f store.File) ([]byte, error) {
	kek, err := s.kekByID(f.KEKKeyID)
	if err != nil {
		return nil, err
	}
	return xph.UnwrapDEK(kek, f.DEKEnvelope)
}

func formatInt64(v int64) string {
	return strconv.FormatInt(v, 10)
}
