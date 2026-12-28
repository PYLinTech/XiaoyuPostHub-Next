package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailauth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/safenet"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/smtpd"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

const StorageSecretAAD = "storage_backend_config_v2"

type CryptoKeyEntry struct {
	ID  int64  `json:"id"`
	Key string `json:"key"`
}

type CryptoKeyring struct {
	NextID int64            `json:"nextId"`
	Keys   []CryptoKeyEntry `json:"keys"`
}

// Service 是 XiaoyuPostHub-Next v2 的核心业务编排层。
type Service struct {
	DB                   *store.DB
	Settings             *settings.Store
	Box                  *secretbox.Box
	Storage              *storage.Registry
	Throttle             *auth.LoginThrottle
	TempDir              string
	SMTPTempDir          string
	SMTP                 *smtpd.Supervisor
	MailAuthResolver     mailauth.TXTResolver
	CloudDownloadFetcher safenet.Fetcher

	kekMu    sync.RWMutex
	cryptoMu sync.Mutex
	kekIDs   []int64
	keks     map[int64][]byte
	nameKeys map[int64][]byte

	setupMu    sync.Mutex
	setupToken string

	cacheAdmitMu           sync.Mutex
	cachePendingAdmitBytes int64
	cacheReserveFree       int64
	syncWake               chan struct{}

	cloudWake      chan struct{}
	cloudCancelsMu sync.Mutex
	cloudCancels   map[string]context.CancelFunc

	objectMigrationContext context.Context
	objectMigrationMu      sync.Mutex
	objectMigrationWG      sync.WaitGroup
	objectMigration        ObjectMigrationStatus
}

// Options 配置 Service 初始化参数。
type Options struct {
	TempDir              string
	SMTPTempDir          string
	MailAuthResolver     mailauth.TXTResolver
	CloudDownloadFetcher safenet.Fetcher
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

	rt, err := st.TryRuntime(ctx)
	if err != nil {
		return nil, fmt.Errorf("加载系统配置失败: %w", err)
	}
	fetcher := opts.CloudDownloadFetcher
	if fetcher == nil {
		fetcher = safenet.NewSafeClient(safenet.Config{})
	}
	svc := &Service{
		DB:                     db,
		Settings:               st,
		Box:                    box,
		Storage:                storage.NewRegistry(),
		Throttle:               auth.NewLoginThrottle(rt.Auth.MaxFailDelay),
		TempDir:                tempDir,
		SMTPTempDir:            strings.TrimSpace(opts.SMTPTempDir),
		MailAuthResolver:       opts.MailAuthResolver,
		CloudDownloadFetcher:   fetcher,
		keks:                   make(map[int64][]byte),
		nameKeys:               make(map[int64][]byte),
		syncWake:               make(chan struct{}, 1),
		cloudWake:              make(chan struct{}, 1),
		cloudCancels:           make(map[string]context.CancelFunc),
		objectMigrationContext: ctx,
	}

	userCount, err := db.CountUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("检查初始化状态失败: %w", err)
	}
	if userCount > 0 {
		if err := svc.ensureKEKGroup(ctx); err != nil {
			return nil, err
		}
	}
	if err := svc.reloadKeyring(ctx); err != nil {
		return nil, err
	}
	if err := svc.ReloadStorageRegistry(ctx); err != nil {
		return nil, err
	}

	st.OnChange(func(changeCtx context.Context, changed []settings.Key) {
		for _, k := range changed {
			switch k {
			case settings.KeyCryptoKeys:
				_ = svc.reloadKeyring(changeCtx)
			case settings.KeyAuthMaxFailDelay:
				svc.Throttle.SetMaxWait(st.Runtime(changeCtx).Auth.MaxFailDelay)
			}
		}
	})
	return svc, nil
}

func (s *Service) ensureKEKGroup(ctx context.Context) error {
	rt, err := s.Settings.TryRuntime(ctx)
	if err != nil {
		return err
	}
	raw := strings.TrimSpace(rt.Crypto.KeysJSON)
	if raw != "" {
		return nil
	}
	kek := make([]byte, xph.KeySize)
	if _, err := rand.Read(kek); err != nil {
		return fmt.Errorf("生成初始文件加密密钥失败: %w", err)
	}
	payload := CryptoKeyring{
		NextID: 2,
		Keys: []CryptoKeyEntry{
			{ID: 1, Key: base64.StdEncoding.EncodeToString(kek)},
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
	var parsed CryptoKeyring
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return fmt.Errorf("解析 crypto.keys 失败: %w", err)
	}
	if len(parsed.Keys) == 0 {
		return fmt.Errorf("crypto.keys 至少需要包含 1 个加密密钥")
	}
	ids := make([]int64, 0, len(parsed.Keys))
	keks := make(map[int64][]byte, len(parsed.Keys))
	names := make(map[int64][]byte, len(parsed.Keys))
	for _, entry := range parsed.Keys {
		if entry.ID <= 0 {
			return fmt.Errorf("加密密钥 ID 必须为正整数: %d", entry.ID)
		}
		if _, dup := keks[entry.ID]; dup {
			return fmt.Errorf("crypto.keys 存在重复的密钥 ID: %d", entry.ID)
		}
		rawKey, err := DecodeEncryptionKey(entry.Key)
		if err != nil {
			return fmt.Errorf("密钥 #%d 无效: %w", entry.ID, err)
		}
		nk, err := xph.DeriveObjectNameKey(rawKey)
		if err != nil {
			return err
		}
		ids = append(ids, entry.ID)
		keks[entry.ID] = rawKey
		names[entry.ID] = nk
	}
	slices.Sort(ids)
	s.kekMu.Lock()
	s.kekIDs = ids
	s.keks = keks
	s.nameKeys = names
	s.kekMu.Unlock()
	return nil
}

func (s *Service) randomKEK() (keyID int64, kek, nameKey []byte, err error) {
	s.kekMu.RLock()
	defer s.kekMu.RUnlock()
	n := len(s.kekIDs)
	if n == 0 {
		return 0, nil, nil, fmt.Errorf("加密密钥组未就绪")
	}
	if n == 1 {
		keyID = s.kekIDs[0]
	} else {
		idx, randErr := rand.Int(rand.Reader, big.NewInt(int64(n)))
		if randErr != nil {
			return 0, nil, nil, fmt.Errorf("随机选择加密密钥失败: %w", randErr)
		}
		keyID = s.kekIDs[idx.Int64()]
	}
	kek = s.keks[keyID]
	nameKey = s.nameKeys[keyID]
	if len(kek) != xph.KeySize {
		return 0, nil, nil, fmt.Errorf("加密密钥组未就绪")
	}
	return keyID, kek, nameKey, nil
}

func (s *Service) hasAnyKEK() bool {
	s.kekMu.RLock()
	defer s.kekMu.RUnlock()
	return len(s.kekIDs) > 0
}

func (s *Service) kekByID(keyID int64) ([]byte, error) {
	s.kekMu.RLock()
	defer s.kekMu.RUnlock()
	kek := s.keks[keyID]
	if len(kek) != xph.KeySize {
		return nil, fmt.Errorf("未找到 ID 为 %d 的加密密钥", keyID)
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
