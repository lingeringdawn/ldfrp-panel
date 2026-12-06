-- 记录每条 frp 代理最近一次出现在节点上报里的时间。
--
-- 节点每次心跳都会把 frps 当前的代理列表带上来（就是采流量的那份数据）。
-- 有它才能回答「这条隧道此刻是不是真的在跑」——设备在线只说明客户端活着，
-- 不代表 frpc 连上了节点、代理注册成功了。
--
-- 只记时间戳，不记业务数据：判活看新鲜度，过期清理交给 housekeeping。

CREATE TABLE IF NOT EXISTS proxy_seen (
    node_id    INTEGER NOT NULL,
    proxy_name TEXT    NOT NULL,
    frp_user   TEXT    NOT NULL DEFAULT '',
    seen_at    TEXT    NOT NULL,
    PRIMARY KEY (node_id, proxy_name)
);

CREATE INDEX IF NOT EXISTS idx_proxy_seen_user ON proxy_seen (frp_user, seen_at);
