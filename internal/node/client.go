package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
	"strings"

	"time"
)

// ErrUnauthorized 表示控制台不认这份身份：设备被撤销、令牌换过，
// 或者节点被删了。这种情况重试没有意义，客户端应当停下来。
var ErrUnauthorized = errors.New("控制台不再认这台设备的身份")

// Client 是节点与控制台之间的 HTTP 客户端。
//
// 节点永远是发起方：注册、心跳都由它主动连出去，
// 所以节点不需要对外开放任何管理端口。
type Client struct {
	baseURL string
	version string

	http *http.Client
}

// NewClient 创建客户端。
func NewClient(baseURL, version string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		version: version,
		// 心跳要快失败：卡住的心跳会让节点误以为还连着
		http: &http.Client{Timeout: 20 * time.Second},
	}
}

// RegisterRequest 是注册请求体。
type RegisterRequest struct {
	// PublicIP 是节点自己探测到的公网地址。
	// 控制台优先用它：同机部署时 RemoteAddr 是 127.0.0.1，没法用。
	PublicIP string `json:"public_ip,omitempty"`
	Token    string `json:"token"`
	Hostname string `json:"hostname"`

	// Name 是部署时用 --name 指定的节点名，留空由控制台按编号命名。
	Name    string `json:"name,omitempty"`
	Version string `json:"version"`

	// Ports 是部署时指定的端口。控制台按它建节点记录，
	// 这样在装节点时就能避开已被占用的 80/443。
	Ports *PortChoice `json:"ports,omitempty"`
}

// PortChoice 是部署阶段指定的端口。
//
// 指针字段用来区分「没指定」和「指定为 0」：
// 前者用控制台默认值，后者表示不启用。
type PortChoice struct {
	BindPort       int `json:"bind_port,omitempty"`
	VhostHTTPPort  int `json:"vhost_http_port,omitempty"`
	VhostHTTPSPort int `json:"vhost_https_port,omitempty"`
	EntryHTTPPort  int `json:"entry_http_port,omitempty"`
	EntryHTTPSPort int `json:"entry_https_port,omitempty"`
	// AllowPorts 是给 TCP / UDP 隧道用的端口段，比如 30000-39999。
	// 可以在节点页添加时一并指定，避免装完后再回来修改。
	AllowPorts string `json:"allow_ports,omitempty"`
}

// RegisterResponse 是控制台的应答。
type RegisterResponse struct {
	OK      bool         `json:"ok"`
	Message string       `json:"message"`
	NodeID  int64        `json:"node_id"`
	NodeKey string       `json:"node_key"`
	Config  *Spec        `json:"config"`
	TLS     *Certificate `json:"tls"`
}

// HeartbeatRequest 是心跳请求体。
type HeartbeatRequest struct {
	FrpsRunning    bool   `json:"frps_running"`
	AppliedVersion int    `json:"applied_version"`
	Version        string `json:"version"`
	Hostname       string `json:"hostname"`
	CertVersion    int    `json:"cert_version"`

	// Traffic 是各代理的当日累计流量，由控制台换算成增量
	Traffic []ProxyTraffic `json:"traffic,omitempty"`

	// EntryHTTP / EntryHTTPS 是入口实际绑定成功的端口，0 表示没起来。
	// 控制台按它判断这台节点能跑哪几种隧道。
	EntryHTTP  int `json:"entry_http,omitempty"`
	EntryHTTPS int `json:"entry_https,omitempty"`

	// Checks 是节点侧自检结果，控制台合并展示
	Checks []diag.Check `json:"checks,omitempty"`
}

// ProxyTraffic 是一条代理的累计流量。
type ProxyTraffic struct {
	Name     string `json:"name"`
	FrpUser  string `json:"user"`
	BytesIn  int64  `json:"in"`
	BytesOut int64  `json:"out"`
}

// HeartbeatResponse 只在配置需要更新时才带 Config。
type HeartbeatResponse struct {
	OK      bool         `json:"ok"`
	Message string       `json:"message"`
	Config  *Spec        `json:"config"`
	TLS     *Certificate `json:"tls"`
}

// Register 用部署令牌换取节点身份。
func (c *Client) Register(ctx context.Context, token, hostname, name string, ports *PortChoice) (*RegisterResponse, error) {
	body, err := json.Marshal(RegisterRequest{
		Token:    token,
		Hostname: hostname,
		Name:     name,
		Version:  c.version,
		Ports:    ports,
		// 注册前探一次自己的公网地址：控制台看到的 RemoteAddr
		// 在同机部署时是 127.0.0.1，在 NAT 后面是内网地址，都用不了
		PublicIP: DetectPublicIP(ctx),
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/node/register", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	var out RegisterResponse

	if err := c.do(req, &out); err != nil {
		return nil, err
	}

	if !out.OK {
		msg := out.Message
		if msg == "" {
			msg = "控制台拒绝了注册"
		}

		return nil, fmt.Errorf("%s", msg)
	}

	return &out, nil
}

// Heartbeat 上报状态并领取配置。
func (c *Client) Heartbeat(ctx context.Context, nodeKey string, in HeartbeatRequest) (*HeartbeatResponse, error) {
	in.Version = c.version

	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/node/heartbeat", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+nodeKey)

	var out HeartbeatResponse

	if err := c.do(req, &out); err != nil {
		return nil, err
	}

	if !out.OK {
		msg := out.Message
		if msg == "" {
			msg = "控制台拒绝了心跳"
		}

		return nil, fmt.Errorf("%s", msg)
	}

	return &out, nil
}

// do 执行请求并解析 JSON 应答。
func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("连接控制台失败：%w", err)
	}
	defer resp.Body.Close()

	// 401 / 403 是身份问题，不是网络问题：重试多少次都一样。
	// 单独分出来，调用方才能停掉正在跑的隧道，而不是一直挂着。
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ErrUnauthorized
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}

	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("控制台返回了非 JSON 响应（HTTP %d）", resp.StatusCode)
	}

	return nil
}
