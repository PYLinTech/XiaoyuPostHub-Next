package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Share struct {
	ID           string `json:"id"`
	UserID       int64  `json:"userId"`
	SharerName   string `json:"sharerName"`
	Kind         string `json:"kind"`
	RootPath     string `json:"rootPath"`
	Name         string `json:"name"`
	AccessMode   string `json:"accessMode"`
	PasswordHash string `json:"-"`
	MarkdownBody string `json:"markdownBody"`
	MaxViews     *int64 `json:"maxViews"`
	Views        int64  `json:"views"`
	MaxDownloads *int64 `json:"maxDownloads"`
	Downloads    int64  `json:"downloads"`
	Status       int    `json:"status"`
	ExpiresAt    *int64 `json:"expiresAt"`
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
}

type ShareAccess struct {
	ID         int64  `json:"id"`
	ShareID    string `json:"shareId"`
	Action     string `json:"action"`
	ActorType  string `json:"actorType"`
	ActorID    string `json:"actorId"`
	IP         string `json:"ip"`
	UserAgent  string `json:"userAgent"`
	TargetPath string `json:"targetPath"`
	Bytes      int64  `json:"bytes"`
	CreatedAt  int64  `json:"createdAt"`
}

type PickupCode struct {
	Code      string `json:"code"`
	ShareID   string `json:"shareId"`
	UserID    int64  `json:"userId"`
	MaxUses   *int64 `json:"maxUses"`
	Uses      int64  `json:"uses"`
	ExpiresAt *int64 `json:"expiresAt"`
	CreatedAt int64  `json:"createdAt"`
}

type DirectLink struct {
	ID                 string `json:"id"`
	Token              string `json:"token"`
	UserID             int64  `json:"userId"`
	LogicalPath        string `json:"logicalPath"`
	FileChecksum       string `json:"fileChecksum"`
	FileName           string `json:"fileName"`
	MimeType           string `json:"mimeType"`
	MaxDownloads       *int64 `json:"maxDownloads"`
	MaxBytesPerIPDaily *int64 `json:"maxBytesPerIpDaily"`
	Downloads          int64  `json:"downloads"`
	BytesServed        int64  `json:"bytesServed"`
	BytesServedMonth   int64  `json:"-"`
	Enabled            bool   `json:"enabled"`
	ExpiresAt          *int64 `json:"expiresAt"`
	CreatedAt          int64  `json:"createdAt"`
	UpdatedAt          int64  `json:"updatedAt"`
	SizePlain          int64  `json:"-"`
	TargetAvailable    bool   `json:"-"`
}

type DownloadTicket struct {
	ID            string       `json:"id"`
	FileChecksum  string       `json:"fileChecksum"`
	StorageID     string       `json:"storageId"`
	ActorType     ActorType    `json:"actorType"`
	ActorID       string       `json:"actorId"`
	OwnerUserID   int64        `json:"ownerUserId"`
	BillingUserID int64        `json:"billingUserId"`
	Purpose       Purpose      `json:"purpose"`
	Mode          DeliveryMode `json:"mode"`
	FileName      string       `json:"fileName"`
	MimeType      string       `json:"mimeType"`
	IPPrefix      string       `json:"ipPrefix"`
	ShareID       string       `json:"shareId,omitempty"`
	PickupCode    string       `json:"pickupCode,omitempty"`
	ReservedBytes int64        `json:"reservedBytes"`
	Settled       bool         `json:"settled"`
	Uses          int          `json:"uses"`
	MaxUses       int          `json:"maxUses"`
	ExpiresAt     int64        `json:"expiresAt"`
	CreatedAt     int64        `json:"createdAt"`
}

func scanShare(sc rowScanner) (Share, error) {
	var s Share
	var maxV, maxD, exp sql.NullInt64
	err := sc.Scan(
		&s.ID, &s.UserID, &s.SharerName, &s.Kind, &s.RootPath, &s.Name,
		&s.AccessMode, &s.PasswordHash, &s.MarkdownBody,
		&maxV, &s.Views, &maxD, &s.Downloads,
		&s.Status, &exp, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Share{}, ErrNotFound
		}
		return Share{}, err
	}
	s.MaxViews = fromNullInt64(maxV)
	s.MaxDownloads = fromNullInt64(maxD)
	s.ExpiresAt = fromNullInt64(exp)
	return s, nil
}

const shareCols = `
	id, user_id, sharer_name, kind, root_path, name,
	access_mode, password_hash, markdown_body,
	max_views, views, max_downloads, downloads,
	status, expires_at, created_at, updated_at`

func (db *DB) CreateShare(ctx context.Context, s Share) (Share, error) {
	now := time.Now().Unix()
	if s.ID == "" {
		s.ID = NewID("sh")
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO shares (`+shareCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 0, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.SharerName, s.Kind, s.RootPath, s.Name,
		s.AccessMode, s.PasswordHash, s.MarkdownBody,
		nullInt64Arg(s.MaxViews), nullInt64Arg(s.MaxDownloads), s.Status, nullInt64Arg(s.ExpiresAt), s.CreatedAt, s.UpdatedAt,
	)
	if err != nil {
		return Share{}, err
	}
	return s, nil
}

func (db *DB) GetShare(ctx context.Context, id string) (Share, error) {
	return scanShare(db.read.QueryRowContext(ctx, `SELECT `+shareCols+` FROM shares WHERE id = ?`, id))
}

func (db *DB) ListSharesByUser(ctx context.Context, userID int64) ([]Share, error) {
	rows, err := db.read.QueryContext(ctx, `SELECT `+shareCols+` FROM shares WHERE user_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Share
	for rows.Next() {
		s, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (db *DB) UpdateShare(ctx context.Context, s Share) error {
	s.UpdatedAt = time.Now().Unix()
	res, err := db.write.ExecContext(ctx, `
		UPDATE shares SET kind = ?, root_path = ?, name = ?, sharer_name = ?, access_mode = ?, password_hash = ?, markdown_body = ?,
			max_views = ?, max_downloads = ?, status = ?, expires_at = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`,
		s.Kind, s.RootPath, s.Name, s.SharerName, s.AccessMode, s.PasswordHash, s.MarkdownBody,
		nullInt64Arg(s.MaxViews), nullInt64Arg(s.MaxDownloads), s.Status, nullInt64Arg(s.ExpiresAt), s.UpdatedAt, s.ID, s.UserID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) DeleteShare(ctx context.Context, userID int64, id string) error {
	res, err := db.write.ExecContext(ctx, `DELETE FROM shares WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) TryIncrementShareViews(ctx context.Context, id string) error {
	res, err := db.write.ExecContext(ctx, `
		UPDATE shares SET views = views + 1
		WHERE id = ? AND (max_views IS NULL OR views < max_views)`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

func incrementShareDownloads(ctx context.Context, tx *sql.Tx, id string) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE shares SET downloads = downloads + 1
		WHERE id = ? AND (max_downloads IS NULL OR downloads < max_downloads)`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

func (db *DB) RecordShareAccess(ctx context.Context, a ShareAccess) error {
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().Unix()
	}
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO share_accesses (share_id, action, actor_type, actor_id, ip, user_agent, target_path, bytes, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ShareID, a.Action, a.ActorType, a.ActorID, a.IP, a.UserAgent, a.TargetPath, a.Bytes, a.CreatedAt,
	)
	return err
}

func (db *DB) ListShareAccesses(ctx context.Context, shareID string, limit int) ([]ShareAccess, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, share_id, action, actor_type, actor_id, ip, user_agent, target_path, bytes, created_at
		FROM share_accesses WHERE share_id = ? ORDER BY created_at DESC LIMIT ?`, shareID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShareAccess
	for rows.Next() {
		var a ShareAccess
		if err := rows.Scan(&a.ID, &a.ShareID, &a.Action, &a.ActorType, &a.ActorID, &a.IP, &a.UserAgent, &a.TargetPath, &a.Bytes, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (db *DB) CreatePickupCode(ctx context.Context, p PickupCode) error {
	if p.CreatedAt == 0 {
		p.CreatedAt = time.Now().Unix()
	}
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO pickup_codes (code, share_id, user_id, max_uses, uses, expires_at, created_at)
		VALUES (?, ?, ?, ?, 0, ?, ?)`,
		p.Code, p.ShareID, p.UserID, nullInt64Arg(p.MaxUses), nullInt64Arg(p.ExpiresAt), p.CreatedAt,
	)
	if err != nil && isUniqueConstraint(err) {
		return ErrConflict
	}
	return err
}

func scanPickupCode(sc rowScanner) (PickupCode, error) {
	var p PickupCode
	var maxU, exp sql.NullInt64
	if err := sc.Scan(&p.Code, &p.ShareID, &p.UserID, &maxU, &p.Uses, &exp, &p.CreatedAt); err != nil {
		return PickupCode{}, err
	}
	p.MaxUses = fromNullInt64(maxU)
	p.ExpiresAt = fromNullInt64(exp)
	return p, nil
}

func (db *DB) GetPickupCode(ctx context.Context, code string) (PickupCode, error) {
	p, err := scanPickupCode(db.read.QueryRowContext(ctx, `
		SELECT code, share_id, user_id, max_uses, uses, expires_at, created_at
		FROM pickup_codes WHERE code = ?`, code))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PickupCode{}, ErrNotFound
		}
		return PickupCode{}, err
	}
	return p, nil
}

func (db *DB) ListPickupCodesByShare(ctx context.Context, shareID string) ([]PickupCode, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT code, share_id, user_id, max_uses, uses, expires_at, created_at
		FROM pickup_codes WHERE share_id = ? ORDER BY created_at DESC`, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PickupCode
	for rows.Next() {
		p, err := scanPickupCode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (db *DB) ConsumePickupCode(ctx context.Context, code string, now int64) (PickupCode, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return PickupCode{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := incrementPickupCodeUses(ctx, tx, code, "", now); err != nil {
		return PickupCode{}, err
	}
	p, err := scanPickupCode(tx.QueryRowContext(ctx, `
		SELECT code, share_id, user_id, max_uses, uses, expires_at, created_at FROM pickup_codes WHERE code = ?`, code,
	))
	if err != nil {
		return PickupCode{}, err
	}
	return p, tx.Commit()
}

func incrementPickupCodeUses(ctx context.Context, tx *sql.Tx, code, shareID string, now int64) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE pickup_codes SET uses = uses + 1
		WHERE code = ? AND (? = '' OR share_id = ?)
		  AND (expires_at IS NULL OR expires_at > ?) AND (max_uses IS NULL OR uses < max_uses)`, code, shareID, shareID, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) DeletePickupCode(ctx context.Context, userID int64, code string) error {
	res, err := db.write.ExecContext(ctx, `DELETE FROM pickup_codes WHERE code = ? AND user_id = ?`, code, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanDirectLink(sc rowScanner) (DirectLink, error) {
	var d DirectLink
	var enabled int
	var maxD, maxIPBytes, exp sql.NullInt64
	err := sc.Scan(
		&d.ID, &d.Token, &d.UserID, &d.LogicalPath, &d.FileChecksum, &d.FileName,
		&d.MimeType, &maxD, &maxIPBytes, &d.Downloads, &d.BytesServed, &enabled, &exp, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return DirectLink{}, ErrNotFound
		}
		return DirectLink{}, err
	}
	d.MaxDownloads = fromNullInt64(maxD)
	d.MaxBytesPerIPDaily = fromNullInt64(maxIPBytes)
	d.ExpiresAt = fromNullInt64(exp)
	d.Enabled = enabled == 1
	return d, nil
}

func scanDirectLinkWithTarget(sc rowScanner) (DirectLink, error) {
	var d DirectLink
	var enabled, avail int
	var maxD, maxIPBytes, exp sql.NullInt64
	err := sc.Scan(
		&d.ID, &d.Token, &d.UserID, &d.LogicalPath, &d.FileChecksum, &d.FileName,
		&d.MimeType, &maxD, &maxIPBytes, &d.Downloads, &d.BytesServed, &enabled, &exp, &d.CreatedAt, &d.UpdatedAt,
		&d.SizePlain, &avail, &d.BytesServedMonth,
	)
	if err != nil {
		return DirectLink{}, err
	}
	d.MaxDownloads = fromNullInt64(maxD)
	d.MaxBytesPerIPDaily = fromNullInt64(maxIPBytes)
	d.ExpiresAt = fromNullInt64(exp)
	d.Enabled = enabled == 1
	d.TargetAvailable = avail == 1
	return d, nil
}

const directLinkCols = `
	id, token, user_id, logical_path, file_checksum, file_name,
	mime_type, max_downloads, max_bytes_per_ip_daily, downloads, bytes_served, enabled, expires_at, created_at, updated_at`

const directLinkJoinSelect = `
	SELECT dl.id, dl.token, dl.user_id, dl.logical_path, dl.file_checksum, dl.file_name,
		dl.mime_type, dl.max_downloads, dl.max_bytes_per_ip_daily, dl.downloads, dl.bytes_served, dl.enabled, dl.expires_at, dl.created_at, dl.updated_at,
		COALESCE(f.size_plain, 0),
		CASE WHEN f.status = ? AND un.node_type = ? AND un.file_checksum = dl.file_checksum THEN 1 ELSE 0 END,
		COALESCE(mu.bytes_served, 0)
	FROM direct_links dl
	LEFT JOIN files f ON f.checksum = dl.file_checksum
	LEFT JOIN user_nodes un ON un.user_id = dl.user_id AND un.logical_path = dl.logical_path
	LEFT JOIN direct_link_monthly_usage mu ON mu.direct_link_id = dl.id AND mu.month = ? `

func (db *DB) CreateDirectLink(ctx context.Context, d DirectLink) (DirectLink, error) {
	now := time.Now().Unix()
	if d.ID == "" {
		d.ID = NewID("dl")
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	if d.MimeType == "" {
		d.MimeType = "application/octet-stream"
	}
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO direct_links (`+directLinkCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, ?, ?)`,
		d.ID, d.Token, d.UserID, d.LogicalPath, d.FileChecksum, d.FileName,
		d.MimeType, nullInt64Arg(d.MaxDownloads), nullInt64Arg(d.MaxBytesPerIPDaily), boolToInt(d.Enabled), nullInt64Arg(d.ExpiresAt), d.CreatedAt, d.UpdatedAt,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return DirectLink{}, ErrConflict
		}
		return DirectLink{}, err
	}
	return d, nil
}

func (db *DB) GetDirectLinkByToken(ctx context.Context, token string) (DirectLink, error) {
	return scanDirectLink(db.read.QueryRowContext(ctx, `SELECT `+directLinkCols+` FROM direct_links WHERE token = ?`, token))
}

func (db *DB) GetDirectLinkByIDOrToken(ctx context.Context, userID int64, idOrToken string) (DirectLink, error) {
	return scanDirectLink(db.read.QueryRowContext(ctx, `SELECT `+directLinkCols+` FROM direct_links WHERE user_id = ? AND (id = ? OR token = ?)`, userID, idOrToken, idOrToken))
}

func (db *DB) ListDirectLinksByChecksums(ctx context.Context, userID int64, checksums []string) ([]DirectLink, error) {
	if len(checksums) == 0 {
		return nil, nil
	}
	monthPeriod := time.Now().UTC().Format("2006-01")
	placeholders := make([]string, len(checksums))
	args := make([]any, 0, len(checksums)+4)
	args = append(args, FileNormal, NodeFile, monthPeriod, userID)
	for i, cs := range checksums {
		placeholders[i] = "?"
		args = append(args, cs)
	}
	rows, err := db.read.QueryContext(ctx,
		directLinkJoinSelect+`WHERE dl.user_id = ? AND dl.file_checksum IN (`+strings.Join(placeholders, ",")+`) ORDER BY dl.created_at DESC`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DirectLink
	for rows.Next() {
		d, err := scanDirectLinkWithTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (db *DB) ListDirectLinksByUser(ctx context.Context, userID int64) ([]DirectLink, error) {
	monthPeriod := time.Now().UTC().Format("2006-01")
	rows, err := db.read.QueryContext(ctx,
		directLinkJoinSelect+`WHERE dl.user_id = ? ORDER BY dl.created_at DESC`,
		FileNormal, NodeFile, monthPeriod, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DirectLink
	for rows.Next() {
		d, err := scanDirectLinkWithTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (db *DB) GetDirectLinkMonthlyBytes(ctx context.Context, id, monthPeriod string) (int64, error) {
	var used int64
	err := db.read.QueryRowContext(ctx, `
		SELECT bytes_served FROM direct_link_monthly_usage WHERE direct_link_id = ? AND month = ?`,
		id, monthPeriod).Scan(&used)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return used, err
}

func (db *DB) UpdateDirectLink(ctx context.Context, d DirectLink) (DirectLink, error) {
	d.UpdatedAt = time.Now().Unix()
	if d.MimeType == "" {
		d.MimeType = "application/octet-stream"
	}
	res, err := db.write.ExecContext(ctx, `
		UPDATE direct_links SET logical_path = ?, file_checksum = ?, file_name = ?, mime_type = ?,
			enabled = ?, max_downloads = ?, max_bytes_per_ip_daily = ?, expires_at = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`,
		d.LogicalPath, d.FileChecksum, d.FileName, d.MimeType,
		boolToInt(d.Enabled), nullInt64Arg(d.MaxDownloads), nullInt64Arg(d.MaxBytesPerIPDaily), nullInt64Arg(d.ExpiresAt), d.UpdatedAt, d.ID, d.UserID,
	)
	if err != nil {
		return DirectLink{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return DirectLink{}, ErrNotFound
	}
	return d, nil
}

func (db *DB) TryIncrementDirectLinkDownloads(ctx context.Context, id string) error {
	res, err := db.write.ExecContext(ctx, `
		UPDATE direct_links SET downloads = downloads + 1, updated_at = ?
		WHERE id = ? AND (max_downloads IS NULL OR downloads < max_downloads)`, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

func (db *DB) DecrementDirectLinkDownloads(ctx context.Context, id string) error {
	_, err := db.write.ExecContext(ctx, `
		UPDATE direct_links SET downloads = CASE WHEN downloads > 0 THEN downloads - 1 ELSE 0 END WHERE id = ?`, id)
	return err
}

func (db *DB) AddDirectLinkBytesServed(ctx context.Context, id, monthPeriod string, deltaBytes int64) error {
	if deltaBytes <= 0 {
		return nil
	}
	now := time.Now().Unix()
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		UPDATE direct_links SET bytes_served = bytes_served + ?, updated_at = ?
		WHERE id = ?`, deltaBytes, now, id); err != nil {
		return err
	}
	if monthPeriod != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO direct_link_monthly_usage (direct_link_id, month, bytes_served, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(direct_link_id, month) DO UPDATE SET
				bytes_served = direct_link_monthly_usage.bytes_served + excluded.bytes_served,
				updated_at = excluded.updated_at`,
			id, monthPeriod, deltaBytes, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReserveDirectLinkIPQuotaTx 在单写事务内原子校验并扣减单条直链的单 IP 每日流量限额。
func (db *DB) ReserveDirectLinkIPQuotaTx(ctx context.Context, directLinkID, ipKey, day string, limit, size int64) error {
	if size <= 0 {
		return nil
	}
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var used int64
	err = tx.QueryRowContext(ctx, `
		SELECT used_bytes FROM direct_link_ip_usage WHERE direct_link_id = ? AND ip_key = ? AND day = ?`,
		directLinkID, ipKey, day).Scan(&used)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if used+size > limit {
		return fmt.Errorf("%w: 该直链单 IP 今日流量已达上限", ErrQuotaExceeded)
	}
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO direct_link_ip_usage (direct_link_id, ip_key, day, used_bytes, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(direct_link_id, ip_key, day) DO UPDATE SET
			used_bytes = direct_link_ip_usage.used_bytes + excluded.used_bytes,
			updated_at = excluded.updated_at`,
		directLinkID, ipKey, day, size, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) AddDirectLinkIPUsage(ctx context.Context, directLinkID, ipKey, day string, deltaBytes int64) error {
	if deltaBytes == 0 {
		return nil
	}
	now := time.Now().Unix()
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO direct_link_ip_usage (direct_link_id, ip_key, day, used_bytes, updated_at)
		VALUES (?, ?, ?, MAX(0, ?), ?)
		ON CONFLICT(direct_link_id, ip_key, day) DO UPDATE SET
			used_bytes = MAX(0, direct_link_ip_usage.used_bytes + ?),
			updated_at = excluded.updated_at`,
		directLinkID, ipKey, day, deltaBytes, now, deltaBytes)
	return err
}

func (db *DB) DeleteDirectLink(ctx context.Context, userID int64, id string) error {
	res, err := db.write.ExecContext(ctx, `DELETE FROM direct_links WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) CreateDownloadTicket(ctx context.Context, t DownloadTicket) (DownloadTicket, error) {
	t = downloadTicketDefaults(t)
	return t, insertDownloadTicket(ctx, db.write, t)
}

// IssueDownloadTicket 将票据、流量预占和本次下载占用的次数一起提交。
func (db *DB) IssueDownloadTicket(ctx context.Context, t DownloadTicket, dayLimit, monthLimit *int64) (DownloadTicket, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return DownloadTicket{}, err
	}
	defer func() { _ = tx.Rollback() }()

	t = downloadTicketDefaults(t)
	if t.Purpose == PurposeDownload && t.PickupCode != "" {
		if err := incrementPickupCodeUses(ctx, tx, t.PickupCode, t.ShareID, time.Now().Unix()); err != nil {
			return DownloadTicket{}, err
		}
	}
	if err := reserveDownloadTraffic(ctx, tx, t, dayLimit, monthLimit); err != nil {
		return DownloadTicket{}, err
	}
	if t.Purpose == PurposeDownload && t.ShareID != "" {
		if err := incrementShareDownloads(ctx, tx, t.ShareID); err != nil {
			return DownloadTicket{}, err
		}
	}
	if err := insertDownloadTicket(ctx, tx, t); err != nil {
		return DownloadTicket{}, err
	}
	if err := tx.Commit(); err != nil {
		return DownloadTicket{}, err
	}
	return t, nil
}

func downloadTicketDefaults(t DownloadTicket) DownloadTicket {
	if t.ID == "" {
		t.ID = NewID("tkt")
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = time.Now().Unix()
	}
	if t.MaxUses <= 0 {
		t.MaxUses = 128
	}
	return t
}

func insertDownloadTicket(ctx context.Context, exec interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, t DownloadTicket) error {
	_, err := exec.ExecContext(ctx, `
		INSERT INTO download_tickets (
			id, file_checksum, storage_id, actor_type, actor_id, owner_user_id, billing_user_id,
			purpose, mode, file_name, mime_type, ip_prefix, share_id, pickup_code, direct_link_id,
			reserved_bytes, settled, uses, max_uses, expires_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, ?)`,
		t.ID, t.FileChecksum, t.StorageID, string(t.ActorType), t.ActorID, t.OwnerUserID, t.BillingUserID,
		string(t.Purpose), string(t.Mode), t.FileName, t.MimeType, t.IPPrefix, t.ShareID, t.PickupCode, "",
		t.ReservedBytes, t.MaxUses, t.ExpiresAt, t.CreatedAt,
	)
	return err
}

const downloadTicketCols = `
	id, file_checksum, storage_id, actor_type, actor_id, owner_user_id, billing_user_id,
	purpose, mode, file_name, mime_type, ip_prefix, share_id, pickup_code,
	reserved_bytes, settled, uses, max_uses, expires_at, created_at`

func scanDownloadTicket(sc rowScanner) (DownloadTicket, error) {
	var t DownloadTicket
	var settled int
	err := sc.Scan(
		&t.ID, &t.FileChecksum, &t.StorageID, &t.ActorType, &t.ActorID, &t.OwnerUserID, &t.BillingUserID,
		&t.Purpose, &t.Mode, &t.FileName, &t.MimeType, &t.IPPrefix, &t.ShareID, &t.PickupCode,
		&t.ReservedBytes, &settled, &t.Uses, &t.MaxUses, &t.ExpiresAt, &t.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return DownloadTicket{}, ErrNotFound
		}
		return DownloadTicket{}, err
	}
	t.Settled = settled == 1
	return t, nil
}

func (db *DB) GetDownloadTicket(ctx context.Context, id string) (DownloadTicket, error) {
	return scanDownloadTicket(db.read.QueryRowContext(ctx, `SELECT `+downloadTicketCols+` FROM download_tickets WHERE id = ?`, id))
}

func (db *DB) consumeDownloadTicket(ctx context.Context, query, id string, now int64) (DownloadTicket, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return DownloadTicket{}, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, query, id, now)
	if err != nil {
		return DownloadTicket{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return DownloadTicket{}, ErrNotFound
	}
	t, err := scanDownloadTicket(tx.QueryRowContext(ctx, `SELECT `+downloadTicketCols+` FROM download_tickets WHERE id = ?`, id))
	if err != nil {
		return DownloadTicket{}, err
	}
	return t, tx.Commit()
}

func (db *DB) ConsumeDownloadTicketUse(ctx context.Context, id string, now int64) (DownloadTicket, error) {
	return db.consumeDownloadTicket(ctx, `
		UPDATE download_tickets SET uses = uses + 1
		WHERE id = ? AND expires_at > ? AND uses < max_uses`, id, now)
}

func (db *DB) ConsumeDownloadTicketRangeUse(ctx context.Context, id string, now int64) (DownloadTicket, error) {
	return db.consumeDownloadTicket(ctx, `
		UPDATE download_tickets SET uses = uses + 1
		WHERE id = ? AND expires_at > ? AND uses > 0 AND uses < max_uses + 256`, id, now)
}

func (db *DB) MarkTicketSettled(ctx context.Context, id string) (bool, error) {
	res, err := db.write.ExecContext(ctx, `UPDATE download_tickets SET settled = 1 WHERE id = ? AND settled = 0`, id)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

func refundExpiredTicketsTx(ctx context.Context, tx *sql.Tx, now int64, storageID string) (int64, error) {
	type refundRow struct {
		actorType     string
		actorID       string
		billingUserID int64
		reservedBytes int64
		createdAt     int64
	}
	whereClause := "expires_at <= ?"
	args := []any{now}
	if storageID != "" {
		whereClause = "storage_id = ? AND expires_at <= ?"
		args = []any{storageID, now}
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT actor_type, actor_id, billing_user_id, reserved_bytes, created_at
		FROM download_tickets
		WHERE settled = 0 AND uses = 0 AND reserved_bytes > 0 AND `+whereClause, args...)
	if err != nil {
		return 0, err
	}
	var refunds []refundRow
	for rows.Next() {
		var r refundRow
		if err := rows.Scan(&r.actorType, &r.actorID, &r.billingUserID, &r.reservedBytes, &r.createdAt); err != nil {
			_ = rows.Close()
			return 0, err
		}
		refunds = append(refunds, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	for _, r := range refunds {
		tType := r.actorType
		tID := r.actorID
		if r.billingUserID > 0 {
			tType = string(ActorUser)
			tID = strconv.FormatInt(r.billingUserID, 10)
		}
		ts := time.Unix(r.createdAt, 0).UTC()
		dayPeriod := ts.Format("2006-01-02")
		monPeriod := ts.Format("2006-01")
		for _, pair := range [2][2]string{{"traffic_daily", dayPeriod}, {"traffic_monthly", monPeriod}} {
			if _, err := tx.ExecContext(ctx, `
				UPDATE quota_counters
				SET used_bytes = MAX(0, used_bytes - ?), updated_at = ?
				WHERE actor_type = ? AND actor_id = ? AND metric = ? AND period = ?`,
				r.reservedBytes, now, tType, tID, pair[0], pair[1],
			); err != nil {
				return 0, err
			}
		}
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM download_tickets WHERE `+whereClause, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (db *DB) PurgeExpiredTickets(ctx context.Context, now int64) (int64, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	deleted, err := refundExpiredTicketsTx(ctx, tx, now, "")
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}
