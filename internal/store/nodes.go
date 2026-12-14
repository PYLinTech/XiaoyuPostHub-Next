package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/vpath"
)

// UserNode 表示用户虚拟目录树中的文件或目录节点。
type UserNode struct {
	UserID       int64    `json:"userId"`
	LogicalPath  string   `json:"path"`
	NodeType     NodeType `json:"nodeType"`
	FileChecksum string   `json:"checksum,omitempty"`
	Name         string   `json:"name"`
	ParentPath   string   `json:"parentPath"`
	SizePlain    int64    `json:"size"`
	Mtime        int64    `json:"mtime"`
	CreatedAt    int64    `json:"createdAt"`
}

// ArchiveBatch 表示回收站/归档保留期内的删除批次。
type ArchiveBatch struct {
	ID          string       `json:"id"`
	UserID      int64        `json:"userId"`
	UserAccount string       `json:"userAccount"`
	RootName    string       `json:"rootName"`
	RootPath    string       `json:"rootPath"`
	NodeType    NodeType     `json:"nodeType"`
	SizeTotal   int64        `json:"sizeTotal"`
	DeletedAt   int64        `json:"deletedAt"`
	State       ArchiveState `json:"state"`
	PurgeAt     int64        `json:"purgeAt"`
	PurgedAt    int64        `json:"purgedAt"`
}

func scanFile(sc rowScanner) (File, error) {
	var f File
	err := sc.Scan(
		&f.Checksum, &f.StorageID, &f.ObjectKey, &f.SizePlain, &f.SizeWire,
		&f.EncAlgo, &f.EncChunkLog2, &f.EncNoncePrefix, &f.EncSalt,
		&f.DEKEnvelope, &f.KEKKeyID, &f.Status, &f.SyncState, &f.DisableReason, &f.DisabledBy, &f.DisabledAt,
		&f.RefCount, &f.ArchivePurgeAt, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return File{}, ErrNotFound
		}
		return File{}, err
	}
	return f, nil
}

const fileSelectCols = `
	checksum, storage_id, object_key, size_plain, size_wire,
	enc_algo, enc_chunk_log2, enc_nonce_prefix, enc_salt,
	dek_envelope, kek_key_id, status, sync_state, disable_reason, disabled_by, disabled_at,
	ref_count, archive_purge_at, created_by, created_at, updated_at`

func (db *DB) GetFile(ctx context.Context, checksum string) (File, error) {
	return scanFile(db.read.QueryRowContext(ctx, `SELECT `+fileSelectCols+` FROM files WHERE checksum = ?`, checksum))
}

// UpsertFileForIngest 原子写入文件元数据；若同校验和记录曾被物理清理 (FilePurged) 则复用该行恢复为有效物理对象。
func (db *DB) UpsertFileForIngest(ctx context.Context, f File) (File, bool, error) {
	return db.UpsertFileWithSyncJob(ctx, f, nil)
}

// UpsertFileWithSyncJob 在单事务内原子写入 files 行与可选的异步上传同步任务，避免文件可见与同步队列脱节。
func (db *DB) UpsertFileWithSyncJob(ctx context.Context, f File, job *FileSyncJob) (File, bool, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return File{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if job != nil {
		f.SyncState = FileSyncCached
	}
	stored, created, err := upsertFileTx(ctx, tx, f)
	if err != nil {
		return stored, created, err
	}
	if job != nil {
		now := stored.UpdatedAt
		if now == 0 {
			now = time.Now().Unix()
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO file_sync_jobs (
				checksum, storage_id, object_key, local_path, size_wire,
				state, attempts, next_retry_at, last_error, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, 'pending', 0, 0, '', ?, ?)`,
			job.Checksum, job.StorageID, job.ObjectKey, job.LocalPath, job.SizeWire, now, now,
		); err != nil {
			return File{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return File{}, false, err
	}
	return stored, created, nil
}

func upsertFileTx(ctx context.Context, tx *sql.Tx, f File) (File, bool, error) {
	existing, err := scanFile(tx.QueryRowContext(ctx, `SELECT `+fileSelectCols+` FROM files WHERE checksum = ?`, f.Checksum))
	if err == nil {
		if existing.Status != FilePurged {
			return existing, false, ErrConflict
		}
		now := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, `
			UPDATE files SET
				storage_id = ?, object_key = ?, size_plain = ?, size_wire = ?,
				enc_algo = ?, enc_chunk_log2 = ?, enc_nonce_prefix = ?, enc_salt = ?,
				dek_envelope = ?, kek_key_id = ?, status = ?, sync_state = ?,
				disable_reason = '', disabled_by = 0, disabled_at = 0,
				ref_count = 0, archive_purge_at = 0, created_by = ?, updated_at = ?
			WHERE checksum = ? AND status = ?`,
			f.StorageID, f.ObjectKey, f.SizePlain, f.SizeWire,
			f.EncAlgo, f.EncChunkLog2, f.EncNoncePrefix, f.EncSalt,
			f.DEKEnvelope, f.KEKKeyID, f.Status, f.SyncState, f.CreatedBy, now, f.Checksum, FilePurged,
		); err != nil {
			if isUniqueConstraint(err) {
				return File{}, false, ErrConflict
			}
			return File{}, false, err
		}
		f.CreatedAt = existing.CreatedAt
		f.UpdatedAt = now
		f.DisableReason = ""
		f.DisabledBy = 0
		f.DisabledAt = 0
		f.RefCount = 0
		f.ArchivePurgeAt = 0
		return f, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return File{}, false, err
	}

	now := time.Now().Unix()
	if f.CreatedAt == 0 {
		f.CreatedAt = now
	}
	f.UpdatedAt = now
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO files (`+fileSelectCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.Checksum, f.StorageID, f.ObjectKey, f.SizePlain, f.SizeWire,
		f.EncAlgo, f.EncChunkLog2, f.EncNoncePrefix, f.EncSalt,
		f.DEKEnvelope, f.KEKKeyID, f.Status, f.SyncState, f.DisableReason, f.DisabledBy, f.DisabledAt,
		f.RefCount, f.ArchivePurgeAt, f.CreatedBy, f.CreatedAt, f.UpdatedAt,
	); err != nil {
		if isUniqueConstraint(err) {
			return File{}, false, ErrConflict
		}
		return File{}, false, err
	}
	return f, true, nil
}

// ClaimFileForPurge 在单事务内原子校验 ref_count == 0 并抢占标记为 FilePurged，防止并发上传或恢复导致线上对象被误删。
func (db *DB) ClaimFileForPurge(ctx context.Context, checksum string, requireArchive bool) (File, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return File{}, err
	}
	defer func() { _ = tx.Rollback() }()

	f, err := scanFile(tx.QueryRowContext(ctx, `SELECT `+fileSelectCols+` FROM files WHERE checksum = ?`, checksum))
	if err != nil {
		return File{}, err
	}
	if f.Status == FilePurged {
		return File{}, ErrNotFound
	}
	if f.Status == FileUploading || f.RefCount > 0 || (requireArchive && f.Status != FileArchive) {
		return File{}, ErrConflict
	}
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `
		UPDATE files SET status = ?, archive_purge_at = 0, updated_at = ?
		WHERE checksum = ? AND ref_count <= 0 AND status != ?`,
		FilePurged, now, checksum, FilePurged,
	)
	if err != nil {
		return File{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return File{}, ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return File{}, err
	}
	return f, nil
}

// RevertClaimedPurge 在物理对象删除失败时回滚已抢占的 FilePurged 状态，避免孤儿物理对象永久泄漏。
func (db *DB) RevertClaimedPurge(ctx context.Context, checksum string, prevStatus FileStatus, prevPurgeAt int64) error {
	now := time.Now().Unix()
	_, err := db.write.ExecContext(ctx, `
		UPDATE files SET status = ?, archive_purge_at = ?, updated_at = ?
		WHERE checksum = ? AND status = ?`,
		prevStatus, prevPurgeAt, now, checksum, FilePurged,
	)
	return err
}

func (db *DB) ListFiles(ctx context.Context, storageID string, status int, query string, limit, offset int) ([]File, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	like := escapeLike(query)
	var total int64
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM files
		WHERE (? = '' OR storage_id = ?) AND (? < 0 OR status = ?) AND (? = '' OR checksum LIKE ? ESCAPE '\' OR object_key LIKE ? ESCAPE '\')`,
		storageID, storageID, status, status, like, like, like,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	orderClause := `ORDER BY created_at DESC`
	if status == int(FileArchive) {
		orderClause = `ORDER BY archive_purge_at ASC, updated_at DESC`
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+fileSelectCols+` FROM files
		WHERE (? = '' OR storage_id = ?) AND (? < 0 OR status = ?) AND (? = '' OR checksum LIKE ? ESCAPE '\' OR object_key LIKE ? ESCAPE '\')
		`+orderClause+` LIMIT ? OFFSET ?`,
		storageID, storageID, status, status, like, like, like, limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, f)
	}
	return out, total, rows.Err()
}

// ListSystemArchiveFiles 分页查询进入系统级回收站（FileArchive）的物理文件及累计体积。
func (db *DB) ListSystemArchiveFiles(ctx context.Context, query string, limit, offset int) ([]File, int64, int64, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	like := escapeLike(query)
	var total, totalPlain, totalWire int64
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1), COALESCE(SUM(size_plain), 0), COALESCE(SUM(size_wire), 0)
		FROM files
		WHERE status = ? AND (? = '' OR checksum LIKE ? ESCAPE '\' OR object_key LIKE ? ESCAPE '\')`,
		FileArchive, like, like, like,
	).Scan(&total, &totalPlain, &totalWire); err != nil {
		return nil, 0, 0, 0, err
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+fileSelectCols+` FROM files
		WHERE status = ? AND (? = '' OR checksum LIKE ? ESCAPE '\' OR object_key LIKE ? ESCAPE '\')
		ORDER BY archive_purge_at ASC, updated_at DESC
		LIMIT ? OFFSET ?`,
		FileArchive, like, like, like, limit, offset,
	)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	defer rows.Close()
	var out []File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, 0, 0, 0, err
		}
		out = append(out, f)
	}
	return out, total, totalPlain, totalWire, rows.Err()
}

// ListSystemArchiveFilesForPurge 返回处于系统级回收站且无引用的待彻底删除物理文件列表。
func (db *DB) ListSystemArchiveFilesForPurge(ctx context.Context, limit, offset int) ([]File, error) {
	if limit <= 0 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+fileSelectCols+` FROM files
		WHERE status = ? AND ref_count <= 0
		ORDER BY archive_purge_at ASC, checksum ASC
		LIMIT ? OFFSET ?`, FileArchive, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (db *DB) UpdateFileStatus(ctx context.Context, checksum string, status FileStatus, reason string, by int64, systemPurgeDays int) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var curStatus FileStatus
	var refCount, archivePurgeAt int64
	if err := tx.QueryRowContext(ctx, `
		SELECT status, ref_count, archive_purge_at FROM files WHERE checksum = ?`, checksum,
	).Scan(&curStatus, &refCount, &archivePurgeAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if curStatus == FilePurged || curStatus == FileUploading || curStatus == FileArchive {
		return ErrConflict
	}

	now := time.Now().Unix()
	nextStatus := status
	nextPurgeAt := archivePurgeAt
	var disabledBy, disabledAt int64
	disableReason := ""
	if status == FileDisabled {
		disabledBy = by
		disabledAt = now
		disableReason = reason
	} else if status == FileNormal && curStatus == FileDisabled && refCount <= 0 {
		nextStatus = FileArchive
		if nextPurgeAt == 0 {
			nextPurgeAt = now + int64(systemPurgeDays)*86400
			if systemPurgeDays <= 0 {
				nextPurgeAt = now
			}
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE files SET status = ?, disable_reason = ?, disabled_by = ?, disabled_at = ?, archive_purge_at = ?, updated_at = ?
		WHERE checksum = ?`,
		nextStatus, disableReason, disabledBy, disabledAt, nextPurgeAt, now, checksum,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// ListPurgeDueFiles 返回到期的归档文件列表（不再被用户节点或邮件部件引用）。
func (db *DB) ListPurgeDueFiles(ctx context.Context, now int64, limit int) ([]File, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+fileSelectCols+` FROM files
		WHERE status = ? AND archive_purge_at > 0 AND archive_purge_at <= ? AND ref_count <= 0
		LIMIT ?`, FileArchive, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func scanUserNode(sc rowScanner) (UserNode, error) {
	var n UserNode
	var checksum sql.NullString
	err := sc.Scan(&n.UserID, &n.LogicalPath, &n.NodeType, &checksum, &n.Name, &n.ParentPath, &n.SizePlain, &n.Mtime, &n.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return UserNode{}, ErrNotFound
		}
		return UserNode{}, err
	}
	n.FileChecksum = checksum.String
	return n, nil
}

func (db *DB) GetNode(ctx context.Context, userID int64, logicalPath string) (UserNode, error) {
	return scanUserNode(db.read.QueryRowContext(ctx, `
		SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
		FROM user_nodes WHERE user_id = ? AND logical_path = ?`, userID, logicalPath))
}

func (db *DB) ListNodes(ctx context.Context, userID int64, parentPath string) ([]UserNode, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
		FROM user_nodes WHERE user_id = ? AND parent_path = ?
		ORDER BY node_type DESC, name ASC`, userID, parentPath)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserNode
	for rows.Next() {
		n, err := scanUserNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (db *DB) ListTreeNodes(ctx context.Context, userID int64, rootPath string) ([]UserNode, error) {
	var rows *sql.Rows
	var err error
	if rootPath == "/" {
		rows, err = db.read.QueryContext(ctx, `
			SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
			FROM user_nodes WHERE user_id = ? ORDER BY logical_path ASC`, userID)
	} else {
		lo, hi := vpath.PrefixBounds(rootPath)
		rows, err = db.read.QueryContext(ctx, `
			SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
			FROM user_nodes WHERE user_id = ? AND (logical_path = ? OR (logical_path >= ? AND logical_path < ?))
			ORDER BY logical_path ASC`, userID, rootPath, lo, hi)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserNode
	for rows.Next() {
		n, err := scanUserNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (db *DB) SearchNodes(ctx context.Context, userID int64, rootPath, query string) ([]UserNode, error) {
	like := escapeLike(query)
	var rows *sql.Rows
	var err error
	if rootPath == "/" {
		rows, err = db.read.QueryContext(ctx, `
			SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
			FROM user_nodes
			WHERE user_id = ? AND (? = '' OR LOWER(name) LIKE LOWER(?) ESCAPE '\')
			ORDER BY logical_path ASC`, userID, like, like)
	} else {
		lo, hi := vpath.PrefixBounds(rootPath)
		rows, err = db.read.QueryContext(ctx, `
			SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
			FROM user_nodes
			WHERE user_id = ? AND (logical_path = ? OR (logical_path >= ? AND logical_path < ?))
				AND (? = '' OR LOWER(name) LIKE LOWER(?) ESCAPE '\')
			ORDER BY logical_path ASC`, userID, rootPath, lo, hi, like, like)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserNode
	for rows.Next() {
		n, err := scanUserNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// SubtreeStats 用单条聚合 SQL 统计目录及子孙的文件数、目录数和总明文大小。
func (db *DB) SubtreeStats(ctx context.Context, userID int64, rootPath string) (files, folders, totalBytes int64, err error) {
	if rootPath == "/" {
		err = db.read.QueryRowContext(ctx, `
			SELECT
				COALESCE(SUM(CASE WHEN node_type = ? THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN node_type = ? THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN node_type = ? THEN size_plain ELSE 0 END), 0)
			FROM user_nodes WHERE user_id = ?`,
			NodeFile, NodeFolder, NodeFile, userID,
		).Scan(&files, &folders, &totalBytes)
		return files, folders, totalBytes, err
	}
	lo, hi := vpath.PrefixBounds(rootPath)
	err = db.read.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN node_type = ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN node_type = ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN node_type = ? THEN size_plain ELSE 0 END), 0)
		FROM user_nodes WHERE user_id = ? AND (logical_path = ? OR (logical_path >= ? AND logical_path < ?))`,
		NodeFile, NodeFolder, NodeFile, userID, rootPath, lo, hi,
	).Scan(&files, &folders, &totalBytes)
	return files, folders, totalBytes, err
}

// UserStorageUsed 返回用户当前占用的网盘存储配额（含网盘活动文件 + 个人回收站暂存文件）。
func (db *DB) UserStorageUsed(ctx context.Context, userID int64) (int64, error) {
	var total int64
	err := db.read.QueryRowContext(ctx, `
		SELECT
			COALESCE((SELECT SUM(size_plain) FROM user_nodes WHERE user_id = ? AND node_type = ?), 0)
			+ COALESCE((SELECT SUM(size_total) FROM archive_batches WHERE user_id = ? AND state = ?), 0)`,
		userID, NodeFile, userID, ArchiveStaged).Scan(&total)
	return total, err
}

// UsersStorageUsed 批量聚合一组用户的网盘已用空间（含活动文件 + 个人回收站暂存文件），消除用户列表 N+1 查询。
func (db *DB) UsersStorageUsed(ctx context.Context, userIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(userIDs))
	nodeArgs := make([]any, 0, len(userIDs)+1)
	nodeArgs = append(nodeArgs, NodeFile)
	archArgs := make([]any, 0, len(userIDs)+1)
	archArgs = append(archArgs, ArchiveStaged)
	for i, id := range userIDs {
		placeholders[i] = "?"
		nodeArgs = append(nodeArgs, id)
		archArgs = append(archArgs, id)
	}
	inClause := strings.Join(placeholders, ",")

	rows, err := db.read.QueryContext(ctx, `
		SELECT user_id, COALESCE(SUM(size_plain), 0)
		FROM user_nodes WHERE node_type = ? AND user_id IN (`+inClause+`)
		GROUP BY user_id`, nodeArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid, used int64
		if err := rows.Scan(&uid, &used); err != nil {
			return nil, err
		}
		out[uid] += used
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	archRows, err := db.read.QueryContext(ctx, `
		SELECT user_id, COALESCE(SUM(size_total), 0)
		FROM archive_batches WHERE state = ? AND user_id IN (`+inClause+`)
		GROUP BY user_id`, archArgs...)
	if err != nil {
		return nil, err
	}
	defer archRows.Close()
	for archRows.Next() {
		var uid, used int64
		if err := archRows.Scan(&uid, &used); err != nil {
			return nil, err
		}
		out[uid] += used
	}
	return out, archRows.Err()
}

func (db *DB) CreateFolder(ctx context.Context, userID int64, folderPath string) (UserNode, error) {
	norm, err := vpath.Normalize(folderPath)
	if err != nil || norm == "/" {
		return UserNode{}, ErrConflict
	}
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return UserNode{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := ensureParentDirsTx(ctx, tx, userID, vpath.Parent(norm)); err != nil {
		return UserNode{}, err
	}
	now := time.Now().Unix()
	name := vpath.Base(norm)
	parent := vpath.Parent(norm)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO user_nodes (user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at)
		VALUES (?, ?, ?, NULL, ?, ?, 0, ?, ?)`,
		userID, norm, NodeFolder, name, parent, now, now,
	); err != nil {
		if isUniqueConstraint(err) {
			return UserNode{}, ErrConflict
		}
		return UserNode{}, err
	}
	if err := tx.Commit(); err != nil {
		return UserNode{}, err
	}
	return UserNode{
		UserID: userID, LogicalPath: norm, NodeType: NodeFolder,
		Name: name, ParentPath: parent, Mtime: now, CreatedAt: now,
	}, nil
}

// CreateFileNodeTx 在节点不存在（或 overwrite=true）时创建文件节点并增加 files.ref_count。
func (db *DB) PutFileNode(ctx context.Context, userID int64, logicalPath, checksum string, sizePlain int64, overwrite bool, retentionDays int) (UserNode, error) {
	norm, err := vpath.Normalize(logicalPath)
	if err != nil || norm == "/" {
		return UserNode{}, ErrConflict
	}
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return UserNode{}, err
	}
	defer func() { _ = tx.Rollback() }()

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

	now := time.Now().Unix()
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
	if err := tx.Commit(); err != nil {
		return UserNode{}, err
	}
	return UserNode{
		UserID: userID, LogicalPath: norm, NodeType: NodeFile, FileChecksum: checksum,
		Name: name, ParentPath: parent, SizePlain: sizePlain, Mtime: now, CreatedAt: now,
	}, nil
}

// MoveNode 移动或重命名文件/文件夹（递归更新子节点路径）。
func (db *DB) MoveNode(ctx context.Context, userID int64, srcPath, dstPath string) error {
	src, err := vpath.Normalize(srcPath)
	if err != nil || src == "/" {
		return ErrNotFound
	}
	dst, err := vpath.Normalize(dstPath)
	if err != nil || dst == "/" {
		return ErrConflict
	}
	if src == dst || vpath.IsAncestor(src, dst) {
		return ErrConflict
	}

	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var nodeType NodeType
	if err := tx.QueryRowContext(ctx, `SELECT node_type FROM user_nodes WHERE user_id = ? AND logical_path = ?`, userID, src).Scan(&nodeType); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM user_nodes WHERE user_id = ? AND logical_path = ?`, userID, dst).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return ErrConflict
	}
	if err := ensureParentDirsTx(ctx, tx, userID, vpath.Parent(dst)); err != nil {
		return err
	}

	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `
		UPDATE user_nodes SET logical_path = ?, name = ?, parent_path = ?, mtime = ?
		WHERE user_id = ? AND logical_path = ?`,
		dst, vpath.Base(dst), vpath.Parent(dst), now, userID, src,
	); err != nil {
		return err
	}

	if nodeType == NodeFolder {
		lo, hi := vpath.PrefixBounds(src)
		if _, err := tx.ExecContext(ctx, `
			UPDATE user_nodes
			SET logical_path = ? || SUBSTR(logical_path, LENGTH(?) + 1),
			    parent_path  = ? || SUBSTR(parent_path, LENGTH(?) + 1),
			    mtime        = ?
			WHERE user_id = ? AND logical_path >= ? AND logical_path < ?`,
			dst, src, dst, src, now, userID, lo, hi,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ArchiveAndDeleteNode 将文件或文件夹移入用户回收站（archive_batches.state=ArchiveStaged）。
// 文件停留在用户回收站期间仍持有底层物理文件引用（不扣减 ref_count），并继续占用用户存储配额；
// 直到用户从回收站删除/清空或保留期届满时才释放引用，引用归零后进入系统级回收站（FileArchive）。
func (db *DB) ArchiveAndDeleteNode(ctx context.Context, userID int64, userAccount, targetPath string, userRetentionDays int) (ArchiveBatch, error) {
	norm, err := vpath.Normalize(targetPath)
	if err != nil || norm == "/" {
		return ArchiveBatch{}, ErrNotFound
	}
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return ArchiveBatch{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var root UserNode
	root, err = scanUserNode(tx.QueryRowContext(ctx, `
		SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
		FROM user_nodes WHERE user_id = ? AND logical_path = ?`, userID, norm))
	if err != nil {
		return ArchiveBatch{}, err
	}

	var nodes []UserNode
	nodes = append(nodes, root)
	if root.NodeType == NodeFolder {
		lo, hi := vpath.PrefixBounds(norm)
		rows, err := tx.QueryContext(ctx, `
			SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
			FROM user_nodes
			WHERE user_id = ? AND logical_path >= ? AND logical_path < ?
			ORDER BY logical_path ASC`, userID, lo, hi)
		if err != nil {
			return ArchiveBatch{}, err
		}
		for rows.Next() {
			n, err := scanUserNode(rows)
			if err != nil {
				_ = rows.Close()
				return ArchiveBatch{}, err
			}
			nodes = append(nodes, n)
		}
		if rerr := rows.Err(); rerr != nil {
			_ = rows.Close()
			return ArchiveBatch{}, rerr
		}
		_ = rows.Close()
	}

	now := time.Now().Unix()
	purgeAt := now + int64(userRetentionDays)*86400
	if userRetentionDays <= 0 {
		purgeAt = now
	}
	var sizeTotal int64
	for _, n := range nodes {
		if n.NodeType == NodeFile {
			sizeTotal += n.SizePlain
		}
	}

	batch := ArchiveBatch{
		ID:          NewID("ar"),
		UserID:      userID,
		UserAccount: userAccount,
		RootName:    root.Name,
		RootPath:    root.LogicalPath,
		NodeType:    root.NodeType,
		SizeTotal:   sizeTotal,
		DeletedAt:   now,
		State:       ArchiveStaged,
		PurgeAt:     purgeAt,
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO archive_batches (id, user_id, user_account, root_name, root_path, node_type, size_total, deleted_at, state, purge_at, purged_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
		batch.ID, batch.UserID, batch.UserAccount, batch.RootName, batch.RootPath, batch.NodeType, batch.SizeTotal, batch.DeletedAt, batch.State, batch.PurgeAt,
	); err != nil {
		return ArchiveBatch{}, err
	}

	for _, n := range nodes {
		var cs any
		if n.NodeType == NodeFile {
			cs = n.FileChecksum
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO archive_nodes (batch_id, original_path, name, node_type, file_checksum, size_plain)
			VALUES (?, ?, ?, ?, ?, ?)`,
			batch.ID, n.LogicalPath, n.Name, n.NodeType, cs, n.SizePlain,
		); err != nil {
			return ArchiveBatch{}, err
		}
	}

	if root.NodeType == NodeFolder {
		lo, hi := vpath.PrefixBounds(norm)
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM user_nodes
			WHERE user_id = ? AND (logical_path = ? OR (logical_path >= ? AND logical_path < ?))`,
			userID, norm, lo, hi); err != nil {
			return ArchiveBatch{}, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_nodes WHERE user_id = ? AND logical_path = ?`, userID, norm); err != nil {
			return ArchiveBatch{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return ArchiveBatch{}, err
	}
	return batch, nil
}

func (db *DB) ListArchiveBatches(ctx context.Context, userID int64, state ArchiveState) ([]ArchiveBatch, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, user_id, user_account, root_name, root_path, node_type, size_total, deleted_at, state, purge_at, purged_at
		FROM archive_batches
		WHERE (? <= 0 OR user_id = ?) AND (? <= 0 OR state = ?)
		ORDER BY deleted_at DESC`, userID, userID, state, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArchiveBatch
	for rows.Next() {
		var b ArchiveBatch
		if err := rows.Scan(&b.ID, &b.UserID, &b.UserAccount, &b.RootName, &b.RootPath, &b.NodeType, &b.SizeTotal, &b.DeletedAt, &b.State, &b.PurgeAt, &b.PurgedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (db *DB) GetArchiveBatch(ctx context.Context, batchID string) (ArchiveBatch, error) {
	var b ArchiveBatch
	err := db.read.QueryRowContext(ctx, `
		SELECT id, user_id, user_account, root_name, root_path, node_type, size_total, deleted_at, state, purge_at, purged_at
		FROM archive_batches WHERE id = ?`, batchID,
	).Scan(&b.ID, &b.UserID, &b.UserAccount, &b.RootName, &b.RootPath, &b.NodeType, &b.SizeTotal, &b.DeletedAt, &b.State, &b.PurgeAt, &b.PurgedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ArchiveBatch{}, ErrNotFound
		}
		return ArchiveBatch{}, err
	}
	return b, nil
}

// RestoreArchiveBatch 仅允许批次所属用户将暂存中的回收站批次还原回原路径。
// 暂存期间物理文件引用计数未曾扣减，因此还原时不再重复递增 ref_count。
func (db *DB) RestoreArchiveBatch(ctx context.Context, userID int64, batchID string) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var ownerID int64
	var state ArchiveState
	if err := tx.QueryRowContext(ctx, `SELECT user_id, state FROM archive_batches WHERE id = ?`, batchID).Scan(&ownerID, &state); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if ownerID != userID {
		return ErrNotFound
	}
	if state != ArchiveStaged {
		return ErrConflict
	}

	rows, err := tx.QueryContext(ctx, `SELECT original_path, name, node_type, file_checksum, size_plain FROM archive_nodes WHERE batch_id = ? ORDER BY original_path ASC`, batchID)
	if err != nil {
		return err
	}
	type restoreNode struct {
		OriginalPath string
		Name         string
		NodeType     NodeType
		FileChecksum string
		SizePlain    int64
	}
	var items []restoreNode
	for rows.Next() {
		var it restoreNode
		var cs sql.NullString
		if err := rows.Scan(&it.OriginalPath, &it.Name, &it.NodeType, &cs, &it.SizePlain); err != nil {
			_ = rows.Close()
			return err
		}
		it.FileChecksum = cs.String
		items = append(items, it)
	}
	if rerr := rows.Err(); rerr != nil {
		_ = rows.Close()
		return rerr
	}
	_ = rows.Close()

	now := time.Now().Unix()
	for _, it := range items {
		if err := ensureParentDirsTx(ctx, tx, ownerID, vpath.Parent(it.OriginalPath)); err != nil {
			return err
		}
		if it.NodeType == NodeFile {
			var fStatus FileStatus
			if err := tx.QueryRowContext(ctx, `SELECT status FROM files WHERE checksum = ?`, it.FileChecksum).Scan(&fStatus); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return ErrNotFound
				}
				return err
			}
			if fStatus == FilePurged {
				return ErrConflict
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO user_nodes (user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ownerID, it.OriginalPath, NodeFile, it.FileChecksum, it.Name, vpath.Parent(it.OriginalPath), it.SizePlain, now, now,
			); err != nil {
				if isUniqueConstraint(err) {
					return ErrConflict
				}
				return err
			}
			if fStatus == FileArchive {
				if _, err := tx.ExecContext(ctx, `
					UPDATE files SET status = ?, archive_purge_at = 0, updated_at = ?
					WHERE checksum = ? AND status = ?`, FileNormal, now, it.FileChecksum, FileArchive); err != nil {
					return err
				}
			}
		} else {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO user_nodes (user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at)
				VALUES (?, ?, ?, NULL, ?, ?, 0, ?, ?)`,
				ownerID, it.OriginalPath, NodeFolder, it.Name, vpath.Parent(it.OriginalPath), now, now,
			); err != nil {
				if !isUniqueConstraint(err) {
					return err
				}
				var existingType NodeType
				if qerr := tx.QueryRowContext(ctx, `SELECT node_type FROM user_nodes WHERE user_id = ? AND logical_path = ?`, ownerID, it.OriginalPath).Scan(&existingType); qerr != nil {
					return qerr
				}
				if existingType != NodeFolder {
					return ErrConflict
				}
			}
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM archive_batches WHERE id = ?`, batchID); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearArchiveBatch 将当前用户回收站中的指定暂存批次清除（ArchiveDeleted），释放物理文件引用；
// 引用归零的物理文件正式进入系统级回收站（FileArchive）并开始系统自动清理倒计时。
func (db *DB) ClearArchiveBatch(ctx context.Context, userID int64, batchID string, systemPurgeDays int) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM archive_batches WHERE id = ? AND user_id = ? AND state = ?`,
		batchID, userID, ArchiveStaged,
	).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrNotFound
	}

	checksums, err := collectBatchFileChecksumsTx(ctx, tx, `
		SELECT file_checksum FROM archive_nodes
		WHERE batch_id = ? AND node_type = ? AND file_checksum IS NOT NULL AND file_checksum != ''`,
		batchID, NodeFile,
	)
	if err != nil {
		return err
	}

	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `
		UPDATE archive_batches SET state = ?, purged_at = ?
		WHERE id = ? AND user_id = ? AND state = ?`,
		ArchiveDeleted, now, batchID, userID, ArchiveStaged)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	for _, cs := range checksums {
		if err := decrFileRefTx(ctx, tx, cs, systemPurgeDays); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearAllArchiveBatches 清空当前用户回收站中的全部暂存批次，批量释放物理文件引用；
// 引用归零的物理文件进入系统级回收站（FileArchive）。
func (db *DB) ClearAllArchiveBatches(ctx context.Context, userID int64, systemPurgeDays int) (int64, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	checksums, err := collectBatchFileChecksumsTx(ctx, tx, `
		SELECT an.file_checksum
		FROM archive_nodes an
		JOIN archive_batches ab ON ab.id = an.batch_id
		WHERE ab.user_id = ? AND ab.state = ? AND an.node_type = ? AND an.file_checksum IS NOT NULL AND an.file_checksum != ''`,
		userID, ArchiveStaged, NodeFile,
	)
	if err != nil {
		return 0, err
	}

	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `
		UPDATE archive_batches SET state = ?, purged_at = ?
		WHERE user_id = ? AND state = ?`,
		ArchiveDeleted, now, userID, ArchiveStaged)
	if err != nil {
		return 0, err
	}
	cleared, _ := res.RowsAffected()
	for _, cs := range checksums {
		if err := decrFileRefTx(ctx, tx, cs, systemPurgeDays); err != nil {
			return 0, err
		}
	}
	return cleared, tx.Commit()
}

// PurgeExpiredArchiveBatches 将已超过用户回收站保留期的暂存批次移出用户回收站、释放引用（归零进入系统级回收站），
// 并物理清理陈旧的已清除批次记录（级联 archive_nodes）。
func (db *DB) PurgeExpiredArchiveBatches(ctx context.Context, now int64, systemPurgeDays int) (int64, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	checksums, err := collectBatchFileChecksumsTx(ctx, tx, `
		SELECT an.file_checksum
		FROM archive_nodes an
		JOIN archive_batches ab ON ab.id = an.batch_id
		WHERE ab.state = ? AND ab.purge_at > 0 AND ab.purge_at <= ?
			AND an.node_type = ? AND an.file_checksum IS NOT NULL AND an.file_checksum != ''`,
		ArchiveStaged, now, NodeFile,
	)
	if err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE archive_batches SET state = ?, purged_at = ?
		WHERE state = ? AND purge_at > 0 AND purge_at <= ?`,
		ArchiveDeleted, now, ArchiveStaged, now,
	); err != nil {
		return 0, err
	}
	for _, cs := range checksums {
		if err := decrFileRefTx(ctx, tx, cs, systemPurgeDays); err != nil {
			return 0, err
		}
	}

	res, err := tx.ExecContext(ctx, `
		DELETE FROM archive_batches WHERE state = ? AND purged_at > 0 AND purged_at <= ?`,
		ArchiveDeleted, now-7*86400,
	)
	if err != nil {
		return 0, err
	}
	deleted, _ := res.RowsAffected()
	return deleted, tx.Commit()
}

func collectBatchFileChecksumsTx(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var checksums []string
	for rows.Next() {
		var cs string
		if err := rows.Scan(&cs); err != nil {
			return nil, err
		}
		checksums = append(checksums, cs)
	}
	return checksums, rows.Err()
}

func ensureParentDirsTx(ctx context.Context, tx *sql.Tx, userID int64, parent string) error {
	if parent == "/" || parent == "" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(parent, "/"), "/")
	cur := ""
	now := time.Now().Unix()
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		par := cur
		if par == "" {
			par = "/"
		}
		cur = cur + "/" + seg
		var existingType int
		err := tx.QueryRowContext(ctx, `SELECT node_type FROM user_nodes WHERE user_id = ? AND logical_path = ?`, userID, cur).Scan(&existingType)
		if err == nil {
			if NodeType(existingType) != NodeFolder {
				return ErrConflict
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_nodes (user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at)
			VALUES (?, ?, ?, NULL, ?, ?, 0, ?, ?)`,
			userID, cur, NodeFolder, seg, par, now, now,
		); err != nil {
			return err
		}
	}
	return nil
}

func decrFileRefTx(ctx context.Context, tx *sql.Tx, checksum string, retentionDays int) error {
	now := time.Now().Unix()
	purgeAt := now + int64(retentionDays)*86400
	if retentionDays <= 0 {
		purgeAt = now
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE files
		SET ref_count = MAX(0, ref_count - 1),
			status = CASE WHEN ref_count - 1 <= 0 AND status = ? THEN ? ELSE status END,
			archive_purge_at = CASE WHEN ref_count - 1 <= 0 AND status = ? THEN ? ELSE archive_purge_at END,
			updated_at = ?
		WHERE checksum = ?`,
		FileNormal, FileArchive, FileNormal, purgeAt, now, checksum,
	)
	return err
}

// CountFilesAndUploadsByKEK 统计每个 KEK 密钥 ID 当前关联的未物理清理文件数与进行中上传任务数。
func (db *DB) CountFilesAndUploadsByKEK(ctx context.Context) (fileCounts map[int64]int64, uploadCounts map[int64]int64, err error) {
	fileCounts = make(map[int64]int64)
	uploadCounts = make(map[int64]int64)

	fRows, err := db.read.QueryContext(ctx, `
		SELECT kek_key_id, COUNT(1)
		FROM files
		WHERE status != ?
		GROUP BY kek_key_id`, FilePurged)
	if err != nil {
		return nil, nil, err
	}
	defer fRows.Close()
	for fRows.Next() {
		var kid int64
		var cnt int64
		if err := fRows.Scan(&kid, &cnt); err != nil {
			return nil, nil, err
		}
		fileCounts[kid] = cnt
	}
	if err := fRows.Err(); err != nil {
		return nil, nil, err
	}

	uRows, err := db.read.QueryContext(ctx, `
		SELECT kek_key_id, COUNT(1)
		FROM upload_tasks
		WHERE state IN ('receiving', 'finalizing')
		GROUP BY kek_key_id`)
	if err != nil {
		return nil, nil, err
	}
	defer uRows.Close()
	for uRows.Next() {
		var kid int64
		var cnt int64
		if err := uRows.Scan(&kid, &cnt); err != nil {
			return nil, nil, err
		}
		uploadCounts[kid] = cnt
	}
	if err := uRows.Err(); err != nil {
		return nil, nil, err
	}
	return fileCounts, uploadCounts, nil
}

// MaxKEKIDInUse 返回 files（含已物理清理记录）与 upload_tasks 中曾使用过的最大密钥 ID。
func (db *DB) MaxKEKIDInUse(ctx context.Context) (int64, error) {
	var maxFileID, maxUploadID int64
	if err := db.read.QueryRowContext(ctx, `SELECT COALESCE(MAX(kek_key_id), 0) FROM files`).Scan(&maxFileID); err != nil {
		return 0, err
	}
	if err := db.read.QueryRowContext(ctx, `SELECT COALESCE(MAX(kek_key_id), 0) FROM upload_tasks`).Scan(&maxUploadID); err != nil {
		return 0, err
	}
	if maxUploadID > maxFileID {
		return maxUploadID, nil
	}
	return maxFileID, nil
}
