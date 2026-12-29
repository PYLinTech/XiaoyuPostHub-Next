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

type Announcement struct {
	ID        int64   `json:"id"`
	Kind      string  `json:"kind"`
	Audience  string  `json:"audience"`
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	Pinned    bool    `json:"pinned"`
	Status    int     `json:"status"`
	CreatedBy int64   `json:"createdBy"`
	ExpiresAt *int64  `json:"expiresAt"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
	TargetIDs []int64 `json:"targetUserIds,omitempty"`
	IsRead    bool    `json:"isRead"`
}

type TrafficDaily struct {
	Day       string `json:"day"`
	ActorType string `json:"actorType"`
	Bytes     int64  `json:"bytes"`
	Requests  int64  `json:"requests"`
}

type TrafficLog struct {
	ID           int64  `json:"id"`
	ActorType    string `json:"actorType"`
	ActorID      string `json:"actorId"`
	OwnerUserID  int64  `json:"ownerUserId"`
	Purpose      string `json:"purpose"`
	Mode         string `json:"mode"`
	FileChecksum string `json:"fileChecksum"`
	Bytes        int64  `json:"bytes"`
	IP           string `json:"ip"`
	CreatedAt    int64  `json:"createdAt"`
}

type AuditLog struct {
	ID        int64  `json:"id"`
	ActorID   int64  `json:"actorId"`
	ActorName string `json:"actorName"`
	Action    string `json:"action"`
	Target    string `json:"target"`
	Detail    string `json:"detail"`
	IP        string `json:"ip"`
	CreatedAt int64  `json:"createdAt"`
}

type OverviewRuntime struct {
	StartedAt          int64  `json:"startedAt"`
	DBBytes            int64  `json:"dbBytes"`
	WALBytes           int64  `json:"walBytes"`
	SiteMode           string `json:"siteMode"`
	RegisterMode       string `json:"registerMode"`
	DirectLinkEnabled  bool   `json:"directLinkEnabled"`
	APIEnabled         bool   `json:"apiEnabled"`
	MailReceiveEnabled bool   `json:"mailReceiveEnabled"`
	GuestDownload      bool   `json:"guestDownload"`
	GuestPreview       bool   `json:"guestPreview"`
}

type OverviewStats struct {
	Users                 int64                       `json:"users"`
	ActiveUsers           int64                       `json:"activeUsers"`
	DisabledUsers         int64                       `json:"disabledUsers"`
	NewUsers7d            int64                       `json:"newUsers7d"`
	ActiveUsers7d         int64                       `json:"activeUsers7d"`
	Files                 int64                       `json:"files"`
	DisabledFiles         int64                       `json:"disabledFiles"`
	PlainBytes            int64                       `json:"plainBytes"`
	WireBytes             int64                       `json:"wireBytes"`
	ArchiveBatches        int64                       `json:"archiveBatches"`
	ArchiveBytes          int64                       `json:"archiveBytes"`
	Shares                int64                       `json:"shares"`
	ActiveShares          int64                       `json:"activeShares"`
	DirectLinks           int64                       `json:"directLinks"`
	ActiveDirectLinks     int64                       `json:"activeDirectLinks"`
	MailMessages          int64                       `json:"mailMessages"`
	Mail7d                int64                       `json:"mail7d"`
	PendingUnbindRequests int64                       `json:"pendingUnbindRequests"`
	ActiveInvites         int64                       `json:"activeInvites"`
	StorageUsed           map[string]StorageUsageStat `json:"storageUsed"`
	Runtime               *OverviewRuntime            `json:"runtime,omitempty"`
}

func (db *DB) CreateAnnouncement(ctx context.Context, a Announcement) (Announcement, error) {
	now := time.Now().Unix()
	if a.CreatedAt == 0 {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return Announcement{}, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO announcements (kind, audience, title, body, pinned, status, created_by, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.Kind, a.Audience, a.Title, a.Body, boolToInt(a.Pinned), a.Status, a.CreatedBy, nullInt64Arg(a.ExpiresAt), a.CreatedAt, a.UpdatedAt,
	)
	if err != nil {
		return Announcement{}, err
	}
	a.ID, _ = res.LastInsertId()
	for _, uid := range a.TargetIDs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO announcement_targets (announcement_id, user_id) VALUES (?, ?)`, a.ID, uid); err != nil {
			return Announcement{}, err
		}
	}
	return a, tx.Commit()
}

func (db *DB) ListAnnouncementsForUser(ctx context.Context, userID int64, includeDisabled bool) ([]Announcement, error) {
	now := time.Now().Unix()
	rows, err := db.read.QueryContext(ctx, `
		SELECT a.id, a.kind, a.audience, a.title, a.body, a.pinned, a.status, a.created_by, a.expires_at, a.created_at, a.updated_at,
			CASE WHEN ar.user_id IS NOT NULL THEN 1 ELSE 0 END AS is_read
		FROM announcements a
		LEFT JOIN announcement_reads ar ON ar.announcement_id = a.id AND ar.user_id = ?
		WHERE (? = 1 OR (a.status = 1 AND (a.expires_at IS NULL OR a.expires_at > ?)))
			AND (
				? = 1
				OR a.audience = 'all'
				OR (? > 0 AND (
					NOT EXISTS (SELECT 1 FROM announcement_targets t WHERE t.announcement_id = a.id)
					OR EXISTS (SELECT 1 FROM announcement_targets t WHERE t.announcement_id = a.id AND t.user_id = ?)
				))
			)
		ORDER BY a.pinned DESC, a.created_at DESC`,
		userID, boolToInt(includeDisabled), now, boolToInt(includeDisabled), userID, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Announcement
	for rows.Next() {
		var a Announcement
		var pinned, isRead int
		var exp sql.NullInt64
		if err := rows.Scan(&a.ID, &a.Kind, &a.Audience, &a.Title, &a.Body, &pinned, &a.Status, &a.CreatedBy, &exp, &a.CreatedAt, &a.UpdatedAt, &isRead); err != nil {
			return nil, err
		}
		a.Pinned = pinned == 1
		a.ExpiresAt = fromNullInt64(exp)
		a.IsRead = isRead == 1
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if includeDisabled && len(out) > 0 {
		placeholders := make([]string, len(out))
		idxByID := make(map[int64]int, len(out))
		args := make([]any, len(out))
		for i, a := range out {
			placeholders[i] = "?"
			idxByID[a.ID] = i
			args[i] = a.ID
		}
		tRows, terr := db.read.QueryContext(ctx, `
			SELECT announcement_id, user_id FROM announcement_targets
			WHERE announcement_id IN (`+strings.Join(placeholders, ",")+`) ORDER BY user_id ASC`, args...)
		if terr != nil {
			return nil, terr
		}
		defer tRows.Close()
		for tRows.Next() {
			var aid, uid int64
			if err := tRows.Scan(&aid, &uid); err != nil {
				return nil, err
			}
			if idx, ok := idxByID[aid]; ok {
				out[idx].TargetIDs = append(out[idx].TargetIDs, uid)
			}
		}
		if err := tRows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (db *DB) GetAnnouncementByID(ctx context.Context, id int64) (Announcement, error) {
	var a Announcement
	var pinned int
	var exp sql.NullInt64
	err := db.read.QueryRowContext(ctx, `
		SELECT id, kind, audience, title, body, pinned, status, created_by, expires_at, created_at, updated_at
		FROM announcements WHERE id = ?`, id,
	).Scan(&a.ID, &a.Kind, &a.Audience, &a.Title, &a.Body, &pinned, &a.Status, &a.CreatedBy, &exp, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Announcement{}, ErrNotFound
		}
		return Announcement{}, err
	}
	a.Pinned = pinned == 1
	a.ExpiresAt = fromNullInt64(exp)
	rows, err := db.read.QueryContext(ctx, `SELECT user_id FROM announcement_targets WHERE announcement_id = ? ORDER BY user_id ASC`, id)
	if err != nil {
		return Announcement{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid int64
		if err := rows.Scan(&uid); err != nil {
			return Announcement{}, err
		}
		a.TargetIDs = append(a.TargetIDs, uid)
	}
	if err := rows.Err(); err != nil {
		return Announcement{}, err
	}
	return a, nil
}

func (db *DB) UpdateAnnouncement(ctx context.Context, a Announcement) (Announcement, error) {
	a.UpdatedAt = time.Now().Unix()
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return Announcement{}, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE announcements SET kind = ?, audience = ?, title = ?, body = ?, pinned = ?, status = ?, expires_at = ?, updated_at = ?
		WHERE id = ?`,
		a.Kind, a.Audience, a.Title, a.Body, boolToInt(a.Pinned), a.Status, nullInt64Arg(a.ExpiresAt), a.UpdatedAt, a.ID,
	)
	if err != nil {
		return Announcement{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Announcement{}, ErrNotFound
	}
	if a.TargetIDs != nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM announcement_targets WHERE announcement_id = ?`, a.ID); err != nil {
			return Announcement{}, err
		}
		for _, uid := range a.TargetIDs {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO announcement_targets (announcement_id, user_id) VALUES (?, ?)`, a.ID, uid); err != nil {
				return Announcement{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return Announcement{}, err
	}
	return a, nil
}

func (db *DB) DeleteAnnouncement(ctx context.Context, id int64) error {
	res, err := db.write.ExecContext(ctx, `DELETE FROM announcements WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) MarkAnnouncementRead(ctx context.Context, announcementID, userID int64) error {
	_, err := db.write.ExecContext(ctx, `
		INSERT OR IGNORE INTO announcement_reads (announcement_id, user_id, read_at) VALUES (?, ?, ?)`,
		announcementID, userID, time.Now().Unix())
	return err
}

func (db *DB) AddQuotaUsage(ctx context.Context, actorType ActorType, actorID, metric, period string, deltaBytes int64) error {
	now := time.Now().Unix()
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO quota_counters (actor_type, actor_id, metric, period, used_bytes, updated_at)
		VALUES (?, ?, ?, ?, MAX(0, ?), ?)
		ON CONFLICT(actor_type, actor_id, metric, period) DO UPDATE SET
			used_bytes = MAX(0, quota_counters.used_bytes + ?),
			updated_at = excluded.updated_at`,
		string(actorType), actorID, metric, period, deltaBytes, now, deltaBytes,
	)
	return err
}

func (db *DB) GetQuotaUsage(ctx context.Context, actorType ActorType, actorID, metric, period string) (int64, error) {
	var used int64
	err := db.read.QueryRowContext(ctx, `
		SELECT used_bytes FROM quota_counters WHERE actor_type = ? AND actor_id = ? AND metric = ? AND period = ?`,
		string(actorType), actorID, metric, period).Scan(&used)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return used, err
}

// reserveDownloadTraffic 在票据事务内校验并预占日/月流量配额。
func reserveDownloadTraffic(ctx context.Context, tx *sql.Tx, ticket DownloadTicket, dayLimit, monthLimit *int64) error {
	size := ticket.ReservedBytes
	if size <= 0 {
		return nil
	}
	actorType, actorID := ticket.ActorType, ticket.ActorID
	if ticket.BillingUserID > 0 {
		actorType, actorID = ActorUser, strconv.FormatInt(ticket.BillingUserID, 10)
	}
	createdAt := time.Unix(ticket.CreatedAt, 0).UTC()
	dayPeriod := createdAt.Format("2006-01-02")
	monthPeriod := createdAt.Format("2006-01")

	queryUsed := func(metric, period string) (int64, error) {
		var used int64
		err := tx.QueryRowContext(ctx, `
			SELECT used_bytes FROM quota_counters WHERE actor_type = ? AND actor_id = ? AND metric = ? AND period = ?`,
			string(actorType), actorID, metric, period).Scan(&used)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return used, err
	}

	if dayLimit != nil {
		used, err := queryUsed("traffic_daily", dayPeriod)
		if err != nil {
			return err
		}
		if used+size > *dayLimit {
			return fmt.Errorf("%w: 今日下载/预览流量配额已用尽", ErrQuotaExceeded)
		}
	}
	if monthLimit != nil {
		used, err := queryUsed("traffic_monthly", monthPeriod)
		if err != nil {
			return err
		}
		if used+size > *monthLimit {
			return fmt.Errorf("%w: 本月下载/预览流量配额已用尽", ErrQuotaExceeded)
		}
	}

	for _, pair := range [2][2]string{{"traffic_daily", dayPeriod}, {"traffic_monthly", monthPeriod}} {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO quota_counters (actor_type, actor_id, metric, period, used_bytes, updated_at)
			VALUES (?, ?, ?, ?, MAX(0, ?), ?)
			ON CONFLICT(actor_type, actor_id, metric, period) DO UPDATE SET
				used_bytes = MAX(0, quota_counters.used_bytes + ?),
				updated_at = excluded.updated_at`,
			string(actorType), actorID, pair[0], pair[1], size, ticket.CreatedAt, size,
		); err != nil {
			return err
		}
	}
	return nil
}

// ReserveDirectTrafficMonthlyTx 在单写事务内原子校验并扣减用户的直链月流量配额（direct_traffic_monthly），
// 独立于常规下行流量与访客配额；monthLimit 为 nil 时仍记录实际用量以便用户查看本月消耗。
func (db *DB) ReserveDirectTrafficMonthlyTx(ctx context.Context, actorID, monthPeriod string, monthLimit *int64, size int64) error {
	if size <= 0 {
		return nil
	}
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if monthLimit != nil {
		var used int64
		err := tx.QueryRowContext(ctx, `
			SELECT used_bytes FROM quota_counters
			WHERE actor_type = ? AND actor_id = ? AND metric = 'direct_traffic_monthly' AND period = ?`,
			string(ActorUser), actorID, monthPeriod).Scan(&used)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if used+size > *monthLimit {
			return fmt.Errorf("%w: 本月直链流量配额已用尽", ErrQuotaExceeded)
		}
	}

	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO quota_counters (actor_type, actor_id, metric, period, used_bytes, updated_at)
		VALUES (?, ?, 'direct_traffic_monthly', ?, MAX(0, ?), ?)
		ON CONFLICT(actor_type, actor_id, metric, period) DO UPDATE SET
			used_bytes = MAX(0, quota_counters.used_bytes + ?),
			updated_at = excluded.updated_at`,
		string(ActorUser), actorID, monthPeriod, size, now, size,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) RecordTraffic(ctx context.Context, l TrafficLog) error {
	if l.CreatedAt == 0 {
		l.CreatedAt = time.Now().Unix()
	}
	day := time.Unix(l.CreatedAt, 0).UTC().Format("2006-01-02")
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO traffic_daily (day, actor_type, bytes, requests) VALUES (?, ?, ?, 1)
		ON CONFLICT(day, actor_type) DO UPDATE SET bytes = bytes + excluded.bytes, requests = requests + 1`,
		day, l.ActorType, l.Bytes,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO traffic_logs (actor_type, actor_id, owner_user_id, purpose, mode, file_checksum, bytes, ip, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ActorType, l.ActorID, l.OwnerUserID, l.Purpose, l.Mode, l.FileChecksum, l.Bytes, l.IP, l.CreatedAt,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) ListTrafficDaily(ctx context.Context, days int) ([]TrafficDaily, error) {
	if days <= 0 {
		days = 30
	}
	since := time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02")
	rows, err := db.read.QueryContext(ctx, `
		SELECT day, actor_type, bytes, requests FROM traffic_daily WHERE day >= ? ORDER BY day DESC, actor_type ASC`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrafficDaily
	for rows.Next() {
		var item TrafficDaily
		if err := rows.Scan(&item.Day, &item.ActorType, &item.Bytes, &item.Requests); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (db *DB) ListTrafficLogs(ctx context.Context, limit, offset int) ([]TrafficLog, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	var total int64
	if err := db.read.QueryRowContext(ctx, `SELECT COUNT(1) FROM traffic_logs`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, actor_type, actor_id, owner_user_id, purpose, mode, file_checksum, bytes, ip, created_at
		FROM traffic_logs ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []TrafficLog
	for rows.Next() {
		var l TrafficLog
		if err := rows.Scan(&l.ID, &l.ActorType, &l.ActorID, &l.OwnerUserID, &l.Purpose, &l.Mode, &l.FileChecksum, &l.Bytes, &l.IP, &l.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, l)
	}
	return out, total, rows.Err()
}

func (db *DB) WriteAuditLog(ctx context.Context, a AuditLog) {
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().Unix()
	}
	_, _ = db.write.ExecContext(ctx, `
		INSERT INTO audit_logs (actor_id, actor_name, action, target, detail, ip, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.ActorID, a.ActorName, a.Action, a.Target, a.Detail, a.IP, a.CreatedAt,
	)
}

func (db *DB) ListAuditLogs(ctx context.Context, action string, limit, offset int) ([]AuditLog, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	action = strings.TrimSpace(action)
	like := escapeLike(action)
	var total int64
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM audit_logs WHERE (? = '' OR LOWER(action) LIKE LOWER(?) ESCAPE '\')`,
		like, like,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, actor_id, actor_name, action, target, detail, ip, created_at
		FROM audit_logs WHERE (? = '' OR LOWER(action) LIKE LOWER(?) ESCAPE '\')
		ORDER BY id DESC LIMIT ? OFFSET ?`,
		like, like, limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []AuditLog
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(&a.ID, &a.ActorID, &a.ActorName, &a.Action, &a.Target, &a.Detail, &a.IP, &a.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

func (db *DB) GetOverviewStats(ctx context.Context) (OverviewStats, error) {
	var st OverviewStats
	now := time.Now().Unix()
	since7d := now - 7*86400
	if err := db.read.QueryRowContext(ctx, `
		SELECT
			COUNT(1),
			COALESCE(SUM(CASE WHEN status = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN last_login_at >= ? THEN 1 ELSE 0 END), 0)
		FROM users`, since7d, since7d).
		Scan(&st.Users, &st.ActiveUsers, &st.DisabledUsers, &st.NewUsers7d, &st.ActiveUsers7d); err != nil {
		return OverviewStats{}, err
	}
	if err := db.read.QueryRowContext(ctx, `
		SELECT
			COUNT(1),
			COALESCE(SUM(size_plain), 0),
			COALESCE(SUM(size_wire), 0),
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0)
		FROM files WHERE status != ?`, FileDisabled, FilePurged).
		Scan(&st.Files, &st.PlainBytes, &st.WireBytes, &st.DisabledFiles); err != nil {
		return OverviewStats{}, err
	}
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1), COALESCE(SUM(size_plain), 0) FROM files WHERE status = ?`, FileArchive).
		Scan(&st.ArchiveBatches, &st.ArchiveBytes); err != nil {
		return OverviewStats{}, err
	}
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1), COALESCE(SUM(CASE WHEN status = 1 AND (expires_at IS NULL OR expires_at > ?) THEN 1 ELSE 0 END), 0)
		FROM shares`, now).
		Scan(&st.Shares, &st.ActiveShares); err != nil {
		return OverviewStats{}, err
	}
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1), COALESCE(SUM(CASE WHEN enabled = 1 AND (expires_at IS NULL OR expires_at > ?) THEN 1 ELSE 0 END), 0)
		FROM direct_links`, now).
		Scan(&st.DirectLinks, &st.ActiveDirectLinks); err != nil {
		return OverviewStats{}, err
	}
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1), COALESCE(SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END), 0)
		FROM mail_messages WHERE system_deleted_at = 0`, since7d).
		Scan(&st.MailMessages, &st.Mail7d); err != nil {
		return OverviewStats{}, err
	}
	if err := db.read.QueryRowContext(ctx, `SELECT COUNT(1) FROM mail_unbind_requests WHERE status = 'pending'`).
		Scan(&st.PendingUnbindRequests); err != nil {
		return OverviewStats{}, err
	}
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM invite_codes
		WHERE status = 1 AND (expires_at IS NULL OR expires_at > ?) AND (max_uses IS NULL OR used_count < max_uses)`, now).
		Scan(&st.ActiveInvites); err != nil {
		return OverviewStats{}, err
	}
	used, err := StorageUsageMap(ctx, db)
	if err != nil {
		return OverviewStats{}, err
	}
	st.StorageUsed = used
	return st, nil
}
