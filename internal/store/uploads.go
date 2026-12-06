package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	KEKKeyID         string                 `json:"-"`
	TargetParentPath string                 `json:"targetParentPath"`
	TargetName       string                 `json:"targetName"`
	ConflictAction   string                 `json:"conflictAction"`
	State            string                 `json:"state"`
	Error            string                 `json:"error,omitempty"`
	ExpiresAt        int64                  `json:"expiresAt"`
	CreatedAt        int64                  `json:"createdAt"`
	UpdatedAt        int64                  `json:"updatedAt"`
}

func scanUploadTask(sc rowScanner) (UploadTask, error) {
	var t UploadTask
	var partsJSON string
	err := sc.Scan(
		&t.ID, &t.UserID, &t.StorageID, &t.ObjectKey, &t.UploadID, &t.Checksum,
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
		_ = json.Unmarshal([]byte(partsJSON), &t.Parts)
	}
	return t, nil
}

const uploadSelectCols = `
	id, user_id, storage_id, object_key, upload_id, checksum,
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
	partsBytes, _ := json.Marshal(t.Parts)
	if len(t.Parts) == 0 {
		partsBytes = []byte("[]")
	}
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO upload_tasks (`+uploadSelectCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.UserID, t.StorageID, t.ObjectKey, t.UploadID, t.Checksum,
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
	partsBytes, _ := json.Marshal(t.Parts)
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

func (db *DB) ListExpiredUploadTasks(ctx context.Context, now int64, limit int) ([]UploadTask, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+uploadSelectCols+` FROM upload_tasks
		WHERE state IN ('receiving', 'error', 'cancelled') AND expires_at <= ?
		LIMIT ?`, now, limit)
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

func (db *DB) DeleteUploadTask(ctx context.Context, id string) error {
	_, err := db.write.ExecContext(ctx, `DELETE FROM upload_tasks WHERE id = ?`, id)
	return err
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
