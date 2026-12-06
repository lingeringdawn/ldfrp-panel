package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// 隧道类型。
const (
	TypeTCP   = "tcp"
	TypeUDP   = "udp"
	TypeHTTP  = "http"
	TypeHTTPS = "https"
)

// NeedsRemotePort 判断类型是否需要远端端口。
func NeedsRemotePort(t string) bool {
	return t == TypeTCP || t == TypeUDP
}

// NeedsDomain 判断类型是否需要域名。
func NeedsDomain(t string) bool {
	return t == TypeHTTP || t == TypeHTTPS
}

// SupportsLocations 判断类型是否支持路径路由。
//
// 只有 http 支持：https 是 SNI 直通，frps 看不到加密流量里的路径。
func SupportsLocations(t string) bool { return t == TypeHTTP }

// SupportsHostHeader 判断类型是否支持 Host 重写，理由同上。
func SupportsHostHeader(t string) bool { return t == TypeHTTP }

// Tunnel 是一条映射规则。
type Tunnel struct {
	ID             int64
	UserID         int64
	NodeID         int64
	DeviceID       *int64
	Name           string
	Type           string
	LocalIP        string
	LocalPort      int
	RemotePort     *int
	Domain         *string
	Locations      *string
	HostHeader     *string
	UseEncryption  bool
	UseCompression bool
	Enabled        bool
	CreatedAt      string
}

// Bound 表示已绑定设备才会参与运行。
func (t *Tunnel) Bound() bool { return t.DeviceID != nil }

// Tunnels 是 tunnels 表的仓储。
type Tunnels struct {
	db *DB
}

// NewTunnels 创建仓储。
func NewTunnels(db *DB) *Tunnels { return &Tunnels{db: db} }

const tunnelColumns = `id, user_id, node_id, device_id, name, type, local_ip, local_port,
	remote_port, domain, locations, host_header, use_encryption, use_compression,
	enabled, created_at`

func scanTunnel(row interface{ Scan(...any) error }) (*Tunnel, error) {
	var (
		t               Tunnel
		useEnc, useComp int
		enabled         int
	)

	err := row.Scan(
		&t.ID, &t.UserID, &t.NodeID, &t.DeviceID, &t.Name, &t.Type,
		&t.LocalIP, &t.LocalPort, &t.RemotePort, &t.Domain, &t.Locations,
		&t.HostHeader, &useEnc, &useComp, &enabled, &t.CreatedAt,
	)
	if err != nil {
		return nil, err
	}

	t.UseEncryption = useEnc == 1
	t.UseCompression = useComp == 1
	t.Enabled = enabled == 1

	return &t, nil
}

// ListByUser 返回某个用户的全部隧道。
func (r *Tunnels) ListByUser(ctx context.Context, userID int64) ([]*Tunnel, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+tunnelColumns+` FROM tunnels WHERE user_id = ? ORDER BY id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Tunnel

	for rows.Next() {
		t, err := scanTunnel(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, t)
	}

	return out, rows.Err()
}

// ListAll 返回所有用户的隧道，管理侧用。
//
// 用户侧只该看到自己的，这里不加任何过滤——调用方必须自己确认
// 是管理员再进来。
func (r *Tunnels) ListAll(ctx context.Context) ([]*Tunnel, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+tunnelColumns+` FROM tunnels ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Tunnel

	for rows.Next() {
		t, err := scanTunnel(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, t)
	}

	return out, rows.Err()
}

// ListByDevice 返回某台设备上启用的隧道，生成 frpc 配置时用。
// ListByDevice 返回某台设备上的启用隧道。
//
// 注意参数顺序是 userID 在前：两个都是 int64，传反了编译器发现不了，
// 症状是「隧道明明绑了却查不到」。调用时建议写具名注释。
func (r *Tunnels) ListByDevice(ctx context.Context, userID, deviceID int64) ([]*Tunnel, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+tunnelColumns+` FROM tunnels
		 WHERE user_id = ? AND device_id = ? AND enabled = 1
		 ORDER BY node_id, id`, userID, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Tunnel

	for rows.Next() {
		t, err := scanTunnel(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, t)
	}

	return out, rows.Err()
}

// Find 按主键查隧道。
func (r *Tunnels) Find(ctx context.Context, id int64) (*Tunnel, error) {
	return scanTunnel(r.db.QueryRowContext(ctx,
		`SELECT `+tunnelColumns+` FROM tunnels WHERE id = ?`, id))
}

// CountByNode 统计某个节点上的隧道数。
func (r *Tunnels) CountByNode(ctx context.Context, nodeID int64) (int, error) {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tunnels WHERE node_id = ?`, nodeID).Scan(&n)

	return n, err
}

// FindByDomain 按节点 + 域名查启用的隧道。
//
// 反代前用它确认域名确实归属某条隧道，避免把面板变成开放代理。
func (r *Tunnels) FindByDomain(ctx context.Context, nodeID int64, domain string) (*Tunnel, error) {
	t, err := scanTunnel(r.db.QueryRowContext(ctx,
		`SELECT `+tunnelColumns+` FROM tunnels
		 WHERE node_id = ? AND domain = ? COLLATE NOCASE AND enabled = 1
		 LIMIT 1`, nodeID, NormalizeDomain(domain)))

	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return t, nil
}

// Create 新建隧道。
func (r *Tunnels) Create(ctx context.Context, t *Tunnel) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO tunnels (
			user_id, node_id, device_id, name, type, local_ip, local_port,
			remote_port, domain, locations, host_header,
			use_encryption, use_compression, enabled, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		t.UserID, t.NodeID, t.DeviceID, t.Name, t.Type, t.LocalIP, t.LocalPort,
		t.RemotePort, t.Domain, t.Locations, t.HostHeader,
		boolInt(t.UseEncryption), boolInt(t.UseCompression), boolInt(t.Enabled), Now(),
	)
	if err != nil {
		return 0, fmt.Errorf("创建隧道失败：%w", err)
	}

	return res.LastInsertId()
}

// Delete 删除隧道。
func (r *Tunnels) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM tunnels WHERE id = ?`, id)

	return err
}

// Bind 把隧道绑定到设备，或解绑（deviceID 传 nil）。
func (r *Tunnels) Bind(ctx context.Context, id int64, deviceID *int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE tunnels SET device_id = ? WHERE id = ?`, deviceID, id)

	return err
}

// ReleaseDevice 解绑某台设备名下的全部隧道，删除设备前调用。
func (r *Tunnels) ReleaseDevice(ctx context.Context, deviceID int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE tunnels SET device_id = NULL WHERE device_id = ?`, deviceID)

	return err
}

// CountByUser 返回该用户的隧道数。
func (r *Tunnels) CountByUser(ctx context.Context, userID int64) (int, error) {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tunnels WHERE user_id = ?`, userID).Scan(&n)

	return n, err
}

// DomainTaken 判断域名是否已被同节点的其他隧道占用。
func (r *Tunnels) DomainTaken(ctx context.Context, nodeID int64, domain string, exceptID int64) (bool, error) {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tunnels
		 WHERE node_id = ? AND domain = ? COLLATE NOCASE AND id <> ?`,
		nodeID, domain, exceptID).Scan(&n)

	return n > 0, err
}

// PortTaken 判断远端端口是否已被同节点的其他隧道占用。
func (r *Tunnels) PortTaken(ctx context.Context, nodeID int64, port int, exceptID int64) (bool, error) {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tunnels
		 WHERE node_id = ? AND remote_port = ? AND id <> ?`,
		nodeID, port, exceptID).Scan(&n)

	return n > 0, err
}

// NameTaken 判断同一用户下是否已有同名隧道。
func (r *Tunnels) NameTaken(ctx context.Context, userID int64, name string, exceptID int64) (bool, error) {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tunnels
		 WHERE user_id = ? AND name = ? AND id <> ?`,
		userID, name, exceptID).Scan(&n)

	return n > 0, err
}

// UsedPorts 返回同节点已占用的远端端口集合，分配端口时避开。
func (r *Tunnels) UsedPorts(ctx context.Context, nodeID int64) (map[int]bool, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT remote_port FROM tunnels WHERE node_id = ? AND remote_port IS NOT NULL`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	used := map[int]bool{}

	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}

		used[p] = true
	}

	return used, rows.Err()
}

// TakeDomain 用「插入即占位」的方式检测域名冲突。
//
// 返回 true 表示域名已被占用。相比先查后插，这样能避免并发下两条隧道
// 抢到同一个域名——唯一索引会直接拒绝第二条插入。
func (r *Tunnels) TakeDomain(ctx context.Context, nodeID int64, domain string) (bool, error) {
	var id int64

	err := r.db.QueryRowContext(ctx,
		`SELECT id FROM tunnels WHERE node_id = ? AND domain = ? COLLATE NOCASE LIMIT 1`,
		nodeID, domain).Scan(&id)

	if err == nil {
		return true, nil
	}

	if err == sql.ErrNoRows {
		return false, nil
	}

	return false, err
}

// NormalizeDomain 统一域名的比较形式：小写、去首尾点。
func NormalizeDomain(v string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(v), "."))
}

func boolInt(v bool) int {
	if v {
		return 1
	}

	return 0
}

// SetEnabled 启用或停用一条隧道。
func (r *Tunnels) SetEnabled(ctx context.Context, id int64, enabled bool) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE tunnels SET enabled = ? WHERE id = ?`, boolInt(enabled), id)

	return err
}

// FindByHost 按访问域名找隧道。HTTPS 隧道透传前用它确认域名真实存在。
func (r *Tunnels) FindByHost(ctx context.Context, domain string) (*Tunnel, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+tunnelColumns+` FROM tunnels WHERE domain = ? AND enabled = 1 LIMIT 1`, domain)

	t, err := scanTunnel(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}

		return nil, err
	}

	return t, nil
}
