package store

import (
	"context"
	"fmt"
)

// Group 是配额模板。
type Group struct {
	ID             int64
	Name           string
	DisplayName    string
	TunnelLimit    int
	DeviceLimit    int
	TrafficLimitMB int64
	InboundKbps    int
	OutboundKbps   int
	Level          int
	PortMin        int
	PortMax        int
	PortMode       string // random | custom
	IsAdmin        bool
	CreatedAt      string
}

// GroupQuota 是从组里取出的额度部分，注册与换组时用。
type GroupQuota struct {
	TunnelLimit    int
	DeviceLimit    int
	TrafficLimitMB int64
	InboundKbps    int
	OutboundKbps   int
}

// Groups 是 groups 表的仓储。
type Groups struct {
	db *DB
}

// NewGroups 创建仓储。
func NewGroups(db *DB) *Groups { return &Groups{db: db} }

const groupColumns = `id, name, display_name, tunnel_limit, device_limit,
	traffic_limit_mb, inbound_kbps, outbound_kbps, level, port_min, port_max,
	port_mode, is_admin, created_at`

func scanGroup(row interface{ Scan(...any) error }) (*Group, error) {
	var (
		g       Group
		isAdmin int
	)

	err := row.Scan(
		&g.ID, &g.Name, &g.DisplayName, &g.TunnelLimit, &g.DeviceLimit,
		&g.TrafficLimitMB, &g.InboundKbps, &g.OutboundKbps, &g.Level,
		&g.PortMin, &g.PortMax, &g.PortMode, &isAdmin, &g.CreatedAt,
	)
	if err != nil {
		return nil, err
	}

	g.IsAdmin = isAdmin == 1

	return &g, nil
}

// List 返回全部用户组，按等级降序。
func (r *Groups) List(ctx context.Context) ([]*Group, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+groupColumns+` FROM groups ORDER BY level DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Group

	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, g)
	}

	return out, rows.Err()
}

// Find 按名字查组。
func (r *Groups) Find(ctx context.Context, name string) (*Group, error) {
	return scanGroup(r.db.QueryRowContext(ctx,
		`SELECT `+groupColumns+` FROM groups WHERE name = ?`, name))
}

// Quota 返回该组的额度快照。
func (r *Groups) Quota(ctx context.Context, name string) (GroupQuota, error) {
	g, err := r.Find(ctx, name)
	if err != nil {
		return GroupQuota{}, err
	}

	return GroupQuota{
		TunnelLimit:    g.TunnelLimit,
		DeviceLimit:    g.DeviceLimit,
		TrafficLimitMB: g.TrafficLimitMB,
		InboundKbps:    g.InboundKbps,
		OutboundKbps:   g.OutboundKbps,
	}, nil
}

// IsAdmin 判断某个组是否具备管理员权限。
func (r *Groups) IsAdmin(ctx context.Context, name string) bool {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM groups WHERE name = ? AND is_admin = 1`, name).Scan(&n)

	return err == nil && n > 0
}

// LevelOf 返回某个组的等级，找不到时按 0 处理。
func (r *Groups) LevelOf(ctx context.Context, name string) int {
	var level int

	if err := r.db.QueryRowContext(ctx,
		`SELECT level FROM groups WHERE name = ?`, name).Scan(&level); err != nil {
		return 0
	}

	return level
}

// fillPortDefaults 补齐端口策略的默认值。
//
// 调用方（尤其是只提交配额的表单）常常不填这三项。port_mode 为空会直接
// 撞上表里的 CHECK 约束，另外两个留 0 则是没有任何端口可用。
func fillPortDefaults(g *Group) {
	if g.PortMode == "" {
		g.PortMode = "random"
	}

	if g.PortMin <= 0 {
		g.PortMin = 30000
	}

	if g.PortMax <= 0 {
		g.PortMax = 39999
	}
}

// Create 新建组。
func (r *Groups) Create(ctx context.Context, g *Group) (int64, error) {
	fillPortDefaults(g)

	isAdmin := 0
	if g.IsAdmin {
		isAdmin = 1
	}

	res, err := r.db.ExecContext(ctx, `
		INSERT INTO groups (
			name, display_name, tunnel_limit, device_limit, traffic_limit_mb,
			inbound_kbps, outbound_kbps, level, port_min, port_max, port_mode,
			is_admin, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		g.Name, g.DisplayName, g.TunnelLimit, g.DeviceLimit, g.TrafficLimitMB,
		g.InboundKbps, g.OutboundKbps, g.Level, g.PortMin, g.PortMax, g.PortMode,
		isAdmin, Now(),
	)
	if err != nil {
		return 0, fmt.Errorf("创建用户组失败：%w", err)
	}

	return res.LastInsertId()
}

// Update 更新组配置。
func (r *Groups) Update(ctx context.Context, g *Group) error {
	fillPortDefaults(g)

	isAdmin := 0
	if g.IsAdmin {
		isAdmin = 1
	}

	_, err := r.db.ExecContext(ctx, `
		UPDATE groups
		SET display_name = ?, tunnel_limit = ?, device_limit = ?, traffic_limit_mb = ?,
		    inbound_kbps = ?, outbound_kbps = ?, level = ?, port_min = ?, port_max = ?,
		    port_mode = ?, is_admin = ?
		WHERE name = ?
	`,
		g.DisplayName, g.TunnelLimit, g.DeviceLimit, g.TrafficLimitMB,
		g.InboundKbps, g.OutboundKbps, g.Level, g.PortMin, g.PortMax,
		g.PortMode, isAdmin, g.Name)

	return err
}

// Delete 删除组。调用方要先确认组里没有用户。
func (r *Groups) Delete(ctx context.Context, name string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM groups WHERE name = ?`, name)

	return err
}

// EnsureDefaults 在空库上写入内置组，首次启动时调用。
//
// 管理员组的 name 固定为 admin，代码里多处按这个名字判断权限。
func (r *Groups) EnsureDefaults(ctx context.Context) error {
	now := Now()

	rows := []struct {
		name, display string
		tunnelLimit   int
		deviceLimit   int
		trafficMB     int64
		level         int
		isAdmin       int
	}{
		// 管理员：额度全部不限
		{"admin", "管理员", -1, -1, 0, 0, 1},
		{"default", "默认组", 5, 3, 1024, 10, 0},
	}

	for _, row := range rows {
		if _, err := r.db.ExecContext(ctx, `
			INSERT INTO groups (
				name, display_name, tunnel_limit, device_limit, traffic_limit_mb,
				inbound_kbps, outbound_kbps, level, port_min, port_max, port_mode,
				is_admin, created_at
			) VALUES (?, ?, ?, ?, ?, 1024, 1024, ?, 0, 0, 'random', ?, ?)
			ON CONFLICT (name) DO NOTHING
		`, row.name, row.display, row.tunnelLimit, row.deviceLimit,
			row.trafficMB, row.level, row.isAdmin, now); err != nil {
			return fmt.Errorf("初始化用户组 %s 失败：%w", row.name, err)
		}
	}

	return nil
}
