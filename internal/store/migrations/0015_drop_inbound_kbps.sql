-- 清理限速字段的命名。
--
-- 入向限速从未生效：frp 只有一个限速值，读写共用同一个令牌桶（见
-- pkg/util/limit 里 NewReader / NewWriter 拿到的是同一个 rate.Limiter），
-- 不存在单独限制入向的配置。表单里也没有对应输入框，读出来永远是 0。
-- 直接删掉，留着会让人以为入向限速可配。
ALTER TABLE groups DROP COLUMN inbound_kbps;
ALTER TABLE users DROP COLUMN inbound_kbps;

-- outbound 这个名字同样在暗示只有出方向受限，与实际的「双向合计」不符。
-- 改叫 bandwidth，与 frp 的 BandwidthLimit 术语对齐。
ALTER TABLE groups RENAME COLUMN outbound_kbps TO bandwidth_kbps;
ALTER TABLE users RENAME COLUMN outbound_kbps TO bandwidth_kbps;
