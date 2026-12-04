-- 节点的入口能力改为按实测记录。
--
-- 配置里写了 entry_http_port = 80，不等于 80 真的绑上了：80 被别的
-- 服务占着是常事。节点每次心跳把实际绑定的端口报上来，控制台按它
-- 判断这台节点能跑哪几种隧道，不再靠人工配置对齐。
ALTER TABLE nodes ADD COLUMN live_entry_http INTEGER NOT NULL DEFAULT 0;
ALTER TABLE nodes ADD COLUMN live_entry_https INTEGER NOT NULL DEFAULT 0;
