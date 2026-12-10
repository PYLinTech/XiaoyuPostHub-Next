package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

// CryptoKeySummary 描述密钥组中的一个加密密钥（不含明文密钥本身）。
type CryptoKeySummary struct {
	ID              int64  `json:"id"`
	Fingerprint     string `json:"fingerprint"`
	FileCount       int64  `json:"fileCount"`
	UploadTaskCount int64  `json:"uploadTaskCount"`
}

// CryptoKeyringView 返回管理中心所需的文件加密密钥组状态与统计。
type CryptoKeyringView struct {
	Ready               bool               `json:"ready"`
	KeyCount            int                `json:"keyCount"`
	TotalEncryptedFiles int64              `json:"totalEncryptedFiles"`
	Keys                []CryptoKeySummary `json:"keys"`
}

// AdminConfigureCryptoKeyInput 描述新增或更换文件加密密钥的请求。
type AdminConfigureCryptoKeyInput struct {
	Mode          string `json:"mode"`          // "generate" | "custom"
	EncryptionKey string `json:"encryptionKey"` // Mode="custom" 时填写 32 字节 Base64
}

// AdminConfigureCryptoKeyResult 返回操作后的密钥组；仅自动生成时一次性回传 EncryptionKey。
type AdminConfigureCryptoKeyResult struct {
	KeyID         int64             `json:"keyId"`
	Fingerprint   string            `json:"fingerprint"`
	Generated     bool              `json:"generated"`
	EncryptionKey string            `json:"encryptionKey,omitempty"`
	Keyring       CryptoKeyringView `json:"keyring"`
}

// DecodeEncryptionKey 校验并解码 32 字节 Base64 加密密钥（兼容 URL-safe / 标准 / 无填充）。
func DecodeEncryptionKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("加密密钥不能为空")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, errors.New("加密密钥不能包含空白字符")
	}
	encodings := []*base64.Encoding{
		base64.RawURLEncoding,
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
	}
	var lastLen int
	for _, enc := range encodings {
		b, err := enc.DecodeString(trimmed)
		if err == nil {
			if len(b) == xph.KeySize {
				return b, nil
			}
			lastLen = len(b)
		}
	}
	if lastLen > 0 {
		return nil, fmt.Errorf("解码后为 %d 字节，必须为 %d 字节", lastLen, xph.KeySize)
	}
	return nil, errors.New("不是有效的 Base64 32 字节密钥（支持 43 位 URL 安全 Base64 或 44 位标准 Base64）")
}

// GenerateEncryptionKey 生成随机 32 字节主密钥，返回原始字节与 43 位 URL 安全 Base64 文本。
func GenerateEncryptionKey() (raw []byte, encoded string, err error) {
	raw = make([]byte, xph.KeySize)
	if _, err := rand.Read(raw); err != nil {
		return nil, "", fmt.Errorf("生成加密密钥失败: %w", err)
	}
	return raw, base64.RawURLEncoding.EncodeToString(raw), nil
}

func encryptionKeyFingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:8])
}

func requireCryptoAdmin(p Principal) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if p.APIKeyID != "" {
		return ErrForbidden
	}
	return p.requirePerm(perm.AdminSystem)
}

func resolveConfiguredKey(in AdminConfigureCryptoKeyInput) (rawKey []byte, oneTimeKey string, generated bool, err error) {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		if strings.TrimSpace(in.EncryptionKey) != "" {
			mode = "custom"
		} else {
			mode = "generate"
		}
	}
	switch mode {
	case "generate":
		rawKey, oneTimeKey, err = GenerateEncryptionKey()
		if err != nil {
			return nil, "", false, err
		}
		return rawKey, oneTimeKey, true, nil
	case "custom":
		rawKey, err = DecodeEncryptionKey(in.EncryptionKey)
		if err != nil {
			return nil, "", false, fmt.Errorf("%w: 文件加密密钥格式不正确：%v", ErrBadRequest, err)
		}
		return rawKey, "", false, nil
	default:
		return nil, "", false, fmt.Errorf("%w: 不支持的密钥配置方式", ErrBadRequest)
	}
}

func checkDuplicateKeyContent(entries []CryptoKeyEntry, skipID int64, rawKey []byte) error {
	for _, entry := range entries {
		if entry.ID == skipID {
			continue
		}
		if existingRaw, decErr := DecodeEncryptionKey(entry.Key); decErr == nil && bytes.Equal(existingRaw, rawKey) {
			return fmt.Errorf("%w: 该密钥内容已存在于密钥 #%d", ErrConflict, entry.ID)
		}
	}
	return nil
}

func (s *Service) loadKeyringLocked(ctx context.Context) (CryptoKeyring, error) {
	rt, err := s.Settings.TryRuntime(ctx)
	if err != nil {
		return CryptoKeyring{}, err
	}
	raw := strings.TrimSpace(rt.Crypto.KeysJSON)
	if raw == "" {
		return CryptoKeyring{NextID: 1}, nil
	}
	var parsed CryptoKeyring
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return CryptoKeyring{}, fmt.Errorf("解析 crypto.keys 失败: %w", err)
	}
	if parsed.NextID <= 0 {
		parsed.NextID = 1
	}
	return parsed, nil
}

func (s *Service) persistKeyringLocked(ctx context.Context, parsed CryptoKeyring, actorID int64) error {
	sort.Slice(parsed.Keys, func(i, j int) bool {
		return parsed.Keys[i].ID < parsed.Keys[j].ID
	})
	encoded, err := json.Marshal(parsed)
	if err != nil {
		return err
	}
	if err := s.Settings.Set(ctx, settings.KeyCryptoKeys, string(encoded), actorID); err != nil {
		return err
	}
	return s.reloadKeyring(ctx)
}

func buildCryptoKeyringViewFromCounts(parsed CryptoKeyring, fileCounts, uploadCounts map[int64]int64) CryptoKeyringView {
	var totalFiles int64
	for _, cnt := range fileCounts {
		totalFiles += cnt
	}
	keys := make([]CryptoKeySummary, 0, len(parsed.Keys))
	for _, entry := range parsed.Keys {
		fp := "invalid"
		if raw, err := DecodeEncryptionKey(entry.Key); err == nil {
			fp = encryptionKeyFingerprint(raw)
		}
		keys = append(keys, CryptoKeySummary{
			ID:              entry.ID,
			Fingerprint:     fp,
			FileCount:       fileCounts[entry.ID],
			UploadTaskCount: uploadCounts[entry.ID],
		})
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].ID < keys[j].ID
	})
	return CryptoKeyringView{
		Ready:               len(keys) > 0,
		KeyCount:            len(keys),
		TotalEncryptedFiles: totalFiles,
		Keys:                keys,
	}
}

func (s *Service) buildCryptoKeyringViewLocked(ctx context.Context, parsed CryptoKeyring) (CryptoKeyringView, error) {
	fileCounts, uploadCounts, err := s.DB.CountFilesAndUploadsByKEK(ctx)
	if err != nil {
		return CryptoKeyringView{}, err
	}
	return buildCryptoKeyringViewFromCounts(parsed, fileCounts, uploadCounts), nil
}

// AdminGetCryptoKeyring 查询当前文件加密密钥组状态及每个密钥的引用文件统计。
func (s *Service) AdminGetCryptoKeyring(ctx context.Context, p Principal) (CryptoKeyringView, error) {
	if err := requireCryptoAdmin(p); err != nil {
		return CryptoKeyringView{}, err
	}
	s.cryptoMu.Lock()
	defer s.cryptoMu.Unlock()

	parsed, err := s.loadKeyringLocked(ctx)
	if err != nil {
		return CryptoKeyringView{}, err
	}
	return s.buildCryptoKeyringViewLocked(ctx, parsed)
}

// AdminAddCryptoKey 向密钥组新增一个文件加密密钥（自增正整数 ID，不可重复使用已分配过的 ID）。
func (s *Service) AdminAddCryptoKey(ctx context.Context, p Principal, in AdminConfigureCryptoKeyInput) (AdminConfigureCryptoKeyResult, error) {
	if err := requireCryptoAdmin(p); err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}
	rawKey, oneTimeKey, generated, err := resolveConfiguredKey(in)
	if err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}

	s.cryptoMu.Lock()
	defer s.cryptoMu.Unlock()

	parsed, err := s.loadKeyringLocked(ctx)
	if err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}
	if err := checkDuplicateKeyContent(parsed.Keys, 0, rawKey); err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}

	nextID := parsed.NextID
	if nextID <= 0 {
		nextID = 1
	}
	for _, entry := range parsed.Keys {
		if entry.ID >= nextID {
			nextID = entry.ID + 1
		}
	}
	maxInUse, err := s.DB.MaxKEKIDInUse(ctx)
	if err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}
	if maxInUse >= nextID {
		nextID = maxInUse + 1
	}

	parsed.Keys = append(parsed.Keys, CryptoKeyEntry{
		ID:  nextID,
		Key: base64.StdEncoding.EncodeToString(rawKey),
	})
	parsed.NextID = nextID + 1

	if err := s.persistKeyringLocked(ctx, parsed, p.User.ID); err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}

	fp := encryptionKeyFingerprint(rawKey)
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: p.User.ID, ActorName: p.User.Account,
		Action: "admin.crypto.key.add", Target: strconv.FormatInt(nextID, 10),
		Detail: fmt.Sprintf("fingerprint=%s generated=%v", fp, generated),
		IP:     p.IP,
	})

	view, err := s.buildCryptoKeyringViewLocked(ctx, parsed)
	if err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}
	res := AdminConfigureCryptoKeyResult{
		KeyID:       nextID,
		Fingerprint: fp,
		Generated:   generated,
		Keyring:     view,
	}
	if generated {
		res.EncryptionKey = oneTimeKey
	}
	return res, nil
}

// AdminReplaceCryptoKey 更换指定 ID 且尚未加密任何文件的空闲密钥内容（保持原 ID 不变）。
func (s *Service) AdminReplaceCryptoKey(ctx context.Context, p Principal, keyID int64, in AdminConfigureCryptoKeyInput) (AdminConfigureCryptoKeyResult, error) {
	if err := requireCryptoAdmin(p); err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}
	if keyID <= 0 {
		return AdminConfigureCryptoKeyResult{}, fmt.Errorf("%w: 无效的密钥 ID", ErrBadRequest)
	}
	rawKey, oneTimeKey, generated, err := resolveConfiguredKey(in)
	if err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}

	s.cryptoMu.Lock()
	defer s.cryptoMu.Unlock()

	parsed, err := s.loadKeyringLocked(ctx)
	if err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}
	targetIdx := -1
	for i, entry := range parsed.Keys {
		if entry.ID == keyID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return AdminConfigureCryptoKeyResult{}, ErrNotFound
	}

	fileCounts, uploadCounts, err := s.DB.CountFilesAndUploadsByKEK(ctx)
	if err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}
	if fileCounts[keyID] > 0 || uploadCounts[keyID] > 0 {
		return AdminConfigureCryptoKeyResult{}, fmt.Errorf("%w: 密钥 #%d 已有加密文件或进行中的上传任务，不可更换，请改为新增密钥", ErrConflict, keyID)
	}
	if err := checkDuplicateKeyContent(parsed.Keys, keyID, rawKey); err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}

	parsed.Keys[targetIdx].Key = base64.StdEncoding.EncodeToString(rawKey)
	if err := s.persistKeyringLocked(ctx, parsed, p.User.ID); err != nil {
		return AdminConfigureCryptoKeyResult{}, err
	}

	fp := encryptionKeyFingerprint(rawKey)
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: p.User.ID, ActorName: p.User.Account,
		Action: "admin.crypto.key.replace", Target: strconv.FormatInt(keyID, 10),
		Detail: fmt.Sprintf("fingerprint=%s generated=%v", fp, generated),
		IP:     p.IP,
	})

	view := buildCryptoKeyringViewFromCounts(parsed, fileCounts, uploadCounts)
	res := AdminConfigureCryptoKeyResult{
		KeyID:       keyID,
		Fingerprint: fp,
		Generated:   generated,
		Keyring:     view,
	}
	if generated {
		res.EncryptionKey = oneTimeKey
	}
	return res, nil
}

// AdminDeleteCryptoKey 删除密钥组中未被引用的空闲密钥（至少保留 1 个密钥，且不回退 nextId）。
func (s *Service) AdminDeleteCryptoKey(ctx context.Context, p Principal, keyID int64) (CryptoKeyringView, error) {
	if err := requireCryptoAdmin(p); err != nil {
		return CryptoKeyringView{}, err
	}
	if keyID <= 0 {
		return CryptoKeyringView{}, fmt.Errorf("%w: 无效的密钥 ID", ErrBadRequest)
	}

	s.cryptoMu.Lock()
	defer s.cryptoMu.Unlock()

	parsed, err := s.loadKeyringLocked(ctx)
	if err != nil {
		return CryptoKeyringView{}, err
	}
	targetIdx := -1
	for i, entry := range parsed.Keys {
		if entry.ID == keyID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return CryptoKeyringView{}, ErrNotFound
	}
	if len(parsed.Keys) <= 1 {
		return CryptoKeyringView{}, fmt.Errorf("%w: 密钥组至少需要保留 1 个密钥，请先新增密钥后再删除", ErrConflict)
	}

	fileCounts, uploadCounts, err := s.DB.CountFilesAndUploadsByKEK(ctx)
	if err != nil {
		return CryptoKeyringView{}, err
	}
	if fileCounts[keyID] > 0 || uploadCounts[keyID] > 0 {
		return CryptoKeyringView{}, fmt.Errorf("%w: 密钥 #%d 仍有 %d 个加密文件或 %d 个上传任务引用，不可删除", ErrConflict, keyID, fileCounts[keyID], uploadCounts[keyID])
	}

	parsed.Keys = append(parsed.Keys[:targetIdx], parsed.Keys[targetIdx+1:]...)
	if err := s.persistKeyringLocked(ctx, parsed, p.User.ID); err != nil {
		return CryptoKeyringView{}, err
	}

	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: p.User.ID, ActorName: p.User.Account,
		Action: "admin.crypto.key.delete", Target: strconv.FormatInt(keyID, 10),
		IP: p.IP,
	})
	return buildCryptoKeyringViewFromCounts(parsed, fileCounts, uploadCounts), nil
}
