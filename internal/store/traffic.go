package store

import (
	"context"
	"time"
)

// TrafficPoint 是某一天的上下行字节数。
type TrafficPoint struct {
	Day      string
	BytesIn  int64
	BytesOut int64
}

// Traffic 负责按天聚合的流量读写。
type Traffic struct {
	db *DB
}

// NewTraffic 创建仓储。
func NewTraffic(db *DB) *Traffic { return &Traffic{db: db} }

// AddUser 累加某个用户当天的流量。
func (r *Traffic) AddUser(ctx context.Context, userID int64, day string, in, out int64) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO traffic_daily (user_id, day, bytes_in, bytes_out)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id, day) DO UPDATE SET
			bytes_in = bytes_in + excluded.bytes_in,
			bytes_out = bytes_out + excluded.bytes_out
	`, userID, day, in, out)

	return err
}

// AddNode 累加某个节点当天的流量。
func (r *Traffic) AddNode(ctx context.Context, nodeID int64, day string, in, out int64) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO node_traffic_daily (node_id, day, bytes_in, bytes_out)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (node_id, day) DO UPDATE SET
			bytes_in = bytes_in + excluded.bytes_in,
			bytes_out = bytes_out + excluded.bytes_out
	`, nodeID, day, in, out)

	return err
}

// TodayByUser 返回某个用户今天的流量。
func (r *Traffic) TodayByUser(ctx context.Context, userID int64) (TrafficPoint, error) {
	return r.point(ctx,
		`SELECT day, bytes_in, bytes_out FROM traffic_daily WHERE user_id = ? AND day = ?`,
		userID, Today())
}

// TodayByNode 返回某个节点今天的流量。
func (r *Traffic) TodayByNode(ctx context.Context, nodeID int64) (TrafficPoint, error) {
	return r.point(ctx,
		`SELECT day, bytes_in, bytes_out FROM node_traffic_daily WHERE node_id = ? AND day = ?`,
		nodeID, Today())
}

// point 查单条记录，没有时返回零值而不是错误。
func (r *Traffic) point(ctx context.Context, query string, args ...any) (TrafficPoint, error) {
	var p TrafficPoint

	err := r.db.QueryRowContext(ctx, query, args...).Scan(&p.Day, &p.BytesIn, &p.BytesOut)

	if err != nil {
		if IsNotFound(err) {
			return TrafficPoint{Day: Today()}, nil
		}

		return p, err
	}

	return p, nil
}

// SeriesByUser 返回最近 days 天某用户的每日流量，缺失的日期补零。
func (r *Traffic) SeriesByUser(ctx context.Context, userID int64, days int) ([]TrafficPoint, error) {
	return r.series(ctx,
		`SELECT day, bytes_in, bytes_out FROM traffic_daily
		 WHERE user_id = ? AND day >= ? ORDER BY day ASC`,
		userID, startDay(days))
}

// SeriesByNode 返回最近 days 天某节点的每日流量。
func (r *Traffic) SeriesByNode(ctx context.Context, nodeID int64, days int) ([]TrafficPoint, error) {
	return r.series(ctx,
		`SELECT day, bytes_in, bytes_out FROM node_traffic_daily
		 WHERE node_id = ? AND day >= ? ORDER BY day ASC`,
		nodeID, startDay(days))
}

func (r *Traffic) series(ctx context.Context, query string, args ...any) ([]TrafficPoint, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	found := map[string]TrafficPoint{}

	for rows.Next() {
		var p TrafficPoint
		if err := rows.Scan(&p.Day, &p.BytesIn, &p.BytesOut); err != nil {
			return nil, err
		}

		found[p.Day] = p
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 数据库里没有的日期补零，前端画图时不用自己处理空洞
	return fillDays(found, 30), nil
}

// fillDays 把稀疏结果补成连续日期。
func fillDays(found map[string]TrafficPoint, maxDays int) []TrafficPoint {
	out := make([]TrafficPoint, 0, maxDays)

	for i := maxDays - 1; i >= 0; i-- {
		day := time.Now().UTC().AddDate(0, 0, -i).Format("2006-01-02")

		if p, ok := found[day]; ok {
			out = append(out, p)
		} else {
			out = append(out, TrafficPoint{Day: day})
		}
	}

	return out
}

// startDay 返回 days 天前的日期字符串。
func startDay(days int) string {
	return time.Now().UTC().AddDate(0, 0, -(days - 1)).Format("2006-01-02")
}

// SumByUser 返回某个用户的历史总流量。
func (r *Traffic) SumByUser(ctx context.Context, userID int64) (in, out int64, err error) {
	err = r.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(bytes_in), 0), COALESCE(SUM(bytes_out), 0)
		 FROM traffic_daily WHERE user_id = ?`, userID).Scan(&in, &out)

	return in, out, err
}

// TopUsers 返回最近 days 天流量最高的用户。
func (r *Traffic) TopUsers(ctx context.Context, days, limit int) ([]struct {
	UserID   int64
	Username string
	Bytes    int64
}, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT t.user_id, u.username, SUM(t.bytes_in + t.bytes_out) AS total
		FROM traffic_daily t
		JOIN users u ON u.id = t.user_id
		WHERE t.day >= ?
		GROUP BY t.user_id
		ORDER BY total DESC
		LIMIT ?
	`, startDay(days), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []struct {
		UserID   int64
		Username string
		Bytes    int64
	}

	for rows.Next() {
		var row struct {
			UserID   int64
			Username string
			Bytes    int64
		}

		if err := rows.Scan(&row.UserID, &row.Username, &row.Bytes); err != nil {
			return nil, err
		}

		out = append(out, row)
	}

	return out, rows.Err()
}

// SiteToday 汇总今天所有用户的流量。
//
// 管理侧概览用：管理员关心的是整站跑了多少，不是某个账号的用量。
func (r *Traffic) SiteToday(ctx context.Context) (TrafficPoint, error) {
	var p TrafficPoint

	err := r.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(bytes_in), 0), COALESCE(SUM(bytes_out), 0)
		FROM traffic_daily WHERE day = ?`, Today()).Scan(&p.BytesIn, &p.BytesOut)

	return p, err
}
