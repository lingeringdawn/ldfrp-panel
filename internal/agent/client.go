package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrUnauthorized 表示控制台不认这份身份：设备被撤销、或者被删了。
// 这种情况重试没有意义，客户端应当停掉隧道退出。
var ErrUnauthorized = errors.New("控制台不再认这台设备的身份")

// Client 是客户端与控制台之间的 HTTP 客户端。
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
		http:    &http.Client{Timeout: 20 * time.Second},
	}
}

// PairRequest 是绑定请求体。
type PairRequest struct {
	Code     string `json:"code"`
	Machine  string `json:"machine_id"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
}

// PairResponse 是绑定结果。
type PairResponse struct {
	OK       bool   `json:"ok"`
	Message  string `json:"message"`
	DeviceID int64  `json:"device_id"`
	Token    string `json:"token"`
	FrpUser  string `json:"frp_user"`
}

// HeartbeatRequest 是心跳请求体。
type HeartbeatRequest struct {
	Version       string `json:"version"`
	Platform      string `json:"platform"`
	ConfigVersion int    `json:"config_version"`
}

// HeartbeatResponse 带回节点与隧道配置。
type HeartbeatResponse struct {
	OK            bool     `json:"ok"`
	Message       string   `json:"message"`
	ConfigVersion int      `json:"config_version"`
	Node          *Node    `json:"node"`
	Tunnels       []Tunnel `json:"tunnels"`

	// Disabled 为真时停掉全部隧道（比如流量超额）
	Disabled bool   `json:"disabled"`
	Reason   string `json:"reason"`
}

// Pair 用令牌换取设备身份。
func (c *Client) Pair(ctx context.Context, code, machine, platform, name string) (*PairResponse, error) {
	body, err := json.Marshal(PairRequest{
		Code:     code,
		Machine:  machine,
		Platform: platform,
		Name:     name,
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/agent/pair", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	var out PairResponse

	if err := c.do(req, &out); err != nil {
		return nil, err
	}

	if !out.OK {
		msg := out.Message
		if msg == "" {
			msg = "绑定失败"
		}

		return nil, fmt.Errorf("%s", msg)
	}

	return &out, nil
}

// Heartbeat 上报状态并领取配置。
func (c *Client) Heartbeat(ctx context.Context, token string, in HeartbeatRequest) (*HeartbeatResponse, error) {
	in.Version = c.version

	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/agent/heartbeat", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	var out HeartbeatResponse

	if err := c.do(req, &out); err != nil {
		return nil, err
	}

	if !out.OK {
		msg := out.Message
		if msg == "" {
			msg = "心跳被拒绝"
		}

		return nil, fmt.Errorf("%s", msg)
	}

	return &out, nil
}

// do 执行请求并解析 JSON。
func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("连接控制台失败：%w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}

	// 401 是身份问题，不是网络问题：重试多少次都一样。
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ErrUnauthorized
	}

	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("控制台返回了非 JSON 响应（HTTP %d）", resp.StatusCode)
	}

	return nil
}

// ReportRequest 是设备回报指令执行结果的内容。
type ReportRequest struct {
	Action  string `json:"action"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Version string `json:"version,omitempty"`
}

// Report 向面板回报一条执行结果。
//
// 上报失败只记日志，不让调用方处理：指令已经执行了，
// 报不上去是面板那边的事，重试由下一次心跳自然覆盖。
func (c *Client) Report(ctx context.Context, token string, req ReportRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/agent/report", bytes.NewReader(body))
	if err != nil {
		return err
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("回报被拒绝：HTTP %d", resp.StatusCode)
	}

	return nil
}
