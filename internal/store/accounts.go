package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// GroupQuota 表示用户组某项配额上限（-1 表示不限制）。
type GroupQuota struct {
	GroupName  string `json:"groupName"`
	Metric     string `json:"metric"`
	LimitBytes int64  `json:"limitBytes"`
}

// Session 表示登录会话行。
type Session struct {
	TokenHash  string
	UserID     int64
	IP         string
	UserAgent  string
	CreatedAt  int64
	LastSeenAt int64
	ExpiresAt  int64
}

// InviteCode 表示注册邀请码。
type InviteCode struct {
	ID        int64  `json:"id"`
	Code      string `json:"code"`
	GroupName string `json:"groupName"`
	MaxUses   int    `json:"maxUses"`
	UsedCount int    `json:"usedCount"`
	Status    int    `json:"status"`
	Note      string `json:"note"`
	CreatedBy int64  `json:"createdBy"`
	ExpiresAt int64  `json:"expiresAt"`
	CreatedAt int64  `json:"createdAt"`
}

// APIKey 表示程序化访问密钥（仅保存哈希）。
type APIKey struct {
	ID         string `json:"id"`
	UserID     int64  `json:"userId"`
	Name       string `json:"name"`
	KeyPrefix  string `json:"keyPrefix"`
	KeyHash    string `json:"-"`
	Scopes     string `json:"scopes"`
	Workspace  string `json:"workspace"`
	LastUsedAt int64  `json:"lastUsedAt"`
	ExpiresAt  int64  `json:"expiresAt"`
	CreatedAt  int64  `json:"createdAt"`
}

func scanUserGroup(sc rowScanner) (UserGroup, error) {
	var g UserGroup
	var defaultStorage sql.NullString
	err := sc.Scan(
		&g.Name, &g.DisplayName, &g.Permissions, &g.PermissionExt,
		&g.Priority, &defaultStorage, &g.CreatedAt, &g.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return UserGroup{}, ErrNotFound
		}
		return UserGroup{}, err
	}
	g.DefaultStorageID = defaultStorage.String
	return g, nil
}

func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.TrimSpace(s)
}

func (db *DB) ListUserGroups(ctx context.Context) ([]UserGroup, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT name, display_name, permissions, permission_ext, priority, default_storage_id, created_at, updated_at
		FROM user_groups
		ORDER BY priority ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserGroup
	for rows.Next() {
		g, err := scanUserGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (db *DB) GetUserGroup(ctx context.Context, name string) (UserGroup, error) {
	return scanUserGroup(db.read.QueryRowContext(ctx, `
		SELECT name, display_name, permissions, permission_ext, priority, default_storage_id, created_at, updated_at
		FROM user_groups WHERE name = ?`, name))
}

func (db *DB) UpsertUserGroup(ctx context.Context, g UserGroup) error {
	now := time.Now().Unix()
	if g.CreatedAt == 0 {
		g.CreatedAt = now
	}
	g.UpdatedAt = now
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO user_groups (name, display_name, permissions, permission_ext, priority, default_storage_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			display_name       = excluded.display_name,
			permissions        = excluded.permissions,
			permission_ext     = excluded.permission_ext,
			priority           = excluded.priority,
			default_storage_id = excluded.default_storage_id,
			updated_at         = excluded.updated_at`,
		g.Name, g.DisplayName, g.Permissions, g.PermissionExt, g.Priority, nullIfEmpty(g.DefaultStorageID), g.CreatedAt, g.UpdatedAt,
	)
	return err
}

func (db *DB) DeleteUserGroup(ctx context.Context, name string) error {
	var cnt int
	if err := db.read.QueryRowContext(ctx, `SELECT COUNT(1) FROM users WHERE group_name = ?`, name).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return ErrConflict
	}
	res, err := db.write.ExecContext(ctx, `DELETE FROM user_groups WHERE name = ?`, name)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) GetGroupQuotas(ctx context.Context, groupName string) (map[string]int64, error) {
	rows, err := db.read.QueryContext(ctx, `SELECT metric, limit_bytes FROM group_quotas WHERE group_name = ?`, groupName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int64)
	for rows.Next() {
		var metric string
		var limit int64
		if err := rows.Scan(&metric, &limit); err != nil {
			return nil, err
		}
		out[metric] = limit
	}
	return out, rows.Err()
}

func (db *DB) SetGroupQuotas(ctx context.Context, groupName string, quotas map[string]int64) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for metric, limit := range quotas {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO group_quotas (group_name, metric, limit_bytes)
			VALUES (?, ?, ?)
			ON CONFLICT(group_name, metric) DO UPDATE SET limit_bytes = excluded.limit_bytes`,
			groupName, metric, limit,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func scanUser(sc rowScanner) (User, error) {
	var u User
	err := sc.Scan(
		&u.ID, &u.Account, &u.DisplayName, &u.PasswordHash,
		&u.GroupName, &u.Status, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	return u, nil
}

func (db *DB) CountUsers(ctx context.Context) (int64, error) {
	var n int64
	err := db.read.QueryRowContext(ctx, `SELECT COUNT(1) FROM users`).Scan(&n)
	return n, err
}

func (db *DB) CreateUser(ctx context.Context, u User) (User, error) {
	now := time.Now().Unix()
	if u.CreatedAt == 0 {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	if u.GroupName == "" {
		u.GroupName = "normal"
	}
	res, err := db.write.ExecContext(ctx, `
		INSERT INTO users (account, display_name, password_hash, group_name, status, created_at, updated_at, last_login_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		u.Account, u.DisplayName, u.PasswordHash, u.GroupName, u.Status, u.CreatedAt, u.UpdatedAt, u.LastLoginAt,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return User{}, ErrConflict
		}
		return User{}, err
	}
	u.ID, _ = res.LastInsertId()
	return u, nil
}

func (db *DB) GetUserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(db.read.QueryRowContext(ctx, `
		SELECT id, account, display_name, password_hash, group_name, status, created_at, updated_at, last_login_at
		FROM users WHERE id = ?`, id))
}

func (db *DB) GetUserByAccount(ctx context.Context, account string) (User, error) {
	return scanUser(db.read.QueryRowContext(ctx, `
		SELECT id, account, display_name, password_hash, group_name, status, created_at, updated_at, last_login_at
		FROM users WHERE LOWER(account) = LOWER(?)`, strings.TrimSpace(account)))
}

func (db *DB) ListUsers(ctx context.Context, query string, limit, offset int) ([]User, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	like := "%" + strings.TrimSpace(query) + "%"
	var total int64
	if err := db.read.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM users WHERE (? = '%%' OR account LIKE ? OR display_name LIKE ?)`,
		like, like, like,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, account, display_name, password_hash, group_name, status, created_at, updated_at, last_login_at
		FROM users
		WHERE (? = '%%' OR account LIKE ? OR display_name LIKE ?)
		ORDER BY id DESC LIMIT ? OFFSET ?`,
		like, like, like, limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, rows.Err()
}

func (db *DB) UpdateUser(ctx context.Context, u User) error {
	u.UpdatedAt = time.Now().Unix()
	res, err := db.write.ExecContext(ctx, `
		UPDATE users SET display_name = ?, password_hash = ?, group_name = ?, status = ?, updated_at = ?, last_login_at = ?
		WHERE id = ?`,
		u.DisplayName, u.PasswordHash, u.GroupName, u.Status, u.UpdatedAt, u.LastLoginAt, u.ID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) CreateSession(ctx context.Context, s Session) error {
	now := time.Now().Unix()
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	if s.LastSeenAt == 0 {
		s.LastSeenAt = now
	}
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO sessions (token_hash, user_id, ip, user_agent, created_at, last_seen_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.TokenHash, s.UserID, s.IP, s.UserAgent, s.CreatedAt, s.LastSeenAt, s.ExpiresAt,
	)
	return err
}

func (db *DB) GetSession(ctx context.Context, tokenHash string) (Session, error) {
	var s Session
	err := db.read.QueryRowContext(ctx, `
		SELECT token_hash, user_id, ip, user_agent, created_at, last_seen_at, expires_at
		FROM sessions WHERE token_hash = ?`, tokenHash).Scan(
		&s.TokenHash, &s.UserID, &s.IP, &s.UserAgent, &s.CreatedAt, &s.LastSeenAt, &s.ExpiresAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, ErrNotFound
		}
		return Session{}, err
	}
	return s, nil
}

func (db *DB) TouchSession(ctx context.Context, tokenHash string, now int64) error {
	_, err := db.write.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`, now, tokenHash)
	return err
}

func (db *DB) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := db.write.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (db *DB) DeleteUserSessions(ctx context.Context, userID int64) error {
	_, err := db.write.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

func (db *DB) PurgeExpiredSessions(ctx context.Context, now int64) (int64, error) {
	res, err := db.write.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanInvite(sc rowScanner) (InviteCode, error) {
	var c InviteCode
	err := sc.Scan(&c.ID, &c.Code, &c.GroupName, &c.MaxUses, &c.UsedCount, &c.Status, &c.Note, &c.CreatedBy, &c.ExpiresAt, &c.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return InviteCode{}, ErrNotFound
		}
		return InviteCode{}, err
	}
	return c, nil
}

func (db *DB) CreateInviteCode(ctx context.Context, c InviteCode) (InviteCode, error) {
	if c.CreatedAt == 0 {
		c.CreatedAt = time.Now().Unix()
	}
	if c.GroupName == "" {
		c.GroupName = "normal"
	}
	res, err := db.write.ExecContext(ctx, `
		INSERT INTO invite_codes (code, group_name, max_uses, used_count, status, note, created_by, expires_at, created_at)
		VALUES (?, ?, ?, 0, ?, ?, ?, ?, ?)`,
		c.Code, c.GroupName, c.MaxUses, c.Status, c.Note, c.CreatedBy, c.ExpiresAt, c.CreatedAt,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return InviteCode{}, ErrConflict
		}
		return InviteCode{}, err
	}
	c.ID, _ = res.LastInsertId()
	return c, nil
}

func (db *DB) GetInviteByCode(ctx context.Context, code string) (InviteCode, error) {
	return scanInvite(db.read.QueryRowContext(ctx, `
		SELECT id, code, group_name, max_uses, used_count, status, note, created_by, expires_at, created_at
		FROM invite_codes WHERE code = ?`, code))
}

func (db *DB) ListInviteCodes(ctx context.Context) ([]InviteCode, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, code, group_name, max_uses, used_count, status, note, created_by, expires_at, created_at
		FROM invite_codes ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InviteCode
	for rows.Next() {
		c, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (db *DB) ConsumeInviteCode(ctx context.Context, inviteID, userID, now int64) error {
	tx, err := db.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `
		UPDATE invite_codes SET used_count = used_count + 1
		WHERE id = ? AND status = 1 AND (expires_at = 0 OR expires_at > ?) AND (max_uses <= 0 OR used_count < max_uses)`,
		inviteID, now,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO invite_uses (invite_id, user_id, used_at) VALUES (?, ?, ?)`, inviteID, userID, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) UpdateInviteStatus(ctx context.Context, id int64, status int) error {
	res, err := db.write.ExecContext(ctx, `UPDATE invite_codes SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) DeleteInviteCode(ctx context.Context, id int64) error {
	res, err := db.write.ExecContext(ctx, `DELETE FROM invite_codes WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanAPIKey(sc rowScanner) (APIKey, error) {
	var k APIKey
	err := sc.Scan(&k.ID, &k.UserID, &k.Name, &k.KeyPrefix, &k.KeyHash, &k.Scopes, &k.Workspace, &k.LastUsedAt, &k.ExpiresAt, &k.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return APIKey{}, ErrNotFound
		}
		return APIKey{}, err
	}
	return k, nil
}

func (db *DB) CreateAPIKey(ctx context.Context, k APIKey) (APIKey, error) {
	if k.ID == "" {
		k.ID = NewID("ak")
	}
	if k.CreatedAt == 0 {
		k.CreatedAt = time.Now().Unix()
	}
	if k.Workspace == "" {
		k.Workspace = "/"
	}
	_, err := db.write.ExecContext(ctx, `
		INSERT INTO api_keys (id, user_id, name, key_prefix, key_hash, scopes, workspace, last_used_at, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		k.ID, k.UserID, k.Name, k.KeyPrefix, k.KeyHash, k.Scopes, k.Workspace, k.ExpiresAt, k.CreatedAt,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return APIKey{}, ErrConflict
		}
		return APIKey{}, err
	}
	return k, nil
}

func (db *DB) GetAPIKeyByHash(ctx context.Context, keyHash string) (APIKey, error) {
	return scanAPIKey(db.read.QueryRowContext(ctx, `
		SELECT id, user_id, name, key_prefix, key_hash, scopes, workspace, last_used_at, expires_at, created_at
		FROM api_keys WHERE key_hash = ?`, keyHash))
}

func (db *DB) ListAPIKeysByUser(ctx context.Context, userID int64) ([]APIKey, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT id, user_id, name, key_prefix, key_hash, scopes, workspace, last_used_at, expires_at, created_at
		FROM api_keys WHERE user_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (db *DB) TouchAPIKey(ctx context.Context, id string, now int64) error {
	_, err := db.write.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, now, id)
	return err
}

func (db *DB) DeleteAPIKey(ctx context.Context, userID int64, id string) error {
	res, err := db.write.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
