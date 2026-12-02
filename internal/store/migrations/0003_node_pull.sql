-- 星型架构：节点主动连控制台。
--
-- 节点不再监听管理 API，所以 admin_port / admin_secret 不再使用
-- （SQLite 删列代价高，留着但代码不再读写）。
--
-- 取而代之的是 node_key_hash：控制台在注册时发给节点一个长期密钥，
-- 库表只存哈希。节点每次心跳带上它，控制台据此认出是哪个节点。

ALTER TABLE nodes ADD COLUMN node_key_hash TEXT NOT NULL DEFAULT '';

-- 节点注册时上报的身份信息
ALTER TABLE nodes ADD COLUMN hostname    TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN public_ip   TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN node_ver    TEXT NOT NULL DEFAULT '';

-- 最后一次心跳时间。列表页用它判断在线/离线。
ALTER TABLE nodes ADD COLUMN heartbeat_at TEXT;

-- 配置版本：控制台每改一次节点配置就 +1，
-- 节点心跳时把自己的版本带上来，不一致时才拉新配置。
ALTER TABLE nodes ADD COLUMN config_version INTEGER NOT NULL DEFAULT 0;

-- 节点当前生效的配置版本，用于判断是否已经同步
ALTER TABLE nodes ADD COLUMN applied_version INTEGER NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_nodes_node_key ON nodes (node_key_hash);
CREATE INDEX IF NOT EXISTS idx_nodes_heartbeat ON nodes (heartbeat_at);

-- 部署令牌补充：记录是哪个管理员生成的，便于审计
ALTER TABLE node_tokens ADD COLUMN created_by INTEGER NOT NULL DEFAULT 0;
