package store

import (
	"context"
	"strings"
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

	// EntryHTTPPort / EntryHTTPSPort 是节点对外入口的端口，
	// 0 表示不启用该入口。机器上已有 nginx 之类占用 80/443 时，
	// 部署阶段就要能改成别的端口。
	EntryHTTPPort  int
	EntryHTTPSPort int


	// SubdomainLength 是自动生成子域名时用的长度。0 表示用默认值。
	SubdomainLength int

	// DomainSuffix 是这台节点上隧道用的域名后缀。
	//
	// 每个节点一个：域名解析在 DNS 层，它不知道隧道建在哪台机器上。
	// 多个节点共用一个后缀时，「解析指向 A、隧道却在 B」必然发生，
	// 访问直接 404。所以后缀跟着节点走。
	DomainSuffix string

	// LiveEntryHTTP / LiveEntryHTTPS 是节点上报的实际监听端口，
	// 0 表示那个入口没起来。判断隧道类型用它们，不用配置值——
	// 配置里写了 80，80 也可能被别人占着。
	LiveEntryHTTP  int
	LiveEntryHTTPS int

	// ConfigVersion 是控制台侧的最新配置版本
	ConfigVersion int
	// AppliedVersion 是节点已生效的版本
	AppliedVersion int

	// NodeKey 只在注册时短暂承载明文密钥，不会从库里读出来
	NodeKey string
}

// entryOrDefault 把 0 当作「用默认端口」。
//
// 0 在这里是「显式关闭入口」的意思会更好，但页面上的空输入框
// 也会传 0，两者分不开。折中：负数表示关闭，0 表示用默认。
func entryOrDefault(v, def int) int {
	if v == 0 {
		return def
	}

	return v
}

// Online 判断节点是否在线。
func (n *Node) Online() bool {
	// 本机节点跑在面板进程里：进程活着它就在线，没有独立的心跳链路
	if n.IsLocal {
		return n.Enabled
	}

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
		// 端口段为空时没有可分配的端口，建不了
		return n.HasTunnelPorts()
	case TypeHTTP:
		return n.VhostHTTPPort > 0 && n.LiveEntryHTTP > 0
	case TypeHTTPS:
		return n.VhostHTTPSPort > 0 && n.LiveEntryHTTPS > 0
	}

	return false
}

// HasTunnelPorts 判断这台节点有没有可用的 TCP / UDP 端口段。
func (n *Node) HasTunnelPorts() bool {
	return strings.TrimSpace(n.AllowPorts) != ""
}

// Types 返回该节点支持的全部类型。
func (n *Node) Types() []string {
	// 直接复用 Supports 的判断：两处各写一遍迟早对不上，
	// 界面上说支持、建的时候又报不支持。
	var out []string

	for _, typ := range []string{TypeTCP, TypeUDP, TypeHTTP, TypeHTTPS} {
		if n.Supports(typ) {
			out = append(out, typ)
		}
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
	config_version, applied_version, entry_http_port, entry_https_port,
	domain_suffix, subdomain_length, live_entry_http, live_entry_https`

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
		&n.ConfigVersion, &n.AppliedVersion, &n.EntryHTTPPort, &n.EntryHTTPSPort,
		&n.DomainSuffix, &n.SubdomainLength, &n.LiveEntryHTTP, &n.LiveEntryHTTPS,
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
			entry_http_port, entry_https_port, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		n.Name, n.IP, n.BindPort, n.VhostHTTPPort, n.VhostHTTPSPort, n.AllowPorts,
		n.FrpToken, n.MaxLevel, boolInt(n.Enabled), boolInt(n.IsLocal),
		n.PublicHTTPPort, n.PublicHTTPSPort,
		entryOrDefault(n.EntryHTTPPort, 80), entryOrDefault(n.EntryHTTPSPort, 443), Now(),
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
			public_ip = ?,
			entry_http_port = ?, entry_https_port = ?,
			domain_suffix = ?, subdomain_length = ?,
			config_version = config_version + 1
		WHERE id = ?
	`,
		n.Name, n.IP, n.BindPort, n.VhostHTTPPort, n.VhostHTTPSPort,
		n.AllowPorts, n.FrpToken, n.MaxLevel, boolInt(n.Enabled),
		n.PublicHTTPPort, n.PublicHTTPSPort, n.PublicIP,
		entryOrDefault(n.EntryHTTPPort, 80), entryOrDefault(n.EntryHTTPSPort, 443),
		NormalizeDomain(n.DomainSuffix), n.SubdomainLength,
		n.ID)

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
		if t.RemotePort == nil {
			return ""
		}

		return fmt.Sprintf("%s:%d", n.Address(), *t.RemotePort)
	}

	if t.Domain == nil || *t.Domain == "" {
		return ""
	}

	// 隧道对外走的是节点的「入口」端口，不是 frps 的 vhost 端口。
	// vhost 只监听 127.0.0.1，由入口反代过去，用户碰不到。
	scheme, port, standard := "http", n.EntryHTTPPort, 80

	if t.Type == TypeHTTPS {
		scheme, port, standard = "https", n.EntryHTTPSPort, 443
	}

	// 节点前面若还有一层反代（nginx 之类），用它暴露的端口
	if t.Type == TypeHTTPS && n.PublicHTTPSPort > 0 {
		port = n.PublicHTTPSPort
	} else if t.Type != TypeHTTPS && n.PublicHTTPPort > 0 {
		port = n.PublicHTTPPort
	}

	if port == 0 || port == standard {
		return scheme + "://" + *t.Domain
	}

	return fmt.Sprintf("%s://%s:%d", scheme, *t.Domain, port)
}

// SetDomainSuffix 只改域名后缀，不动其他配置。
func (r *Nodes) SetDomainSuffix(ctx context.Context, id int64, suffix string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE nodes SET domain_suffix = ?, config_version = config_version + 1 WHERE id = ?`,
		NormalizeDomain(suffix), id)

	return err
}
// SetLiveEntries 记录节点上报的实际入口端口。
func (r *Nodes) SetLiveEntries(ctx context.Context, id int64, httpPort, httpsPort int) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE nodes SET live_entry_http = ?, live_entry_https = ? WHERE id = ?`,
		httpPort, httpsPort, id)

	return err
}
// RotateFrpToken 换掉节点的 frp 认证令牌，并把配置版本推进一格。
//
// frp 的 token 是整台 frps 共用的，没有「按设备撤销」这回事。要让
// 某台设备连不上，只能换掉它所在节点的令牌：新令牌随配置下发给
// 其余设备，被撤销的那台拿不到，重连自然失败。
func (r *Nodes) RotateFrpToken(ctx context.Context, id int64, token string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE nodes SET frp_token = ?, config_version = config_version + 1 WHERE id = ?`,
		token, id)

	return err
}

// IDsForDevice 返回某台设备的隧道分布在哪些节点上。
func (r *Nodes) IDsForDevice(ctx context.Context, deviceID int64) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT DISTINCT node_id FROM tunnels WHERE device_id = ?`, deviceID)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	var out []int64

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}

		out = append(out, id)
	}

	return out, rows.Err()
}