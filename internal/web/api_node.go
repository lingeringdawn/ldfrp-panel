package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
	"github.com/lingeringdawn/ldfrp-panel/internal/node"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 节点与控制台之间的协议。
//
// 方向是节点主动连控制台，所以节点不需要开放任何管理端口：
//
//	POST /api/node/register   用部署令牌换取长期密钥
//	POST /api/node/heartbeat  定期上报状态并领取配置
//
// 两个接口都不走会话认证，靠令牌 / 节点密钥识别身份。

// registerRequest 是节点首次启动时提交的信息。
type registerRequest struct {
	Token    string `json:"token"`
	Hostname string `json:"hostname"`
	Version  string `json:"version"`

	// Name 是部署时用 --name 指定的节点名。
	// 留空就用生成命令时定的那个，再空才按编号生成。
	Name string `json:"name,omitempty"`
	// Ports 是部署时指定的端口，控制台按它建记录
	Ports *node.PortChoice `json:"ports"`

	// PublicIP 是节点自己探测的公网地址，优先于 RemoteAddr
	PublicIP string `json:"public_ip"`
}

// registerResponse 把密钥和初始配置一次交给节点。
type registerResponse struct {
	OK      bool       `json:"ok"`
	Message string     `json:"message,omitempty"`
	NodeID  int64      `json:"node_id,omitempty"`
	NodeKey string     `json:"node_key,omitempty"`
	Config  *node.Spec `json:"config,omitempty"`
	// TLS 是隧道域名证书，多节点时由控制台统一签发
	TLS *node.Certificate `json:"tls,omitempty"`
}

// publicAddrField 决定节点记录里的「对外地址」。
//
// 只有确实是公网地址时才写：面板据此判断节点能不能对外服务。
func publicAddrField(ip string, isPublic bool) string {
	if isPublic {
		return ip
	}

	return ""
}

// handleNodeRegister 处理节点注册。
func (s *Server) handleNodeRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest

	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))

	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, registerResponse{Message: "请求体不是合法 JSON"})

		return
	}

	ctx := r.Context()

	// 令牌一次性：这里会顺手作废
	name, err := s.deployTokens.Consume(ctx, strings.TrimSpace(req.Token))
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, registerResponse{Message: err.Error()})

		return
	}

	// 部署时用 --name 指定的名字优先，其次是生成命令时定的那个，
	// 都没有就按编号给一个。
	if v := store.CleanNodeName(req.Name); v != "" {
		name = v
	}

	if name == "" {
		name = s.nextNodeName(ctx)
	}

	nodeKey := "ndk_" + randomString(24)

	// 节点自己探到的公网地址优先。
	//
	// 节点必须有公网地址：客户端要连它、用户要访问它的入口。
	// 所以优先用节点自己探测的，其次用 RemoteAddr。
	//
	// 两个都不是公网地址时仍然建记录——但要记下来，
	// 让面板明确显示「这个节点不可用」，而不是让它看起来正常。
	ip := clientIP(r)
	if node.IsPublicIP(req.PublicIP) {
		ip = req.PublicIP
	}

	publicAddr := node.IsPublicIP(ip)

	// 先建记录再回填密钥：节点记录 ID 需要先有
	// 新节点给一套能直接用的默认值，部署时指定的端口优先：
	// bind 7000 对外，vhost 8080 供 HTTP 隧道用。
	// 管理员之后可以在节点页改。
	n := &store.Node{
		Name:           name,
		IP:             ip,
		PublicIP:       publicAddrField(ip, publicAddr),
		BindPort:       7000,
		VhostHTTPPort:  8080,
		AllowPorts:     "30000-39999",
		EntryHTTPPort:  80,
		EntryHTTPSPort: 443,
		MaxLevel:       99,
		Enabled:        true,
	}

	if req.Ports != nil {
		if req.Ports.BindPort > 0 {
			n.BindPort = req.Ports.BindPort
		}

		if req.Ports.VhostHTTPPort > 0 {
			n.VhostHTTPPort = req.Ports.VhostHTTPPort
		}

		if req.Ports.VhostHTTPSPort > 0 {
			n.VhostHTTPSPort = req.Ports.VhostHTTPSPort
		}

		if req.Ports.EntryHTTPPort > 0 {
			n.EntryHTTPPort = req.Ports.EntryHTTPPort
		}

		if req.Ports.EntryHTTPSPort > 0 {
			n.EntryHTTPSPort = req.Ports.EntryHTTPSPort
		}

		if v := strings.TrimSpace(req.Ports.AllowPorts); v != "" {
			n.AllowPorts = v
		}
	}

	id, err := s.nodes.Create(ctx, n)
	if err != nil {
		s.log.Error("创建节点记录失败", "err", err)
		writeJSON(w, http.StatusInternalServerError, registerResponse{Message: "服务器内部错误"})

		return
	}

	if err := s.nodes.RegisterNode(ctx, id, nodeKey, req.Hostname, ip, req.Version); err != nil {
		s.log.Error("保存节点密钥失败", "err", err)
		writeJSON(w, http.StatusInternalServerError, registerResponse{Message: "服务器内部错误"})

		return
	}

	// 首次注册就给一套默认配置，节点启动后即可工作
	if _, err := s.nodes.BumpConfigVersion(ctx, id); err != nil {
		s.log.Warn("设置配置版本失败", "err", err)
	}

	n.ID = id
	n.NodeKey = nodeKey

	s.log.Info("节点已注册", "name", name, "ip", ip, "hostname", req.Hostname)

	// 顺手把隧道域名证书一起给节点，省一次往返
	tlsCert, certErr := s.nodeCertificate(ctx, n)
	if certErr != nil {
		s.log.Warn("签发节点证书失败", "node", name, "err", certErr)
	}

	writeJSON(w, http.StatusOK, registerResponse{
		OK:      true,
		NodeID:  id,
		NodeKey: nodeKey,
		Config:  specOf(n, 1),
		TLS:     tlsCert,
	})
}

// heartbeatRequest 是节点每次心跳上报的状态。
type heartbeatRequest struct {
	FrpsRunning    bool   `json:"frps_running"`
	AppliedVersion int    `json:"applied_version"`
	Version        string `json:"version"`
	Hostname       string `json:"hostname"`
	// CertVersion 是节点已安装的证书版本，落后时控制台才重发
	CertVersion int `json:"cert_version"`

	// Traffic 是各代理的当日累计流量
	Traffic []nodeProxyTraffic `json:"traffic"`

	// EntryHTTP / EntryHTTPS 是入口实际绑定成功的端口，0 表示没起来
	EntryHTTP  int `json:"entry_http"`
	EntryHTTPS int `json:"entry_https"`

	// Checks 是节点侧自检结果
	Checks []diag.Check `json:"checks"`
}

// nodeProxyTraffic 与节点侧的结构对应。
type nodeProxyTraffic struct {
	Name     string `json:"name"`
	FrpUser  string `json:"user"`
	BytesIn  int64  `json:"in"`
	BytesOut int64  `json:"out"`
}

// heartbeatResponse 要么什么都不用做，要么带回新配置。
type heartbeatResponse struct {
	OK      bool              `json:"ok"`
	Message string            `json:"message,omitempty"`
	Config  *node.Spec        `json:"config,omitempty"`
	TLS     *node.Certificate `json:"tls,omitempty"`
}

// handleNodeHeartbeat 处理节点心跳。
//
// 节点把「我当前生效的配置版本」带上来，控制台比对后决定要不要下发新的。
// 这样配置只在真的要变时才传，心跳包本身很小。
func (s *Server) handleNodeHeartbeat(w http.ResponseWriter, r *http.Request) {
	key := bearerToken(r)

	if key == "" {
		writeJSON(w, http.StatusUnauthorized, heartbeatResponse{Message: "缺少节点密钥"})

		return
	}

	ctx := r.Context()

	n, err := s.nodes.NodeByKey(ctx, key)
	if err != nil || n == nil {
		writeJSON(w, http.StatusUnauthorized, heartbeatResponse{Message: "节点密钥无效"})

		return
	}

	var req heartbeatRequest

	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))

	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, heartbeatResponse{Message: "请求体不是合法 JSON"})

		return
	}

	if err := s.nodes.TouchHeartbeat(ctx, n.ID, req.FrpsRunning, req.Version, req.AppliedVersion); err != nil {
		s.log.Warn("记录心跳失败", "node", n.Name, "err", err)
	}

	// 节点侧自检结果随心跳带上来，存一份最新的供自检页展示
	if len(req.Checks) > 0 {
		if err := s.nodes.SaveChecks(ctx, n.ID, req.Checks); err != nil {
			s.log.Debug("保存节点自检结果失败", "node", n.Name, "err", err)
		}
	}

	// 流量入库放在心跳里做：节点每 30 秒来一次，频率刚好，
	// 也不需要额外开一条上报通道
	if len(req.Traffic) > 0 {
		stats := make([]store.ProxyTraffic, 0, len(req.Traffic))

		for _, t := range req.Traffic {
			stats = append(stats, store.ProxyTraffic{
				Name:     t.Name,
				FrpUser:  t.FrpUser,
				BytesIn:  t.BytesIn,
				BytesOut: t.BytesOut,
			})
		}

		if in, out, err := s.trafficRec.Record(ctx, n.ID, stats); err != nil {
			s.log.Warn("记录流量失败", "node", n.Name, "err", err)
		} else if in > 0 || out > 0 {
			s.log.Debug("流量已入库", "node", n.Name, "in", in, "out", out)
		}
	}

	// 记下入口实际能不能用。配置里写了 80 不等于 80 绑得上——
	// 80 被别的服务占着是常事，隧道类型要按实际能力判断。
	if req.EntryHTTP != n.LiveEntryHTTP || req.EntryHTTPS != n.LiveEntryHTTPS {
		if err := s.nodes.SetLiveEntries(ctx, n.ID, req.EntryHTTP, req.EntryHTTPS); err != nil {
			s.log.Warn("记录节点入口能力失败", "node", n.Name, "err", err)
		}
	}

	resp := heartbeatResponse{OK: true}

	// 配置版本落后才下发，正常情况下这一项是空的
	if req.AppliedVersion < n.ConfigVersion {
		resp.Config = specOf(n, n.ConfigVersion)
	}

	// 证书同理：只有节点装的版本和期望不一致时才传 PEM
	if cert, err := s.nodeCertificate(ctx, n); err == nil && cert != nil && cert.Version != req.CertVersion {
		resp.TLS = cert
	}

	writeJSON(w, http.StatusOK, resp)
}

// writeJSON 输出 JSON 应答。
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// bearerToken 从 Authorization 头取令牌。
func bearerToken(r *http.Request) string {
	v := r.Header.Get("Authorization")

	return strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
}
