-- 节点远程管理。
--
-- 节点不再由面板进程内嵌，而是独立部署的 `ldfrpd --node`：
-- 它监听一个管理 API 和一个 frps，面板通过「地址 + 密钥」远程管理。
-- 这样同一个节点可以被多个面板使用（谁拿到密钥谁就能管）。

-- 管理接口的端口与密钥。
ALTER TABLE nodes ADD COLUMN admin_port   INTEGER NOT NULL DEFAULT 7400;
ALTER TABLE nodes ADD COLUMN admin_secret TEXT    NOT NULL DEFAULT '';

-- 节点上报的运行时状态。面板每次拉取时刷新，用于列表展示。
ALTER TABLE nodes ADD COLUMN last_seen_at TEXT;
ALTER TABLE nodes ADD COLUMN node_version TEXT NOT NULL DEFAULT '';
-- 节点侧 frps 是否在跑（由节点自己上报，和面板的 enabled 是两回事）
ALTER TABLE nodes ADD COLUMN frps_running INTEGER NOT NULL DEFAULT 0;

-- 一次性部署令牌：面板生成，节点用它换取自己的管理密钥。
CREATE TABLE IF NOT EXISTS node_tokens (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    token_hash TEXT    NOT NULL UNIQUE,
    name       TEXT    NOT NULL DEFAULT 'node',
    -- 生成时预设的节点名，部署时生效
    expires_at TEXT    NOT NULL,
    used_at    TEXT,
    created_at TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_node_token_expires ON node_tokens (expires_at);
