package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// FileSyncJob 表示已写入本地上传缓存等待异步上传到对象存储池的同步任务。
type FileSyncJob struct {
	Checksum    string `json:"checksum"`
	StorageID   string `json:"storageId"`
	ObjectKey   string `json:"objectKey"`
	LocalPath   string `json:"localPath,omitempty"`
	SizeWire    int64  `json:"sizeWire"`
	State       string `json:"state"`
	Attempts    int    `json:"attempts"`
	NextRetryAt int64  `json:"nextRetryAt"`
	LastError   string `json:"lastError"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// SyncQueueStats 汇总本地上传缓存同步队列状态与最近任务。
type SyncQueueStats struct {
	Pending      int64         `json:"pending"`
	Syncing      int64         `json:"syncing"`
	Failed       int64         `json:"failed"`
	PendingBytes int64         `json:"pendingBytes"`
	RecentJobs   []FileSyncJob `json:"recentJobs"`
}

const syncJobSelectCols = `
	checksum, storage_id, object_key, local_path, size_wire,
	state, attempts, next_retry_at, last_error, created_at, updated_at`

func scanSyncJob(sc rowScanner) (FileSyncJob, error) {
	var j FileSyncJob
	err := sc.Scan(
		&j.Checksum, &j.StorageID, &j.ObjectKey, &j.LocalPath, &j.SizeWire,
		&j.State, &j.Attempts, &j.NextRetryAt, &j.LastError, &j.CreatedAt, &j.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return FileSyncJob{}, ErrNotFound
		}
		return FileSyncJob{}, err
	}
	return j, nil
}

// UploadCacheUsage 返回当前正在使用本地上传缓存的分片暂存字节数和待同步字节数。
func (db *DB) UploadCacheUsage(ctx context.Context) (stagingBytes, pendingSyncBytes int64, err error) {
	if err = db.read.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(size_wire), 0)
		FROM upload_tasks
		WHERE cache_dir != '' AND state IN ('receiving', 'finalizing')`,
	).Scan(&stagingBytes); err != nil {
		return 0, 0, err
	}
	if err = db.read.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(size_wire), 0)
		FROM file_sync_jobs`,
	).Scan(&pendingSyncBytes); err != nil {
		return 0, 0, err
	}
	return stagingBytes, pendingSyncBytes, nil
}

// ResetStuckSyncJobs 服务启动时将上次进程退出遗留的 syncing 状态重置为 pending。
func (db *DB) ResetStuckSyncJobs(ctx context.Context) error {
	now := time.Now().Unix()
	_, err := db.write.ExecContext(ctx, `
		UPDATE file_sync_jobs SET state = 'pending', updated_at = ?
		WHERE state = 'syncing'`, now,
	)
	return err
}

// ClaimNextSyncJob 原子抢占一条可执行（pending 或已到重试时间的 failed）同步任务置为 syncing。
func (db *DB) ClaimNextSyncJob(ctx context.Context, now int64) (FileSyncJob, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return FileSyncJob{}, err
	}
	defer func() { _ = tx.Rollback() }()

	j, err := scanSyncJob(tx.QueryRowContext(ctx, `
		SELECT `+syncJobSelectCols+` FROM file_sync_jobs
		WHERE (state = 'pending' OR state = 'failed') AND next_retry_at <= ?
		ORDER BY created_at ASC, checksum ASC
		LIMIT 1`, now,
	))
	if err != nil {
		return FileSyncJob{}, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE file_sync_jobs SET state = 'syncing', updated_at = ?
		WHERE checksum = ? AND state IN ('pending', 'failed')`, now, j.Checksum,
	)
	if err != nil {
		return FileSyncJob{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return FileSyncJob{}, ErrNotFound
	}
	j.State = "syncing"
	j.UpdatedAt = now
	if err := tx.Commit(); err != nil {
		return FileSyncJob{}, err
	}
	return j, nil
}

// GetSyncJob 查询指定 checksum 对应的缓存同步任务。
func (db *DB) GetSyncJob(ctx context.Context, checksum string) (FileSyncJob, error) {
	return scanSyncJob(db.read.QueryRowContext(ctx, `SELECT `+syncJobSelectCols+` FROM file_sync_jobs WHERE checksum = ?`, checksum))
}

// CompleteSyncJob 在单事务内校验 files 行仍指向预期对象且未物理清理后，将其标记为已同步并删除队列行。
func (db *DB) CompleteSyncJob(ctx context.Context, checksum, expectedObjectKey string) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var status FileStatus
	var objKey string
	err = tx.QueryRowContext(ctx, `SELECT status, object_key FROM files WHERE checksum = ?`, checksum).Scan(&status, &objKey)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_, _ = tx.ExecContext(ctx, `DELETE FROM file_sync_jobs WHERE checksum = ? AND object_key = ?`, checksum, expectedObjectKey)
			_ = tx.Commit()
			return ErrConflict
		}
		return err
	}
	if status == FilePurged || objKey != expectedObjectKey {
		_, _ = tx.ExecContext(ctx, `DELETE FROM file_sync_jobs WHERE checksum = ? AND object_key = ?`, checksum, expectedObjectKey)
		_ = tx.Commit()
		return ErrConflict
	}

	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `
		UPDATE files SET sync_state = ?, updated_at = ?
		WHERE checksum = ? AND status != ? AND object_key = ?`,
		FileSyncSynced, now, checksum, FilePurged, expectedObjectKey,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM file_sync_jobs WHERE checksum = ? AND object_key = ?`, checksum, expectedObjectKey); err != nil {
		return err
	}
	return tx.Commit()
}

// FailSyncJob 标记同步失败并设置下次退避重试时间（保留本地缓存文件）。
func (db *DB) FailSyncJob(ctx context.Context, checksum, errMsg string, nextRetryAt int64) error {
	if len(errMsg) > 512 {
		errMsg = errMsg[:512]
	}
	now := time.Now().Unix()
	_, err := db.write.ExecContext(ctx, `
		UPDATE file_sync_jobs
		SET state = 'failed', attempts = attempts + 1, last_error = ?, next_retry_at = ?, updated_at = ?
		WHERE checksum = ?`,
		errMsg, nextRetryAt, now, checksum,
	)
	return err
}

// DeleteSyncJob 删除指定 checksum 的同步任务行。
func (db *DB) DeleteSyncJob(ctx context.Context, checksum string) error {
	_, err := db.write.ExecContext(ctx, `DELETE FROM file_sync_jobs WHERE checksum = ?`, checksum)
	return err
}

// RetryFailedSyncJobs 将所有 failed 任务立即重置为 pending，等待同步器重拾。
func (db *DB) RetryFailedSyncJobs(ctx context.Context) (int64, error) {
	now := time.Now().Unix()
	res, err := db.write.ExecContext(ctx, `
		UPDATE file_sync_jobs
		SET state = 'pending', next_retry_at = 0, updated_at = ?
		WHERE state = 'failed'`, now,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SyncQueueStats 返回队列状态聚合统计与最近失败/待处理任务。
func (db *DB) SyncQueueStats(ctx context.Context, maxRecent int) (SyncQueueStats, error) {
	if maxRecent <= 0 {
		maxRecent = 20
	}
	var st SyncQueueStats
	rows, err := db.read.QueryContext(ctx, `
		SELECT state, COUNT(1), COALESCE(SUM(size_wire), 0)
		FROM file_sync_jobs
		GROUP BY state`,
	)
	if err != nil {
		return SyncQueueStats{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var cnt, sumBytes int64
		if err := rows.Scan(&state, &cnt, &sumBytes); err != nil {
			return SyncQueueStats{}, err
		}
		st.PendingBytes += sumBytes
		switch state {
		case "pending":
			st.Pending = cnt
		case "syncing":
			st.Syncing = cnt
		case "failed":
			st.Failed = cnt
		}
	}
	if err := rows.Err(); err != nil {
		return SyncQueueStats{}, err
	}

	jrows, err := db.read.QueryContext(ctx, `
		SELECT `+syncJobSelectCols+` FROM file_sync_jobs
		ORDER BY CASE state WHEN 'failed' THEN 0 WHEN 'syncing' THEN 1 ELSE 2 END, updated_at DESC
		LIMIT ?`, maxRecent,
	)
	if err != nil {
		return SyncQueueStats{}, err
	}
	defer jrows.Close()
	st.RecentJobs = make([]FileSyncJob, 0)
	for jrows.Next() {
		j, err := scanSyncJob(jrows)
		if err != nil {
			return SyncQueueStats{}, err
		}
		j.LocalPath = "" // 管理接口概览不暴露或按需展示，由上层决定
		st.RecentJobs = append(st.RecentJobs, j)
	}
	return st, jrows.Err()
}
