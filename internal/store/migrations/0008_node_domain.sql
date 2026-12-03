-- 每个节点自己的隧道域名后缀。
--
-- 之前后缀是全局的一个设置，所有节点共用。单节点没问题，多节点就会错：
-- 域名解析在 DNS 层，它不知道隧道建在哪个节点上。共用一个后缀时
-- 「解析指向节点 A、隧道却在节点 B」必然发生，访问直接 404。
--
-- 改成每个节点带自己的后缀，隧道建在哪个节点就用那个后缀，
-- 证书也按后缀各签一张。
ALTER TABLE nodes ADD COLUMN domain_suffix TEXT NOT NULL DEFAULT '';

-- 把原来的全局后缀搬到已有节点上：升级后行为不变，
-- 部署者再按需要给不同节点改成不同后缀。
UPDATE nodes
SET domain_suffix = COALESCE(
    (SELECT value FROM settings WHERE key = 'tunnel.domain_suffix'),
    ''
)
WHERE domain_suffix = '';
