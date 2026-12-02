-- 设备绑定令牌。
--
-- 取代原来的 pair_codes（8 位易读配对码）。两者结构一样，
-- 区别只在令牌形态：长随机串而不是 AB3D-7FK2。
--
-- 不直接改 pair_codes 的原因：旧表里的记录已经没有任何用途
-- （码都在 10 分钟内过期），建新表比原地改字段更干净。

CREATE TABLE IF NOT EXISTS device_tokens (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash TEXT    NOT NULL UNIQUE,
    name       TEXT    NOT NULL DEFAULT '设备',
    expires_at TEXT    NOT NULL,
    used_at    TEXT,
    created_at TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_device_token_user ON device_tokens (user_id);

-- 旧表留着不动：万一有人正在用旧版客户端配对，还能正常工作一次。
-- 等确认没人在用之后再删。
