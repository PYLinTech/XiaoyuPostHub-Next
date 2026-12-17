package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/vpath"
)

const (
	CloudDownloadStateQueued      = "queued"
	CloudDownloadStateDownloading = "downloading"
	CloudDownloadStateSaving      = "saving"
	CloudDownloadStateDone        = "done"
	CloudDownloadStateFailed      = "failed"
	CloudDownloadStateCanceled    = "canceled"
)

// ErrTooManyTasks 表示用户或全局活跃云下载任务数已达上限。
var ErrTooManyTasks = errors.New("store: too many cloud download tasks")

// CloudDownloadTask 表示持久化在 cloud_download_tasks 表中的云下载任务记录。
type CloudDownloadTask struct {
	ID               string `json:"id"`
	UserID           int64  `json:"userId"`
	SourceURL        string `json:"sourceUrl"`
	FinalURL         string `json:"finalUrl"`
	TargetParentPath string `json:"targetParentPath"`
	RequestedName    string `json:"requestedName"`
	ResolvedName     string `json:"resolvedName"`
	ConflictAction   string `json:"conflictAction"`
	State            string `json:"state"`
	DownloadedBytes  int64  `json:"downloadedBytes"`
	TotalBytes       int64  `json:"totalBytes"`
	ContentType      string `json:"contentType"`
	ErrorCode        string `json:"errorCode"`
	ErrorMessage     string `json:"errorMessage"`
	Attempts         int    `json:"attempts"`
	ResultPath       string `json:"resultPath"`
	FileChecksum     string `json:"fileChecksum"`
	CreatedAt        int64  `json:"createdAt"`
	StartedAt        int64  `json:"startedAt"`
	FinishedAt       int64  `json:"finishedAt"`
	UpdatedAt        int64  `json:"updatedAt"`
}

const cloudDownloadSelectCols = `
	id, user_id, source_url, final_url, target_parent_path,
	requested_name, resolved_name, conflict_action, state,
	downloaded_bytes, total_bytes, content_type, error_code, error_message,
	attempts, result_path, file_checksum,
	created_at, started_at, finished_at, updated_at`

func scanCloudDownloadTask(sc rowScanner) (CloudDownloadTask, error) {
	var t CloudDownloadTask
	err := sc.Scan(
		&t.ID, &t.UserID, &t.SourceURL, &t.FinalURL, &t.TargetParentPath,
		&t.RequestedName, &t.ResolvedName, &t.ConflictAction, &t.State,
		&t.DownloadedBytes, &t.TotalBytes, &t.ContentType, &t.ErrorCode, &t.ErrorMessage,
		&t.Attempts, &t.ResultPath, &t.FileChecksum,
		&t.CreatedAt, &t.StartedAt, &t.FinishedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CloudDownloadTask{}, ErrNotFound
		}
		return CloudDownloadTask{}, err
	}
	return t, nil
}

func checkCloudDownloadActiveLimitsTx(ctx context.Context, tx *sql.Tx, userID int64, perUserActiveLimit, globalActiveLimit int) error {
	if perUserActiveLimit > 0 {
		var userActive int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(1) FROM cloud_download_tasks
			WHERE user_id = ? AND state IN (?, ?, ?)`,
			userID, CloudDownloadStateQueued, CloudDownloadStateDownloading, CloudDownloadStateSaving,
		).Scan(&userActive); err != nil {
			return err
		}
		if userActive >= perUserActiveLimit {
			return ErrTooManyTasks
		}
	}
	if globalActiveLimit > 0 {
		var globalActive int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(1) FROM cloud_download_tasks
			WHERE state IN (?, ?, ?)`,
			CloudDownloadStateQueued, CloudDownloadStateDownloading, CloudDownloadStateSaving,
		).Scan(&globalActive); err != nil {
			return err
		}
		if globalActive >= globalActiveLimit {
			return ErrTooManyTasks
		}
	}
	return nil
}

func unixNowIfZero(now int64) int64 {
	if now <= 0 {
		return time.Now().Unix()
	}
	return now
}

// CreateCloudDownloadTask 在单事务内原子校验用户及全局活跃任务数上限并插入新任务。
func (db *DB) CreateCloudDownloadTask(ctx context.Context, t CloudDownloadTask, perUserActiveLimit, globalActiveLimit int) (CloudDownloadTask, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return CloudDownloadTask{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := checkCloudDownloadActiveLimitsTx(ctx, tx, t.UserID, perUserActiveLimit, globalActiveLimit); err != nil {
		return CloudDownloadTask{}, err
	}

	now := time.Now().Unix()
	if t.ID == "" {
		t.ID = NewID("cdl")
	}
	if t.TargetParentPath == "" {
		t.TargetParentPath = "/"
	}
	if t.ConflictAction == "" {
		t.ConflictAction = "rename"
	}
	if t.State == "" {
		t.State = CloudDownloadStateQueued
	}
	if t.TotalBytes == 0 && t.State == CloudDownloadStateQueued {
		t.TotalBytes = -1
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	if t.UpdatedAt == 0 {
		t.UpdatedAt = now
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO cloud_download_tasks (`+cloudDownloadSelectCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.UserID, t.SourceURL, t.FinalURL, t.TargetParentPath,
		t.RequestedName, t.ResolvedName, t.ConflictAction, t.State,
		t.DownloadedBytes, t.TotalBytes, t.ContentType, t.ErrorCode, t.ErrorMessage,
		t.Attempts, t.ResultPath, t.FileChecksum,
		t.CreatedAt, t.StartedAt, t.FinishedAt, t.UpdatedAt,
	); err != nil {
		if isUniqueConstraint(err) {
			return CloudDownloadTask{}, ErrConflict
		}
		return CloudDownloadTask{}, err
	}
	if err := tx.Commit(); err != nil {
		return CloudDownloadTask{}, err
	}
	return t, nil
}

// ListCloudDownloadTasksByUser 分页列出指定用户的云下载任务及同过滤条件下的总数。
func (db *DB) ListCloudDownloadTasksByUser(ctx context.Context, userID int64, statusFilter, workspaceRoot string, limit, offset int) ([]CloudDownloadTask, int64, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}

	whereClause := `WHERE user_id = ?`
	filterArgs := []any{userID}
	switch statusFilter {
	case "", "all":
	case "active":
		whereClause += ` AND state IN (?, ?, ?)`
		filterArgs = append(filterArgs, CloudDownloadStateQueued, CloudDownloadStateDownloading, CloudDownloadStateSaving)
	case "finished":
		whereClause += ` AND state IN (?, ?, ?)`
		filterArgs = append(filterArgs, CloudDownloadStateDone, CloudDownloadStateFailed, CloudDownloadStateCanceled)
	default:
		whereClause += ` AND state = ?`
		filterArgs = append(filterArgs, statusFilter)
	}
	if workspaceRoot != "" && workspaceRoot != vpath.Root {
		lower, upper := vpath.PrefixBounds(workspaceRoot)
		whereClause += ` AND (target_parent_path = ? OR (target_parent_path >= ? AND target_parent_path < ?))`
		filterArgs = append(filterArgs, workspaceRoot, lower, upper)
	}

	var total int64
	if err := db.read.QueryRowContext(ctx, `SELECT COUNT(1) FROM cloud_download_tasks `+whereClause, filterArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}

	listArgs := make([]any, 0, len(filterArgs)+2)
	listArgs = append(listArgs, filterArgs...)
	listArgs = append(listArgs, limit, offset)

	rows, err := db.read.QueryContext(ctx, `
		SELECT `+cloudDownloadSelectCols+` FROM cloud_download_tasks
		`+whereClause+`
		ORDER BY created_at DESC, id DESC
		LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]CloudDownloadTask, 0)
	for rows.Next() {
		t, err := scanCloudDownloadTask(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// GetCloudDownloadTaskByID 根据任务 ID 查询云下载任务。
func (db *DB) GetCloudDownloadTaskByID(ctx context.Context, id string) (CloudDownloadTask, error) {
	return scanCloudDownloadTask(db.read.QueryRowContext(ctx, `
		SELECT `+cloudDownloadSelectCols+` FROM cloud_download_tasks WHERE id = ?`, id))
}

// ResetStuckCloudDownloadTasks 服务启动时将遗留的 downloading/saving 任务标记为中断失败，queued 保持不变。
func (db *DB) ResetStuckCloudDownloadTasks(ctx context.Context, now int64) (int64, error) {
	now = unixNowIfZero(now)
	res, err := db.write.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET state = ?,
		    error_code = 'interrupted',
		    error_message = '服务重启，任务已中断',
		    resolved_name = '',
		    result_path = '',
		    file_checksum = '',
		    finished_at = ?,
		    updated_at = ?
		WHERE state IN (?, ?)`,
		CloudDownloadStateFailed, now, now,
		CloudDownloadStateDownloading, CloudDownloadStateSaving,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ClaimNextCloudDownloadTask 在单事务内按 FIFO 顺序原子领取一条未超过单用户运行并发上限的 queued 任务。
func (db *DB) ClaimNextCloudDownloadTask(ctx context.Context, perUserRunningLimit int) (CloudDownloadTask, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return CloudDownloadTask{}, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := scanCloudDownloadTask(tx.QueryRowContext(ctx, `
		SELECT `+cloudDownloadSelectCols+`
		FROM cloud_download_tasks t
		WHERE t.state = ?
		  AND (? <= 0 OR (
		      SELECT COUNT(1)
		      FROM cloud_download_tasks r
		      WHERE r.user_id = t.user_id AND r.state IN (?, ?)
		  ) < ?)
		ORDER BY t.created_at ASC, t.id ASC
		LIMIT 1`,
		CloudDownloadStateQueued,
		perUserRunningLimit,
		CloudDownloadStateDownloading, CloudDownloadStateSaving,
		perUserRunningLimit,
	))
	if err != nil {
		return CloudDownloadTask{}, err
	}

	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET state = ?,
		    attempts = attempts + 1,
		    started_at = ?,
		    finished_at = 0,
		    final_url = '',
		    content_type = '',
		    error_code = '',
		    error_message = '',
		    downloaded_bytes = 0,
		    total_bytes = -1,
		    resolved_name = '',
		    result_path = '',
		    file_checksum = '',
		    updated_at = ?
		WHERE id = ? AND state = ?`,
		CloudDownloadStateDownloading, now, now, t.ID, CloudDownloadStateQueued,
	)
	if err != nil {
		return CloudDownloadTask{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return CloudDownloadTask{}, ErrNotFound
	}

	t.State = CloudDownloadStateDownloading
	t.Attempts++
	t.StartedAt = now
	t.FinishedAt = 0
	t.FinalURL = ""
	t.ContentType = ""
	t.ErrorCode = ""
	t.ErrorMessage = ""
	t.DownloadedBytes = 0
	t.TotalBytes = -1
	t.ResolvedName = ""
	t.ResultPath = ""
	t.FileChecksum = ""
	t.UpdatedAt = now

	if err := tx.Commit(); err != nil {
		return CloudDownloadTask{}, err
	}
	return t, nil
}

// UpdateCloudDownloadMeta 更新下载中任务的响应元数据（仅当 attempts 匹配且处于 downloading 时生效）。
func (db *DB) UpdateCloudDownloadMeta(ctx context.Context, id string, attempts int, finalURL, resolvedName, contentType string, totalBytes int64, now int64) error {
	now = unixNowIfZero(now)
	res, err := db.write.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET final_url = ?, resolved_name = ?, content_type = ?, total_bytes = ?, updated_at = ?
		WHERE id = ? AND attempts = ? AND state = ?`,
		finalURL, resolvedName, contentType, totalBytes, now,
		id, attempts, CloudDownloadStateDownloading,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// UpdateCloudDownloadProgress 更新下载进度字节数（仅当 attempts 匹配且处于 downloading 时生效）。
func (db *DB) UpdateCloudDownloadProgress(ctx context.Context, id string, attempts int, downloadedBytes, now int64) error {
	now = unixNowIfZero(now)
	res, err := db.write.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET downloaded_bytes = ?, updated_at = ?
		WHERE id = ? AND attempts = ? AND state = ?`,
		downloadedBytes, now,
		id, attempts, CloudDownloadStateDownloading,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// MarkCloudDownloadSaving 将任务从 downloading 原子推进至 saving 状态。
func (db *DB) MarkCloudDownloadSaving(ctx context.Context, id string, attempts int, resolvedName, contentType string, totalBytes, now int64) error {
	now = unixNowIfZero(now)
	res, err := db.write.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET state = ?,
		    resolved_name = ?,
		    content_type = ?,
		    total_bytes = CASE WHEN ? >= 0 THEN ? ELSE total_bytes END,
		    updated_at = ?
		WHERE id = ? AND attempts = ? AND state = ?`,
		CloudDownloadStateSaving, resolvedName, contentType, totalBytes, totalBytes, now,
		id, attempts, CloudDownloadStateDownloading,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// CompleteCloudDownloadAndPutNode 在单事务内原子写入用户文件节点（并维护 files.ref_count）且将任务标记为 done。
func (db *DB) CompleteCloudDownloadAndPutNode(ctx context.Context, id string, attempts int, userID int64, logicalPath, checksum string, sizePlain int64, overwrite bool, retentionDays int, now int64) (UserNode, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return UserNode{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var taskUserID int64
	var taskAttempts int
	var taskState string
	if err := tx.QueryRowContext(ctx, `
		SELECT user_id, attempts, state FROM cloud_download_tasks WHERE id = ?`, id,
	).Scan(&taskUserID, &taskAttempts, &taskState); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return UserNode{}, ErrNotFound
		}
		return UserNode{}, err
	}
	if taskUserID != userID || taskAttempts != attempts || taskState != CloudDownloadStateSaving {
		return UserNode{}, ErrConflict
	}

	norm, err := vpath.Normalize(logicalPath)
	if err != nil || norm == "/" {
		return UserNode{}, ErrConflict
	}

	if err := ensureParentDirsTx(ctx, tx, userID, vpath.Parent(norm)); err != nil {
		return UserNode{}, err
	}

	var oldType int
	var oldChecksum sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT node_type, file_checksum FROM user_nodes WHERE user_id = ? AND logical_path = ?`, userID, norm).Scan(&oldType, &oldChecksum)
	if err == nil {
		if !overwrite || NodeType(oldType) != NodeFile {
			return UserNode{}, ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_nodes WHERE user_id = ? AND logical_path = ?`, userID, norm); err != nil {
			return UserNode{}, err
		}
		if oldChecksum.Valid {
			if err := decrFileRefTx(ctx, tx, oldChecksum.String, retentionDays); err != nil {
				return UserNode{}, err
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return UserNode{}, err
	}

	now = unixNowIfZero(now)
	name := vpath.Base(norm)
	parent := vpath.Parent(norm)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO user_nodes (user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, norm, NodeFile, checksum, name, parent, sizePlain, now, now,
	); err != nil {
		return UserNode{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE files SET ref_count = ref_count + 1, status = CASE WHEN status = ? THEN ? ELSE status END, archive_purge_at = 0, updated_at = ?
		WHERE checksum = ?`, FileArchive, FileNormal, now, checksum); err != nil {
		return UserNode{}, err
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET state = ?,
		    result_path = ?,
		    file_checksum = ?,
		    resolved_name = CASE WHEN resolved_name = '' THEN ? ELSE resolved_name END,
		    downloaded_bytes = ?,
		    total_bytes = CASE WHEN total_bytes < 0 THEN ? ELSE total_bytes END,
		    error_code = '',
		    error_message = '',
		    finished_at = ?,
		    updated_at = ?
		WHERE id = ? AND user_id = ? AND attempts = ? AND state = ?`,
		CloudDownloadStateDone, norm, checksum, name, sizePlain, sizePlain, now, now,
		id, userID, attempts, CloudDownloadStateSaving,
	)
	if err != nil {
		return UserNode{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return UserNode{}, ErrConflict
	}

	if err := tx.Commit(); err != nil {
		return UserNode{}, err
	}
	return UserNode{
		UserID:       userID,
		LogicalPath:  norm,
		NodeType:     NodeFile,
		FileChecksum: checksum,
		Name:         name,
		ParentPath:   parent,
		SizePlain:    sizePlain,
		Mtime:        now,
		CreatedAt:    now,
	}, nil
}

// FailCloudDownloadTask 将处于 downloading/saving 且 attempts 匹配的任务标记为 failed（不得覆盖 canceled/done）。
func (db *DB) FailCloudDownloadTask(ctx context.Context, id string, attempts int, code, message string, now int64) error {
	now = unixNowIfZero(now)
	res, err := db.write.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET state = ?, error_code = ?, error_message = ?, finished_at = ?, updated_at = ?
		WHERE id = ? AND attempts = ? AND state IN (?, ?)`,
		CloudDownloadStateFailed, code, message, now, now,
		id, attempts, CloudDownloadStateDownloading, CloudDownloadStateSaving,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// CancelCloudDownloadTask 原子取消处于活跃态（queued/downloading/saving）的云下载任务。
func (db *DB) CancelCloudDownloadTask(ctx context.Context, id string, now int64) (CloudDownloadTask, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return CloudDownloadTask{}, err
	}
	defer func() { _ = tx.Rollback() }()

	now = unixNowIfZero(now)
	res, err := tx.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET state = ?, error_code = '', error_message = '', finished_at = ?, updated_at = ?
		WHERE id = ? AND state IN (?, ?, ?)`,
		CloudDownloadStateCanceled, now, now,
		id, CloudDownloadStateQueued, CloudDownloadStateDownloading, CloudDownloadStateSaving,
	)
	if err != nil {
		return CloudDownloadTask{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, qerr := scanCloudDownloadTask(tx.QueryRowContext(ctx, `
			SELECT `+cloudDownloadSelectCols+` FROM cloud_download_tasks WHERE id = ?`, id)); qerr != nil {
			return CloudDownloadTask{}, qerr
		}
		return CloudDownloadTask{}, ErrConflict
	}

	t, err := scanCloudDownloadTask(tx.QueryRowContext(ctx, `
		SELECT `+cloudDownloadSelectCols+` FROM cloud_download_tasks WHERE id = ?`, id))
	if err != nil {
		return CloudDownloadTask{}, err
	}
	if err := tx.Commit(); err != nil {
		return CloudDownloadTask{}, err
	}
	return t, nil
}

// RetryCloudDownloadTask 在单事务内将 failed/canceled 任务重置为 queued 并校验活跃任务数上限（attempts 不清零）。
func (db *DB) RetryCloudDownloadTask(ctx context.Context, id string, perUserActiveLimit, globalActiveLimit int, now int64) (CloudDownloadTask, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return CloudDownloadTask{}, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := scanCloudDownloadTask(tx.QueryRowContext(ctx, `
		SELECT `+cloudDownloadSelectCols+` FROM cloud_download_tasks WHERE id = ?`, id))
	if err != nil {
		return CloudDownloadTask{}, err
	}
	if t.State != CloudDownloadStateFailed && t.State != CloudDownloadStateCanceled {
		return CloudDownloadTask{}, ErrConflict
	}

	if err := checkCloudDownloadActiveLimitsTx(ctx, tx, t.UserID, perUserActiveLimit, globalActiveLimit); err != nil {
		return CloudDownloadTask{}, err
	}

	now = unixNowIfZero(now)
	res, err := tx.ExecContext(ctx, `
		UPDATE cloud_download_tasks
		SET state = ?,
		    final_url = '',
		    content_type = '',
		    error_code = '',
		    error_message = '',
		    downloaded_bytes = 0,
		    total_bytes = -1,
		    resolved_name = '',
		    result_path = '',
		    file_checksum = '',
		    started_at = 0,
		    finished_at = 0,
		    updated_at = ?
		WHERE id = ? AND state IN (?, ?)`,
		CloudDownloadStateQueued, now, id, CloudDownloadStateFailed, CloudDownloadStateCanceled,
	)
	if err != nil {
		return CloudDownloadTask{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return CloudDownloadTask{}, ErrConflict
	}

	t.State = CloudDownloadStateQueued
	t.FinalURL = ""
	t.ContentType = ""
	t.ErrorCode = ""
	t.ErrorMessage = ""
	t.DownloadedBytes = 0
	t.TotalBytes = -1
	t.ResolvedName = ""
	t.ResultPath = ""
	t.FileChecksum = ""
	t.StartedAt = 0
	t.FinishedAt = 0
	t.UpdatedAt = now

	if err := tx.Commit(); err != nil {
		return CloudDownloadTask{}, err
	}
	return t, nil
}

// DeleteFinishedCloudDownloadTask 删除已处于终态（done/failed/canceled）的任务；活跃任务返回 ErrConflict。
func (db *DB) DeleteFinishedCloudDownloadTask(ctx context.Context, id string) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		DELETE FROM cloud_download_tasks
		WHERE id = ? AND state IN (?, ?, ?)`,
		id, CloudDownloadStateDone, CloudDownloadStateFailed, CloudDownloadStateCanceled,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		if qerr := tx.QueryRowContext(ctx, `SELECT 1 FROM cloud_download_tasks WHERE id = ?`, id).Scan(&exists); qerr != nil {
			if errors.Is(qerr, sql.ErrNoRows) {
				return ErrNotFound
			}
			return qerr
		}
		return ErrConflict
	}
	return tx.Commit()
}

// PurgeFinishedCloudDownloadTasks 批量清理结束时间早于 finishedBefore 的终态任务。
func (db *DB) PurgeFinishedCloudDownloadTasks(ctx context.Context, finishedBefore int64) (int64, error) {
	res, err := db.write.ExecContext(ctx, `
		DELETE FROM cloud_download_tasks
		WHERE state IN (?, ?, ?) AND finished_at > 0 AND finished_at < ?`,
		CloudDownloadStateDone, CloudDownloadStateFailed, CloudDownloadStateCanceled, finishedBefore,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
