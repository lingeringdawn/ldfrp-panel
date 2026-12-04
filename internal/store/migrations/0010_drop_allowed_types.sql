-- 隧道类型改为按节点实际能力判断，不再单独配置。
--
-- HTTP / HTTPS 看这个节点有没有对应的对外端口，TCP / UDP 看有没有
-- 可分配的端口段。这些字段本来就在，多一个 allowed_types 只会出现
-- 「填了 tcp 但端口段是空的」这种自相矛盾的配置。
ALTER TABLE nodes DROP COLUMN allowed_types;
