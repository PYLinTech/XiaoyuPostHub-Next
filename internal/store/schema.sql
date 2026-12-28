-- XiaoyuPostHub-Next v2 SQLite STRICT Schema
-- 彻底去除 123 云盘遗留字段与 staging 冗余表，引入多存储池 storage_backends。

CREATE TABLE IF NOT EXISTS storage_backends (
    id                   TEXT PRIMARY KEY,
    name                 TEXT NOT NULL UNIQUE,
    driver               TEXT NOT NULL CHECK (driver IN ('local', 'object')),
    status               TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'readonly', 'disabled')),
    is_default           INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    priority             INTEGER NOT NULL DEFAULT 100,
    quota_bytes          INTEGER DEFAULT NULL CHECK (quota_bytes IS NULL OR quota_bytes > 0),
    max_file_bytes       INTEGER DEFAULT NULL CHECK (max_file_bytes IS NULL OR max_file_bytes > 0),
    upload_chunk_bytes   INTEGER NOT NULL DEFAULT 8388608 CHECK (upload_chunk_bytes > 0),
    upload_concurrency   INTEGER NOT NULL DEFAULT 4 CHECK (upload_concurrency > 0),
    download_concurrency INTEGER NOT NULL DEFAULT 16 CHECK (download_concurrency > 0),
    delivery_policy      TEXT NOT NULL DEFAULT 'proxy_preferred'
        CHECK (delivery_policy IN ('direct_preferred', 'proxy_preferred', 'proxy_decrypt_only')),
    config_enc_json      TEXT NOT NULL,
    created_at           INTEGER NOT NULL,
    updated_at           INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_storage_backends_route
    ON storage_backends(status, is_default DESC, priority ASC);

CREATE TABLE IF NOT EXISTS user_groups (
    name               TEXT PRIMARY KEY,
    display_name       TEXT NOT NULL,
    permissions        INTEGER NOT NULL DEFAULT 0,
    permission_ext     TEXT NOT NULL DEFAULT '',
    priority           INTEGER NOT NULL DEFAULT 100,
    default_storage_id TEXT REFERENCES storage_backends(id) ON DELETE SET NULL,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS group_quotas (
    group_name  TEXT NOT NULL REFERENCES user_groups(name) ON DELETE CASCADE,
    metric      TEXT NOT NULL CHECK (metric IN ('storage', 'traffic_daily', 'traffic_monthly', 'direct_traffic_monthly', 'mail_storage')),
    limit_bytes INTEGER DEFAULT NULL CHECK (limit_bytes IS NULL OR limit_bytes >= 0),
    PRIMARY KEY (group_name, metric)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    account       TEXT NOT NULL UNIQUE,
    display_name  TEXT NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL,
    group_name    TEXT NOT NULL DEFAULT 'normal' REFERENCES user_groups(name),
    status        INTEGER NOT NULL DEFAULT 1 CHECK (status IN (0, 1)),
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    last_login_at INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_account_lower ON users(LOWER(account));

CREATE TABLE IF NOT EXISTS sessions (
    token_hash   TEXT PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    ip           TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_exp  ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS invite_codes (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    code        TEXT NOT NULL UNIQUE,
    group_name  TEXT NOT NULL REFERENCES user_groups(name),
    max_uses    INTEGER DEFAULT 1 CHECK (max_uses IS NULL OR max_uses > 0),
    used_count  INTEGER NOT NULL DEFAULT 0,
    status      INTEGER NOT NULL DEFAULT 1 CHECK (status IN (0, 1)),
    note        TEXT NOT NULL DEFAULT '',
    created_by  INTEGER NOT NULL DEFAULT 0,
    expires_at  INTEGER DEFAULT NULL CHECK (expires_at IS NULL OR expires_at > 0),
    created_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS invite_uses (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    invite_id INTEGER NOT NULL REFERENCES invite_codes(id) ON DELETE CASCADE,
    user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    used_at   INTEGER NOT NULL,
    UNIQUE (invite_id, user_id)
) STRICT;

CREATE TABLE IF NOT EXISTS api_keys (
    id           TEXT PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    key_prefix   TEXT NOT NULL,
    key_hash     TEXT NOT NULL UNIQUE,
    scopes       TEXT NOT NULL DEFAULT '',
    workspace    TEXT NOT NULL DEFAULT '/',
    last_used_at INTEGER NOT NULL DEFAULT 0,
    expires_at   INTEGER DEFAULT NULL CHECK (expires_at IS NULL OR expires_at > 0),
    created_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_api_keys_user ON api_keys(user_id);

CREATE TABLE IF NOT EXISTS files (
    checksum         TEXT PRIMARY KEY,
    storage_id       TEXT NOT NULL REFERENCES storage_backends(id),
    object_key       TEXT NOT NULL,
    size_plain       INTEGER NOT NULL,
    size_wire        INTEGER NOT NULL,
    enc_algo         TEXT NOT NULL,
    enc_chunk_log2   INTEGER NOT NULL,
    enc_nonce_prefix INTEGER NOT NULL,
    enc_salt         BLOB NOT NULL,
    dek_envelope     BLOB NOT NULL,
    kek_key_id       INTEGER NOT NULL CHECK (kek_key_id > 0),
    status           INTEGER NOT NULL DEFAULT 0 CHECK (status IN (0, 1, 2, 3, 4)),
    sync_state       INTEGER NOT NULL DEFAULT 0 CHECK (sync_state IN (0, 1)),
    disable_reason   TEXT NOT NULL DEFAULT '',
    disabled_by      INTEGER NOT NULL DEFAULT 0,
    disabled_at      INTEGER NOT NULL DEFAULT 0,
    ref_count        INTEGER NOT NULL DEFAULT 0,
    archive_purge_at INTEGER NOT NULL DEFAULT 0,
    created_by       INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    UNIQUE (storage_id, object_key)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_files_storage_status ON files(storage_id, status);
CREATE INDEX IF NOT EXISTS idx_files_status_purge   ON files(status, archive_purge_at);
CREATE INDEX IF NOT EXISTS idx_files_created_at     ON files(created_at DESC);

CREATE TABLE IF NOT EXISTS reserved_object_keys (
    object_key TEXT PRIMARY KEY
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS retired_object_keys (
    storage_id TEXT NOT NULL REFERENCES storage_backends(id) ON DELETE RESTRICT,
    object_key TEXT NOT NULL,
    delete_after INTEGER NOT NULL,
    PRIMARY KEY (storage_id, object_key)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS user_nodes (
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    logical_path  TEXT NOT NULL,
    node_type     INTEGER NOT NULL CHECK (node_type IN (0, 1)),
    file_checksum TEXT REFERENCES files(checksum),
    name          TEXT NOT NULL,
    parent_path   TEXT NOT NULL,
    size_plain    INTEGER NOT NULL DEFAULT 0,
    mtime         INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL,
    PRIMARY KEY (user_id, logical_path),
    CHECK ((node_type = 0 AND file_checksum IS NOT NULL)
        OR (node_type = 1 AND file_checksum IS NULL))
) STRICT;

CREATE INDEX IF NOT EXISTS idx_user_nodes_parent   ON user_nodes(user_id, parent_path);
CREATE INDEX IF NOT EXISTS idx_user_nodes_checksum ON user_nodes(file_checksum);

CREATE TABLE IF NOT EXISTS archive_batches (
    id           TEXT PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_account TEXT NOT NULL,
    root_name    TEXT NOT NULL,
    root_path    TEXT NOT NULL,
    node_type    INTEGER NOT NULL CHECK (node_type IN (0, 1)),
    size_total   INTEGER NOT NULL DEFAULT 0,
    deleted_at   INTEGER NOT NULL,
    state        INTEGER NOT NULL DEFAULT 1 CHECK (state IN (1, 2)),
    purge_at     INTEGER NOT NULL DEFAULT 0,
    purged_at    INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX IF NOT EXISTS idx_archive_batches_user_state ON archive_batches(user_id, state);

CREATE TABLE IF NOT EXISTS archive_nodes (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id      TEXT NOT NULL REFERENCES archive_batches(id) ON DELETE CASCADE,
    original_path TEXT NOT NULL,
    name          TEXT NOT NULL,
    node_type     INTEGER NOT NULL CHECK (node_type IN (0, 1)),
    file_checksum TEXT,
    size_plain    INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX IF NOT EXISTS idx_archive_nodes_batch ON archive_nodes(batch_id);

CREATE TABLE IF NOT EXISTS upload_tasks (
    id                 TEXT PRIMARY KEY,
    user_id            INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    storage_id         TEXT NOT NULL REFERENCES storage_backends(id),
    object_key         TEXT NOT NULL,
    upload_id          TEXT NOT NULL DEFAULT '',
    cache_dir          TEXT NOT NULL DEFAULT '',
    checksum           TEXT NOT NULL,
    size_plain         INTEGER NOT NULL,
    size_wire          INTEGER NOT NULL,
    chunk_size         INTEGER NOT NULL,
    chunk_total        INTEGER NOT NULL,
    received_mask      BLOB NOT NULL,
    parts_json         TEXT NOT NULL DEFAULT '[]',
    enc_nonce_prefix   INTEGER NOT NULL,
    enc_salt           BLOB NOT NULL,
    dek_envelope       BLOB NOT NULL,
    kek_key_id         INTEGER NOT NULL CHECK (kek_key_id > 0),
    target_parent_path TEXT NOT NULL,
    target_name        TEXT NOT NULL,
    conflict_action    TEXT NOT NULL DEFAULT 'rename' CHECK (conflict_action IN ('rename', 'overwrite', 'skip')),
    state              TEXT NOT NULL DEFAULT 'receiving' CHECK (state IN ('receiving', 'finalizing', 'done', 'error', 'cancelled')),
    error              TEXT NOT NULL DEFAULT '',
    expires_at         INTEGER NOT NULL,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_upload_tasks_user_state ON upload_tasks(user_id, state);
CREATE INDEX IF NOT EXISTS idx_upload_tasks_exp        ON upload_tasks(expires_at);
CREATE INDEX IF NOT EXISTS idx_upload_tasks_storage    ON upload_tasks(storage_id);
CREATE INDEX IF NOT EXISTS idx_upload_tasks_object     ON upload_tasks(storage_id, object_key);

CREATE TABLE IF NOT EXISTS cloud_download_tasks (
    id                 TEXT PRIMARY KEY,
    user_id            INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_url         TEXT NOT NULL,
    final_url          TEXT NOT NULL DEFAULT '',
    target_parent_path TEXT NOT NULL,
    requested_name     TEXT NOT NULL DEFAULT '',
    resolved_name      TEXT NOT NULL DEFAULT '',
    conflict_action    TEXT NOT NULL DEFAULT 'rename' CHECK (conflict_action IN ('rename', 'overwrite', 'skip')),
    state              TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'downloading', 'saving', 'done', 'failed', 'canceled')),
    downloaded_bytes   INTEGER NOT NULL DEFAULT 0 CHECK (downloaded_bytes >= 0),
    total_bytes        INTEGER NOT NULL DEFAULT -1 CHECK (total_bytes >= -1),
    content_type       TEXT NOT NULL DEFAULT '',
    error_code         TEXT NOT NULL DEFAULT '',
    error_message      TEXT NOT NULL DEFAULT '',
    attempts           INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    result_path        TEXT NOT NULL DEFAULT '',
    file_checksum      TEXT NOT NULL DEFAULT '',
    created_at         INTEGER NOT NULL,
    started_at         INTEGER NOT NULL DEFAULT 0,
    finished_at        INTEGER NOT NULL DEFAULT 0,
    updated_at         INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_cdl_user_created  ON cloud_download_tasks(user_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_cdl_state_created ON cloud_download_tasks(state, created_at ASC, id ASC);
CREATE INDEX IF NOT EXISTS idx_cdl_user_state    ON cloud_download_tasks(user_id, state);
CREATE INDEX IF NOT EXISTS idx_cdl_finished      ON cloud_download_tasks(state, finished_at);

CREATE TABLE IF NOT EXISTS shares (
    id             TEXT PRIMARY KEY,
    user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    sharer_name    TEXT NOT NULL DEFAULT '',
    kind           TEXT NOT NULL CHECK (kind IN ('file', 'folder')),
    root_path      TEXT NOT NULL,
    name           TEXT NOT NULL,
    access_mode    TEXT NOT NULL CHECK (access_mode IN ('public', 'password', 'login', 'restricted')),
    password_hash  TEXT NOT NULL DEFAULT '',
    markdown_body  TEXT NOT NULL DEFAULT '',
    max_views      INTEGER DEFAULT NULL CHECK (max_views IS NULL OR max_views > 0),
    views          INTEGER NOT NULL DEFAULT 0,
    max_downloads  INTEGER DEFAULT NULL CHECK (max_downloads IS NULL OR max_downloads > 0),
    downloads      INTEGER NOT NULL DEFAULT 0,
    status         INTEGER NOT NULL DEFAULT 1 CHECK (status IN (0, 1)),
    expires_at     INTEGER DEFAULT NULL CHECK (expires_at IS NULL OR expires_at > 0),
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_shares_user ON shares(user_id);

CREATE TABLE IF NOT EXISTS share_accesses (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    share_id     TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
    action       TEXT NOT NULL,
    actor_type   TEXT NOT NULL,
    actor_id     TEXT NOT NULL DEFAULT '',
    ip           TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT '',
    target_path  TEXT NOT NULL DEFAULT '',
    bytes        INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_share_accesses_share ON share_accesses(share_id, created_at DESC);

CREATE TABLE IF NOT EXISTS pickup_codes (
    code       TEXT PRIMARY KEY,
    share_id   TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    max_uses   INTEGER DEFAULT NULL CHECK (max_uses IS NULL OR max_uses > 0),
    uses       INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER DEFAULT NULL CHECK (expires_at IS NULL OR expires_at > 0),
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_pickup_codes_share ON pickup_codes(share_id);
CREATE INDEX IF NOT EXISTS idx_pickup_codes_user  ON pickup_codes(user_id);

CREATE TABLE IF NOT EXISTS direct_links (
    id                     TEXT PRIMARY KEY,
    token                  TEXT NOT NULL UNIQUE,
    user_id                INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    logical_path           TEXT NOT NULL,
    file_checksum          TEXT NOT NULL REFERENCES files(checksum),
    file_name              TEXT NOT NULL,
    mime_type              TEXT NOT NULL DEFAULT 'application/octet-stream',
    max_downloads          INTEGER DEFAULT NULL CHECK (max_downloads IS NULL OR max_downloads > 0),
    max_bytes_per_ip_daily INTEGER DEFAULT NULL CHECK (max_bytes_per_ip_daily IS NULL OR max_bytes_per_ip_daily > 0),
    downloads              INTEGER NOT NULL DEFAULT 0,
    bytes_served           INTEGER NOT NULL DEFAULT 0,
    enabled                INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    expires_at             INTEGER DEFAULT NULL CHECK (expires_at IS NULL OR expires_at > 0),
    created_at             INTEGER NOT NULL,
    updated_at             INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_direct_links_user     ON direct_links(user_id);
CREATE INDEX IF NOT EXISTS idx_direct_links_path     ON direct_links(user_id, logical_path);
CREATE INDEX IF NOT EXISTS idx_direct_links_checksum ON direct_links(file_checksum);

CREATE TABLE IF NOT EXISTS direct_link_ip_usage (
    direct_link_id TEXT NOT NULL REFERENCES direct_links(id) ON DELETE CASCADE,
    ip_key         TEXT NOT NULL,
    day            TEXT NOT NULL,
    used_bytes     INTEGER NOT NULL DEFAULT 0,
    updated_at     INTEGER NOT NULL,
    PRIMARY KEY (direct_link_id, ip_key, day)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS direct_link_monthly_usage (
    direct_link_id TEXT NOT NULL REFERENCES direct_links(id) ON DELETE CASCADE,
    month          TEXT NOT NULL,
    bytes_served   INTEGER NOT NULL DEFAULT 0,
    updated_at     INTEGER NOT NULL,
    PRIMARY KEY (direct_link_id, month)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS download_tickets (
    id             TEXT PRIMARY KEY,
    file_checksum  TEXT NOT NULL REFERENCES files(checksum),
    storage_id     TEXT NOT NULL REFERENCES storage_backends(id),
    actor_type     TEXT NOT NULL CHECK (actor_type IN ('user', 'guest')),
    actor_id       TEXT NOT NULL,
    owner_user_id  INTEGER NOT NULL,
    billing_user_id INTEGER NOT NULL DEFAULT 0,
    purpose        TEXT NOT NULL CHECK (purpose IN ('download', 'preview')),
    mode           TEXT NOT NULL CHECK (mode IN ('direct', 'proxy', 'proxy_decrypt')),
    file_name      TEXT NOT NULL,
    mime_type      TEXT NOT NULL,
    ip_prefix      TEXT NOT NULL DEFAULT '',
    share_id       TEXT NOT NULL DEFAULT '',
    pickup_code    TEXT NOT NULL DEFAULT '',
    direct_link_id TEXT NOT NULL DEFAULT '',
    reserved_bytes INTEGER NOT NULL DEFAULT 0,
    settled        INTEGER NOT NULL DEFAULT 0 CHECK (settled IN (0, 1)),
    uses           INTEGER NOT NULL DEFAULT 0,
    max_uses       INTEGER NOT NULL DEFAULT 128,
    expires_at     INTEGER NOT NULL,
    created_at     INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_tickets_exp      ON download_tickets(expires_at);
CREATE INDEX IF NOT EXISTS idx_tickets_checksum ON download_tickets(file_checksum);
CREATE INDEX IF NOT EXISTS idx_tickets_storage  ON download_tickets(storage_id);

CREATE TABLE IF NOT EXISTS mail_domains (
    domain     TEXT PRIMARY KEY,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS group_mail_domains (
    group_name      TEXT NOT NULL REFERENCES user_groups(name) ON DELETE CASCADE,
    domain          TEXT NOT NULL REFERENCES mail_domains(domain) ON DELETE CASCADE,
    receive_enabled INTEGER NOT NULL DEFAULT 1 CHECK (receive_enabled IN (0, 1)),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    PRIMARY KEY (group_name, domain)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS mail_addresses (
    address    TEXT PRIMARY KEY,
    local_part TEXT NOT NULL,
    domain     TEXT NOT NULL REFERENCES mail_domains(domain),
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status     TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'frozen')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (local_part, domain)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_mail_addresses_user   ON mail_addresses(user_id);
CREATE INDEX IF NOT EXISTS idx_mail_addresses_domain ON mail_addresses(domain);

CREATE TABLE IF NOT EXISTS mail_unbind_requests (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    address     TEXT NOT NULL,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status      TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
    reason      TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    reviewed_by INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    reviewed_at INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX IF NOT EXISTS idx_mail_unbind_status ON mail_unbind_requests(status);
CREATE INDEX IF NOT EXISTS idx_mail_unbind_user   ON mail_unbind_requests(user_id);

CREATE TABLE IF NOT EXISTS mail_messages (
    id               TEXT PRIMARY KEY,
    message_id       TEXT NOT NULL,
    from_name        TEXT NOT NULL DEFAULT '',
    from_address     TEXT NOT NULL DEFAULT '',
    subject          TEXT NOT NULL DEFAULT '',
    snippet          TEXT NOT NULL DEFAULT '',
    sent_at          INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    thread_root      TEXT NOT NULL DEFAULT '',
    in_reply_to      TEXT NOT NULL DEFAULT '',
    size_plain       INTEGER NOT NULL DEFAULT 0,
    attachment_count INTEGER NOT NULL DEFAULT 0,
    spf_result       TEXT NOT NULL DEFAULT ''
        CHECK (spf_result IN ('', 'none', 'neutral', 'pass', 'fail', 'softfail', 'temperror', 'permerror')),
    dkim_result      TEXT NOT NULL DEFAULT '',
    dmarc_result     TEXT NOT NULL DEFAULT '',
    tls_used         INTEGER NOT NULL DEFAULT 0 CHECK (tls_used IN (0, 1)),
    remote_ip        TEXT NOT NULL DEFAULT '',
    system_deleted_at INTEGER NOT NULL DEFAULT 0,
    system_purge_at   INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX IF NOT EXISTS idx_mail_messages_rfc_id ON mail_messages(message_id);

CREATE TABLE IF NOT EXISTS mail_inbound_logs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    conn_id      TEXT NOT NULL DEFAULT '',
    remote_ip    TEXT NOT NULL DEFAULT '',
    helo         TEXT NOT NULL DEFAULT '',
    tls_used     INTEGER NOT NULL DEFAULT 0 CHECK (tls_used IN (0, 1)),
    mail_from    TEXT NOT NULL DEFAULT '',
    recipients   TEXT NOT NULL DEFAULT '',
    stage        TEXT NOT NULL DEFAULT '',
    code         INTEGER NOT NULL DEFAULT 0,
    outcome      TEXT NOT NULL DEFAULT '',
    spf_result   TEXT NOT NULL DEFAULT '',
    dkim_result  TEXT NOT NULL DEFAULT '',
    dmarc_result TEXT NOT NULL DEFAULT '',
    message_id   TEXT NOT NULL DEFAULT '',
    detail       TEXT NOT NULL DEFAULT '',
    size_bytes   INTEGER NOT NULL DEFAULT 0,
    duration_ms  INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_mail_inbound_logs_created ON mail_inbound_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_mail_inbound_logs_outcome ON mail_inbound_logs(outcome, id DESC);

CREATE TABLE IF NOT EXISTS mail_message_recipients (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id TEXT NOT NULL REFERENCES mail_messages(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('to', 'cc')),
    name       TEXT NOT NULL DEFAULT '',
    address    TEXT NOT NULL,
    seq        INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX IF NOT EXISTS idx_mail_recips_msg ON mail_message_recipients(message_id);

CREATE TABLE IF NOT EXISTS mail_parts (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id    TEXT NOT NULL REFERENCES mail_messages(id) ON DELETE CASCADE,
    seq           INTEGER NOT NULL DEFAULT 0,
    kind          TEXT NOT NULL CHECK (kind IN ('body', 'attachment', 'inline')),
    file_name     TEXT NOT NULL DEFAULT '',
    content_type  TEXT NOT NULL DEFAULT '',
    content_id    TEXT NOT NULL DEFAULT '',
    size_plain    INTEGER NOT NULL DEFAULT 0,
    file_checksum TEXT NOT NULL REFERENCES files(checksum),
    UNIQUE (message_id, seq)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_mail_parts_checksum ON mail_parts(file_checksum);

CREATE TABLE IF NOT EXISTS mailboxes (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id    TEXT NOT NULL REFERENCES mail_messages(id) ON DELETE CASCADE,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role          TEXT NOT NULL DEFAULT 'inbox' CHECK (role = 'inbox'),
    is_read       INTEGER NOT NULL DEFAULT 0 CHECK (is_read IN (0, 1)),
    is_starred    INTEGER NOT NULL DEFAULT 0 CHECK (is_starred IN (0, 1)),
    status        TEXT NOT NULL DEFAULT 'normal' CHECK (status IN ('normal', 'archived', 'released')),
    charged_bytes INTEGER NOT NULL DEFAULT 0,
    archived_at   INTEGER NOT NULL DEFAULT 0,
    purge_at      INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL,
    UNIQUE (message_id, user_id, role)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_mailboxes_user_status  ON mailboxes(user_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_mailboxes_status_purge ON mailboxes(status, purge_at);

CREATE TABLE IF NOT EXISTS announcements (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    kind       TEXT NOT NULL CHECK (kind IN ('ticker', 'announcement', 'message')),
    audience   TEXT NOT NULL CHECK (audience IN ('all', 'users')),
    title      TEXT NOT NULL DEFAULT '',
    body       TEXT NOT NULL,
    pinned     INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    status     INTEGER NOT NULL DEFAULT 1 CHECK (status IN (0, 1)),
    created_by INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER DEFAULT NULL CHECK (expires_at IS NULL OR expires_at > 0),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS announcement_targets (
    announcement_id INTEGER NOT NULL REFERENCES announcements(id) ON DELETE CASCADE,
    user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (announcement_id, user_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS announcement_reads (
    announcement_id INTEGER NOT NULL REFERENCES announcements(id) ON DELETE CASCADE,
    user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    read_at         INTEGER NOT NULL,
    PRIMARY KEY (announcement_id, user_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS quota_counters (
    actor_type TEXT NOT NULL CHECK (actor_type IN ('user', 'guest')),
    actor_id   TEXT NOT NULL,
    metric     TEXT NOT NULL,
    period     TEXT NOT NULL,
    used_bytes INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (actor_type, actor_id, metric, period)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS traffic_daily (
    day        TEXT NOT NULL,
    actor_type TEXT NOT NULL CHECK (actor_type IN ('user', 'guest')),
    bytes      INTEGER NOT NULL DEFAULT 0,
    requests   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (day, actor_type)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS traffic_logs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_type    TEXT NOT NULL CHECK (actor_type IN ('user', 'guest')),
    actor_id      TEXT NOT NULL,
    owner_user_id INTEGER NOT NULL DEFAULT 0,
    purpose       TEXT NOT NULL DEFAULT 'download',
    mode          TEXT NOT NULL DEFAULT 'proxy',
    file_checksum TEXT NOT NULL DEFAULT '',
    bytes         INTEGER NOT NULL DEFAULT 0,
    ip            TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_traffic_logs_created ON traffic_logs(created_at DESC);

CREATE TABLE IF NOT EXISTS audit_logs (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_id   INTEGER NOT NULL DEFAULT 0,
    actor_name TEXT NOT NULL DEFAULT '',
    action     TEXT NOT NULL,
    target     TEXT NOT NULL DEFAULT '',
    detail     TEXT NOT NULL DEFAULT '',
    ip         TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_audit_logs_created   ON audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_action_id ON audit_logs(action, id DESC);

CREATE TABLE IF NOT EXISTS system_config (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    value_type TEXT NOT NULL DEFAULT 'string',
    updated_at INTEGER NOT NULL,
    updated_by INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE IF NOT EXISTS file_sync_jobs (
    checksum      TEXT PRIMARY KEY REFERENCES files(checksum) ON DELETE CASCADE,
    storage_id    TEXT NOT NULL,
    object_key    TEXT NOT NULL,
    local_path    TEXT NOT NULL,
    size_wire     INTEGER NOT NULL,
    state         TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'syncing', 'failed')),
    attempts      INTEGER NOT NULL DEFAULT 0,
    next_retry_at INTEGER NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_file_sync_jobs_state_retry ON file_sync_jobs(state, next_retry_at);
