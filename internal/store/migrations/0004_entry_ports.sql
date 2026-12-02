-- 节点的入口端口改为可配置。
--
-- 之前写死 80/443：机器上有 nginx 之类的服务占着时，入口就起不来，
-- 而且没法像控制台那样避开被占用的端口。
--
-- 0 表示不启用该入口。

ALTER TABLE nodes ADD COLUMN entry_http_port  INTEGER NOT NULL DEFAULT 80;
ALTER TABLE nodes ADD COLUMN entry_https_port INTEGER NOT NULL DEFAULT 443;
