-- ldfrp 面板的完整表结构。
--
-- 设计取向：
--   * SQLite 原生写法，不迁就 MySQL（反引号、UNSIGNED、AUTO_INCREMENT 一律不用）
--   * 时间统一用 TEXT 存 ISO 8601（UTC），排序与比较都正确
--   * 枚举用 TEXT + CHECK，比 INTEGER 可读，出问题时直接看得懂
--   * 布尔用 INTEGER 0/1
--   * 外键开启 ON DELETE，靠 PRAGMA foreign_keys = ON 生效

-- ---------------------------------------------------------------- 用户组
-- 配额模板。用户的额度在注册时从所属组复制一份，之后各自独立，
-- 换组时才重新同步，避免「改组把老用户的手动调整冲掉」。
CREATE TABLE IF NOT EXISTS groups (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    name             TEXT    NOT NULL UNIQUE,
    display_name     TEXT    NOT NULL,
    tunnel_limit     INTEGER NOT NULL DEFAULT 5,      -- -1 表示不限
    device_limit     INTEGER NOT NULL DEFAULT 3,      -- -1 表示不限
    traffic_limit_mb INTEGER NOT NULL DEFAULT 1024,   -- 0 表示不限
    inbound_kbps     INTEGER NOT NULL DEFAULT 1024,
    outbound_kbps    INTEGER NOT NULL DEFAULT 1024,
    level            INTEGER NOT NULL DEFAULT 10,     -- 可用的最高节点等级
    port_min         INTEGER NOT NULL DEFAULT 0,      -- 0 表示跟随全局端口池
    port_max         INTEGER NOT NULL DEFAULT 0,
    port_mode        TEXT    NOT NULL DEFAULT 'random'
                     CHECK (port_mode IN ('random', 'custom')),
    is_admin         INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
    created_at       TEXT    NOT NULL
);

-- ---------------------------------------------------------------- 用户
CREATE TABLE IF NOT EXISTS users (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    username         TEXT    NOT NULL UNIQUE,
    email            TEXT    UNIQUE,
    password_hash    TEXT    NOT NULL,
    group_name       TEXT    NOT NULL DEFAULT 'default',
    status           TEXT    NOT NULL DEFAULT 'pending'
                     CHECK (status IN ('active', 'pending', 'disabled')),
    -- 额度：注册时从组复制，之后由管理员按用户调整
    traffic_limit_mb INTEGER NOT NULL DEFAULT 1024,
    traffic_used_mb  INTEGER NOT NULL DEFAULT 0,
    tunnel_limit     INTEGER NOT NULL DEFAULT 5,
    inbound_kbps     INTEGER NOT NULL DEFAULT 1024,
    outbound_kbps    INTEGER NOT NULL DEFAULT 1024,
    -- frp 的鉴权用户名，与登录名解耦，改名不影响已下发的配置
    frp_user         TEXT    NOT NULL UNIQUE,
    -- 外部身份接入（OAuth2 / OIDC）
    sso_sub          TEXT    UNIQUE,
    sso_login        TEXT,
    last_login_at    TEXT,
    created_at       TEXT    NOT NULL,
    updated_at       TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_users_group ON users (group_name);

-- ---------------------------------------------------------------- 节点
-- 一个节点 = 一个 frps 实例。本机节点由面板进程自己托管，
-- 远程节点由 ld frpd --node 托管。
CREATE TABLE IF NOT EXISTS nodes (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    name             TEXT    NOT NULL,
    ip               TEXT    NOT NULL,
    bind_port        INTEGER NOT NULL DEFAULT 7000,
    vhost_http_port  INTEGER NOT NULL DEFAULT 0,
    vhost_https_port INTEGER NOT NULL DEFAULT 0,
    allow_ports      TEXT    NOT NULL DEFAULT '30000-39999',
    frp_token        TEXT    NOT NULL DEFAULT '',
    max_level        INTEGER NOT NULL DEFAULT 99,
    enabled          INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    -- 本机节点由面板进程内嵌的 frps 托管，不走远程注册
    is_local         INTEGER NOT NULL DEFAULT 0 CHECK (is_local IN (0, 1)),
    -- 对外访问端口：留 0 表示按 vhost 端口推导。
    -- 前面挂了反向代理（把 80/443 转到 vhost 端口）时填 80 / 443。
    public_http_port  INTEGER NOT NULL DEFAULT 0,
    public_https_port INTEGER NOT NULL DEFAULT 0,
    created_at       TEXT    NOT NULL
);

-- ---------------------------------------------------------------- 设备
-- 用户的一台机器。token 只存 SHA-256，明文仅在配对时返回一次。
CREATE TABLE IF NOT EXISTS devices (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id       INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name          TEXT    NOT NULL DEFAULT 'agent',
    -- 硬件指纹，同一个用户下唯一，用于重装后认回同一台设备
    machine_id    TEXT,
    token_hash    TEXT    NOT NULL UNIQUE,
    prefix        TEXT    NOT NULL,
    platform      TEXT    NOT NULL DEFAULT '',
    agent_version TEXT    NOT NULL DEFAULT '',
    last_seen_at  TEXT,
    revoked_at    TEXT,
    created_at    TEXT    NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_device_machine
    ON devices (user_id, machine_id) WHERE machine_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_device_user ON devices (user_id);

-- 一次性配对码：网页生成，装 agent 时换取长期 token。
CREATE TABLE IF NOT EXISTS pair_codes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash  TEXT    NOT NULL UNIQUE,
    name       TEXT    NOT NULL DEFAULT 'agent',
    expires_at TEXT    NOT NULL,
    used_at    TEXT,
    created_at TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_pair_user ON pair_codes (user_id);

-- ---------------------------------------------------------------- 隧道
CREATE TABLE IF NOT EXISTS tunnels (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id          INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id          INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    -- 归属设备：为 NULL 表示未绑定，不参与运行
    device_id        INTEGER REFERENCES devices (id) ON DELETE SET NULL,
    name             TEXT    NOT NULL,
    type             TEXT    NOT NULL
                     CHECK (type IN ('tcp', 'udp', 'http', 'https')),
    local_ip         TEXT    NOT NULL DEFAULT '127.0.0.1',
    local_port       INTEGER NOT NULL,
    remote_port      INTEGER,
    domain           TEXT,
    -- 仅 http 有效：https 是 SNI 直通，看不到路径与请求头
    locations        TEXT,
    host_header      TEXT,
    use_encryption   INTEGER NOT NULL DEFAULT 0 CHECK (use_encryption IN (0, 1)),
    use_compression  INTEGER NOT NULL DEFAULT 0 CHECK (use_compression IN (0, 1)),
    enabled          INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at       TEXT    NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_tunnel_user_name ON tunnels (user_id, name);
CREATE UNIQUE INDEX IF NOT EXISTS uk_tunnel_node_port
    ON tunnels (node_id, remote_port) WHERE remote_port IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uk_tunnel_node_domain
    ON tunnels (node_id, domain) WHERE domain IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tunnel_device ON tunnels (device_id);
CREATE INDEX IF NOT EXISTS idx_tunnel_user_enabled ON tunnels (user_id, enabled);

-- ---------------------------------------------------------------- 流量
-- 按天聚合。原始采样在内存里滚，只有跨天或进程退出时才落一次盘。
CREATE TABLE IF NOT EXISTS traffic_daily (
    user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    day       TEXT    NOT NULL,
    bytes_in  INTEGER NOT NULL DEFAULT 0,
    bytes_out INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, day)
);

CREATE INDEX IF NOT EXISTS idx_traffic_day ON traffic_daily (day);

CREATE TABLE IF NOT EXISTS node_traffic_daily (
    node_id   INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    day       TEXT    NOT NULL,
    bytes_in  INTEGER NOT NULL DEFAULT 0,
    bytes_out INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, day)
);

CREATE INDEX IF NOT EXISTS idx_node_traffic_day ON node_traffic_daily (day);

-- ---------------------------------------------------------------- 会话
-- 存库而不是签名 cookie：停用账号时要能立刻把会话全部失效。
CREATE TABLE IF NOT EXISTS sessions (
    id         TEXT    PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    csrf_token TEXT    NOT NULL,
    ip         TEXT    NOT NULL DEFAULT '',
    user_agent TEXT    NOT NULL DEFAULT '',
    expires_at TEXT    NOT NULL,
    created_at TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_session_user ON sessions (user_id);
CREATE INDEX IF NOT EXISTS idx_session_expires ON sessions (expires_at);

-- ---------------------------------------------------------------- 登录限流
CREATE TABLE IF NOT EXISTS login_attempts (
    identifier    TEXT    NOT NULL,
    ip            TEXT    NOT NULL,
    attempts      INTEGER NOT NULL DEFAULT 0,
    blocked_until TEXT,
    updated_at    TEXT    NOT NULL,
    PRIMARY KEY (identifier, ip)
);

-- ---------------------------------------------------------------- 设置
-- 网页上能改的配置全部落在这里，改完即时生效，不需要重启。
CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

-- ---------------------------------------------------------------- 迁移记录
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,
    applied_at TEXT NOT NULL
);
