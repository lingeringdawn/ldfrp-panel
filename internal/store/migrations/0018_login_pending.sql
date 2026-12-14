-- 待验证的两步登录。
--
-- 密码对、但账号开了 TOTP 时，先把登录挂起：生成一枚短期令牌放进 cookie，
-- 用户去 /login/2fa 输完动态码才真正建会话。
--
-- 单独一张表而不是复用 sessions：会话一旦存在就意味着「已认证」，
-- 让未过第二步的请求也拿着一张 session 太容易出错，迟早有人写漏。

CREATE TABLE IF NOT EXISTS login_pending (
    token      TEXT    PRIMARY KEY,
    user_id    INTEGER NOT NULL,
    expires_at TEXT    NOT NULL,
    created_at TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_login_pending_expiry ON login_pending (expires_at);
