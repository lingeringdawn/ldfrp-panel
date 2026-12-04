-- 流量按字节记。
--
-- 原来累加的是整 MB：每次心跳把增量除以 1MB 再相加，不到 1MB 的部分
-- 直接丢掉。心跳 20–30 秒一次，等于只有超过 35 KB/s 的隧道才会被统计，
-- 大多数隧道的流量永远归零，配额也就永远不会触发。
--
-- 改成先记字节，展示和配额判断再换算。老的 MB 值留着做迁移起点。
ALTER TABLE users ADD COLUMN traffic_used_bytes INTEGER NOT NULL DEFAULT 0;

UPDATE users SET traffic_used_bytes = traffic_used_mb * 1024 * 1024 WHERE traffic_used_mb > 0;
