-- 每台设备一个独立的 frp 用户。
--
-- 原来是每个面板用户一个 frp 用户，同一账号下所有设备共用同一个身份：
-- 撤销其中一台，其余设备也跟着没了身份，也没法单独作废某一台。
--
-- 改成设备各自一个，面板账号和 frp 身份彻底分开：
--   frp_user 只用来在 frps 上标识这台设备，和登录账号无关
--   撤销一台设备就作废它自己那一个
ALTER TABLE devices ADD COLUMN frp_user TEXT NOT NULL DEFAULT '';

-- 老数据补上，避免空值撞唯一索引的语义问题
UPDATE devices SET frp_user = 'd_' || lower(hex(randomblob(6))) WHERE frp_user = '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_devices_frp_user ON devices(frp_user);
