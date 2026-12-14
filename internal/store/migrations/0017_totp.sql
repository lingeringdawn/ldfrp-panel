-- 两步验证（TOTP）。
--
-- 密钥明文存库：数据库泄露本身就是灾难级事件，那时再强的加密也挡不住
-- 攻击者从同一台机器上读走密钥文件。不额外引入一层需要维护的密钥。
--
-- totp_enabled 单独存一列而不是靠 secret 是否为空判断：启用流程是
-- 「先生成密钥 → 用户扫码 → 确认一次验证码 → 才生效」，中间那个状态
-- 必须能和「已启用」区分开，否则扫了码没确认就开始要求验证码。

ALTER TABLE users ADD COLUMN totp_secret  TEXT    NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0;
