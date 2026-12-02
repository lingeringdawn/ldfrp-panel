package store

import (
	"context"
	"fmt"
	"time"
)

// Node 是一个 frps 实例。
type Node struct {
	ID             int64
	Name           string
	IP             string
	BindPort       int
	VhostHTTPPort  int
	VhostHTTPSPort int
	AllowPorts     string
	FrpToken       string
	MaxLevel       int
	Enabled        bool
	IsLocal        bool
	PublicHTTPPort  int
	PublicHTTPSPort int
	CreatedAt      string

	// VhostBindAddr 是 vhost 端口的监听地址（不入库，由调用方设置）
	VhostBindAddr string

	// ---- 节点主动上报的信息 ----
	//
	// 节点启动时用部署令牌注册，之后每 30 秒心跳一次。
	// 控制台靠 heartbeat_at 判断在线，靠 applied_version 判断配置是否同步。
	Hostname     string
	PublicIP     string
	NodeVersion  string
	HeartbeatAt  *string
	FrpsRunning  bool

	// ConfigVersion 是控制台侧的最新配置版本
	ConfigVersion int
	// AppliedVersion 是节点已生效的版本
	AppliedVersion int

	// NodeKey 只在注册时短暂承载明文密钥，不会从库里读出来
	NodeKey string
}

// Online 判断节点是否在线。
func (n *Node) Online() bool {
	if n.HeartbeatAt == nil {
		return false
	}

	t, err := ParseTime(*n.HeartbeatAt)
	if err != nil {
		return false
	}

	return time.Since(t).Seconds() < float64(NodeOnlineWindow)
}

// Synced 判断节点是否已经应用了最新配置。
func (n *Node) Synced() bool {
	return n.AppliedVersion >= n.ConfigVersion
}

// Address 返回节点的对外访问地址，优先用注册时上报的公网 IP。
func (n *Node) Address() string {
	host := n.PublicIP
	if host == "" {
		host = n.IP
	}

	return host
}

// Supports 判断节点是否支持某种隧道类型。
func (n *Node) Supports(typ string) bool {
	switch typ {
	case TypeTCP, TypeUDP:
		return true
	case TypeHTTP:
		return n.VhostHTTPPort > 0
	case TypeHTTPS:
		return n.VhostHTTPSPort > 0
	}

	return false
}

// Types 返回该节点支持的全部类型。
func (n *Node) Types() []string {
	out := []string{TypeTCP, TypeUDP}

	if n.VhostHTTPPort > 0 {
		out = append(out, TypeHTTP)
	}

	if n.VhostHTTPSPort > 0 {
		out = append(out, TypeHTTPS)
	}

	return out
}

// Nodes 是 nodes 表的仓储。
type Nodes struct {
	db *DB
}

// NewNodes 创建仓储。
func NewNodes(db *DB) *Nodes { return &Nodes{db: db} }

const nodeColumns = `id, name, ip, bind_port, vhost_http_port, vhost_https_port,
	allow_ports, frp_token, max_level, enabled, is_local,
	public_http_port, public_https_port, created_at,
	hostname, public_ip, node_ver, heartbeat_at, frps_running,
	config_version, applied_version`

func scanNode(row interface{ Scan(...any) error }) (*Node, error) {
	var (
		n              Node
		enabled        int
		isLocal        int
	)

	var frpsRunning int

	err := row.Scan(
		&n.ID, &n.Name, &n.IP, &n.BindPort, &n.VhostHTTPPort, &n.VhostHTTPSPort,
		&n.AllowPorts, &n.FrpToken, &n.MaxLevel, &enabled, &isLocal,
		&n.PublicHTTPPort, &n.PublicHTTPSPort, &n.CreatedAt,
		&n.Hostname, &n.PublicIP, &n.NodeVersion, &n.HeartbeatAt, &frpsRunning,
		&n.ConfigVersion, &n.AppliedVersion,
	)
	if err != nil {
		return nil, err
	}

	n.Enabled = enabled == 1
	n.IsLocal = isLocal == 1
	n.FrpsRunning = frpsRunning == 1

	return &n, nil
}

// List 返回全部节点。
func (r *Nodes) List(ctx context.Context) ([]*Node, error) {
	return r.query(ctx, `SELECT `+nodeColumns+` FROM nodes ORDER BY id ASC`)
}

// ListVisible 返回等级不超过 maxLevel 的启用节点。
func (r *Nodes) ListVisible(ctx context.Context, maxLevel int) ([]*Node, error) {
	return r.query(ctx,
		`SELECT `+nodeColumns+` FROM nodes
		 WHERE enabled = 1 AND max_level >= ?
		 ORDER BY id ASC`, maxLevel)
}

// ListEnabled 返回全部启用节点。
func (r *Nodes) ListEnabled(ctx context.Context) ([]*Node, error) {
	return r.query(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE enabled = 1 ORDER BY id ASC`)
}

func (r *Nodes) query(ctx context.Context, sqlStr string, args ...any) ([]*Node, error) {
	rows, err := r.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Node

	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, n)
	}

	return out, rows.Err()
}

// Find 按主键查节点。
func (r *Nodes) Find(ctx context.Context, id int64) (*Node, error) {
	return scanNode(r.db.QueryRowContext(ctx,
		`SELECT `+nodeColumns+` FROM nodes WHERE id = ?`, id))
}

// Local 返回本机托管的节点，没有则返回 nil。
func (r *Nodes) Local(ctx context.Context) (*Node, error) {
	n, err := scanNode(r.db.QueryRowContext(ctx,
		`SELECT `+nodeColumns+` FROM nodes WHERE is_local = 1 LIMIT 1`))

	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return n, nil
}

// Create 新建节点。
func (r *Nodes) Create(ctx context.Context, n *Node) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO nodes (
			name, ip, bind_port, vhost_http_port, vhost_https_port, allow_ports,
			frp_token, max_level, enabled, is_local, public_http_port, public_https_port,
			created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		n.Name, n.IP, n.BindPort, n.VhostHTTPPort, n.VhostHTTPSPort, n.AllowPorts,
		n.FrpToken, n.MaxLevel, boolInt(n.Enabled), boolInt(n.IsLocal),
		n.PublicHTTPPort, n.PublicHTTPSPort, Now(),
	)
	if err != nil {
		return 0, fmt.Errorf("创建节点失败：%w", err)
	}

	return res.LastInsertId()
}

// Update 更新节点配置。
func (r *Nodes) Update(ctx context.Context, n *Node) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE nodes SET
			name = ?, ip = ?, bind_port = ?, vhost_http_port = ?, vhost_https_port = ?,
			allow_ports = ?, frp_token = ?, max_level = ?, enabled = ?,
			public_http_port = ?, public_https_port = ?,
			config_version = config_version + 1
		WHERE id = ?
	`,
		n.Name, n.IP, n.BindPort, n.VhostHTTPPort, n.VhostHTTPSPort,
		n.AllowPorts, n.FrpToken, n.MaxLevel, boolInt(n.Enabled),
		n.PublicHTTPPort, n.PublicHTTPSPort, n.ID)

	return err
}

// Delete 删除节点，其下的隧道由外键级联删除。
func (r *Nodes) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)

	return err
}



// ShareURL 拼出隧道的访问地址。
//
// 端口规则：标准端口（80/443）不写端口；节点声明了对外端口优先；
// 否则用 vhost 端口，非标准时带上。
func (n *Node) ShareURL(t *Tunnel) string {
	if NeedsRemotePort(t.Type) {
		if t.RemotePort == nil || n.IP == "" {
			return ""
		}

		return fmt.Sprintf("%s:%d", n.IP, *t.RemotePort)
	}

	if t.Domain == nil || *t.Domain == "" {
		return ""
	}

	scheme := "http"
	port := n.VhostHTTPPort
	standard := 80

	if t.Type == TypeHTTPS {
		scheme = "https"
		port = n.VhostHTTPSPort
		standard = 443

		if n.PublicHTTPSPort > 0 {
			port = n.PublicHTTPSPort
		}
	} else if n.PublicHTTPPort > 0 {
		port = n.PublicHTTPPort
	}

	if port == 0 || port == standard {
		return scheme + "://" + *t.Domain
	}

	return fmt.Sprintf("%s://%s:%d", scheme, *t.Domain, port)
}
