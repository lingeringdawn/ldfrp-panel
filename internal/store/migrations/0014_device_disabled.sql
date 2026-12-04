-- 设备可以临时停用，之后恢复。
--
-- 撤销是作废身份、要重新绑定；停用只是让这台设备的 frpc 停下来，
-- 配置保留，恢复后继续用。
ALTER TABLE devices ADD COLUMN disabled_at TEXT;
