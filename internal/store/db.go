package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

const (
	busyTimeoutMS = 5000
	maxReadConns  = 8
)

// DB 封装单写多读 SQLite 连接池（WAL + STRICT + 外键强约束）。
type DB struct {
	read  *sql.DB
	write *sql.DB
	path  string
}

// Open 打开或初始化数据库并应用 v2 Schema。
func Open(path string) (*DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("数据库路径不能为空")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." && !strings.HasPrefix(path, ":") {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("创建数据库目录失败: %w", err)
		}
	}

	writeDSN := "file:" + path +
		"?_pragma=busy_timeout(" + strconv.Itoa(busyTimeoutMS) + ")" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=temp_store(MEMORY)" +
		"&_pragma=cache_size(-65536)" +
		"&_pragma=mmap_size(268435456)" +
		"&_pragma=wal_autocheckpoint(1000)" +
		"&_pragma=auto_vacuum(2)"

	readDSN := "file:" + path +
		"?_pragma=busy_timeout(" + strconv.Itoa(busyTimeoutMS) + ")" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=temp_store(MEMORY)" +
		"&_pragma=cache_size(-65536)" +
		"&_pragma=mmap_size(268435456)" +
		"&_pragma=query_only(1)"

	write, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, fmt.Errorf("打开写连接池失败: %w", err)
	}
	write.SetMaxOpenConns(1)
	write.SetMaxIdleConns(1)
	write.SetConnMaxLifetime(0)

	read, err := sql.Open("sqlite", readDSN)
	if err != nil {
		_ = write.Close()
		return nil, fmt.Errorf("打开读连接池失败: %w", err)
	}
	read.SetMaxOpenConns(maxReadConns)
	read.SetMaxIdleConns(maxReadConns)
	read.SetConnMaxLifetime(0)

	db := &DB{read: read, write: write, path: path}
	if err := db.write.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("数据库不可用: %w", err)
	}
	if _, err := db.write.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("初始化数据库结构失败: %w", err)
	}
	if err := ensureSchemaUpgrades(context.Background(), db.write); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("升级数据库结构失败: %w", err)
	}
	return db, nil
}

func ensureSchemaUpgrades(ctx context.Context, writeDB *sql.DB) error {
	if err := ensureColumn(ctx, writeDB, "files", "sync_state",
		`ALTER TABLE files ADD COLUMN sync_state INTEGER NOT NULL DEFAULT 0 CHECK (sync_state IN (0, 1))`); err != nil {
		return err
	}
	if err := ensureColumn(ctx, writeDB, "upload_tasks", "cache_dir",
		`ALTER TABLE upload_tasks ADD COLUMN cache_dir TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := ensureColumn(ctx, writeDB, "mail_messages", "dkim_result",
		`ALTER TABLE mail_messages ADD COLUMN dkim_result TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := ensureColumn(ctx, writeDB, "mail_messages", "dmarc_result",
		`ALTER TABLE mail_messages ADD COLUMN dmarc_result TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := ensureColumn(ctx, writeDB, "mail_messages", "tls_used",
		`ALTER TABLE mail_messages ADD COLUMN tls_used INTEGER NOT NULL DEFAULT 0 CHECK (tls_used IN (0, 1))`); err != nil {
		return err
	}
	if err := ensureColumn(ctx, writeDB, "mail_messages", "remote_ip",
		`ALTER TABLE mail_messages ADD COLUMN remote_ip TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := ensureColumn(ctx, writeDB, "mail_messages", "system_deleted_at",
		`ALTER TABLE mail_messages ADD COLUMN system_deleted_at INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := ensureColumn(ctx, writeDB, "mail_messages", "system_purge_at",
		`ALTER TABLE mail_messages ADD COLUMN system_purge_at INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := ensureColumn(ctx, writeDB, "direct_links", "max_bytes_per_ip_daily",
		`ALTER TABLE direct_links ADD COLUMN max_bytes_per_ip_daily INTEGER DEFAULT NULL CHECK (max_bytes_per_ip_daily IS NULL OR max_bytes_per_ip_daily > 0)`); err != nil {
		return err
	}
	if err := ensureGroupQuotasDirectMetric(ctx, writeDB); err != nil {
		return err
	}
	if _, err := writeDB.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_mail_messages_sys_purge ON mail_messages(system_deleted_at, system_purge_at)`); err != nil {
		return err
	}
	if err := reconcileTwoTierArchiveRefs(ctx, writeDB); err != nil {
		return err
	}
	return nil
}

// ensureGroupQuotasDirectMetric 升级存量数据库的 group_quotas 表，允许 direct_traffic_monthly 配额项。
func ensureGroupQuotasDirectMetric(ctx context.Context, writeDB *sql.DB) error {
	var ddl string
	err := writeDB.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'group_quotas'`).Scan(&ddl)
	if err != nil {
		return err
	}
	if strings.Contains(ddl, "direct_traffic_monthly") {
		return nil
	}
	tx, err := writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE group_quotas_new (
			group_name  TEXT NOT NULL REFERENCES user_groups(name) ON DELETE CASCADE,
			metric      TEXT NOT NULL CHECK (metric IN ('storage', 'traffic_daily', 'traffic_monthly', 'direct_traffic_monthly', 'mail_storage')),
			limit_bytes INTEGER DEFAULT NULL CHECK (limit_bytes IS NULL OR limit_bytes >= 0),
			PRIMARY KEY (group_name, metric)
		) STRICT, WITHOUT ROWID`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO group_quotas_new (group_name, metric, limit_bytes)
		SELECT group_name, metric, limit_bytes FROM group_quotas`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE group_quotas`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE group_quotas_new RENAME TO group_quotas`); err != nil {
		return err
	}
	return tx.Commit()
}

// reconcileTwoTierArchiveRefs 是一次性数据迁移（PRAGMA user_version < 1）：
// 将历史版本中“移入用户回收站即扣减 ref_count”造成的引用计数校准为两级回收站语义
// （ref_count = user_nodes + 暂存态 archive_nodes + mail_parts）。
func reconcileTwoTierArchiveRefs(ctx context.Context, writeDB *sql.DB) error {
	var ver int
	if err := writeDB.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&ver); err != nil {
		return err
	}
	if ver >= 1 {
		return nil
	}

	tx, err := writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	defaultPurgeAt := now + 7*86400
	if _, err := tx.ExecContext(ctx, `
		UPDATE files
		SET ref_count = (
			(SELECT COUNT(1) FROM user_nodes un WHERE un.file_checksum = files.checksum)
			+ (SELECT COUNT(1) FROM archive_nodes an
			   JOIN archive_batches ab ON ab.id = an.batch_id
			   WHERE ab.state = ? AND an.node_type = ? AND an.file_checksum = files.checksum)
			+ (SELECT COUNT(1) FROM mail_parts mp WHERE mp.file_checksum = files.checksum)
		)
		WHERE status != ?`,
		ArchiveStaged, NodeFile, FilePurged,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE files
		SET status = ?, archive_purge_at = 0, updated_at = ?
		WHERE status = ? AND ref_count > 0`,
		FileNormal, now, FileArchive,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE files
		SET status = ?,
			archive_purge_at = CASE WHEN archive_purge_at > 0 THEN archive_purge_at ELSE ? END,
			updated_at = ?
		WHERE status = ? AND ref_count <= 0`,
		FileArchive, defaultPurgeAt, now, FileNormal,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA user_version = 1`); err != nil {
		return err
	}
	return tx.Commit()
}

func ensureColumn(ctx context.Context, writeDB *sql.DB, table, column, alterSQL string) error {
	rows, err := writeDB.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = writeDB.ExecContext(ctx, alterSQL)
	return err
}

// R 返回只读连接池。
func (d *DB) R() *sql.DB { return d.read }

// W 返回写连接池。
func (d *DB) W() *sql.DB { return d.write }

// Path 返回数据库文件路径。
func (d *DB) Path() string { return d.path }

// Close 关闭读写连接池。
func (d *DB) Close() error {
	var err1, err2 error
	if d.read != nil {
		err1 = d.read.Close()
	}
	if d.write != nil {
		err2 = d.write.Close()
	}
	if err2 != nil {
		return err2
	}
	return err1
}

// CheckpointWAL 执行 WAL 落盘检查点。
func (d *DB) CheckpointWAL(ctx context.Context, truncate bool) error {
	mode := "PASSIVE"
	if truncate {
		mode = "TRUNCATE"
	}
	_, err := d.write.ExecContext(ctx, "PRAGMA wal_checkpoint("+mode+")")
	return err
}

// IntegrityCheck 执行 SQLite 完整性检查，返回检查结果行（正常为 ["ok"]）。
func (d *DB) IntegrityCheck(ctx context.Context) ([]string, error) {
	rows, err := d.read.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Optimize 执行 PRAGMA optimize 与增量/全量空间回收。
func (d *DB) Optimize(ctx context.Context, vacuum bool) error {
	if vacuum {
		if _, err := d.write.ExecContext(ctx, "VACUUM"); err != nil {
			return err
		}
	} else {
		if _, err := d.write.ExecContext(ctx, "PRAGMA incremental_vacuum"); err != nil {
			return err
		}
	}
	if _, err := d.write.ExecContext(ctx, "PRAGMA optimize"); err != nil {
		return err
	}
	return nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// escapeLike 对用户输入做 LIKE 通配符转义（配合 ESCAPE '\'）。
func escapeLike(q string) string {
	trimmed := strings.TrimSpace(q)
	if trimmed == "" {
		return ""
	}
	return "%" + likeEscaper.Replace(trimmed) + "%"
}

// DBStats 描述数据库文件与 WAL 指标。
type DBStats struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
	WALBytes  int64  `json:"walBytes"`
	SHMBytes  int64  `json:"shmBytes"`
	PageSize  int64  `json:"pageSize"`
	PageCount int64  `json:"pageCount"`
}

// Stats 返回数据库体积与页统计信息。
func (d *DB) Stats(ctx context.Context) (DBStats, error) {
	st := DBStats{Path: d.path}
	if fi, err := os.Stat(d.path); err == nil {
		st.SizeBytes = fi.Size()
	}
	if fi, err := os.Stat(d.path + "-wal"); err == nil {
		st.WALBytes = fi.Size()
	}
	if fi, err := os.Stat(d.path + "-shm"); err == nil {
		st.SHMBytes = fi.Size()
	}
	_ = d.read.QueryRowContext(ctx, "PRAGMA page_size").Scan(&st.PageSize)
	_ = d.read.QueryRowContext(ctx, "PRAGMA page_count").Scan(&st.PageCount)
	return st, nil
}

// EnsureBuiltinGroups 初始化 guest / normal / admin 预设用户组，并校准用户组级别与管理权限不变量。
func EnsureBuiltinGroups(ctx context.Context, exec interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}) error {
	now := time.Now().Unix()
	for _, g := range perm.BuiltinGroups() {
		if _, err := exec.ExecContext(ctx, `
			INSERT INTO user_groups (name, display_name, permissions, permission_ext, priority, created_at, updated_at)
			VALUES (?, ?, ?, '', ?, ?, ?)
			ON CONFLICT(name) DO NOTHING`,
			g.Name, g.DisplayName, g.Permissions, g.Priority, now, now); err != nil {
			return fmt.Errorf("初始化预设组 %s 失败: %w", g.Name, err)
		}
	}
	adminMask := int64(perm.AdminAll)
	nonAdminMask := ^adminMask
	// 1. admin 始终固定最高级别 (1000) 并持有全部后台管理权限（业务能力保留既有开关）。
	if _, err := exec.ExecContext(ctx, `
		UPDATE user_groups
		SET priority = ?, permissions = (permissions | ?), updated_at = ?
		WHERE name = ? AND (priority != ? OR (permissions & ?) != ?)`,
		perm.LevelAdmin, adminMask, now, perm.GroupAdmin, perm.LevelAdmin, adminMask, adminMask); err != nil {
		return fmt.Errorf("校准管理员组失败: %w", err)
	}
	// 2. guest 始终固定最低级别 (0) 且清除任何后台管理权限位。
	if _, err := exec.ExecContext(ctx, `
		UPDATE user_groups
		SET priority = ?, permissions = (permissions & ?), updated_at = ?
		WHERE name = ? AND (priority != ? OR (permissions & ?) != 0)`,
		perm.LevelGuest, nonAdminMask, now, perm.GroupGuest, perm.LevelGuest, adminMask); err != nil {
		return fmt.Errorf("校准访客组失败: %w", err)
	}
	// 3. 非 admin / guest 组：历史 priority <= 0 归正到 100（guest 独享 0），>= 1000 钳制到 999（admin 独享 1000）。
	if _, err := exec.ExecContext(ctx, `
		UPDATE user_groups
		SET priority = ?, updated_at = ?
		WHERE name NOT IN (?, ?) AND priority <= ?`,
		perm.LevelNormal, now, perm.GroupAdmin, perm.GroupGuest, perm.LevelGuest); err != nil {
		return fmt.Errorf("归正低级别用户组失败: %w", err)
	}
	if _, err := exec.ExecContext(ctx, `
		UPDATE user_groups
		SET priority = ?, updated_at = ?
		WHERE name NOT IN (?, ?) AND priority >= ?`,
		perm.LevelMaxCustom, now, perm.GroupAdmin, perm.GroupGuest, perm.LevelAdmin); err != nil {
		return fmt.Errorf("归正越界用户组失败: %w", err)
	}
	return nil
}
