package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

type MailDomain struct {
	Domain    string `json:"domain"`
	CreatedAt int64  `json:"createdAt"`
}

type GroupMailDomain struct {
	GroupName      string `json:"groupName"`
	Domain         string `json:"domain"`
	ReceiveEnabled bool   `json:"receiveEnabled"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
}

type MailAddress struct {
	Address   string `json:"address"`
	LocalPart string `json:"localPart"`
	Domain    string `json:"domain"`
	UserID    int64  `json:"userId"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type MailUnbindRequest struct {
	ID         int64  `json:"id"`
	Address    string `json:"address"`
	UserID     int64  `json:"userId"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	Note       string `json:"note"`
	ReviewedBy int64  `json:"reviewedBy"`
	CreatedAt  int64  `json:"createdAt"`
	ReviewedAt int64  `json:"reviewedAt"`
}

type MailMessage struct {
	ID              string `json:"id"`
	MessageID       string `json:"messageId"`
	FromName        string `json:"fromName"`
	FromAddress     string `json:"fromAddress"`
	Subject         string `json:"subject"`
	Snippet         string `json:"snippet"`
	SentAt          int64  `json:"sentAt"`
	CreatedAt       int64  `json:"createdAt"`
	ThreadRoot      string `json:"threadRoot"`
	InReplyTo       string `json:"inReplyTo"`
	SizePlain       int64  `json:"sizePlain"`
	AttachmentCount int    `json:"attachmentCount"`
	SPFResult       string `json:"spfResult"`
	DKIMResult      string `json:"dkimResult"`
	DMARCResult     string `json:"dmarcResult"`
	TLSUsed         bool   `json:"tlsUsed"`
	RemoteIP        string `json:"remoteIp"`
}

type MailInboundLog struct {
	ID          int64  `json:"id"`
	ConnID      string `json:"connId"`
	RemoteIP    string `json:"remoteIp"`
	Helo        string `json:"helo"`
	TLSUsed     bool   `json:"tlsUsed"`
	MailFrom    string `json:"mailFrom"`
	Recipients  string `json:"recipients"`
	Stage       string `json:"stage"`
	Code        int    `json:"code"`
	Outcome     string `json:"outcome"`
	SPFResult   string `json:"spfResult"`
	DKIMResult  string `json:"dkimResult"`
	DMARCResult string `json:"dmarcResult"`
	MessageID   string `json:"messageId"`
	Detail      string `json:"detail"`
	SizeBytes   int64  `json:"sizeBytes"`
	DurationMS  int64  `json:"durationMs"`
	CreatedAt   int64  `json:"createdAt"`
}

// SystemTrashedMail 表示已进入系统级邮件回收站等待彻底删除的邮件元数据。
type SystemTrashedMail struct {
	ID              string `json:"id"`
	MessageID       string `json:"messageId"`
	FromName        string `json:"fromName"`
	FromAddress     string `json:"fromAddress"`
	Recipients      string `json:"recipients"`
	Subject         string `json:"subject"`
	Snippet         string `json:"snippet"`
	SentAt          int64  `json:"sentAt"`
	SizePlain       int64  `json:"sizePlain"`
	AttachmentCount int    `json:"attachmentCount"`
	SystemDeletedAt int64  `json:"systemDeletedAt"`
	SystemPurgeAt   int64  `json:"systemPurgeAt"`
}

type MailRecipient struct {
	ID        int64  `json:"id"`
	MessageID string `json:"messageId"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	Seq       int    `json:"seq"`
}

type MailPart struct {
	ID           int64  `json:"id"`
	MessageID    string `json:"messageId"`
	Seq          int    `json:"seq"`
	Kind         string `json:"kind"`
	FileName     string `json:"fileName"`
	ContentType  string `json:"contentType"`
	ContentID    string `json:"contentId"`
	SizePlain    int64  `json:"sizePlain"`
	FileChecksum string `json:"fileChecksum"`
}

type MailboxItem struct {
	ID           int64       `json:"id"`
	MessageID    string      `json:"messageId"`
	UserID       int64       `json:"userId"`
	Role         string      `json:"role"`
	IsRead       bool        `json:"isRead"`
	IsStarred    bool        `json:"isStarred"`
	Status       string      `json:"status"`
	ChargedBytes int64       `json:"chargedBytes"`
	ArchivedAt   int64       `json:"archivedAt"`
	PurgeAt      int64       `json:"purgeAt"`
	CreatedAt    int64       `json:"createdAt"`
	Message      MailMessage `json:"message"`
}

func (db *DB) CreateMailDomain(ctx context.Context, domain string) error {
	domain = strings.ToLower(strings.TrimSpace(domain))
	_, err := db.write.ExecContext(ctx, `INSERT INTO mail_domains (domain, created_at) VALUES (?, ?)`, domain, time.Now().Unix())
	if err != nil && isUniqueConstraint(err) {
		return ErrConflict
	}
	return err
}

func (db *DB) ListMailDomains(ctx context.Context) ([]MailDomain, error) {
	rows, err := db.read.QueryContext(ctx, `SELECT domain, created_at FROM mail_domains ORDER BY domain ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailDomain
	for rows.Next() {
		var d MailDomain
		if err := rows.Scan(&d.Domain, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (db *DB) HasMailDomain(ctx context.Context, domain string) (bool, error) {
	var ok int
	err := db.read.QueryRowContext(ctx, `SELECT 1 FROM mail_domains WHERE domain = ? LIMIT 1`, strings.ToLower(strings.TrimSpace(domain))).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (db *DB) DeleteMailDomain(ctx context.Context, domain string) error {
	domain = strings.ToLower(strings.TrimSpace(domain))
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var cnt int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM mail_addresses WHERE domain = ?`, domain).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return ErrConflict
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM mail_domains WHERE domain = ?`, domain)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (db *DB) SetGroupMailDomain(ctx context.Context, groupName, domain string, receiveEnabled bool) error {
	now := time.Now().Unix()
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO group_mail_domains (group_name, domain, receive_enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(group_name, domain) DO UPDATE SET
			receive_enabled = excluded.receive_enabled,
			updated_at = excluded.updated_at`,
		groupName, strings.ToLower(strings.TrimSpace(domain)), boolToInt(receiveEnabled), now, now,
	)
	return err
}

func (db *DB) ListGroupMailDomains(ctx context.Context, groupName string) ([]GroupMailDomain, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT group_name, domain, receive_enabled, created_at, updated_at
		FROM group_mail_domains WHERE (? = '' OR group_name = ?) ORDER BY group_name ASC, domain ASC`, groupName, groupName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GroupMailDomain
	for rows.Next() {
		var item GroupMailDomain
		var en int
		if err := rows.Scan(&item.GroupName, &item.Domain, &en, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.ReceiveEnabled = en == 1
		out = append(out, item)
	}
	return out, rows.Err()
}

func (db *DB) BindMailAddress(ctx context.Context, userID int64, localPart, domain string) (MailAddress, error) {
	localPart = strings.ToLower(strings.TrimSpace(localPart))
	domain = strings.ToLower(strings.TrimSpace(domain))
	address := localPart + "@" + domain
	now := time.Now().Unix()
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO mail_addresses (address, local_part, domain, user_id, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'active', ?, ?)`, address, localPart, domain, userID, now, now)
	if err != nil {
		if isUniqueConstraint(err) {
			return MailAddress{}, ErrConflict
		}
		return MailAddress{}, err
	}
	return MailAddress{
		Address: address, LocalPart: localPart, Domain: domain, UserID: userID,
		Status: "active", CreatedAt: now, UpdatedAt: now,
	}, nil
}

func (db *DB) GetMailAddress(ctx context.Context, address string) (MailAddress, error) {
	var a MailAddress
	err := db.read.QueryRowContext(ctx, `
		SELECT address, local_part, domain, user_id, status, created_at, updated_at
		FROM mail_addresses WHERE address = ?`, strings.ToLower(strings.TrimSpace(address)),
	).Scan(&a.Address, &a.LocalPart, &a.Domain, &a.UserID, &a.Status, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MailAddress{}, ErrNotFound
		}
		return MailAddress{}, err
	}
	return a, nil
}

func (db *DB) ListMailAddressesByUser(ctx context.Context, userID int64) ([]MailAddress, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT address, local_part, domain, user_id, status, created_at, updated_at
		FROM mail_addresses WHERE (? <= 0 OR user_id = ?) ORDER BY created_at DESC`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailAddress
	for rows.Next() {
		var a MailAddress
		if err := rows.Scan(&a.Address, &a.LocalPart, &a.Domain, &a.UserID, &a.Status, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (db *DB) UpdateMailAddressStatus(ctx context.Context, address, status string) error {
	res, err := db.write.ExecContext(ctx, `
		UPDATE mail_addresses SET status = ?, updated_at = ? WHERE address = ?`,
		status, time.Now().Unix(), strings.ToLower(strings.TrimSpace(address)))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) DeleteMailAddress(ctx context.Context, address string) error {
	res, err := db.write.ExecContext(ctx, `DELETE FROM mail_addresses WHERE address = ?`, strings.ToLower(strings.TrimSpace(address)))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) HasPendingUnbindRequest(ctx context.Context, userID int64, address string) (bool, error) {
	var cnt int
	err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM mail_unbind_requests
		WHERE user_id = ? AND address = ? AND status = 'pending'`,
		userID, strings.ToLower(strings.TrimSpace(address)),
	).Scan(&cnt)
	return cnt > 0, err
}

func (db *DB) CreateUnbindRequest(ctx context.Context, userID int64, address, reason string) (MailUnbindRequest, error) {
	now := time.Now().Unix()
	address = strings.ToLower(strings.TrimSpace(address))
	res, err := db.write.ExecContext(ctx, `
		INSERT INTO mail_unbind_requests (address, user_id, status, reason, note, reviewed_by, created_at, reviewed_at)
		VALUES (?, ?, 'pending', ?, '', 0, ?, 0)`, address, userID, reason, now)
	if err != nil {
		return MailUnbindRequest{}, err
	}
	id, _ := res.LastInsertId()
	return MailUnbindRequest{ID: id, Address: address, UserID: userID, Status: "pending", Reason: reason, CreatedAt: now}, nil
}

func (db *DB) ListUnbindRequests(ctx context.Context, userID int64, status string) ([]MailUnbindRequest, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, address, user_id, status, reason, note, reviewed_by, created_at, reviewed_at
		FROM mail_unbind_requests
		WHERE (? <= 0 OR user_id = ?) AND (? = '' OR status = ?)
		ORDER BY id DESC`, userID, userID, status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailUnbindRequest
	for rows.Next() {
		var r MailUnbindRequest
		if err := rows.Scan(&r.ID, &r.Address, &r.UserID, &r.Status, &r.Reason, &r.Note, &r.ReviewedBy, &r.CreatedAt, &r.ReviewedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (db *DB) ReviewUnbindRequest(ctx context.Context, id int64, approve bool, reviewerID int64, note string) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var address, curStatus string
	if err := tx.QueryRowContext(ctx, `SELECT address, status FROM mail_unbind_requests WHERE id = ?`, id).Scan(&address, &curStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if curStatus != "pending" {
		return ErrConflict
	}
	nextStatus := "rejected"
	if approve {
		nextStatus = "approved"
	}
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `
		UPDATE mail_unbind_requests SET status = ?, note = ?, reviewed_by = ?, reviewed_at = ? WHERE id = ?`,
		nextStatus, note, reviewerID, now, id); err != nil {
		return err
	}
	if approve {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mail_addresses WHERE address = ?`, address); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// HasUserReceivedRFCMessageID 检查指定用户是否已投递过同一 RFC Message-ID，避免跨用户越权复投。
func (db *DB) HasUserReceivedRFCMessageID(ctx context.Context, userID int64, rfcMsgID string) (bool, error) {
	if strings.TrimSpace(rfcMsgID) == "" {
		return false, nil
	}
	var exists int
	err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM mailboxes mb
		JOIN mail_messages mm ON mm.id = mb.message_id
		WHERE mb.user_id = ? AND mm.message_id = ? AND mb.status != 'released'`,
		userID, rfcMsgID,
	).Scan(&exists)
	return exists > 0, err
}

// StoreInboundMailTx 在单事务内写入 mail_messages, mail_message_recipients, mail_parts 并投递 mailboxes；同时递增 files.ref_count。
func (db *DB) StoreInboundMailTx(ctx context.Context, msg MailMessage, recips []MailRecipient, parts []MailPart, userIDs []int64) (MailMessage, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return MailMessage{}, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	if msg.ID == "" {
		msg.ID = NewID("msg")
	}
	if msg.CreatedAt == 0 {
		msg.CreatedAt = now
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO mail_messages (id, message_id, from_name, from_address, subject, snippet, sent_at, created_at, thread_root, in_reply_to, size_plain, attachment_count, spf_result, dkim_result, dmarc_result, tls_used, remote_ip)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.ID, msg.MessageID, msg.FromName, msg.FromAddress, msg.Subject, msg.Snippet,
		msg.SentAt, msg.CreatedAt, msg.ThreadRoot, msg.InReplyTo, msg.SizePlain, msg.AttachmentCount,
		msg.SPFResult, msg.DKIMResult, msg.DMARCResult, boolToInt(msg.TLSUsed), msg.RemoteIP,
	); err != nil {
		return MailMessage{}, err
	}

	for _, r := range recips {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO mail_message_recipients (message_id, kind, name, address, seq)
			VALUES (?, ?, ?, ?, ?)`,
			msg.ID, r.Kind, r.Name, r.Address, r.Seq,
		); err != nil {
			return MailMessage{}, err
		}
	}

	for _, p := range parts {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO mail_parts (message_id, seq, kind, file_name, content_type, content_id, size_plain, file_checksum)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			msg.ID, p.Seq, p.Kind, p.FileName, p.ContentType, p.ContentID, p.SizePlain, p.FileChecksum,
		); err != nil {
			return MailMessage{}, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE files SET ref_count = ref_count + 1, status = CASE WHEN status = ? THEN ? ELSE status END, archive_purge_at = 0, updated_at = ?
			WHERE checksum = ?`, FileArchive, FileNormal, now, p.FileChecksum,
		); err != nil {
			return MailMessage{}, err
		}
	}

	seenUser := make(map[int64]bool, len(userIDs))
	for _, uid := range userIDs {
		if uid <= 0 || seenUser[uid] {
			continue
		}
		seenUser[uid] = true
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO mailboxes (message_id, user_id, role, is_read, is_starred, status, charged_bytes, archived_at, purge_at, created_at)
			VALUES (?, ?, 'inbox', 0, 0, 'normal', ?, 0, 0, ?)`,
			msg.ID, uid, msg.SizePlain, now,
		); err != nil {
			return MailMessage{}, err
		}
	}
	return msg, tx.Commit()
}

func (db *DB) UserMailStorageUsed(ctx context.Context, userID int64) (int64, error) {
	var total int64
	err := db.read.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(charged_bytes), 0) FROM mailboxes WHERE user_id = ? AND status IN ('normal', 'archived')`,
		userID).Scan(&total)
	return total, err
}

// UsersMailStorageUsed 批量聚合一组用户的邮箱已用空间，消除用户列表 N+1 查询。
func (db *DB) UsersMailStorageUsed(ctx context.Context, userIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(userIDs))
	args := make([]any, len(userIDs))
	for i, id := range userIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT user_id, COALESCE(SUM(charged_bytes), 0)
		FROM mailboxes WHERE status IN ('normal', 'archived') AND user_id IN (`+strings.Join(placeholders, ",")+`)
		GROUP BY user_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid, used int64
		if err := rows.Scan(&uid, &used); err != nil {
			return nil, err
		}
		out[uid] = used
	}
	return out, rows.Err()
}

func (db *DB) ListMailboxMessages(ctx context.Context, userID int64, status string, starredOnly, unreadOnly bool, address, query string, limit, offset int) ([]MailboxItem, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	addr := strings.ToLower(strings.TrimSpace(address))
	like := escapeLike(query)
	var total int64
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM mailboxes mb
		JOIN mail_messages mm ON mm.id = mb.message_id
		WHERE mb.user_id = ?
			AND (? = '' OR mb.status = ?)
			AND (? = 0 OR mb.is_starred = 1)
			AND (? = 0 OR mb.is_read = 0)
			AND (? = '' OR EXISTS (
				SELECT 1 FROM mail_message_recipients mr
				WHERE mr.message_id = mb.message_id AND LOWER(mr.address) = ?
			))
			AND (? = '' OR mm.subject LIKE ? ESCAPE '\' OR mm.from_address LIKE ? ESCAPE '\' OR mm.snippet LIKE ? ESCAPE '\')`,
		userID, status, status, boolToInt(starredOnly), boolToInt(unreadOnly), addr, addr, like, like, like, like,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT mb.id, mb.message_id, mb.user_id, mb.role, mb.is_read, mb.is_starred, mb.status, mb.charged_bytes, mb.archived_at, mb.purge_at, mb.created_at,
			mm.id, mm.message_id, mm.from_name, mm.from_address, mm.subject, mm.snippet, mm.sent_at, mm.created_at, mm.thread_root, mm.in_reply_to, mm.size_plain, mm.attachment_count, mm.spf_result, mm.dkim_result, mm.dmarc_result, mm.tls_used, mm.remote_ip
		FROM mailboxes mb
		JOIN mail_messages mm ON mm.id = mb.message_id
		WHERE mb.user_id = ?
			AND (? = '' OR mb.status = ?)
			AND (? = 0 OR mb.is_starred = 1)
			AND (? = 0 OR mb.is_read = 0)
			AND (? = '' OR EXISTS (
				SELECT 1 FROM mail_message_recipients mr
				WHERE mr.message_id = mb.message_id AND LOWER(mr.address) = ?
			))
			AND (? = '' OR mm.subject LIKE ? ESCAPE '\' OR mm.from_address LIKE ? ESCAPE '\' OR mm.snippet LIKE ? ESCAPE '\')
		ORDER BY mm.sent_at DESC, mb.id DESC
		LIMIT ? OFFSET ?`,
		userID, status, status, boolToInt(starredOnly), boolToInt(unreadOnly), addr, addr, like, like, like, like, limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []MailboxItem
	for rows.Next() {
		var it MailboxItem
		var isRead, isStar, tlsUsed int
		if err := rows.Scan(
			&it.ID, &it.MessageID, &it.UserID, &it.Role, &isRead, &isStar, &it.Status, &it.ChargedBytes, &it.ArchivedAt, &it.PurgeAt, &it.CreatedAt,
			&it.Message.ID, &it.Message.MessageID, &it.Message.FromName, &it.Message.FromAddress, &it.Message.Subject, &it.Message.Snippet,
			&it.Message.SentAt, &it.Message.CreatedAt, &it.Message.ThreadRoot, &it.Message.InReplyTo, &it.Message.SizePlain, &it.Message.AttachmentCount,
			&it.Message.SPFResult, &it.Message.DKIMResult, &it.Message.DMARCResult, &tlsUsed, &it.Message.RemoteIP,
		); err != nil {
			return nil, 0, err
		}
		it.IsRead = isRead == 1
		it.IsStarred = isStar == 1
		it.Message.TLSUsed = tlsUsed == 1
		out = append(out, it)
	}
	return out, total, rows.Err()
}

func (db *DB) GetMailboxDetail(ctx context.Context, userID int64, messageID string) (MailboxItem, []MailRecipient, []MailPart, error) {
	var it MailboxItem
	var isRead, isStar, tlsUsed int
	err := db.read.QueryRowContext(ctx, `
		SELECT mb.id, mb.message_id, mb.user_id, mb.role, mb.is_read, mb.is_starred, mb.status, mb.charged_bytes, mb.archived_at, mb.purge_at, mb.created_at,
			mm.id, mm.message_id, mm.from_name, mm.from_address, mm.subject, mm.snippet, mm.sent_at, mm.created_at, mm.thread_root, mm.in_reply_to, mm.size_plain, mm.attachment_count, mm.spf_result, mm.dkim_result, mm.dmarc_result, mm.tls_used, mm.remote_ip
		FROM mailboxes mb
		JOIN mail_messages mm ON mm.id = mb.message_id
		WHERE mb.user_id = ? AND mb.message_id = ? AND mb.status != 'released'`, userID, messageID,
	).Scan(
		&it.ID, &it.MessageID, &it.UserID, &it.Role, &isRead, &isStar, &it.Status, &it.ChargedBytes, &it.ArchivedAt, &it.PurgeAt, &it.CreatedAt,
		&it.Message.ID, &it.Message.MessageID, &it.Message.FromName, &it.Message.FromAddress, &it.Message.Subject, &it.Message.Snippet,
		&it.Message.SentAt, &it.Message.CreatedAt, &it.Message.ThreadRoot, &it.Message.InReplyTo, &it.Message.SizePlain, &it.Message.AttachmentCount,
		&it.Message.SPFResult, &it.Message.DKIMResult, &it.Message.DMARCResult, &tlsUsed, &it.Message.RemoteIP,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MailboxItem{}, nil, nil, ErrNotFound
		}
		return MailboxItem{}, nil, nil, err
	}
	it.IsRead = isRead == 1
	it.IsStarred = isStar == 1
	it.Message.TLSUsed = tlsUsed == 1

	rRows, err := db.read.QueryContext(ctx, `
		SELECT id, message_id, kind, name, address, seq FROM mail_message_recipients WHERE message_id = ? ORDER BY seq ASC`, messageID)
	if err != nil {
		return MailboxItem{}, nil, nil, err
	}
	defer rRows.Close()
	recips := make([]MailRecipient, 0)
	for rRows.Next() {
		var r MailRecipient
		if err := rRows.Scan(&r.ID, &r.MessageID, &r.Kind, &r.Name, &r.Address, &r.Seq); err != nil {
			return MailboxItem{}, nil, nil, err
		}
		recips = append(recips, r)
	}
	if err := rRows.Err(); err != nil {
		return MailboxItem{}, nil, nil, err
	}

	pRows, err := db.read.QueryContext(ctx, `
		SELECT id, message_id, seq, kind, file_name, content_type, content_id, size_plain, file_checksum
		FROM mail_parts WHERE message_id = ? ORDER BY seq ASC`, messageID)
	if err != nil {
		return MailboxItem{}, nil, nil, err
	}
	defer pRows.Close()
	parts := make([]MailPart, 0)
	for pRows.Next() {
		var p MailPart
		if err := pRows.Scan(&p.ID, &p.MessageID, &p.Seq, &p.Kind, &p.FileName, &p.ContentType, &p.ContentID, &p.SizePlain, &p.FileChecksum); err != nil {
			return MailboxItem{}, nil, nil, err
		}
		parts = append(parts, p)
	}
	return it, recips, parts, pRows.Err()
}

func (db *DB) GetMailPartForUser(ctx context.Context, userID int64, messageID string, partID int64) (MailPart, error) {
	var p MailPart
	err := db.read.QueryRowContext(ctx, `
		SELECT mp.id, mp.message_id, mp.seq, mp.kind, mp.file_name, mp.content_type, mp.content_id, mp.size_plain, mp.file_checksum
		FROM mail_parts mp
		JOIN mailboxes mb ON mb.message_id = mp.message_id
		WHERE mb.user_id = ? AND mp.message_id = ? AND mp.id = ? AND mb.status != 'released'`,
		userID, messageID, partID,
	).Scan(&p.ID, &p.MessageID, &p.Seq, &p.Kind, &p.FileName, &p.ContentType, &p.ContentID, &p.SizePlain, &p.FileChecksum)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MailPart{}, ErrNotFound
		}
		return MailPart{}, err
	}
	return p, nil
}

func (db *DB) UpdateMailboxFlags(ctx context.Context, userID int64, messageID string, isRead, isStarred *bool) error {
	if isRead != nil {
		res, err := db.write.ExecContext(ctx, `UPDATE mailboxes SET is_read = ? WHERE user_id = ? AND message_id = ? AND status != 'released'`, boolToInt(*isRead), userID, messageID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
	}
	if isStarred != nil {
		res, err := db.write.ExecContext(ctx, `UPDATE mailboxes SET is_starred = ? WHERE user_id = ? AND message_id = ? AND status != 'released'`, boolToInt(*isStarred), userID, messageID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
	}
	return nil
}

func (db *DB) UpdateMailboxStatus(ctx context.Context, userID int64, messageID, status string, purgeDays, systemPurgeDays int) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	var archivedAt, purgeAt int64
	if status == "archived" {
		archivedAt = now
		if purgeDays > 0 {
			purgeAt = now + int64(purgeDays)*86400
		} else {
			purgeAt = now
		}
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE mailboxes SET status = ?, archived_at = ?, purge_at = ?,
			charged_bytes = CASE WHEN ? = 'released' THEN 0 ELSE charged_bytes END
		WHERE user_id = ? AND message_id = ? AND status != 'released'`, status, archivedAt, purgeAt, status, userID, messageID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if status == "released" {
		if err := stageOrphanMailMessagesTx(ctx, tx, now, systemPurgeDays); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BatchUpdateArchivedMailboxes 对当前用户的已归档邮件执行批量操作（restore: 移回收件箱；release: 从用户归档删除并释放邮箱空间）。
func (db *DB) BatchUpdateArchivedMailboxes(ctx context.Context, userID int64, messageIDs []string, action string, systemPurgeDays int) (int64, error) {
	if len(messageIDs) == 0 {
		return 0, nil
	}
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	placeholders := make([]string, len(messageIDs))
	args := make([]any, 0, len(messageIDs)+1)
	args = append(args, userID)
	for i, id := range messageIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	inClause := strings.Join(placeholders, ",")

	var res sql.Result
	switch action {
	case "restore":
		res, err = tx.ExecContext(ctx, `
			UPDATE mailboxes SET status = 'normal', archived_at = 0, purge_at = 0
			WHERE user_id = ? AND status = 'archived' AND message_id IN (`+inClause+`)`, args...)
	case "release":
		res, err = tx.ExecContext(ctx, `
			UPDATE mailboxes SET status = 'released', archived_at = 0, purge_at = 0, charged_bytes = 0
			WHERE user_id = ? AND status = 'archived' AND message_id IN (`+inClause+`)`, args...)
	default:
		return 0, ErrConflict
	}
	if err != nil {
		return 0, err
	}
	updated, _ := res.RowsAffected()
	if action == "release" && updated > 0 {
		if err := stageOrphanMailMessagesTx(ctx, tx, time.Now().Unix(), systemPurgeDays); err != nil {
			return 0, err
		}
	}
	return updated, tx.Commit()
}

// ClearArchivedMailboxes 清空当前用户全部（或指定收信地址下）的已归档邮件，无其他收件人持有的邮件转入系统邮件回收站。
func (db *DB) ClearArchivedMailboxes(ctx context.Context, userID int64, address string, systemPurgeDays int) (int64, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	addr := strings.ToLower(strings.TrimSpace(address))
	res, err := tx.ExecContext(ctx, `
		UPDATE mailboxes SET status = 'released', archived_at = 0, purge_at = 0, charged_bytes = 0
		WHERE user_id = ? AND status = 'archived'
			AND (? = '' OR EXISTS (
				SELECT 1 FROM mail_message_recipients mr
				WHERE mr.message_id = mailboxes.message_id AND LOWER(mr.address) = ?
			))`, userID, addr, addr)
	if err != nil {
		return 0, err
	}
	cleared, _ := res.RowsAffected()
	if cleared > 0 {
		if err := stageOrphanMailMessagesTx(ctx, tx, time.Now().Unix(), systemPurgeDays); err != nil {
			return 0, err
		}
	}
	return cleared, tx.Commit()
}

// PurgeDueMailboxes 清理已到期的用户 archived 邮件记录，并将无剩余活跃收件人的邮件转入系统邮件回收站。
func (db *DB) PurgeDueMailboxes(ctx context.Context, now int64, systemPurgeDays int) (int64, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE mailboxes SET status = 'released', charged_bytes = 0
		WHERE status = 'archived' AND purge_at > 0 AND purge_at <= ?`, now)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()

	if err := stageOrphanMailMessagesTx(ctx, tx, now, systemPurgeDays); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// stageOrphanMailMessagesTx 将所有收件人均已释放（released）的活跃邮件转入系统邮件回收站，
// 期间保留 mail_messages / mail_parts 记录与 files.ref_count，直至管理员彻底删除或到期自动彻底删除。
func stageOrphanMailMessagesTx(ctx context.Context, tx *sql.Tx, now int64, systemPurgeDays int) error {
	purgeAt := now + int64(systemPurgeDays)*86400
	if systemPurgeDays <= 0 {
		purgeAt = now
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE mail_messages
		SET system_deleted_at = ?, system_purge_at = ?
		WHERE system_deleted_at = 0
			AND NOT EXISTS (
				SELECT 1 FROM mailboxes mb WHERE mb.message_id = mail_messages.id AND mb.status != 'released'
			)`, now, purgeAt)
	return err
}

// ListSystemTrashedMails 分页查询进入系统级邮件回收站的邮件及累计占用体积。
func (db *DB) ListSystemTrashedMails(ctx context.Context, query string, limit, offset int) ([]SystemTrashedMail, int64, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	like := escapeLike(query)
	var total, totalBytes int64
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1), COALESCE(SUM(mm.size_plain), 0)
		FROM mail_messages mm
		WHERE mm.system_deleted_at > 0
			AND (? = '' OR mm.subject LIKE ? ESCAPE '\' OR mm.from_address LIKE ? ESCAPE '\' OR mm.from_name LIKE ? ESCAPE '\' OR mm.snippet LIKE ? ESCAPE '\'
				OR EXISTS (SELECT 1 FROM mail_message_recipients mr WHERE mr.message_id = mm.id AND LOWER(mr.address) LIKE LOWER(?) ESCAPE '\'))`,
		like, like, like, like, like, like,
	).Scan(&total, &totalBytes); err != nil {
		return nil, 0, 0, err
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT mm.id, mm.message_id, mm.from_name, mm.from_address,
			COALESCE((SELECT GROUP_CONCAT(address, ', ') FROM mail_message_recipients mr WHERE mr.message_id = mm.id), ''),
			mm.subject, mm.snippet, mm.sent_at, mm.size_plain, mm.attachment_count, mm.system_deleted_at, mm.system_purge_at
		FROM mail_messages mm
		WHERE mm.system_deleted_at > 0
			AND (? = '' OR mm.subject LIKE ? ESCAPE '\' OR mm.from_address LIKE ? ESCAPE '\' OR mm.from_name LIKE ? ESCAPE '\' OR mm.snippet LIKE ? ESCAPE '\'
				OR EXISTS (SELECT 1 FROM mail_message_recipients mr WHERE mr.message_id = mm.id AND LOWER(mr.address) LIKE LOWER(?) ESCAPE '\'))
		ORDER BY mm.system_purge_at ASC, mm.system_deleted_at DESC
		LIMIT ? OFFSET ?`,
		like, like, like, like, like, like, limit, offset,
	)
	if err != nil {
		return nil, 0, 0, err
	}
	defer rows.Close()
	out := make([]SystemTrashedMail, 0)
	for rows.Next() {
		var it SystemTrashedMail
		if err := rows.Scan(
			&it.ID, &it.MessageID, &it.FromName, &it.FromAddress, &it.Recipients,
			&it.Subject, &it.Snippet, &it.SentAt, &it.SizePlain, &it.AttachmentCount,
			&it.SystemDeletedAt, &it.SystemPurgeAt,
		); err != nil {
			return nil, 0, 0, err
		}
		out = append(out, it)
	}
	return out, total, totalBytes, rows.Err()
}

// ListDueSystemTrashedMailIDs 返回系统邮件回收站中已到期、应自动彻底删除的邮件 ID 列表。
func (db *DB) ListDueSystemTrashedMailIDs(ctx context.Context, now int64, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT id FROM mail_messages
		WHERE system_deleted_at > 0 AND system_purge_at > 0 AND system_purge_at <= ?
		ORDER BY system_purge_at ASC, id ASC
		LIMIT ?`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListAllSystemTrashedMailIDs 返回当前系统邮件回收站中的邮件 ID 批次（供一键清空使用）。
func (db *DB) ListAllSystemTrashedMailIDs(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT id FROM mail_messages
		WHERE system_deleted_at > 0
		ORDER BY system_purge_at ASC, id ASC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// PurgeSystemTrashedMailMessage 在单事务内彻底删除一封处于系统回收站的邮件记录，
// 扣减关联 mail_parts 的 files.ref_count（归零立即置为到期 FileArchive），并返回涉及的校验和供调用方立即物理清理。
func (db *DB) PurgeSystemTrashedMailMessage(ctx context.Context, msgID string) (int64, []string, error) {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var sizePlain, sysDelAt int64
	if err := tx.QueryRowContext(ctx, `SELECT size_plain, system_deleted_at FROM mail_messages WHERE id = ?`, msgID).Scan(&sizePlain, &sysDelAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil, ErrNotFound
		}
		return 0, nil, err
	}
	if sysDelAt <= 0 {
		return 0, nil, ErrConflict
	}

	rows, err := tx.QueryContext(ctx, `SELECT file_checksum FROM mail_parts WHERE message_id = ?`, msgID)
	if err != nil {
		return 0, nil, err
	}
	var checksums []string
	for rows.Next() {
		var cs string
		if err := rows.Scan(&cs); err != nil {
			_ = rows.Close()
			return 0, nil, err
		}
		if cs != "" {
			checksums = append(checksums, cs)
		}
	}
	if rerr := rows.Err(); rerr != nil {
		_ = rows.Close()
		return 0, nil, rerr
	}
	_ = rows.Close()

	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_messages WHERE id = ? AND system_deleted_at > 0`, msgID); err != nil {
		return 0, nil, err
	}
	for _, cs := range checksums {
		if err := decrFileRefTx(ctx, tx, cs, 0); err != nil {
			return 0, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return sizePlain, checksums, nil
}

// InsertMailInboundLog 写入一条入站 SMTP 投递或拒信审计日志（忽略非关键写入错误由调用方兜底）。
func (db *DB) InsertMailInboundLog(ctx context.Context, entry MailInboundLog) error {
	now := entry.CreatedAt
	if now <= 0 {
		now = time.Now().Unix()
	}
	detail := entry.Detail
	if len(detail) > 512 {
		detail = detail[:512]
	}
	recips := entry.Recipients
	if len(recips) > 512 {
		recips = recips[:512]
	}
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO mail_inbound_logs (
			conn_id, remote_ip, helo, tls_used, mail_from, recipients, stage, code, outcome,
			spf_result, dkim_result, dmarc_result, message_id, detail, size_bytes, duration_ms, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ConnID, entry.RemoteIP, entry.Helo, boolToInt(entry.TLSUsed), entry.MailFrom, recips,
		entry.Stage, entry.Code, entry.Outcome, entry.SPFResult, entry.DKIMResult, entry.DMARCResult,
		entry.MessageID, detail, entry.SizeBytes, entry.DurationMS, now,
	)
	return err
}

// ListMailInboundLogs 分页查询入站 SMTP 投递与拒信日志（支持 outcome 与关键词过滤）。
func (db *DB) ListMailInboundLogs(ctx context.Context, outcome, query string, limit, offset int) ([]MailInboundLog, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	outcome = strings.TrimSpace(outcome)
	like := escapeLike(query)
	var total int64
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM mail_inbound_logs
		WHERE (? = '' OR outcome = ?)
			AND (? = '' OR remote_ip LIKE ? ESCAPE '\' OR mail_from LIKE ? ESCAPE '\' OR recipients LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`,
		outcome, outcome, like, like, like, like, like,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, conn_id, remote_ip, helo, tls_used, mail_from, recipients, stage, code, outcome,
			spf_result, dkim_result, dmarc_result, message_id, detail, size_bytes, duration_ms, created_at
		FROM mail_inbound_logs
		WHERE (? = '' OR outcome = ?)
			AND (? = '' OR remote_ip LIKE ? ESCAPE '\' OR mail_from LIKE ? ESCAPE '\' OR recipients LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')
		ORDER BY id DESC
		LIMIT ? OFFSET ?`,
		outcome, outcome, like, like, like, like, like, limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]MailInboundLog, 0)
	for rows.Next() {
		var item MailInboundLog
		var tlsInt int
		if err := rows.Scan(
			&item.ID, &item.ConnID, &item.RemoteIP, &item.Helo, &tlsInt, &item.MailFrom, &item.Recipients,
			&item.Stage, &item.Code, &item.Outcome, &item.SPFResult, &item.DKIMResult, &item.DMARCResult,
			&item.MessageID, &item.Detail, &item.SizeBytes, &item.DurationMS, &item.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		item.TLSUsed = tlsInt == 1
		out = append(out, item)
	}
	return out, total, rows.Err()
}

// PurgeOldMailInboundLogs 清理早于 cutoffUnix 的历史 SMTP 入站日志。
func (db *DB) PurgeOldMailInboundLogs(ctx context.Context, cutoffUnix int64) (int64, error) {
	res, err := db.write.ExecContext(ctx, `DELETE FROM mail_inbound_logs WHERE created_at < ?`, cutoffUnix)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
