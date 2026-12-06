package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ProxyTraffic 是某个代理的累计流量，来自 frps dashboard。
type ProxyTraffic struct {
	Name     string
	FrpUser  string
	BytesIn  int64
	BytesOut int64
}

// TrafficRecorder 把 frps 上报的累计值换算成增量并入库。
//
// frps 报的是当日累计，所以要用「当前值 - 上次值」得到增量，
// 再累加到用户的日统计里。跨天或 frps 重启时累计会归零，
// 这时把当前值整个当作增量。
type TrafficRecorder struct {
	db *DB
}

// NewTrafficRecorder 创建记录器。
func NewTrafficRecorder(db *DB) *TrafficRecorder {
	return &TrafficRecorder{db: db}
}

// Record 处理一个节点上报的一批代理流量。
//
// 返回本次实际累加的字节数，便于日志核对。
func (r *TrafficRecorder) Record(ctx context.Context, nodeID int64, stats []ProxyTraffic) (in, out int64, err error) {
	if len(stats) == 0 {
		return 0, 0, nil
	}

	today := Today()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}

	defer func() { _ = tx.Rollback() }()

	// 这批代理此刻存在于 frps 上——顺手记下它们还活着。
	// 和流量入库放同一个事务：一次心跳只开一次写，也不需要多查一遍。
	//
	// 这一步不能因为「没有流量」就跳过：一条空闲但连着客户端的隧道，
	// 同样是运行中的。
	seen := make([]ProxySeenEntry, 0, len(stats))

	for _, s := range stats {
		if s.Name == "" {
			continue
		}

		seen = append(seen, ProxySeenEntry{Name: s.Name, FrpUser: s.FrpUser})
	}

	if err := NewProxySeen(r.db).touch(ctx, tx, nodeID, seen); err != nil {
		return 0, 0, err
	}

	for _, s := range stats {
		if s.Name == "" {
			continue
		}

		deltaIn, deltaOut, err := r.delta(ctx, tx, nodeID, s, today)
		if err != nil {
			return 0, 0, err
		}

		if deltaIn == 0 && deltaOut == 0 {
			continue
		}

		// 按 frp 用户名找到面板用户，累加到当日统计
		if uid := r.userIDOf(ctx, tx, s.FrpUser); uid > 0 {
			if err := addDaily(ctx, tx, uid, today, deltaIn, deltaOut); err != nil {
				return 0, 0, err
			}
		}

		in += deltaIn
		out += deltaOut
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}

	return in, out, nil
}

// delta 算出一个代理相对上次的增量，并更新记录。
func (r *TrafficRecorder) delta(
	ctx context.Context,
	tx *sql.Tx,
	nodeID int64,
	s ProxyTraffic,
	today string,
) (int64, int64, error) {
	var (
		lastIn  int64
		lastOut int64
		lastDay string
	)

	err := tx.QueryRowContext(ctx, `
		SELECT bytes_in, bytes_out, day FROM proxy_traffic_state
		WHERE node_id = ? AND proxy_name = ?
	`, nodeID, s.Name).Scan(&lastIn, &lastOut, &lastDay)

	switch {
	case err == sql.ErrNoRows:
		// 第一次见到这个代理：当前值就是全部增量
		lastIn, lastOut, lastDay = 0, 0, today

	case err != nil:
		return 0, 0, err

	case lastDay != today:
		// 跨天了：frps 的累计值已归零重算，基准也要跟着归零
		lastIn, lastOut = 0, 0
	}

	// 负增量有两种来源，这里区分不了：
	//
	//   1. frps 重启，当天的累计归零
	//   2. 一条活跃连接刚断开、frp 还没把它的字节数补进累计，
	//      而节点的 ss 采样里它已经消失了（两者之间的窗口）
	//
	// 统一按 0 处理：最坏情况是漏掉一个采样周期的量，但绝不会重复计算。
	// 若按「当前值即增量」处理，第 2 种情况会把整条隧道的累计再加一遍。
	deltaIn := s.BytesIn - lastIn
	if deltaIn < 0 {
		deltaIn = 0
	}

	deltaOut := s.BytesOut - lastOut
	if deltaOut < 0 {
		deltaOut = 0
	}

	// 没有新流量就不回写基准。
	//
	// 空闲隧道每 30 秒也会走到这里，无条件 UPDATE 等于凭空制造写入：
	// 每次都要碰 WAL、占 IO，而 updated_at 只写不读，没有任何收益。
	//
	// 三种情况仍然要写：
	//   1. 有增量——记下来
	//   2. 跨天——要把 day 换成新的
	//   3. 回落（当前值比基准小）——frps 重启后累计归零，
	//      基准必须跟着归位，否则它会一直卡在旧的大值上，
	//      之后真实的流量都会被算成负增量丢掉
	fell := s.BytesIn < lastIn || s.BytesOut < lastOut

	if !fell && deltaIn == 0 && deltaOut == 0 && lastDay == today {
		return 0, 0, nil
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO proxy_traffic_state
			(node_id, proxy_name, frp_user, bytes_in, bytes_out, day, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (node_id, proxy_name) DO UPDATE SET
			frp_user   = excluded.frp_user,
			bytes_in   = excluded.bytes_in,
			bytes_out  = excluded.bytes_out,
			day        = excluded.day,
			updated_at = excluded.updated_at
	`, nodeID, s.Name, s.FrpUser, s.BytesIn, s.BytesOut, today, Now())
	if err != nil {
		return 0, 0, err
	}

	return deltaIn, deltaOut, nil
}

// userIDOf 按 frp 用户名找面板用户。
func (r *TrafficRecorder) userIDOf(ctx context.Context, tx *sql.Tx, frpUser string) int64 {
	if frpUser == "" {
		return 0
	}

	var id int64

	if err := tx.QueryRowContext(ctx,
		// 每台设备一个 frp 用户，流量归到设备所属的面板账号
		`SELECT user_id FROM devices WHERE frp_user = ?`, frpUser).Scan(&id); err != nil {
		return 0
	}

	return id
}

// addDaily 把增量累加到用户当日统计，同时更新用户的当月已用。
func addDaily(ctx context.Context, tx *sql.Tx, userID int64, day string, in, out int64) error {
	// 按字节累加。原来先除以 1MB 再相加，每个心跳不足 1MB 的部分直接
	// 丢掉——心跳二十几秒一次，等于只有跑到几十 KB/s 以上的隧道才会被
	// 统计，配额永远触发不了。
	_, err := tx.ExecContext(ctx, `
		INSERT INTO traffic_daily (user_id, day, bytes_in, bytes_out)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id, day) DO UPDATE SET
			bytes_in  = bytes_in + excluded.bytes_in,
			bytes_out = bytes_out + excluded.bytes_out
	`, userID, day, in, out)
	if err != nil {
		return fmt.Errorf("写入日流量失败：%w", err)
	}

	if delta := in + out; delta > 0 {
		// traffic_used_bytes 是准数，traffic_used_mb 只是展示用的换算，
		// 从字节数除出来，避免两处各算一遍对不上。
		if _, err := tx.ExecContext(ctx, `
			UPDATE users SET
				traffic_used_bytes = traffic_used_bytes + ?,
				traffic_used_mb    = (traffic_used_bytes + ?) / (1024 * 1024),
				updated_at         = ?
			WHERE id = ?`,
			delta, delta, Now(), userID); err != nil {
			return fmt.Errorf("更新用户流量失败：%w", err)
		}
	}

	return nil
}

// ResetMonth 把上月之前的日统计清掉，避免无限增长。
//
// 保留最近 90 天：够看趋势，也不至于让表无限变大。
func (r *TrafficRecorder) ResetMonth(ctx context.Context) error {
	cutoff := time.Now().AddDate(0, 0, -90).Format("2006-01-02")

	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM traffic_daily WHERE day < ?`, cutoff); err != nil {
		return err
	}

	_, err := r.db.ExecContext(ctx,
		`DELETE FROM proxy_traffic_state WHERE day < ?`, cutoff)

	return err
}
