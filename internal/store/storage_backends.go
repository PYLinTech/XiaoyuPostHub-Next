package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
)

// StorageUsageStat 记录存储池的当前对象数与占用密文体积。
type StorageUsageStat struct {
	ObjectCount int64 `json:"objectCount"`
	UsedBytes   int64 `json:"usedBytes"`
}

// CreateStorageBackend 新增一个存储池。若 IsDefault=true，会在同一事务内清除其它存储的默认标记。
func CreateStorageBackend(ctx context.Context, db *DB, rec StorageBackendRecord) (StorageBackendRecord, error) {
	if strings.TrimSpace(rec.ID) == "" {
		rec.ID = NewID("stg_")
	}
	now := time.Now().Unix()
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	tx, err := db.W().BeginTx(ctx, nil)
	if err != nil {
		return StorageBackendRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if rec.IsDefault {
		if _, err := tx.ExecContext(ctx, `UPDATE storage_backends SET is_default = 0 WHERE is_default = 1`); err != nil {
			return StorageBackendRecord{}, err
		}
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO storage_backends (
			id, name, driver, status, is_default, priority,
			quota_bytes, max_file_bytes, upload_chunk_bytes, upload_concurrency,
			download_concurrency, delivery_policy, config_enc_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.Name, string(rec.Driver), string(rec.Status), boolToInt(rec.IsDefault), rec.Priority,
		nullInt64Arg(rec.QuotaBytes), nullInt64Arg(rec.MaxFileBytes), rec.UploadChunkBytes, rec.UploadConcurrency,
		rec.DownloadConcurrency, string(rec.DeliveryPolicy), rec.ConfigEncJSON, rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		if isUniqueConstraint(err) {
			return StorageBackendRecord{}, fmt.Errorf("%w: 存储池名称 %q 已存在", ErrConflict, rec.Name)
		}
		return StorageBackendRecord{}, err
	}

	if err := tx.Commit(); err != nil {
		return StorageBackendRecord{}, err
	}
	return rec, nil
}

// UpdateStorageBackend 更新已有存储池；若 IsDefault=true 会原子切换全站默认标记。
func UpdateStorageBackend(ctx context.Context, db *DB, rec StorageBackendRecord) (StorageBackendRecord, error) {
	rec.UpdatedAt = time.Now().Unix()

	tx, err := db.W().BeginTx(ctx, nil)
	if err != nil {
		return StorageBackendRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if rec.IsDefault {
		if _, err := tx.ExecContext(ctx, `UPDATE storage_backends SET is_default = 0 WHERE is_default = 1 AND id != ?`, rec.ID); err != nil {
			return StorageBackendRecord{}, err
		}
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE storage_backends
		SET name = ?, driver = ?, status = ?, is_default = ?, priority = ?,
		    quota_bytes = ?, max_file_bytes = ?, upload_chunk_bytes = ?, upload_concurrency = ?,
		    download_concurrency = ?, delivery_policy = ?, config_enc_json = ?, updated_at = ?
		WHERE id = ?`,
		rec.Name, string(rec.Driver), string(rec.Status), boolToInt(rec.IsDefault), rec.Priority,
		nullInt64Arg(rec.QuotaBytes), nullInt64Arg(rec.MaxFileBytes), rec.UploadChunkBytes, rec.UploadConcurrency,
		rec.DownloadConcurrency, string(rec.DeliveryPolicy), rec.ConfigEncJSON, rec.UpdatedAt, rec.ID)
	if err != nil {
		if isUniqueConstraint(err) {
			return StorageBackendRecord{}, fmt.Errorf("%w: 存储池名称 %q 已存在", ErrConflict, rec.Name)
		}
		return StorageBackendRecord{}, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return StorageBackendRecord{}, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return StorageBackendRecord{}, err
	}
	return rec, nil
}

// GetStorageBackend 按 ID 查询存储池。
func GetStorageBackend(ctx context.Context, db *DB, id string) (StorageBackendRecord, error) {
	row := db.R().QueryRowContext(ctx, `
		SELECT id, name, driver, status, is_default, priority,
		       quota_bytes, max_file_bytes, upload_chunk_bytes, upload_concurrency,
		       download_concurrency, delivery_policy, config_enc_json, created_at, updated_at
		FROM storage_backends WHERE id = ?`, id)
	rec, err := scanStorageBackend(row)
	if errors.Is(err, sql.ErrNoRows) {
		return StorageBackendRecord{}, ErrNotFound
	}
	return rec, err
}

// ListStorageBackends 列出全部存储池，按默认优先、优先级升序、名称升序排列。
func ListStorageBackends(ctx context.Context, db *DB) ([]StorageBackendRecord, error) {
	rows, err := db.R().QueryContext(ctx, `
		SELECT id, name, driver, status, is_default, priority,
		       quota_bytes, max_file_bytes, upload_chunk_bytes, upload_concurrency,
		       download_concurrency, delivery_policy, config_enc_json, created_at, updated_at
		FROM storage_backends
		ORDER BY is_default DESC, priority ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StorageBackendRecord
	for rows.Next() {
		rec, err := scanStorageBackend(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// SetDefaultStorageBackend 在单事务内把指定存储池设为默认写入池。
func SetDefaultStorageBackend(ctx context.Context, db *DB, id string) error {
	tx, err := db.W().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM storage_backends WHERE id = ?`, id).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrNotFound
	}
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE storage_backends SET is_default = 0, updated_at = ? WHERE is_default = 1`, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE storage_backends SET is_default = 1, updated_at = ? WHERE id = ?`, now, id); err != nil {
		return err
	}
	return tx.Commit()
}

// StorageObjectCount 返回某存储池下尚未彻底清除（files 行仍存在或上传中）的引用对象数。
func StorageObjectCount(ctx context.Context, db *DB, storageID string) (int64, error) {
	var fileCnt, taskCnt int64
	if err := db.R().QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE storage_id = ? AND status != ?`, storageID, FilePurged).Scan(&fileCnt); err != nil {
		return 0, err
	}
	if err := db.R().QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM upload_tasks WHERE storage_id = ? AND
			(state IN ('receiving', 'finalizing') OR (upload_id = ? AND parts_json != '[]')))
		+ (SELECT COUNT(*) FROM retired_object_keys WHERE storage_id = ?)`, storageID, StoredPartsUploadID, storageID).Scan(&taskCnt); err != nil {
		return 0, err
	}
	return fileCnt + taskCnt, nil
}

// DeleteStorageBackend 安全删除存储池：仅当没有任何未清理文件或进行中上传任务时才允许删除。
func DeleteStorageBackend(ctx context.Context, db *DB, id string) error {
	tx, err := db.W().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var cnt int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE storage_id = ? AND status != ?`, id, FilePurged).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return ErrStorageInUse
	}
	if err := tx.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM upload_tasks WHERE storage_id = ? AND
			(state IN ('receiving', 'finalizing') OR (upload_id = ? AND parts_json != '[]')))
		+ (SELECT COUNT(*) FROM retired_object_keys WHERE storage_id = ?)`, id, StoredPartsUploadID, id).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return ErrStorageInUse
	}
	now := time.Now().Unix()
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_tickets WHERE storage_id = ? AND expires_at > ?`, id, now).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return ErrStorageInUse
	}
	// 清理已终结的上传任务、已过期票据（含退还未使用配额）、指向已清理文件的直链和已物理删除的墓碑行，避免外键阻止删除空存储池。
	if _, err := tx.ExecContext(ctx, `DELETE FROM upload_tasks WHERE storage_id = ? AND state IN ('done', 'error', 'cancelled')`, id); err != nil {
		return err
	}
	if _, err := refundExpiredTicketsTx(ctx, tx, now, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM direct_links WHERE file_checksum IN (SELECT checksum FROM files WHERE storage_id = ? AND status = ?)`, id, FilePurged); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE storage_id = ? AND status = ?`, id, FilePurged); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM storage_backends WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// StorageUsageMap 按存储池聚合已用密文体积（含上传中/正常/禁用/归档待清理，排除已物理删除的 FilePurged）。
func StorageUsageMap(ctx context.Context, db *DB) (map[string]StorageUsageStat, error) {
	rows, err := db.R().QueryContext(ctx, `
		SELECT storage_id, COUNT(*), COALESCE(SUM(size_wire), 0)
		FROM files
		WHERE status != ?
		GROUP BY storage_id`, FilePurged)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]StorageUsageStat)
	for rows.Next() {
		var id string
		var st StorageUsageStat
		if err := rows.Scan(&id, &st.ObjectCount, &st.UsedBytes); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanStorageBackend(s rowScanner) (StorageBackendRecord, error) {
	var rec StorageBackendRecord
	var driver, status, policy string
	var isDef int
	var quota, maxFile sql.NullInt64
	err := s.Scan(
		&rec.ID, &rec.Name, &driver, &status, &isDef, &rec.Priority,
		&quota, &maxFile, &rec.UploadChunkBytes, &rec.UploadConcurrency,
		&rec.DownloadConcurrency, &policy, &rec.ConfigEncJSON, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return StorageBackendRecord{}, err
	}
	rec.QuotaBytes = fromNullInt64(quota)
	rec.MaxFileBytes = fromNullInt64(maxFile)
	rec.Driver = storage.Driver(driver)
	rec.Status = storage.Status(status)
	rec.DeliveryPolicy = storage.DeliveryPolicy(policy)
	rec.IsDefault = isDef != 0
	return rec, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func isUniqueConstraint(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
