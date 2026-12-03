package web

import (
	"context"
	"net/http"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 流量展示：站点趋势与用户排行。
//
// 数据来自 traffic_daily（按用户按天），由节点心跳上报的累计值换算而来。

// TrafficDay 是趋势图里的一个点。
type TrafficDay struct {
	Day   string
	In    int64
	Out   int64
	Total int64
	// Ratio 是相对峰值的百分比（0–100），用于画柱状图
	Ratio int
}

// trafficSeries 把日统计整理成连续的序列，缺的天补零。
//
// userID 传 0 表示全站汇总。
func (s *Server) trafficSeries(ctx context.Context, userID int64, days int) ([]TrafficDay, int64, int64) {
	var (
		rows []store.TrafficPoint
		err  error
	)

	traffic := store.NewTraffic(s.db)

	if userID > 0 {
		rows, err = traffic.SeriesByUser(ctx, userID, days)
	} else {
		// 全站汇总：把每个用户的日数据加起来
		rows, err = s.siteSeries(ctx, days)
	}

	if err != nil {
		s.log.Warn("读取流量失败", "err", err)

		return nil, 0, 0
	}

	byDay := make(map[string]store.TrafficPoint, len(rows))
	for _, p := range rows {
		byDay[p.Day] = p
	}

	points := make([]TrafficDay, 0, days)

	var totalIn, totalOut int64

	// 用 UTC 定日期，和 store.Today() 保持一致。
	//
	// 流量是按 UTC 自然日切分的（见 store.TrafficRecorder），
	// 这里如果跟着服务器时区走，跨过零点那几小时就会出现
	// 「页面列了 12-03，数据其实记在 12-02」的错位。
	now := time.Now().UTC()

	for i := days - 1; i >= 0; i-- {
		day := now.AddDate(0, 0, -i).Format("2006-01-02")
		p := byDay[day]

		points = append(points, TrafficDay{
			Day:   day,
			In:    p.BytesIn,
			Out:   p.BytesOut,
			Total: p.BytesIn + p.BytesOut,
		})

		totalIn += p.BytesIn
		totalOut += p.BytesOut
	}

	// 按峰值归一化，柱状图才有直观的高度
	var peak int64

	for _, p := range points {
		if p.Total > peak {
			peak = p.Total
		}
	}

	if peak > 0 {
		for i := range points {
			points[i].Ratio = int(points[i].Total * 100 / peak)
		}
	}

	return points, totalIn, totalOut
}

// siteSeries 汇总全站的每日流量。
func (s *Server) siteSeries(ctx context.Context, days int) ([]store.TrafficPoint, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT day, SUM(bytes_in), SUM(bytes_out)
		FROM traffic_daily
		WHERE day >= ?
		GROUP BY day
		ORDER BY day ASC
	`, time.Now().AddDate(0, 0, -days).Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []store.TrafficPoint

	for rows.Next() {
		var p store.TrafficPoint

		if err := rows.Scan(&p.Day, &p.BytesIn, &p.BytesOut); err != nil {
			return nil, err
		}

		out = append(out, p)
	}

	return out, rows.Err()
}

// adminTrafficPage 展示全站流量。
func (s *Server) adminTrafficPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	series, siteIn, siteOut := s.trafficSeries(ctx, 0, 14)

	// 按用户排行：直接读日统计求和
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.username, u.group_name,
		       SUM(t.bytes_in) AS in_bytes, SUM(t.bytes_out) AS out_bytes
		FROM traffic_daily t
		JOIN users u ON u.id = t.user_id
		GROUP BY u.id
		ORDER BY (SUM(t.bytes_in) + SUM(t.bytes_out)) DESC
		LIMIT 30
	`)
	if err != nil {
		s.log.Error("读取流量排行失败", "err", err)
	}

	type row struct {
		ID       int64
		Username string
		Group    string
		In       int64
		Out      int64
	}

	var list []row

	if rows != nil {
		defer rows.Close()

		for rows.Next() {
			var x row

			if err := rows.Scan(&x.ID, &x.Username, &x.Group, &x.In, &x.Out); err != nil {
				break
			}

			list = append(list, x)
		}
	}

	d := s.newPage(w, r, "流量", "admin-traffic")
	d["Series"] = series
	d["SiteIn"] = siteIn
	d["SiteOut"] = siteOut
	d["Rows"] = list

	s.render(w, r, http.StatusOK, "admin_traffic", d)
}
