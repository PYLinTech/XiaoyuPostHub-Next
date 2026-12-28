package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/bits"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
)

// UploadTask 表示分片加密上传任务（v2 单表直落）。
type UploadTask struct {
	ID               string                 `json:"id"`
	UserID           int64                  `json:"userId"`
	StorageID        string                 `json:"storageId"`
	ObjectKey        string                 `json:"objectKey"`
	UploadID         string                 `json:"uploadId,omitempty"`
	CacheDir         string                 `json:"cacheDir,omitempty"`
	Checksum         string                 `json:"checksum"`
	SizePlain        int64                  `json:"sizePlain"`
	SizeWire         int64                  `json:"sizeWire"`
	ChunkSize        int64                  `json:"chunkSize"`
	ChunkTotal       int                    `json:"chunkTotal"`
	ReceivedMask     []byte                 `json:"-"`
	Parts            []storage.UploadedPart `json:"parts,omitempty"`
	EncNoncePrefix   int64                  `json:"-"`
	EncSalt          []byte                 `json:"-"`
	DEKEnvelope      []byte                 `json:"-"`
	KEKKeyID         int64                  `json:"-"`
	TargetParentPath string                 `json:"targetParentPath"`
	TargetName       string                 `json:"targetName"`
	ConflictAction   string                 `json:"conflictAction"`
	State            string                 `json:"state"`
	Error            string                 `json:"error,omitempty"`
	ExpiresAt        int64                  `json:"expiresAt"`
	CreatedAt        int64                  `json:"createdAt"`
	UpdatedAt        int64                  `json:"updatedAt"`
}

const StoredPartsUploadID = "xph-stored-parts"

func (t UploadTask) HasStoredParts() bool {
	return t.UploadID == StoredPartsUploadID
}

func scanUploadTask(sc rowScanner) (UploadTask, error) {
	var t UploadTask
	var partsJSON string
	err := sc.Scan(
		&t.ID, &t.UserID, &t.StorageID, &t.ObjectKey, &t.UploadID, &t.CacheDir, &t.Checksum,
		&t.SizePlain, &t.SizeWire, &t.ChunkSize, &t.ChunkTotal, &t.ReceivedMask, &partsJSON,
		&t.EncNoncePrefix, &t.EncSalt, &t.DEKEnvelope, &t.KEKKeyID,
		&t.TargetParentPath, &t.TargetName, &t.ConflictAction, &t.State, &t.Error,
		&t.ExpiresAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return UploadTask{}, ErrNotFound
		}
		return UploadTask{}, err
	}
	if partsJSON != "" && partsJSON != "[]" {
		if err := json.Unmarshal([]byte(partsJSON), &t.Parts); err != nil {
			return UploadTask{}, err
		}
	}
	return t, nil
}

const uploadSelectCols = `
	id, user_id, storage_id, object_key, upload_id, cache_dir, checksum,
	size_plain, size_wire, chunk_size, chunk_total, received_mask, parts_json,
	enc_nonce_prefix, enc_salt, dek_envelope, kek_key_id,
	target_parent_path, target_name, conflict_action, state, error,
	expires_at, created_at, updated_at`

func (db *DB) CreateUploadTask(ctx context.Context, t UploadTask) (UploadTask, error) {
	now := time.Now().Unix()
	if t.ID == "" {
		t.ID = NewID("up")
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	if t.ConflictAction == "" {
		t.ConflictAction = "rename"
	}
	if t.State == "" {
		t.State = "receiving"
	}
	if t.ReceivedMask == nil {
		t.ReceivedMask = make([]byte, (t.ChunkTotal+7)/8)
	}
	partsBytes, err := json.Marshal(t.Parts)
	if err != nil {
		return UploadTask{}, err
	}
	if len(t.Parts) == 0 {
		partsBytes = []byte("[]")
	}
	_, err = db.write.ExecContext(ctx, `
		INSERT INTO upload_tasks (`+uploadSelectCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.UserID, t.StorageID, t.ObjectKey, t.UploadID, t.CacheDir, t.Checksum,
		t.SizePlain, t.SizeWire, t.ChunkSize, t.ChunkTotal, t.ReceivedMask, string(partsBytes),
		t.EncNoncePrefix, t.EncSalt, t.DEKEnvelope, t.KEKKeyID,
		t.TargetParentPath, t.TargetName, t.ConflictAction, t.State, t.Error,
		t.ExpiresAt, t.CreatedAt, t.UpdatedAt,
	)
	if err != nil {
		return UploadTask{}, err
	}
	return t, nil
}

func (db *DB) GetUploadTask(ctx context.Context, id string) (UploadTask, error) {
	return scanUploadTask(db.read.QueryRowContext(ctx, `SELECT `+uploadSelectCols+` FROM upload_tasks WHERE id = ?`, id))
}

// ClaimUploadTaskForFinalize 在单事务内校验归属并原子抢占处于 receiving 且未过期的上传任务，防止越权、并发重复提交或误删线上对象。
func (db *DB) ClaimUploadTaskForFinalize(ctx context.Context, id string, userID, now int64) (UploadTask, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return UploadTask{}, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := scanUploadTask(tx.QueryRowContext(ctx, `SELECT `+uploadSelectCols+` FROM upload_tasks WHERE id = ?`, id))
	if err != nil {
		return UploadTask{}, err
	}
	if t.UserID != userID {
		return UploadTask{}, ErrForbidden
	}
	if t.State != "receiving" || t.ExpiresAt <= now {
		return t, ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE upload_tasks SET state = 'finalizing', error = '', updated_at = ?
		WHERE id = ? AND state = 'receiving'`, now, id,
	); err != nil {
		return UploadTask{}, err
	}
	t.State = "finalizing"
	t.Error = ""
	t.UpdatedAt = now
	if err := tx.Commit(); err != nil {
		return UploadTask{}, err
	}
	return t, nil
}

// ClaimUploadTaskForCancel 在单事务内校验归属并原子抢占处于 receiving 的上传任务置为 cancelled，严禁取消已完成或正在落库的任务。
func (db *DB) ClaimUploadTaskForCancel(ctx context.Context, id string, userID int64, allowAdmin bool) (UploadTask, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return UploadTask{}, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := scanUploadTask(tx.QueryRowContext(ctx, `SELECT `+uploadSelectCols+` FROM upload_tasks WHERE id = ?`, id))
	if err != nil {
		return UploadTask{}, err
	}
	if !allowAdmin && t.UserID != userID {
		return UploadTask{}, ErrForbidden
	}
	if t.State != "receiving" {
		return UploadTask{}, ErrConflict
	}
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `
		UPDATE upload_tasks SET state = 'cancelled', error = 'user cancelled', updated_at = ?
		WHERE id = ? AND state = 'receiving'`, now, id,
	)
	if err != nil {
		return UploadTask{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return UploadTask{}, ErrConflict
	}
	t.State = "cancelled"
	t.Error = "user cancelled"
	t.UpdatedAt = now
	if err := tx.Commit(); err != nil {
		return UploadTask{}, err
	}
	return t, nil
}

func (db *DB) MarkUploadChunkReceived(ctx context.Context, id string, index int, part *storage.UploadedPart) (UploadTask, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return UploadTask{}, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := scanUploadTask(tx.QueryRowContext(ctx, `SELECT `+uploadSelectCols+` FROM upload_tasks WHERE id = ?`, id))
	if err != nil {
		return UploadTask{}, err
	}
	if t.State != "receiving" {
		return UploadTask{}, ErrConflict
	}
	if index < 0 || index >= t.ChunkTotal {
		return UploadTask{}, ErrConflict
	}
	byteIdx := index / 8
	bitMask := byte(1 << (index % 8))
	if byteIdx >= len(t.ReceivedMask) {
		grow := make([]byte, byteIdx+1)
		copy(grow, t.ReceivedMask)
		t.ReceivedMask = grow
	}
	t.ReceivedMask[byteIdx] |= bitMask
	if part != nil {
		replaced := false
		for i := range t.Parts {
			if t.Parts[i].PartNumber == part.PartNumber {
				if part.StagedKey != "" {
					return t, nil
				}
				t.Parts[i] = *part
				replaced = true
				break
			}
		}
		if !replaced {
			t.Parts = append(t.Parts, *part)
		}
	}
	t.UpdatedAt = time.Now().Unix()
	partsBytes, err := json.Marshal(t.Parts)
	if err != nil {
		return UploadTask{}, err
	}
	if len(t.Parts) == 0 {
		partsBytes = []byte("[]")
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE upload_tasks SET received_mask = ?, parts_json = ?, updated_at = ? WHERE id = ?`,
		t.ReceivedMask, string(partsBytes), t.UpdatedAt, id,
	); err != nil {
		return UploadTask{}, err
	}
	if err := tx.Commit(); err != nil {
		return UploadTask{}, err
	}
	return t, nil
}

func (db *DB) UpdateUploadTaskState(ctx context.Context, id, state, errMsg string) error {
	now := time.Now().Unix()
	res, err := db.write.ExecContext(ctx, `
		UPDATE upload_tasks SET state = ?, error = ?, updated_at = ? WHERE id = ?`,
		state, errMsg, now, id,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListExpiredUploadTasks 列出指定可用存储池下已过期的未完成上传任务（排除已被正式 files 表引用的对象）。
func (db *DB) ListExpiredUploadTasks(ctx context.Context, now int64, activeStorageIDs []string, limit int) ([]UploadTask, error) {
	if len(activeStorageIDs) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	placeholders := make([]string, len(activeStorageIDs))
	args := make([]any, 0, len(activeStorageIDs)+3)
	for i, sid := range activeStorageIDs {
		placeholders[i] = "?"
		args = append(args, sid)
	}
	args = append(args, now, now-1800, StoredPartsUploadID, now, limit)
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+uploadSelectCols+` FROM upload_tasks
		WHERE storage_id IN (`+strings.Join(placeholders, ",")+`)
		  AND (
		    (state IN ('receiving', 'error', 'cancelled') AND expires_at <= ?)
		    OR (state = 'finalizing' AND updated_at <= ?)
		    OR (state = 'done' AND upload_id = ? AND parts_json != '[]' AND expires_at <= ?)
		  )
		  AND NOT EXISTS (
		    SELECT 1 FROM files f WHERE f.storage_id = upload_tasks.storage_id AND f.object_key = upload_tasks.object_key
		  )
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UploadTask
	for rows.Next() {
		t, err := scanUploadTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ClaimExpiredUploadTask 在删除对象前原子校验任务尚未完成且没有任何 files 行引用该 (storage_id, object_key)。
func (db *DB) ClaimExpiredUploadTask(ctx context.Context, id string) (UploadTask, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return UploadTask{}, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := scanUploadTask(tx.QueryRowContext(ctx, `SELECT `+uploadSelectCols+` FROM upload_tasks WHERE id = ?`, id))
	if err != nil {
		return UploadTask{}, err
	}
	if t.State == "done" {
		if t.HasStoredParts() && len(t.Parts) != 0 && t.ExpiresAt <= time.Now().Unix() {
			return t, nil
		}
		return UploadTask{}, ErrConflict
	}
	var ref int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM files WHERE storage_id = ? AND object_key = ?`, t.StorageID, t.ObjectKey).Scan(&ref); err != nil {
		return UploadTask{}, err
	}
	if ref > 0 {
		return UploadTask{}, ErrConflict
	}
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `
		UPDATE upload_tasks SET state = 'error', error = 'expired', updated_at = ?
		WHERE id = ? AND state != 'done'`, now, id,
	)
	if err != nil {
		return UploadTask{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return UploadTask{}, ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return UploadTask{}, err
	}
	return t, nil
}

func (db *DB) DeleteUploadTask(ctx context.Context, id string) error {
	_, err := db.write.ExecContext(ctx, `DELETE FROM upload_tasks WHERE id = ?`, id)
	return err
}

func (db *DB) ClearStoredUploadParts(ctx context.Context, id string) error {
	_, err := db.write.ExecContext(ctx, `UPDATE upload_tasks SET parts_json = '[]' WHERE id = ? AND upload_id = ?`, id, StoredPartsUploadID)
	return err
}

// PurgeFinishedUploadTasks 分批清理已完成且更新时间早于 before 的上传任务行，避免无界膨胀及阻塞空存储池删除。
func (db *DB) PurgeFinishedUploadTasks(ctx context.Context, before int64, limit int) (int64, error) {
	if limit <= 0 {
		limit = 500
	}
	res, err := db.write.ExecContext(ctx, `
		DELETE FROM upload_tasks
		WHERE id IN (
			SELECT id FROM upload_tasks
			WHERE state = 'done' AND updated_at <= ?
			LIMIT ?
		)`, before, limit)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// HasAllChunks 检查上传位图是否已收齐全部 0..chunkTotal-1 分片。
func (t UploadTask) HasAllChunks() bool {
	for i := 0; i < t.ChunkTotal; i++ {
		byteIdx := i / 8
		if byteIdx >= len(t.ReceivedMask) || (t.ReceivedMask[byteIdx]&byte(1<<(i%8))) == 0 {
			return false
		}
	}
	return true
}

// MissingChunks 返回尚未收到的分片序号。
func (t UploadTask) MissingChunks() []int {
	var missing []int
	for i := 0; i < t.ChunkTotal; i++ {
		byteIdx := i / 8
		if byteIdx >= len(t.ReceivedMask) || (t.ReceivedMask[byteIdx]&byte(1<<(i%8))) == 0 {
			missing = append(missing, i)
		}
	}
	return missing
}

// ReceivedChunks 返回已经收到的分片序号。
func (t UploadTask) ReceivedChunks() []int {
	capHint := 0
	for _, b := range t.ReceivedMask {
		capHint += bits.OnesCount8(b)
	}
	if capHint > t.ChunkTotal {
		capHint = t.ChunkTotal
	}
	received := make([]int, 0, capHint)
	for i := 0; i < t.ChunkTotal; i++ {
		byteIdx := i / 8
		if byteIdx < len(t.ReceivedMask) && (t.ReceivedMask[byteIdx]&byte(1<<(i%8))) != 0 {
			received = append(received, i)
		}
	}
	return received
}

// ReceivedBytes 计算当前已接收分片的明文总字节数。
func (t UploadTask) ReceivedBytes() int64 {
	var sum int64
	for _, idx := range t.ReceivedChunks() {
		if idx == t.ChunkTotal-1 {
			rem := t.SizePlain - int64(idx)*t.ChunkSize
			if rem > 0 {
				sum += rem
			}
		} else {
			sum += t.ChunkSize
		}
	}
	return sum
}

// ListActiveUploadTasksByUser 返回当前用户处于 receiving/finalizing 状态的上传任务。
func (db *DB) ListActiveUploadTasksByUser(ctx context.Context, userID int64) ([]UploadTask, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+uploadSelectCols+` FROM upload_tasks
		WHERE user_id = ? AND state IN ('receiving', 'finalizing')
		ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UploadTask
	for rows.Next() {
		t, err := scanUploadTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
