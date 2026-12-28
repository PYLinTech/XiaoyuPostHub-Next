package store

import (
	"context"
	"database/sql"
	"time"
)

// ReserveObjectKey also accounts for records written by releases that predate reservations.
func (db *DB) ReserveObjectKey(ctx context.Context, storageID, key string) (bool, error) {
	result, err := db.write.ExecContext(ctx, `
		INSERT INTO reserved_object_keys (object_key)
		SELECT ? WHERE NOT EXISTS (SELECT 1 FROM files WHERE storage_id = ? AND object_key = ?)
		AND NOT EXISTS (SELECT 1 FROM upload_tasks WHERE storage_id = ? AND object_key = ?)
		AND NOT EXISTS (SELECT 1 FROM retired_object_keys WHERE storage_id = ? AND object_key = ?)
		ON CONFLICT DO NOTHING`, key, storageID, key, storageID, key, storageID, key)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (db *DB) RekeyCachedObject(ctx context.Context, job FileSyncJob, key string) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
		UPDATE files SET object_key = ? WHERE checksum = ? AND storage_id = ?
		AND object_key = ? AND sync_state = ? AND status IN (?, ?, ?)`,
		key, job.Checksum, job.StorageID, job.ObjectKey, FileSyncCached, FileNormal, FileDisabled, FileArchive)
	if err := requireObjectUpdate(result, err); err != nil {
		return err
	}
	result, err = tx.ExecContext(ctx, `
		UPDATE file_sync_jobs SET object_key = ? WHERE checksum = ? AND object_key = ?`,
		key, job.Checksum, job.ObjectKey)
	if err := requireObjectUpdate(result, err); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) RekeySingleUpload(ctx context.Context, id, oldKey, key string) error {
	result, err := db.write.ExecContext(ctx, `
		UPDATE upload_tasks SET object_key = ?
		WHERE id = ? AND state = 'receiving' AND chunk_total = 1 AND object_key = ?
		AND received_mask = zeroblob(length(received_mask))`, key, id, oldKey)
	return requireObjectUpdate(result, err)
}

func (db *DB) AbandonUploadObject(ctx context.Context, id, key string) error {
	_, err := db.write.ExecContext(ctx, `
		UPDATE upload_tasks SET object_key = '', upload_id = '' WHERE id = ? AND object_key = ?`, id, key)
	return err
}

func (db *DB) RekeyFinalizingUpload(ctx context.Context, id, oldKey, key string) error {
	result, err := db.write.ExecContext(ctx, `
		UPDATE upload_tasks SET object_key = ?
		WHERE id = ? AND state = 'finalizing' AND object_key = ?`, key, id, oldKey)
	return requireObjectUpdate(result, err)
}

const datedObjectKey = "[0-9][0-9][0-9][0-9]/[0-9][0-9]/[0-9][0-9]/*.xph"

func (db *DB) ListDatedObjects(ctx context.Context, after string, limit int) ([]File, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT `+fileSelectCols+` FROM files
		WHERE checksum > ? AND status IN (?, ?, ?) AND sync_state = ?
		AND object_key GLOB ? AND substr(object_key, 12) NOT GLOB '*/*'
		ORDER BY checksum LIMIT ?`, after, FileNormal, FileDisabled, FileArchive, FileSyncSynced, datedObjectKey, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

func (db *DB) SwitchDatedObject(ctx context.Context, src File, dst string, deleteAfter time.Time) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
		UPDATE files SET object_key = ?, updated_at = ?
		WHERE checksum = ? AND storage_id = ? AND object_key = ?
		AND status IN (?, ?, ?) AND sync_state = ?`, dst, time.Now().Unix(), src.Checksum,
		src.StorageID, src.ObjectKey, FileNormal, FileDisabled, FileArchive, FileSyncSynced)
	if err := requireObjectUpdate(result, err); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO retired_object_keys(storage_id, object_key, delete_after) VALUES (?, ?, ?)`,
		src.StorageID, src.ObjectKey, deleteAfter.Unix())
	if err != nil {
		return err
	}
	return tx.Commit()
}

type RetiredObject struct {
	StorageID string
	ObjectKey string
}

func (db *DB) ListRetiredObjects(ctx context.Context, now time.Time, limit int) ([]RetiredObject, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT storage_id, object_key FROM retired_object_keys AS retired
		WHERE delete_after <= ? AND NOT EXISTS (
			SELECT 1 FROM files WHERE storage_id = retired.storage_id AND object_key = retired.object_key AND status != ?
		)
		ORDER BY delete_after, storage_id, object_key LIMIT ?`, now.Unix(), FilePurged, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var objects []RetiredObject
	for rows.Next() {
		var object RetiredObject
		if err := rows.Scan(&object.StorageID, &object.ObjectKey); err != nil {
			return nil, err
		}
		objects = append(objects, object)
	}
	return objects, rows.Err()
}

func (db *DB) RemoveRetiredObject(ctx context.Context, object RetiredObject) error {
	_, err := db.write.ExecContext(ctx, `DELETE FROM retired_object_keys WHERE storage_id = ? AND object_key = ?`,
		object.StorageID, object.ObjectKey)
	return err
}

func requireObjectUpdate(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return ErrConflict
	}
	return err
}

func (db *DB) DeferRetiredObject(ctx context.Context, object RetiredObject, retryAt time.Time) error {
	_, err := db.write.ExecContext(ctx, `UPDATE retired_object_keys SET delete_after = ? WHERE storage_id = ? AND object_key = ?`,
		retryAt.Unix(), object.StorageID, object.ObjectKey)
	return err
}

func (db *DB) CountRetiredObjects(ctx context.Context) (int, error) {
	var count int
	err := db.read.QueryRowContext(ctx, `SELECT count(*) FROM retired_object_keys`).Scan(&count)
	return count, err
}
