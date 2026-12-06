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

// ArchiveNode 表示归档批次中的节点快照。
type ArchiveNode struct {
	ID           int64    `json:"id"`
	BatchID      string   `json:"batchId"`
	OriginalPath string   `json:"originalPath"`
	Name         string   `json:"name"`
	NodeType     NodeType `json:"nodeType"`
	FileChecksum string   `json:"checksum,omitempty"`
	SizePlain    int64    `json:"size"`
}

func scanFile(sc rowScanner) (File, error) {
	var f File
	err := sc.Scan(
		&f.Checksum, &f.StorageID, &f.ObjectKey, &f.SizePlain, &f.SizeWire,
		&f.EncAlgo, &f.EncChunkLog2, &f.EncNoncePrefix, &f.EncSalt,
		&f.DEKEnvelope, &f.KEKKeyID, &f.Status, &f.DisableReason, &f.DisabledBy, &f.DisabledAt,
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
	dek_envelope, kek_key_id, status, disable_reason, disabled_by, disabled_at,
	ref_count, archive_purge_at, created_by, created_at, updated_at`

func (db *DB) GetFile(ctx context.Context, checksum string) (File, error) {
	return scanFile(db.read.QueryRowContext(ctx, `SELECT `+fileSelectCols+` FROM files WHERE checksum = ?`, checksum))
}

func (db *DB) InsertFile(ctx context.Context, f File) error {
	now := time.Now().Unix()
	if f.CreatedAt == 0 {
		f.CreatedAt = now
	}
	f.UpdatedAt = now
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO files (`+fileSelectCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.Checksum, f.StorageID, f.ObjectKey, f.SizePlain, f.SizeWire,
		f.EncAlgo, f.EncChunkLog2, f.EncNoncePrefix, f.EncSalt,
		f.DEKEnvelope, f.KEKKeyID, f.Status, f.DisableReason, f.DisabledBy, f.DisabledAt,
		f.RefCount, f.ArchivePurgeAt, f.CreatedBy, f.CreatedAt, f.UpdatedAt,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return ErrConflict
		}
		return err
	}
	return nil
}

func (db *DB) ListFiles(ctx context.Context, storageID string, status int, query string, limit, offset int) ([]File, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	like := "%" + strings.TrimSpace(query) + "%"
	var total int64
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM files
		WHERE (? = '' OR storage_id = ?) AND (? < 0 OR status = ?) AND (? = '%%' OR checksum LIKE ? OR object_key LIKE ?)`,
		storageID, storageID, status, status, like, like, like,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+fileSelectCols+` FROM files
		WHERE (? = '' OR storage_id = ?) AND (? < 0 OR status = ?) AND (? = '%%' OR checksum LIKE ? OR object_key LIKE ?)
		ORDER BY created_at DESC LIMIT ? OFFSET ?`,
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

func (db *DB) UpdateFileStatus(ctx context.Context, checksum string, status FileStatus, reason string, by int64) error {
	now := time.Now().Unix()
	disabledAt := int64(0)
	if status == FileDisabled {
		disabledAt = now
	}
	res, err := db.write.ExecContext(ctx, `
		UPDATE files SET status = ?, disable_reason = ?, disabled_by = ?, disabled_at = ?, updated_at = ?
		WHERE checksum = ?`,
		status, reason, by, disabledAt, now, checksum,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) UpdateFileStorageLocation(ctx context.Context, checksum, storageID, objectKey string) error {
	now := time.Now().Unix()
	res, err := db.write.ExecContext(ctx, `
		UPDATE files SET storage_id = ?, object_key = ?, updated_at = ? WHERE checksum = ?`,
		storageID, objectKey, now, checksum,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) DeleteFileRow(ctx context.Context, checksum string) error {
	res, err := db.write.ExecContext(ctx, `DELETE FROM files WHERE checksum = ?`, checksum)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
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
		prefix := rootPath + "/%"
		rows, err = db.read.QueryContext(ctx, `
			SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
			FROM user_nodes WHERE user_id = ? AND (logical_path = ? OR logical_path LIKE ?)
			ORDER BY logical_path ASC`, userID, rootPath, prefix)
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

func (db *DB) UserStorageUsed(ctx context.Context, userID int64) (int64, error) {
	var total int64
	err := db.read.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(size_plain), 0) FROM user_nodes WHERE user_id = ? AND node_type = ?`,
		userID, NodeFile).Scan(&total)
	return total, err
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
		rows, err := tx.QueryContext(ctx, `SELECT logical_path FROM user_nodes WHERE user_id = ? AND logical_path LIKE ?`, userID, src+"/%")
		if err != nil {
			return err
		}
		var children []string
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				_ = rows.Close()
				return err
			}
			children = append(children, p)
		}
		_ = rows.Close()
		for _, oldChild := range children {
			newChild := dst + strings.TrimPrefix(oldChild, src)
			if _, err := tx.ExecContext(ctx, `
				UPDATE user_nodes SET logical_path = ?, parent_path = ?, mtime = ?
				WHERE user_id = ? AND logical_path = ?`,
				newChild, vpath.Parent(newChild), now, userID, oldChild,
			); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// ArchiveAndDeleteNode 将文件或文件夹移入归档批次，减少引用计数并在归零时置为 archive 状态。
func (db *DB) ArchiveAndDeleteNode(ctx context.Context, userID int64, userAccount, targetPath string, retentionDays int) (ArchiveBatch, error) {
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
		rows, err := tx.QueryContext(ctx, `
			SELECT user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at
			FROM user_nodes WHERE user_id = ? AND logical_path LIKE ? ORDER BY logical_path ASC`, userID, norm+"/%")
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
		_ = rows.Close()
	}

	now := time.Now().Unix()
	purgeAt := now + int64(retentionDays)*86400
	if retentionDays <= 0 {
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
			if err := decrFileRefTx(ctx, tx, n.FileChecksum, retentionDays); err != nil {
				return ArchiveBatch{}, err
			}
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
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_nodes WHERE user_id = ? AND (logical_path = ? OR logical_path LIKE ?)`, userID, norm, norm+"/%"); err != nil {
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

func (db *DB) RestoreArchiveBatch(ctx context.Context, userID int64, batchID string, allowAdmin bool) error {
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
	if !allowAdmin && ownerID != userID {
		return ErrNotFound
	}
	if state != ArchiveStaged {
		return ErrConflict
	}

	rows, err := tx.QueryContext(ctx, `SELECT original_path, name, node_type, file_checksum, size_plain FROM archive_nodes WHERE batch_id = ? ORDER BY original_path ASC`, batchID)
	if err != nil {
		return err
	}
	var items []ArchiveNode
	for rows.Next() {
		var it ArchiveNode
		var cs sql.NullString
		if err := rows.Scan(&it.OriginalPath, &it.Name, &it.NodeType, &cs, &it.SizePlain); err != nil {
			_ = rows.Close()
			return err
		}
		it.FileChecksum = cs.String
		items = append(items, it)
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
				return ErrNotFound
			}
			if fStatus == FilePurged {
				return ErrConflict
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO user_nodes (user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ownerID, it.OriginalPath, NodeFile, it.FileChecksum, it.Name, vpath.Parent(it.OriginalPath), it.SizePlain, now, now,
			); err != nil {
				return ErrConflict
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE files SET ref_count = ref_count + 1, status = CASE WHEN status = ? THEN ? ELSE status END, archive_purge_at = 0, updated_at = ?
				WHERE checksum = ?`, FileArchive, FileNormal, now, it.FileChecksum); err != nil {
				return err
			}
		} else {
			_, _ = tx.ExecContext(ctx, `
				INSERT OR IGNORE INTO user_nodes (user_id, logical_path, node_type, file_checksum, name, parent_path, size_plain, mtime, created_at)
				VALUES (?, ?, ?, NULL, ?, ?, 0, ?, ?)`,
				ownerID, it.OriginalPath, NodeFolder, it.Name, vpath.Parent(it.OriginalPath), now, now,
			)
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM archive_batches WHERE id = ?`, batchID); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) MarkArchiveBatchState(ctx context.Context, batchID string, state ArchiveState, now int64) error {
	res, err := db.write.ExecContext(ctx, `UPDATE archive_batches SET state = ?, purged_at = ? WHERE id = ?`, state, now, batchID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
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
