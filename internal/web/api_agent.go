package web

import (
	"crypto/sha256"
	"strconv"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/frpc"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 客户端（agent）与控制台之间的协议。
//
// 和控制台↔节点一样，方向也是客户端主动连出来：
//
//	POST /api/agent/pair       用令牌换设备令牌
//	POST /api/agent/heartbeat  上报状态并领取隧道配置
//
// 设备令牌存在客户端本地，之后每次心跳带上它。

// pairRequest 是设备绑定请求。
type pairRequest struct {
	Code     string `json:"code"`
	Machine  string `json:"machine_id"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
}

// pairResponse 返回设备令牌与它要连的节点。
type pairResponse struct {
	OK       bool   `json:"ok"`
	Message  string `json:"message,omitempty"`
	DeviceID int64  `json:"device_id,omitempty"`
	Token    string `json:"token,omitempty"`
	// FrpUser 是设备在 frps 上的身份，隧道名要带上它做前缀
	FrpUser string `json:"frp_user,omitempty"`
}

// handleAgentPair 用令牌换取设备令牌。
func (s *Server) handleAgentPair(w http.ResponseWriter, r *http.Request) {
	var req pairRequest

	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))

	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, pairResponse{Message: "请求体不是合法 JSON"})

		return
	}

	ctx := r.Context()

	userID, name, err := s.deviceTokens.Consume(ctx, strings.TrimSpace(req.Code))
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, pairResponse{Message: err.Error()})

		return
	}

	user, err := s.users.FindByID(ctx, userID)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, pairResponse{Message: "用户不存在"})

		return
	}

	if !user.Active() {
		writeJSON(w, http.StatusForbidden, pairResponse{Message: "账号尚未放行"})

		return
	}

	// 同一台机器重复绑定就复用原记录，避免刷新一次多一台设备
	if machine := strings.TrimSpace(req.Machine); machine != "" {
		if existing, err := s.devices.FindByMachine(ctx, userID, machine); err == nil && existing != nil {
			token, err := s.devices.IssueToken(ctx, existing.ID)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, pairResponse{Message: "签发令牌失败"})

				return
			}

			writeJSON(w, http.StatusOK, pairResponse{
				OK:       true,
				DeviceID: existing.ID,
				Token:    token,
				FrpUser:  existing.FrpUser,
			})

			return
		}
	}

	// 令牌里是用户自己起的名字，优先用它；
	// 客户端传来的主机名只在没起名时兜底——不然用户填「我的笔记本」，
	// 列表里却显示成 DESKTOP-ABC，很难对上是哪台
	if (name == "" || name == "agent") && strings.TrimSpace(req.Name) != "" {
		name = strings.TrimSpace(req.Name)
	}

	dev, token, err := s.devices.Create(ctx, userID, name, req.Machine, req.Platform)
	if err != nil {
		s.log.Error("创建设备失败", "err", err)
		writeJSON(w, http.StatusInternalServerError, pairResponse{Message: "创建设备失败"})

		return
	}

	s.log.Info("设备已绑定", "user", user.Username, "device", dev.Name, "platform", req.Platform)

	writeJSON(w, http.StatusOK, pairResponse{
		OK:       true,
		DeviceID: dev.ID,
		Token:    token,
		FrpUser:  dev.FrpUser,
	})
}

// agentHeartbeatReq 是客户端心跳。
type agentHeartbeatReq struct {
	Version  string `json:"version"`
	Platform string `json:"platform"`
	// ConfigVersion 是客户端当前生效的配置版本
	ConfigVersion int `json:"config_version"`
}

// AgentTunnel 是下发给客户端的一条隧道。
//
// 字段名与 frpc 的配置一一对应，客户端可以直接拼成 TOML。
type AgentTunnel struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	LocalIP    string `json:"local_ip"`
	LocalPort  int    `json:"local_port"`
	RemotePort int    `json:"remote_port,omitempty"`
	Domain     string `json:"domain,omitempty"`
	Locations  string `json:"locations,omitempty"`
	HostHeader string `json:"host_header,omitempty"`
	Encryption bool   `json:"use_encryption"`
	Compression bool  `json:"use_compression"`

	// BandwidthLimit 是这条隧道的出方向限速，形如 "256KB"。
	// 空表示不限。frp 只有单值限速，入方向那个字段不参与。
	BandwidthLimit string `json:"bandwidth_limit,omitempty"`
}

// AgentNode 是客户端要连的节点信息。
type AgentNode struct {
	Addr      string `json:"addr"`
	BindPort  int    `json:"bind_port"`
	FrpToken  string `json:"frp_token"`
}

// agentHeartbeatResp 带回节点与隧道配置。
type agentHeartbeatResp struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	// ConfigVersion 变化时客户端才需要重建 frpc
	ConfigVersion int           `json:"config_version"`
	Node          *AgentNode    `json:"node,omitempty"`
	Tunnels       []AgentTunnel `json:"tunnels,omitempty"`
	// Disabled 为真时客户端应该停掉全部隧道
	Disabled bool `json:"disabled,omitempty"`
	// Reason 说明为什么被停用，客户端会写进日志
	Reason string `json:"reason,omitempty"`
}

// handleAgentHeartbeat 处理客户端心跳。
func (s *Server) handleAgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)

	if token == "" {
		writeJSON(w, http.StatusUnauthorized, agentHeartbeatResp{Message: "缺少设备令牌"})

		return
	}

	ctx := r.Context()

	dev, err := s.devices.FindByToken(ctx, token)
	if err != nil || dev == nil {
		writeJSON(w, http.StatusUnauthorized, agentHeartbeatResp{Message: "设备令牌无效"})

		return
	}

	if dev.RevokedAt != nil {
		writeJSON(w, http.StatusForbidden, agentHeartbeatResp{Message: "设备已被撤销，请重新绑定"})

		return
	}

	var req agentHeartbeatReq

	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	_ = dec.Decode(&req)

	if err := s.devices.Touch(ctx, dev.ID, req.Version, req.Platform); err != nil {
		s.log.Warn("更新设备心跳失败", "err", err)
	}

	// 设备带着新版本连回来了：这次更新才算真的完成
	if req.Version != "" {
		s.commands.markReady(dev.ID, req.Version)
	}

	user, err := s.users.FindByID(ctx, dev.UserID)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, agentHeartbeatResp{Message: "用户不存在"})

		return
	}

	if !user.Active() {
		writeJSON(w, http.StatusForbidden, agentHeartbeatResp{Message: "账号已停用"})

		return
	}

	// 设备被临时停用：不下发隧道，客户端会把 frpc 停掉
	if dev.Disabled() {
		writeJSON(w, http.StatusOK, agentHeartbeatResp{
			OK:            true,
			Disabled:      true,
			Reason:        "这台设备已停用，恢复后继续工作",
			ConfigVersion: -1,
		})

		return
	}

	// 流量超额时不再下发隧道：客户端拿到空配置会把 frpc 停掉，
	// 隧道随之断开。比起只在前端标个红字，这才是真的约束。
	if user.OverTraffic() {
		writeJSON(w, http.StatusOK, agentHeartbeatResp{
			OK:       true,
			Disabled: true,
			Reason:   fmt.Sprintf("本月流量已超额（%d / %d MB），下月自动恢复", user.TrafficUsedMB, user.TrafficLimitMB),
			// 版本号跟着变，客户端才会真的重建
			ConfigVersion: -1,
		})

		return
	}

	// 取这台设备上的隧道
	list, err := s.tunnels.ListByDevice(ctx, user.ID, dev.ID)
	if err != nil {
		s.log.Error("读取设备隧道失败", "err", err)
	}

	tunnels := make([]AgentTunnel, 0, len(list))

	for _, t := range list {
		if !t.Enabled {
			continue
		}

		tunnels = append(tunnels, AgentTunnel{
			Name:        t.Name,
			Type:        t.Type,
			LocalIP:     t.LocalIP,
			LocalPort:   t.LocalPort,
			RemotePort:  derefInt(t.RemotePort),
			Domain:      derefString(t.Domain),
			Locations:   derefString(t.Locations),
			HostHeader:  derefString(t.HostHeader),
			Encryption:  t.UseEncryption,
			Compression: t.UseCompression,

			// 限速跟着账号配额走：改了配额，下次心跳就生效
			BandwidthLimit: bandwidthQuantity(user.OutboundKbps),
		})
	}

	// 节点信息：取这条设备上隧道所属的节点；没有隧道时给第一个可用节点
	var node *AgentNode

	if n := s.nodeForDevice(ctx, dev.ID, user); n != nil {
		node = &AgentNode{
			Addr:     n.Address(),
			BindPort: n.BindPort,
			FrpToken: n.FrpToken,
		}
	}

	writeJSON(w, http.StatusOK, agentHeartbeatResp{
		OK:            true,
		ConfigVersion: configVersionOf(node, tunnels),
		Node:          node,
		Tunnels:       tunnels,
	})
}

// nodeForDevice 找出设备该连哪个节点。
func (s *Server) nodeForDevice(ctx context.Context, deviceID int64, user *store.User) *store.Node {
	list, err := s.tunnels.ListByDevice(ctx, user.ID, deviceID)
	if err != nil {
		return nil
	}

	for _, t := range list {
		if n, err := s.nodes.Find(ctx, t.NodeID); err == nil && n.Enabled {
			return n
		}
	}

	// 还没建隧道：给一个该用户可见的节点，客户端可以先连上
	nodes, err := s.nodes.ListVisible(ctx, s.groups.LevelOf(ctx, user.GroupName))
	if err != nil || len(nodes) == 0 {
		return nil
	}

	return nodes[0]
}

// configVersionOf 用「节点 + 隧道」算一个版本号。
//
// 内容变了版本就变，客户端据此决定要不要重建 frpc。
// 必须把节点信息也算进去：节点地址或端口改了，隧道没变，
// 客户端也得重新连——否则它会一直连旧地址。
// configVersionOf 把下发内容算成一个版本号，客户端据此判断要不要重建。
//
// 必须覆盖全部字段。原来逐字段累加，加新字段时忘了同步，改它就不生效
// ——限速就是这么丢的：配置变了，版本没变，客户端认为无事发生。
//
// 这里直接对完整内容做哈希，以后再加字段不需要记得来改这。
func configVersionOf(node *AgentNode, tunnels []AgentTunnel) int {
	buf, err := json.Marshal(struct {
		Node    *AgentNode
		Tunnels []AgentTunnel
	}{node, tunnels})
	if err != nil {
		return 0
	}

	sum := sha256.Sum256(buf)

	// 取前 4 字节并抹掉符号位：这个值要经过 JSON 往返，正数最省事
	return int(binary.BigEndian.Uint32(sum[:4]) & 0x7fffffff)
}

func derefInt(v *int) int {
	if v == nil {
		return 0
	}

	return *v
}

func derefString(v *string) string {
	if v == nil {
		return ""
	}

	return *v
}

// 引用 frpc 包，客户端配置格式与这里保持一致。
var _ = frpc.Render

// bandwidthQuantity 把 kbps 换算成 frp 认的限速字符串。
//
// frp 只接受 "<n>KB" 或 "<n>MB"，单位是字节每秒；入参是千比特每秒，
// 先换成字节再按 KB 写。0 或负数表示不限，返回空串。
func bandwidthQuantity(kbps int) string {
	if kbps <= 0 {
		return ""
	}

	// kbps → 字节/秒：千比特 ÷ 8 × 1000
	bytesPerSec := float64(kbps) * 125

	return strconv.FormatFloat(bytesPerSec/1024, 'f', 2, 64) + "KB"
}