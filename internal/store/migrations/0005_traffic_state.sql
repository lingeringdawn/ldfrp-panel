-- 代理流量的增量计算状态。
--
-- frps 报的是「当日累计」，不是增量。直接覆盖会出错：
--   - 多个节点各自的累计值不能相加
--   - frps 重启后累计归零，覆盖会丢掉之前的数据
--
-- 所以按 (节点, 代理) 记住上次见到的值，每次用差值累加到日统计。

CREATE TABLE IF NOT EXISTS proxy_traffic_state (
    node_id    INTEGER NOT NULL,
    proxy_name TEXT    NOT NULL,
    -- 代理名里带用户名，重建时不用再查隧道表
    frp_user   TEXT    NOT NULL DEFAULT '',
    bytes_in   INTEGER NOT NULL DEFAULT 0,
    bytes_out  INTEGER NOT NULL DEFAULT 0,
    -- 累计值所属的日期，跨天时归零重算
    day        TEXT    NOT NULL DEFAULT '',
    updated_at TEXT    NOT NULL,
    PRIMARY KEY (node_id, proxy_name)
);

CREATE INDEX IF NOT EXISTS idx_proxy_traffic_day ON proxy_traffic_state (day);
