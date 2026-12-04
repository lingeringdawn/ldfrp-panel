-- 允许的隧道类型、自动子域名长度，改为每个节点各自配置。
--
-- 之前这两项是全局设置，所有节点共用。但节点之间的差异很实际：
-- 带宽小的只适合 TCP，给公网用户用的需要限制类型，内部节点可以放开。
-- 端口段早就是节点级的（allow_ports），这两项跟着一起下放。
ALTER TABLE nodes ADD COLUMN allowed_types TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN subdomain_length INTEGER NOT NULL DEFAULT 0;

-- 空值表示沿用默认，这里把全局设置搬下来，升级后行为不变
UPDATE nodes
SET allowed_types = COALESCE(
    (SELECT value FROM settings WHERE key = 'tunnel.allowed_types'),
    ''
)
WHERE allowed_types = '';

UPDATE nodes
SET subdomain_length = COALESCE(
    CAST((SELECT value FROM settings WHERE key = 'tunnel.subdomain_length') AS INTEGER),
    0
)
WHERE subdomain_length = 0;
