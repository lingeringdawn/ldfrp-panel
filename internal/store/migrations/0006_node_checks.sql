-- 节点自检结果。
--
-- 存成 JSON 而不是关系表：这是一份「最近一次的快照」，
-- 只会整体读写，拆成表的收益远小于多一张表的心智负担。
-- 节点离线时也能看到它最后一次自检的样子，这比清空更有用。

ALTER TABLE nodes ADD COLUMN checks_json TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN checks_at   TEXT NOT NULL DEFAULT '';
