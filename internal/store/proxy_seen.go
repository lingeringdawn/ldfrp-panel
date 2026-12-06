package store

import (
	"context"
	"database/sql"
	"time"
)

// ProxySeen 记录每条 frp 代理最近一次被节点上报的时间。
//
// 用途只有一个：判断某条隧道此刻是否真的在跑。设备在线只说明客户端还在
// 心跳，不代表 frpc 连上了节点、代理注册成功——本地服务没起、节点换了、
// 隧道被停用，都会让隧道名在 frps 的代理列表里消失，而设备仍然在线。
type ProxySeen struct {
	db *DB
}

// ProxySeenWindow 是「还活着」的判定窗口（秒）。
//
// 节点每 30 秒心跳一次，留三个周期：偶尔丢一两次心跳不至于把正在跑的
// 隧道判成停掉。
const ProxySeenWindow = 90

// NewProxySeen 创建代理存活记录的仓储。
func NewProxySeen(db *DB) *ProxySeen { return &ProxySeen{db: db} }

// ProxySeenEntry 是上报里的一条代理。
type ProxySeenEntry struct {
	Name    string
	FrpUser string
}

// touch 记下这批代理的最新出现时间。
//
// 在流量入库的同一个事务里调用：代理列表就是这次心跳带上来的 frps 现状，
// 没必要再多查一次。
func (r *ProxySeen) touch(ctx context.Context, tx *sql.Tx, nodeID int64, entries []ProxySeenEntry) error {
	now := Now()

	for _, e := range entries {
		if e.Name == "" {
			continue
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO proxy_seen (node_id, proxy_name, frp_user, seen_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT (node_id, proxy_name) DO UPDATE SET
				frp_user = excluded.frp_user,
				seen_at  = excluded.seen_at
		`, nodeID, e.Name, e.FrpUser, now); err != nil {
			return err
		}
	}

	return nil
}

// Running 返回这个 frp 用户下当前仍在跑的代理名。
//
// 只认 ProxySeenWindow 内出现过的：超出窗口说明节点已经不再上报它，
// 要么隧道被停用，要么 frpc 掉线，要么本地服务挂了。
func (r *ProxySeen) Running(ctx context.Context, frpUser string) (map[string]bool, error) {
	cutoff := time.Now().UTC().
		Add(-ProxySeenWindow * time.Second).
		Format("2006-01-02 15:04:05")

	rows, err := r.db.QueryContext(ctx, `
		SELECT proxy_name FROM proxy_seen
		WHERE frp_user = ? AND seen_at >= ?
	`, frpUser, cutoff)
	if err != nil {
		return nil, err
	}

	defer func() { _ = rows.Close() }()

	out := map[string]bool{}

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}

		out[name] = true
	}

	return out, rows.Err()
}

// Cleanup 删除很久没有出现的记录。
func (r *ProxySeen) Cleanup(ctx context.Context, keepDays int) error {
	cutoff := time.Now().UTC().
		AddDate(0, 0, -keepDays).
		Format("2006-01-02 15:04:05")

	_, err := r.db.ExecContext(ctx,
		`DELETE FROM proxy_seen WHERE seen_at < ?`, cutoff)

	return err
}
