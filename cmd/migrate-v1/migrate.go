package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
	_ "modernc.org/sqlite"
)

const multipartThresholdBytes = int64(32 << 20)

type CopyMode string

const (
	CopyUpload     CopyMode = "upload"
	CopyVerifyOnly CopyMode = "verify-only"
	CopyHardlink   CopyMode = "hardlink"
)

type Config struct {
	SrcDBPath        string
	SrcMasterKeyPath string
	UpstreamDir      string
	DstDir           string
	Force            bool
	CopyMode         CopyMode
	VerifyDecrypt    bool
	Workers          int
	TrustedProxies   string
	ObjectsManifest  string
	Storage          storage.BackendConfig
}

type Report struct {
	StartedAt        int64  `json:"startedAt"`
	DurationMS       int64  `json:"durationMs"`
	StorageID        string `json:"storageId"`
	StorageDriver    string `json:"storageDriver"`
	CopyMode         string `json:"copyMode"`
	Groups           int64  `json:"groups"`
	Users            int64  `json:"users"`
	APIKeys          int64  `json:"apiKeys"`
	FilesMigrated    int64  `json:"filesMigrated"`
	FilesSkippedGone int64  `json:"filesSkippedGone"`
	PlainBytesTotal  int64  `json:"plainBytesTotal"`
	WireBytesTotal   int64  `json:"wireBytesTotal"`
	UserNodes        int64  `json:"userNodes"`
	ArchiveBatches   int64  `json:"archiveBatches"`
	Shares           int64  `json:"shares"`
	PickupCodes      int64  `json:"pickupCodes"`
	DirectLinks      int64  `json:"directLinks"`
	MailDomains      int64  `json:"mailDomains"`
	MailAddresses    int64  `json:"mailAddresses"`
	MailMessages     int64  `json:"mailMessages"`
	Announcements    int64  `json:"announcements"`
	InvitesSkipped   int64  `json:"invitesSkipped"`
	ObjectsUploaded  int64  `json:"objectsUploaded"`
	ObjectsSkipped   int64  `json:"objectsSkipped"`
	ObjectsVerified  int64  `json:"objectsVerified"`
	ObjectsMissing   int64  `json:"objectsMissing"`
	ByteMismatches   int64  `json:"byteMismatches"`
	DBIntegrity      string `json:"dbIntegrity"`
	ForeignKeyErrors int64  `json:"foreignKeyErrors"`
	StoreUsageCount  int64  `json:"storeUsageCount"`
	StoreUsageBytes  int64  `json:"storeUsageBytes"`
}

type migratedFileJob struct {
	Checksum       string
	ObjectKey      string
	SizePlain      int64
	SizeWire       int64
	EncNoncePrefix int64
	EncChunkLog2   int
	DEKEnvelope    []byte
	KEKKeyID       int64
}

func RunMigration(ctx context.Context, cfg Config) (Report, error) {
	started := time.Now()
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}
	if cfg.CopyMode == "" {
		cfg.CopyMode = CopyUpload
	}
	report := Report{
		StartedAt:     started.Unix(),
		StorageID:     cfg.Storage.ID,
		StorageDriver: string(cfg.Storage.Driver),
		CopyMode:      string(cfg.CopyMode),
	}
	cfg.Storage.NormalizeDefaults()
	cfg.Storage.IsDefault = true
	if cfg.Storage.Status == "" {
		cfg.Storage.Status = storage.StatusActive
	}
	if err := cfg.Storage.Validate(); err != nil {
		return report, fmt.Errorf("目标存储配置不合法: %w", err)
	}

	rawMaster, err := os.ReadFile(cfg.SrcMasterKeyPath)
	if err != nil {
		return report, fmt.Errorf("读取 v1 master.key 失败: %w", err)
	}
	trimmedMaster := bytes.TrimSpace(rawMaster)
	box, err := secretbox.New(trimmedMaster)
	if err != nil {
		return report, fmt.Errorf("初始化 secretbox 失败: %w", err)
	}

	if err := os.MkdirAll(cfg.DstDir, 0o700); err != nil {
		return report, fmt.Errorf("创建目标目录失败: %w", err)
	}
	dstDBPath := filepath.Join(cfg.DstDir, "xph.db")
	if _, statErr := os.Stat(dstDBPath); statErr == nil {
		if !cfg.Force {
			return report, fmt.Errorf("目标数据库 %s 已存在（如需覆盖请显式传 --force）", dstDBPath)
		}
		_ = os.Remove(dstDBPath)
		_ = os.Remove(dstDBPath + "-wal")
		_ = os.Remove(dstDBPath + "-shm")
	}
	if err := os.WriteFile(filepath.Join(cfg.DstDir, "master.key"), rawMaster, 0o600); err != nil {
		return report, fmt.Errorf("写入目标 master.key 失败: %w", err)
	}

	srcDB, err := sql.Open("sqlite", "file:"+cfg.SrcDBPath+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return report, fmt.Errorf("打开源库失败: %w", err)
	}
	defer srcDB.Close()

	dstDB, err := store.Open(dstDBPath)
	if err != nil {
		return report, fmt.Errorf("初始化目标库失败: %w", err)
	}
	defer dstDB.Close()

	if err := store.EnsureBuiltinGroups(ctx, dstDB.W()); err != nil {
		return report, err
	}

	stStore := settings.NewStore(dstDB, box)
	keks, kekIDMap, err := migrateSystemConfig(ctx, srcDB, stStore, box)
	if err != nil {
		return report, err
	}
	if tp := strings.TrimSpace(cfg.TrustedProxies); tp != "" {
		if err := stStore.Set(ctx, settings.KeyAuthTrustedProxies, tp, 0); err != nil {
			return report, fmt.Errorf("写入 trusted_proxies 失败: %w", err)
		}
	}

	if err := createTargetStorage(ctx, dstDB, box, cfg.Storage); err != nil {
		return report, err
	}

	fileJobs, err := migrateTablesTx(ctx, srcDB, dstDB, cfg.Storage.ID, kekIDMap, &report)
	if err != nil {
		return report, err
	}

	var blobStore storage.BlobStore
	if cfg.CopyMode != CopyVerifyOnly {
		blobStore, err = storage.NewStore(cfg.Storage)
		if err != nil {
			return report, fmt.Errorf("构造目标存储驱动失败: %w", err)
		}
	}

	if err := processObjects(ctx, cfg, blobStore, keks, fileJobs, &report); err != nil {
		return report, err
	}

	if manifestPath := strings.TrimSpace(cfg.ObjectsManifest); manifestPath != "" {
		keys := make([]string, 0, len(fileJobs))
		for _, job := range fileJobs {
			keys = append(keys, job.ObjectKey)
		}
		sort.Strings(keys)
		var content string
		if len(keys) > 0 {
			content = strings.Join(keys, "\n") + "\n"
		}
		if err := os.WriteFile(manifestPath, []byte(content), 0o600); err != nil {
			return report, fmt.Errorf("写出对象清单失败: %w", err)
		}
	}

	if lines, err := dstDB.IntegrityCheck(ctx); err != nil {
		return report, err
	} else {
		report.DBIntegrity = strings.Join(lines, "; ")
		if len(lines) != 1 || !strings.EqualFold(strings.TrimSpace(lines[0]), "ok") {
			return report, fmt.Errorf("目标库 integrity_check 未通过: %s", report.DBIntegrity)
		}
	}
	if fkRows, err := countForeignKeyErrors(ctx, dstDB); err != nil {
		return report, err
	} else {
		report.ForeignKeyErrors = fkRows
		if fkRows > 0 {
			return report, fmt.Errorf("目标库外键校验发现 %d 条错误", fkRows)
		}
	}
	usageMap, err := store.StorageUsageMap(ctx, dstDB)
	if err != nil {
		return report, err
	}
	stUsage := usageMap[cfg.Storage.ID]
	report.StoreUsageCount = stUsage.ObjectCount
	report.StoreUsageBytes = stUsage.UsedBytes
	if err := dstDB.CheckpointWAL(ctx, true); err != nil {
		return report, err
	}

	report.DurationMS = time.Since(started).Milliseconds()
	return report, nil
}

func migrateSystemConfig(ctx context.Context, srcDB *sql.DB, st *settings.Store, box *secretbox.Box) (map[int64][]byte, map[string]int64, error) {
	rows, err := srcDB.QueryContext(ctx, `SELECT key, value FROM system_config`)
	if err != nil {
		return nil, nil, fmt.Errorf("读取 v1 system_config 失败: %w", err)
	}
	defer rows.Close()

	keks := make(map[int64][]byte)
	kekIDMap := make(map[string]int64)
	knownKeys := st.Runtime(ctx).Raw
	updates := make(map[settings.Key]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, nil, err
		}
		if strings.HasPrefix(k, "pan123.") {
			continue
		}
		if k == "crypto.keys" {
			plain := v
			if strings.HasPrefix(v, "enc:") {
				plain, err = box.Open(v, "crypto.keys")
				if err != nil {
					return nil, nil, fmt.Errorf("解密 v1 crypto.keys 失败（master.key 是否匹配?）: %w", err)
				}
			}
			parsedKEKs, idMap, jsonPayload, err := convertV1CryptoKeys(plain)
			if err != nil {
				return nil, nil, err
			}
			keks = parsedKEKs
			kekIDMap = idMap
			updates[settings.KeyCryptoKeys] = jsonPayload
			continue
		}
		key := settings.Key(k)
		if _, ok := knownKeys[key]; ok {
			plain := v
			if strings.HasPrefix(v, "enc:") {
				plain, err = box.Open(v, k)
				if err != nil {
					continue
				}
			}
			if key == settings.KeyUploadMaxFileBytes && strings.TrimSpace(plain) == "0" {
				plain = settings.Unlimited
			} else if key == settings.KeySharePickupTTL && (strings.TrimSpace(plain) == "0" || strings.TrimSpace(plain) == "0s") {
				plain = settings.Unlimited
			}
			updates[key] = plain
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	for k, val := range updates {
		if err := st.Set(ctx, k, val, 0); err != nil && k == settings.KeyCryptoKeys {
			return nil, nil, fmt.Errorf("写入 v2 crypto.keys 失败: %w", err)
		}
	}
	return keks, kekIDMap, nil
}

func convertV1CryptoKeys(raw string) (map[int64][]byte, map[string]int64, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil, "", errors.New("v1 crypto.keys 为空")
	}
	if strings.HasPrefix(raw, "{") {
		var obj struct {
			Primary string            `json:"primary"`
			Keys    map[string]string `json:"keys"`
		}
		if err := json.Unmarshal([]byte(raw), &obj); err == nil && len(obj.Keys) > 0 {
			decoded := make(map[string][]byte, len(obj.Keys))
			for id, enc := range obj.Keys {
				b, decErr := service.DecodeEncryptionKey(enc)
				if decErr == nil {
					decoded[id] = b
				}
			}
			if len(decoded) > 0 {
				primaryName := ""
				if _, ok := decoded[obj.Primary]; ok && obj.Primary != "" {
					primaryName = obj.Primary
				} else if _, ok := decoded["primary"]; ok {
					primaryName = "primary"
				}

				keks := make(map[int64][]byte, len(decoded))
				idMap := make(map[string]int64, len(decoded))
				entries := make([]service.CryptoKeyEntry, 0, len(decoded))
				var nextID int64 = 1

				if primaryName != "" {
					b := decoded[primaryName]
					keks[1] = b
					idMap[primaryName] = 1
					entries = append(entries, service.CryptoKeyEntry{
						ID:  1,
						Key: base64.StdEncoding.EncodeToString(b),
					})
					nextID = 2
				}

				restNames := make([]string, 0, len(decoded))
				for name := range decoded {
					if name != primaryName {
						restNames = append(restNames, name)
					}
				}
				sort.Strings(restNames)
				for _, name := range restNames {
					b := decoded[name]
					id := nextID
					nextID++
					keks[id] = b
					idMap[name] = id
					entries = append(entries, service.CryptoKeyEntry{
						ID:  id,
						Key: base64.StdEncoding.EncodeToString(b),
					})
				}
				payload, _ := json.Marshal(service.CryptoKeyring{
					NextID: nextID,
					Keys:   entries,
				})
				return keks, idMap, string(payload), nil
			}
		}
	}
	keyBytes, err := service.DecodeEncryptionKey(raw)
	if err != nil {
		return nil, nil, "", fmt.Errorf("解析 v1 crypto.keys 为 32 字节密钥失败: %v", err)
	}
	b64Std := base64.StdEncoding.EncodeToString(keyBytes)
	payload, _ := json.Marshal(service.CryptoKeyring{
		NextID: 2,
		Keys: []service.CryptoKeyEntry{
			{ID: 1, Key: b64Std},
		},
	})
	return map[int64][]byte{1: keyBytes}, map[string]int64{"primary": 1, "": 1}, string(payload), nil
}

func createTargetStorage(ctx context.Context, dstDB *store.DB, box *secretbox.Box, cfg storage.BackendConfig) error {
	encJSON, err := service.SealStorageConfig(box, cfg)
	if err != nil {
		return err
	}
	_, err = store.CreateStorageBackend(ctx, dstDB, store.StorageBackendRecord{
		ID:                  cfg.ID,
		Name:                cfg.Name,
		Driver:              cfg.Driver,
		Status:              cfg.Status,
		IsDefault:           true,
		Priority:            cfg.Priority,
		QuotaBytes:          cfg.QuotaBytes,
		MaxFileBytes:        cfg.MaxFileBytes,
		UploadChunkBytes:    cfg.UploadChunkBytes,
		UploadConcurrency:   cfg.UploadConcurrency,
		DownloadConcurrency: cfg.DownloadConcurrency,
		DeliveryPolicy:      cfg.DeliveryPolicy,
		ConfigEncJSON:       encJSON,
	})
	return err
}

func nullablePositiveInt64(v int64) any {
	if v <= 0 {
		return nil
	}
	return v
}

func nullableNonNegLimit(v int64) any {
	if v < 0 {
		return nil
	}
	return v
}

func srcTableExists(ctx context.Context, srcDB *sql.DB, tableName string) (bool, error) {
	var cnt int
	err := srcDB.QueryRowContext(ctx, `SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = ?`, tableName).Scan(&cnt)
	if err != nil {
		return false, err
	}
	return cnt > 0, nil
}

func migrateTablesTx(ctx context.Context, srcDB *sql.DB, dstDB *store.DB, storageID string, kekIDMap map[string]int64, report *Report) ([]migratedFileJob, error) {
	tx, err := dstDB.W().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. user_groups & group_quotas
	gRows, err := srcDB.QueryContext(ctx, `SELECT name, display_name, permissions, priority, created_at FROM user_groups`)
	if err != nil {
		return nil, err
	}
	for gRows.Next() {
		var name, disp string
		var perms int64
		var prio int
		var createdAt int64
		if err := gRows.Scan(&name, &disp, &perms, &prio, &createdAt); err != nil {
			_ = gRows.Close()
			return nil, err
		}
		switch name {
		case perm.GroupAdmin:
			prio = perm.LevelAdmin
			perms |= int64(perm.AdminAll)
		case perm.GroupGuest:
			prio = perm.LevelGuest
			perms &^= int64(perm.AdminAll)
		default:
			if prio <= perm.LevelGuest {
				prio = perm.LevelNormal
			} else if prio > perm.LevelMaxCustom {
				prio = perm.LevelMaxCustom
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_groups (name, display_name, permissions, permission_ext, priority, default_storage_id, created_at, updated_at)
			VALUES (?, ?, ?, '', ?, NULL, ?, ?)
			ON CONFLICT(name) DO UPDATE SET
				display_name = excluded.display_name,
				permissions  = excluded.permissions,
				priority     = excluded.priority,
				updated_at   = excluded.updated_at`,
			name, disp, perms, prio, createdAt, createdAt,
		); err != nil {
			_ = gRows.Close()
			return nil, err
		}
		report.Groups++
	}
	if err := gRows.Err(); err != nil {
		_ = gRows.Close()
		return nil, err
	}
	_ = gRows.Close()

	qRows, err := srcDB.QueryContext(ctx, `SELECT group_name, quota_key, limit_value FROM group_quotas`)
	if err != nil {
		return nil, err
	}
	for qRows.Next() {
		var gName, qKey string
		var limitVal int64
		if err := qRows.Scan(&gName, &qKey, &limitVal); err != nil {
			_ = qRows.Close()
			return nil, err
		}
		var metric string
		switch qKey {
		case "storage.total":
			metric = "storage"
		case "mail.storage.total":
			metric = "mail_storage"
		case "traffic.daily.download":
			metric = "traffic_daily"
		default:
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO group_quotas (group_name, metric, limit_bytes) VALUES (?, ?, ?)
			ON CONFLICT(group_name, metric) DO UPDATE SET limit_bytes = excluded.limit_bytes`,
			gName, metric, nullableNonNegLimit(limitVal),
		); err != nil {
			_ = qRows.Close()
			return nil, err
		}
	}
	if err := qRows.Err(); err != nil {
		_ = qRows.Close()
		return nil, err
	}
	_ = qRows.Close()

	// 2. users (keep exact user IDs)
	userDisplay := make(map[int64]string)
	var maxUserID int64
	uRows, err := srcDB.QueryContext(ctx, `
		SELECT id, account, display_name, password_hash, group_name, status, last_action_at, created_at, updated_at
		FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	for uRows.Next() {
		var id, lastAction, createdAt, updatedAt int64
		var acc, disp, pwdHash, grp string
		var status int
		if err := uRows.Scan(&id, &acc, &disp, &pwdHash, &grp, &status, &lastAction, &createdAt, &updatedAt); err != nil {
			_ = uRows.Close()
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO users (id, account, display_name, password_hash, group_name, status, created_at, updated_at, last_login_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, acc, disp, pwdHash, grp, status, createdAt, updatedAt, lastAction,
		); err != nil {
			_ = uRows.Close()
			return nil, err
		}
		if disp != "" {
			userDisplay[id] = disp
		} else {
			userDisplay[id] = acc
		}
		if id > maxUserID {
			maxUserID = id
		}
		report.Users++
	}
	if err := uRows.Err(); err != nil {
		_ = uRows.Close()
		return nil, err
	}
	_ = uRows.Close()
	if maxUserID > 0 {
		_, _ = tx.ExecContext(ctx, `INSERT OR REPLACE INTO sqlite_sequence(name, seq) VALUES ('users', ?)`, maxUserID)
	}

	// 3. api_keys
	akRows, err := srcDB.QueryContext(ctx, `SELECT id, user_id, name, key_hash, prefix, workspace_path, scopes, expires_at, last_used_at, created_at FROM api_keys`)
	if err != nil {
		return nil, err
	}
	for akRows.Next() {
		var id, name, keyHash, prefix, ws string
		var userID, scopesMask, exp, lastUsed, createdAt int64
		if err := akRows.Scan(&id, &userID, &name, &keyHash, &prefix, &ws, &scopesMask, &exp, &lastUsed, &createdAt); err != nil {
			_ = akRows.Close()
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO api_keys (id, user_id, name, key_prefix, key_hash, scopes, workspace, last_used_at, expires_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, userID, name, prefix, keyHash, mapV1APIKeyScopes(scopesMask), ws, lastUsed, nullablePositiveInt64(exp), createdAt,
		); err != nil {
			_ = akRows.Close()
			return nil, err
		}
		report.APIKeys++
	}
	if err := akRows.Err(); err != nil {
		_ = akRows.Close()
		return nil, err
	}
	_ = akRows.Close()

	// invite_codes in v1 only stored code_hash (unrecoverable plaintext); count for report.
	_ = srcDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM invite_codes`).Scan(&report.InvitesSkipped)

	// 4. files (仅迁移正常/禁用文件 status IN (1, 2)；跳过 status=0 未完成、status=3 已释放邮件文件与 status=4 已清理记录)
	_ = srcDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE status NOT IN (1, 2)`).Scan(&report.FilesSkippedGone)
	fRows, err := srcDB.QueryContext(ctx, `
		SELECT checksum, pan_object_name, size_plain, pan_size_wire, enc_algo, enc_chunk_log2,
			enc_nonce_prefix, enc_salt, dek_envelope, kek_key_id, status, disable_reason,
			disabled_by, disabled_at, ref_count, archive_purge_at, created_by, created_at, updated_at
		FROM files WHERE status IN (1, 2)`)
	if err != nil {
		return nil, err
	}
	var jobs []migratedFileJob
	migratedFiles := make(map[string]struct{})
	for fRows.Next() {
		var cs, objKey, encAlgo, kekID, disReason string
		var sizePlain, sizeWire, noncePfx, disBy, disAt, refCnt, purgeAt, createdBy, createdAt, updatedAt int64
		var chunkLog2, status int
		var salt, env []byte
		if err := fRows.Scan(
			&cs, &objKey, &sizePlain, &sizeWire, &encAlgo, &chunkLog2,
			&noncePfx, &salt, &env, &kekID, &status, &disReason,
			&disBy, &disAt, &refCnt, &purgeAt, &createdBy, &createdAt, &updatedAt,
		); err != nil {
			_ = fRows.Close()
			return nil, err
		}
		newKEKID, ok := kekIDMap[kekID]
		if !ok && strings.TrimSpace(kekID) == "" {
			newKEKID, ok = kekIDMap["primary"]
		}
		if !ok {
			_ = fRows.Close()
			return nil, fmt.Errorf("文件 %s 引用了未知的 v1 密钥 %q", cs, kekID)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO files (
				checksum, storage_id, object_key, size_plain, size_wire, enc_algo, enc_chunk_log2,
				enc_nonce_prefix, enc_salt, dek_envelope, kek_key_id, status, disable_reason,
				disabled_by, disabled_at, ref_count, archive_purge_at, created_by, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			cs, storageID, objKey, sizePlain, sizeWire, encAlgo, chunkLog2,
			noncePfx, salt, env, newKEKID, status, disReason,
			disBy, disAt, refCnt, purgeAt, createdBy, createdAt, updatedAt,
		); err != nil {
			_ = fRows.Close()
			return nil, err
		}
		report.FilesMigrated++
		report.PlainBytesTotal += sizePlain
		report.WireBytesTotal += sizeWire
		migratedFiles[cs] = struct{}{}
		jobs = append(jobs, migratedFileJob{
			Checksum: cs, ObjectKey: objKey, SizePlain: sizePlain, SizeWire: sizeWire,
			EncNoncePrefix: noncePfx, EncChunkLog2: chunkLog2, DEKEnvelope: env, KEKKeyID: newKEKID,
		})
	}
	if err := fRows.Err(); err != nil {
		_ = fRows.Close()
		return nil, err
	}
	_ = fRows.Close()

	// 5. user_nodes (跳过引用未迁移文件的孤立文件节点)
	nRows, err := srcDB.QueryContext(ctx, `SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at FROM user_nodes`)
	if err != nil {
		return nil, err
	}
	migratedNodes := make(map[string]struct{})
	for nRows.Next() {
		var uid, sizePlain, mtime, createdAt int64
		var lPath, name, pPath string
		var nType int
		var cs sql.NullString
		if err := nRows.Scan(&uid, &lPath, &nType, &cs, &name, &pPath, &sizePlain, &mtime, &createdAt); err != nil {
			_ = nRows.Close()
			return nil, err
		}
		if nType == 0 {
			if !cs.Valid {
				continue
			}
			if _, ok := migratedFiles[cs.String]; !ok {
				continue
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_nodes (user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			uid, lPath, nType, cs, name, pPath, sizePlain, mtime, createdAt,
		); err != nil {
			_ = nRows.Close()
			return nil, err
		}
		migratedNodes[fmt.Sprintf("%d\x00%s", uid, lPath)] = struct{}{}
		report.UserNodes++
	}
	if err := nRows.Err(); err != nil {
		_ = nRows.Close()
		return nil, err
	}
	_ = nRows.Close()

	// 6. archive_batches & archive_nodes (仅迁移仍在回收站的 state=1 批次，丢弃历史 state=3 已清理垃圾)
	if err := copyTable1to1(ctx, srcDB, tx, "archive_batches",
		`SELECT id, user_id, user_account, root_name, root_path, node_type, size_total, deleted_at, state, purge_at, purged_at FROM archive_batches WHERE state = 1`,
		`INSERT INTO archive_batches (id, user_id, user_account, root_name, root_path, node_type, size_total, deleted_at, state, purge_at, purged_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		11, &report.ArchiveBatches); err != nil {
		return nil, err
	}
	if hasAN, err := srcTableExists(ctx, srcDB, "archive_nodes"); err != nil {
		return nil, err
	} else if hasAN {
		anRows, err := srcDB.QueryContext(ctx, `
			SELECT an.batch_id, an.original_path, an.name, an.node_type, an.file_checksum, an.size_plain
			FROM archive_nodes an JOIN archive_batches ab ON ab.id = an.batch_id WHERE ab.state = 1`)
		if err != nil {
			return nil, err
		}
		for anRows.Next() {
			var bid, opath, name string
			var ntype int
			var cs sql.NullString
			var sz int64
			if err := anRows.Scan(&bid, &opath, &name, &ntype, &cs, &sz); err != nil {
				_ = anRows.Close()
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO archive_nodes (batch_id, original_path, name, node_type, file_checksum, size_plain) VALUES (?, ?, ?, ?, ?, ?)`,
				bid, opath, name, ntype, cs, sz,
			); err != nil {
				_ = anRows.Close()
				return nil, err
			}
		}
		if err := anRows.Err(); err != nil {
			_ = anRows.Close()
			return nil, err
		}
		_ = anRows.Close()
	}

	// 7. shares, pickup_codes, direct_links (仅迁移启用且目标仍存在的有效分享/直链与可用取件码)
	shareOwners := make(map[string]int64)
	sRows, err := srcDB.QueryContext(ctx, `
		SELECT id, owner_id, show_sharer_name, kind, root_path, access_mode, pwd_hash, custom_markdown,
			visits, max_deliveries, delivery_count, disabled, expires_at, created_at, updated_at
		FROM shares WHERE disabled = 0`)
	if err != nil {
		return nil, err
	}
	for sRows.Next() {
		var id, kind, rootPath, mode, pwdHash, md string
		var ownerID, visits, maxDl, dlCnt, exp, createdAt, updatedAt int64
		var showSharer, disabled int
		if err := sRows.Scan(&id, &ownerID, &showSharer, &kind, &rootPath, &mode, &pwdHash, &md, &visits, &maxDl, &dlCnt, &disabled, &exp, &createdAt, &updatedAt); err != nil {
			_ = sRows.Close()
			return nil, err
		}
		if rootPath != "/" {
			if _, ok := migratedNodes[fmt.Sprintf("%d\x00%s", ownerID, rootPath)]; !ok {
				continue
			}
		}
		sharerName := ""
		if showSharer == 1 {
			sharerName = userDisplay[ownerID]
		}
		name := path.Base(rootPath)
		if name == "/" || name == "." || name == "" {
			name = "全部文件"
		}
		if updatedAt == 0 {
			updatedAt = createdAt
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO shares (id, user_id, sharer_name, kind, root_path, name, access_mode, password_hash, markdown_body, max_views, views, max_downloads, downloads, status, expires_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, 1, ?, ?, ?)`,
			id, ownerID, sharerName, kind, rootPath, name, mode, pwdHash, md, visits, nullablePositiveInt64(maxDl), dlCnt, nullablePositiveInt64(exp), createdAt, updatedAt,
		); err != nil {
			_ = sRows.Close()
			return nil, err
		}
		shareOwners[id] = ownerID
		report.Shares++
	}
	if err := sRows.Err(); err != nil {
		_ = sRows.Close()
		return nil, err
	}
	_ = sRows.Close()

	if hasPC, err := srcTableExists(ctx, srcDB, "pickup_codes"); err != nil {
		return nil, err
	} else if hasPC {
		pcRows, err := srcDB.QueryContext(ctx, `
			SELECT code, share_id, created_by, max_uses, used_count, created_at
			FROM pickup_codes WHERE disabled = 0 AND (max_uses <= 0 OR used_count < max_uses)`)
		if err != nil {
			return nil, err
		}
		for pcRows.Next() {
			var code, sid string
			var cby, maxU, usedCnt, cat int64
			if err := pcRows.Scan(&code, &sid, &cby, &maxU, &usedCnt, &cat); err != nil {
				_ = pcRows.Close()
				return nil, err
			}
			ownerID, ok := shareOwners[sid]
			if !ok {
				continue
			}
			uid := cby
			if uid <= 0 {
				uid = ownerID
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO pickup_codes (code, share_id, user_id, max_uses, uses, expires_at, created_at)
				VALUES (?, ?, ?, ?, ?, NULL, ?)`,
				code, sid, uid, nullablePositiveInt64(maxU), usedCnt, cat,
			); err != nil {
				_ = pcRows.Close()
				return nil, err
			}
			report.PickupCodes++
		}
		if err := pcRows.Err(); err != nil {
			_ = pcRows.Close()
			return nil, err
		}
		_ = pcRows.Close()
	}

	dlRows, err := srcDB.QueryContext(ctx, `
		SELECT id, owner_id, source_path, file_checksum, source_name, mime_type, max_hits, hits, disabled, expires_at, created_at, updated_at
		FROM direct_links WHERE disabled = 0`)
	if err != nil {
		return nil, err
	}
	for dlRows.Next() {
		var id, srcPath, cs, srcName, mimeType string
		var ownerID, maxHits, hits, exp, createdAt, updatedAt int64
		var disabled int
		if err := dlRows.Scan(&id, &ownerID, &srcPath, &cs, &srcName, &mimeType, &maxHits, &hits, &disabled, &exp, &createdAt, &updatedAt); err != nil {
			_ = dlRows.Close()
			return nil, err
		}
		if _, ok := migratedFiles[cs]; !ok {
			continue
		}
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		if updatedAt == 0 {
			updatedAt = createdAt
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO direct_links (id, token, user_id, logical_path, file_checksum, file_name, mime_type, max_downloads, downloads, bytes_served, enabled, expires_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?, ?)`,
			id, id, ownerID, srcPath, cs, srcName, mimeType, nullablePositiveInt64(maxHits), hits, nullablePositiveInt64(exp), createdAt, updatedAt,
		); err != nil {
			_ = dlRows.Close()
			return nil, err
		}
		report.DirectLinks++
	}
	if err := dlRows.Err(); err != nil {
		_ = dlRows.Close()
		return nil, err
	}
	_ = dlRows.Close()

	// 8. Mail tables (跳过已释放邮件与已审批历史解绑记录)
	if err := migrateMailTx(ctx, srcDB, tx, migratedFiles, report); err != nil {
		return nil, err
	}

	// 9. announcements
	if hasAnn, err := srcTableExists(ctx, srcDB, "announcements"); err != nil {
		return nil, err
	} else if hasAnn {
		aRows, err := srcDB.QueryContext(ctx, `SELECT kind, audience, title, body, pinned, enabled, created_by, expire_at, created_at, updated_at FROM announcements`)
		if err != nil {
			return nil, err
		}
		for aRows.Next() {
			var kind, aud, title, body string
			var pinned, enabled int
			var cby, expAt, cat, uat int64
			if err := aRows.Scan(&kind, &aud, &title, &body, &pinned, &enabled, &cby, &expAt, &cat, &uat); err != nil {
				_ = aRows.Close()
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO announcements (kind, audience, title, body, pinned, status, created_by, expires_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				kind, aud, title, body, pinned, enabled, cby, nullablePositiveInt64(expAt), cat, uat,
			); err != nil {
				_ = aRows.Close()
				return nil, err
			}
			report.Announcements++
		}
		if err := aRows.Err(); err != nil {
			_ = aRows.Close()
			return nil, err
		}
		_ = aRows.Close()
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return jobs, nil
}

func copyTable1to1(ctx context.Context, srcDB *sql.DB, tx *sql.Tx, tableName, selectSQL, insertSQL string, cols int, count *int64) error {
	has, err := srcTableExists(ctx, srcDB, tableName)
	if err != nil || !has {
		return err
	}
	rows, err := srcDB.QueryContext(ctx, selectSQL)
	if err != nil {
		return err
	}
	defer rows.Close()

	vals := make([]any, cols)
	ptrs := make([]any, cols)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, insertSQL, vals...); err != nil {
			return err
		}
		if count != nil {
			*count++
		}
	}
	return rows.Err()
}

func migrateMailTx(ctx context.Context, srcDB *sql.DB, tx *sql.Tx, migratedFiles map[string]struct{}, report *Report) error {
	staticTables := []struct {
		name      string
		selectSQL string
		insertSQL string
		cols      int
		count     *int64
	}{
		{
			name:      "mail_domains",
			selectSQL: `SELECT domain, created_at FROM mail_domains`,
			insertSQL: `INSERT INTO mail_domains (domain, created_at) VALUES (?, ?)`,
			cols:      2,
			count:     &report.MailDomains,
		},
		{
			name:      "group_mail_domains",
			selectSQL: `SELECT group_name, domain, receive_enabled, created_at, updated_at FROM group_mail_domains`,
			insertSQL: `INSERT INTO group_mail_domains (group_name, domain, receive_enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
			cols:      5,
		},
		{
			name:      "mail_addresses",
			selectSQL: `SELECT address, local_part, domain, user_id, status, created_at, updated_at FROM mail_addresses`,
			insertSQL: `INSERT INTO mail_addresses (address, local_part, domain, user_id, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			cols:      7,
			count:     &report.MailAddresses,
		},
		{
			name:      "mail_unbind_requests",
			selectSQL: `SELECT address, user_id, status, reason, note, reviewed_by, created_at, reviewed_at FROM mail_unbind_requests WHERE status = 'pending'`,
			insertSQL: `INSERT INTO mail_unbind_requests (address, user_id, status, reason, note, reviewed_by, created_at, reviewed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			cols:      8,
		},
	}
	for _, t := range staticTables {
		if err := copyTable1to1(ctx, srcDB, tx, t.name, t.selectSQL, t.insertSQL, t.cols, t.count); err != nil {
			return err
		}
	}

	hasMM, err := srcTableExists(ctx, srcDB, "mail_messages")
	if err != nil || !hasMM {
		return err
	}
	hasMB, err := srcTableExists(ctx, srcDB, "mailboxes")
	if err != nil || !hasMB {
		return err
	}
	hasMP, err := srcTableExists(ctx, srcDB, "mail_parts")
	if err != nil {
		return err
	}

	brokenMsg := make(map[string]bool)
	if hasMP {
		pRows, err := srcDB.QueryContext(ctx, `SELECT message_id, file_checksum FROM mail_parts`)
		if err != nil {
			return err
		}
		for pRows.Next() {
			var mid, cs string
			if err := pRows.Scan(&mid, &cs); err != nil {
				_ = pRows.Close()
				return err
			}
			if cs != "" {
				if _, ok := migratedFiles[cs]; !ok {
					brokenMsg[mid] = true
				}
			}
		}
		if err := pRows.Err(); err != nil {
			_ = pRows.Close()
			return err
		}
		_ = pRows.Close()
	}

	migratedMsgs := make(map[string]struct{})
	mbLiveRows, err := srcDB.QueryContext(ctx, `SELECT DISTINCT message_id FROM mailboxes WHERE status != 'released'`)
	if err != nil {
		return err
	}
	for mbLiveRows.Next() {
		var mid string
		if err := mbLiveRows.Scan(&mid); err != nil {
			_ = mbLiveRows.Close()
			return err
		}
		if !brokenMsg[mid] {
			migratedMsgs[mid] = struct{}{}
		}
	}
	if err := mbLiveRows.Err(); err != nil {
		_ = mbLiveRows.Close()
		return err
	}
	_ = mbLiveRows.Close()
	if len(migratedMsgs) == 0 {
		return nil
	}

	if err := copyFilteredMsgTable(ctx, srcDB, tx, "mail_messages", migratedMsgs,
		`SELECT id, message_id, from_name, from_address, subject, snippet, sent_at, created_at, thread_root, in_reply_to, size_plain, attachment_count, spf_result FROM mail_messages`,
		`INSERT INTO mail_messages (id, message_id, from_name, from_address, subject, snippet, sent_at, created_at, thread_root, in_reply_to, size_plain, attachment_count, spf_result) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		13, &report.MailMessages); err != nil {
		return err
	}
	if err := copyFilteredMsgTable(ctx, srcDB, tx, "mail_message_recipients", migratedMsgs,
		`SELECT message_id, kind, name, address, seq FROM mail_message_recipients`,
		`INSERT INTO mail_message_recipients (message_id, kind, name, address, seq) VALUES (?, ?, ?, ?, ?)`,
		5, nil); err != nil {
		return err
	}
	if hasMP {
		if err := copyFilteredMsgTable(ctx, srcDB, tx, "mail_parts", migratedMsgs,
			`SELECT message_id, seq, kind, file_name, content_type, content_id, size_plain, file_checksum FROM mail_parts`,
			`INSERT INTO mail_parts (message_id, seq, kind, file_name, content_type, content_id, size_plain, file_checksum) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			8, nil); err != nil {
			return err
		}
	}
	return copyFilteredMsgTable(ctx, srcDB, tx, "mailboxes", migratedMsgs,
		`SELECT message_id, user_id, role, is_read, is_starred, status, charged_bytes, archived_at, purge_at, created_at FROM mailboxes WHERE status != 'released'`,
		`INSERT INTO mailboxes (message_id, user_id, role, is_read, is_starred, status, charged_bytes, archived_at, purge_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		10, nil)
}

func copyFilteredMsgTable(ctx context.Context, srcDB *sql.DB, tx *sql.Tx, tableName string, keep map[string]struct{}, selectSQL, insertSQL string, cols int, count *int64) error {
	has, err := srcTableExists(ctx, srcDB, tableName)
	if err != nil || !has {
		return err
	}
	rows, err := srcDB.QueryContext(ctx, selectSQL)
	if err != nil {
		return err
	}
	defer rows.Close()

	vals := make([]any, cols)
	ptrs := make([]any, cols)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		mid, _ := vals[0].(string)
		if _, ok := keep[mid]; !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, insertSQL, vals...); err != nil {
			return err
		}
		if count != nil {
			*count++
		}
	}
	return rows.Err()
}

func mapV1APIKeyScopes(mask int64) string {
	scopes := []string{string(auth.ScopeFSRead)}
	if mask&((1<<0)|(1<<3)) != 0 {
		scopes = append(scopes, string(auth.ScopeFSWrite))
	}
	if mask&((1<<1)|(1<<2)) != 0 {
		scopes = append(scopes, string(auth.ScopeDeliveryPlan))
	}
	if mask&(1<<4) != 0 {
		scopes = append(scopes, string(auth.ScopeShareWrite))
	}
	if mask&(1<<5) != 0 {
		scopes = append(scopes, string(auth.ScopeDirectWrite))
	}
	return strings.Join(scopes, ",")
}

func processObjects(ctx context.Context, cfg Config, dst storage.BlobStore, keks map[int64][]byte, jobs []migratedFileJob, report *Report) error {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan migratedFileJob)
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup

	worker := func() {
		defer wg.Done()
		for job := range ch {
			if err := processOneObject(wctx, cfg, dst, keks, job, report); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("对象 %s (%s): %w", job.ObjectKey, job.Checksum, err)
				}
				mu.Unlock()
				cancel()
				return
			}
		}
	}

	for i := 0; i < cfg.Workers; i++ {
		wg.Add(1)
		go worker()
	}
sendLoop:
	for _, j := range jobs {
		select {
		case <-wctx.Done():
			break sendLoop
		case ch <- j:
		}
	}
	close(ch)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func processOneObject(ctx context.Context, cfg Config, dst storage.BlobStore, keks map[int64][]byte, job migratedFileJob, report *Report) error {
	srcPath := filepath.Join(cfg.UpstreamDir, filepath.FromSlash(job.ObjectKey))
	st, err := os.Stat(srcPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			atomic.AddInt64(&report.ObjectsMissing, 1)
			return fmt.Errorf("源文件缺失: %s", srcPath)
		}
		return err
	}
	if st.Size() != job.SizeWire {
		atomic.AddInt64(&report.ByteMismatches, 1)
		return fmt.Errorf("字节长度不一致: 磁盘=%d 库=%d", st.Size(), job.SizeWire)
	}

	if cfg.VerifyDecrypt {
		if err := verifyXphObjectFile(srcPath, job, keks); err != nil {
			return err
		}
		atomic.AddInt64(&report.ObjectsVerified, 1)
	}

	switch cfg.CopyMode {
	case CopyVerifyOnly:
		atomic.AddInt64(&report.ObjectsSkipped, 1)
		return nil

	case CopyHardlink:
		if cfg.Storage.Driver != storage.DriverLocal || cfg.Storage.Local == nil {
			return errors.New("hardlink 模式仅支持 local 存储驱动")
		}
		dstPath := filepath.Join(cfg.Storage.Local.RootDir, filepath.FromSlash(job.ObjectKey))
		if dSt, err := os.Stat(dstPath); err == nil && dSt.Size() == job.SizeWire {
			atomic.AddInt64(&report.ObjectsSkipped, 1)
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		if err := os.Link(srcPath, dstPath); err == nil {
			atomic.AddInt64(&report.ObjectsUploaded, 1)
			return nil
		}
		// 跨挂载点时回退为 Put 流式拷贝
		fallthrough

	case CopyUpload:
		if info, err := dst.Stat(ctx, job.ObjectKey); err == nil && info.Size == job.SizeWire {
			atomic.AddInt64(&report.ObjectsSkipped, 1)
			return nil
		}
		if err := uploadObjectFile(ctx, dst, srcPath, job.ObjectKey, job.SizeWire, cfg.Storage.UploadChunkBytes); err != nil {
			return err
		}
		info, err := dst.Stat(ctx, job.ObjectKey)
		if err != nil || info.Size != job.SizeWire {
			atomic.AddInt64(&report.ByteMismatches, 1)
			return fmt.Errorf("上传后 Stat 核对失败: err=%v size=%d want=%d", err, info.Size, job.SizeWire)
		}
		atomic.AddInt64(&report.ObjectsUploaded, 1)
		return nil

	default:
		return fmt.Errorf("未知的 copy-mode: %s", cfg.CopyMode)
	}
}

func verifyXphObjectFile(srcPath string, job migratedFileJob, keks map[int64][]byte) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()

	hdrBuf := make([]byte, xph.HeaderSize)
	if _, err := io.ReadFull(f, hdrBuf); err != nil {
		return fmt.Errorf("读文件头失败: %w", err)
	}
	hdr, err := xph.ParseHeader(hdrBuf)
	if err != nil {
		return fmt.Errorf("解析 XPHCRPT1 头失败: %w", err)
	}
	if hdr.PlainSize != job.SizePlain || hdr.CipherSize() != job.SizeWire {
		return fmt.Errorf("头几何尺寸不符: plain=%d/%d wire=%d/%d", hdr.PlainSize, job.SizePlain, hdr.CipherSize(), job.SizeWire)
	}
	if int(hdr.BlockLog2) != job.EncChunkLog2 {
		return fmt.Errorf("头块指数不符: head=%d db=%d", hdr.BlockLog2, job.EncChunkLog2)
	}
	if hdr.NoncePrefix != uint32(job.EncNoncePrefix) {
		return fmt.Errorf("头 NoncePrefix 不符: head=%d db=%d", hdr.NoncePrefix, job.EncNoncePrefix)
	}
	kek := keks[job.KEKKeyID]
	if len(kek) != xph.KeySize {
		return fmt.Errorf("缺少密钥 ID %d", job.KEKKeyID)
	}
	dek, err := xph.UnwrapDEK(kek, job.DEKEnvelope)
	if err != nil {
		return fmt.Errorf("解开 DEK 信封失败: %w", err)
	}
	if hdr.PlainSize > 0 {
		blkLen := hdr.BlockCipherLen(0)
		blkBuf := make([]byte, blkLen)
		if _, err := io.ReadFull(f, blkBuf); err != nil {
			return fmt.Errorf("读第 0 块失败: %w", err)
		}
		plain0, err := xph.ChunkDecrypt(dek, hdr.AAD(), xph.BlockNonce(hdr.NoncePrefix, 0), blkBuf)
		if err != nil {
			return fmt.Errorf("解密第 0 块失败: %w", err)
		}
		if int64(len(plain0)) != hdr.PayloadLen(0) {
			return fmt.Errorf("第 0 块明文长度不符")
		}
	}
	return nil
}

func uploadObjectFile(ctx context.Context, dst storage.BlobStore, srcPath, objectKey string, sizeWire, partSize int64) error {
	fh, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer fh.Close()

	if sizeWire <= multipartThresholdBytes {
		return dst.Put(ctx, objectKey, fh, sizeWire, storage.PutOptions{ContentType: "application/octet-stream"})
	}
	if partSize < 5<<20 {
		partSize = 8 << 20
	}
	uploadID, err := dst.InitMultipart(ctx, objectKey, "application/octet-stream")
	if err != nil {
		return err
	}
	var parts []storage.UploadedPart
	partNo := 1
	var offset int64
	for offset < sizeWire {
		n := partSize
		if offset+n > sizeWire {
			n = sizeWire - offset
		}
		sec := io.NewSectionReader(fh, offset, n)
		upPart, err := dst.UploadPart(ctx, objectKey, uploadID, partNo, sec, n)
		if err != nil {
			_ = dst.AbortMultipart(ctx, objectKey, uploadID)
			return err
		}
		parts = append(parts, upPart)
		offset += n
		partNo++
	}
	if err := dst.CompleteMultipart(ctx, objectKey, uploadID, parts); err != nil {
		_ = dst.AbortMultipart(ctx, objectKey, uploadID)
		return err
	}
	return nil
}

func countForeignKeyErrors(ctx context.Context, db *store.DB) (int64, error) {
	rows, err := db.R().QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var cnt int64
	for rows.Next() {
		cnt++
	}
	return cnt, rows.Err()
}
