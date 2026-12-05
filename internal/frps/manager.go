// Package frps 把 frp 的服务端作为库嵌进面板进程。
//
// 这样面板自己就是 frps：不需要额外的二进制、不需要写配置文件、
// 不需要读日志解析指标。改节点配置时重建 Service 即可。
package frps

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fatedier/frp/pkg/config/types"
	"github.com/fatedier/frp/pkg/config/v1"
	"github.com/fatedier/frp/server"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// Manager 托管本机节点的 frps 实例。
//
// 同一时刻只跑一个：面板进程对内嵌 frps 的定位是「本机节点」，
// 多个节点由远程 ld frpd --node 承担。
type Manager struct {
	// base 是进程级 context。
	//
	// 绝不能用 HTTP 请求的 context 来跑 frps：请求一结束它就被取消了，
	// frps 会跟着退出，表现为「日志说启动成功但端口不监听」。
	base context.Context

	log *slog.Logger

	// pluginAddr 是面板自己的回调地址，frps 用它判断某台设备还能不能
	// 登录。空字符串表示不校验（节点独立运行时没有面板可问）。
	pluginAddr string

	mu  sync.RWMutex
	svc *server.Service
	cfg *v1.ServerConfig

	cancel context.CancelFunc

	// dashboard 是 frps 内置的只读 API，用来取每条代理的流量。
	// 只监听 127.0.0.1，端口每次启动现挑，密码随机生成。
	dashPort int
	dashPass string
}

// New 创建管理器。base 应当是进程级 context，随进程退出而取消。
func New(base context.Context, log *slog.Logger) *Manager {
	return &Manager{base: base, log: log}
}

// Build 把节点记录翻译成 frp 的 ServerConfig。
//
// 单独抽出来是为了能在不启动的情况下校验配置——管理页保存节点时
// 先用它检查端口是否合法，避免「点了保存才发现起不来」。
// dashboard 的固定用户名；密码每次启动随机生成。
const dashUser = "ldfrp"

// dashCandidates 是 dashboard 端口的候选范围。
//
// 不从 0 起让 frps 自己分配：那样外部拿不到实际端口，
// 也就没法采集流量。这段端口不在常见服务范围，也不和隧道端口池冲突。
var dashCandidates = []int{17400, 17401, 17402, 17403, 17404}

// pickDashPort 找一个可用的 dashboard 端口。
func pickDashPort() int {
	for _, p := range dashCandidates {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			continue
		}

		_ = ln.Close()

		return p
	}

	return 0
}

// randomPassword 生成 dashboard 密码。
func randomPassword() string {
	buf := make([]byte, 16)

	if _, err := rand.Read(buf); err != nil {
		return "ldfrp-dashboard"
	}

	return hex.EncodeToString(buf)
}

// DashboardURL 返回 dashboard 的地址与凭据，供流量采集使用。
//
// 没在运行时返回空串。
func (m *Manager) DashboardURL() (addr, user, pass string) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.svc == nil || m.dashPort == 0 {
		return "", "", ""
	}

	return net.JoinHostPort("127.0.0.1", strconv.Itoa(m.dashPort)), dashUser, m.dashPass
}

func Build(node *store.Node, dashPort int, dashPass, pluginAddr string) (*v1.ServerConfig, error) {
	if node == nil {
		return nil, errors.New("节点为空")
	}

	if node.BindPort <= 0 || node.BindPort > 65535 {
		return nil, fmt.Errorf("bindPort 必须在 1–65535 之间，当前 %d", node.BindPort)
	}

	allowPorts, err := parsePorts(node.AllowPorts)
	if err != nil {
		return nil, err
	}

	// ProxyBindAddr 同时决定 TCP/UDP 隧道端口和 vhost 的监听地址，
	// frps 没有把它们分开的选项。
	//
	// TCP/UDP 端口必须对外：用户直接连 节点IP:端口，没有反向代理能
	// 覆盖任意端口。所以只能绑 0.0.0.0，vhost 端口跟着一起对外。
	//
	// vhost 对外暴露没有实际风险：它按 Host 分流，匹配不到的返回 404，
	// 而且真正对外的入口是 entry 的 80/443。防火墙只放行 80/443、
	// 客户端接入端口和隧道端口段即可，vhost 端口不用放行。
	proxyAddr := "0.0.0.0"

	cfg := &v1.ServerConfig{
		BindAddr:       node.IP,
		BindPort:       node.BindPort,
		ProxyBindAddr:  proxyAddr,
		VhostHTTPPort:  node.VhostHTTPPort,
		VhostHTTPSPort: node.VhostHTTPSPort,
		AllowPorts:     allowPorts,
		// 鉴权由面板负责，dashboard 不对外暴露
		// 内置 dashboard：只监听本机，供流量采集使用。
		// 端口固定 0 的话 frps 会随机分配，外部拿不到，
		// 所以启动前先探一个空闲端口。
		WebServer: v1.WebServerConfig{
			Addr:     "127.0.0.1",
			Port:     dashPort,
			User:     dashUser,
			Password: dashPass,
		},
		Log: v1.LogConfig{
			To:    "console",
			Level: "info",
		},
	}

	// 登录交给面板判一次。
	//
	// frp 的令牌是整台 frps 共用的，没有「按设备撤销」这回事。设备
	// 各自有 frp 用户之后，面板就能在登录这一步回答「这台还认不认」，
	// 撤销过的直接被拒，不用去动全局令牌。
	if pluginAddr != "" {
		cfg.HTTPPlugins = []v1.HTTPPluginOptions{{
			Name: "panel",
			Addr: pluginAddr,
			Path: "/api/frp/plugin",
			Ops:  []string{"Login", "NewProxy"},
		}}
	}

	if node.FrpToken != "" {
		cfg.Auth.Method = "token"
		cfg.Auth.Token = node.FrpToken
	}

	// frp 内部有大量零值语义（比如 TCPMux 的 nil 表示开启），
	// Complete 负责把默认值补齐，绝不能跳过。
	if err := cfg.Complete(); err != nil {
		return nil, fmt.Errorf("补全 frp 配置失败：%w", err)
	}

	return cfg, nil
}

// Start 按节点配置启动（或重启）内嵌 frps。
//
// 传入的 ctx 只用于本次启动的准备工作；frps 本身跑在进程级 context 上。
func (m *Manager) Start(_ context.Context, node *store.Node) error {
	// 每次重建都换新端口和新密码：dashboard 只读，
	// 但没必要让旧凭据一直有效
	port := pickDashPort()
	pass := randomPassword()

	cfg, err := Build(node, port, pass, m.pluginAddr)
	if err != nil {
		return err
	}

	m.Stop()

	svc, err := server.NewService(cfg)
	if err != nil {
		return fmt.Errorf("启动 frps 失败：%w", err)
	}

	runCtx, cancel := context.WithCancel(m.base)

	m.mu.Lock()
	m.svc = svc
	m.cfg = cfg
	m.cancel = cancel
	m.dashPort = port
	m.dashPass = pass
	m.mu.Unlock()

	go func() {
		defer func() {
			// frp 内部偶有 panic（比如端口被抢占后的竞态），
			// 这里兜住，不要让整个面板跟着退出
			if rec := recover(); rec != nil {
				m.log.Error("frps 运行时 panic", "panic", fmt.Sprint(rec))
			}
		}()

		svc.Run(runCtx)
	}()

	if m.pluginAddr != "" {
		m.log.Info("设备登录会先向面板确认身份", "回调", m.pluginAddr+"/api/frp/plugin")
	} else {
		m.log.Warn("未配置登录校验回调", "原因", "面板内部端点尚未就绪")
	}

	m.log.Info("内嵌 frps 已启动",
		"bind", fmt.Sprintf("%s:%d", cfg.BindAddr, cfg.BindPort),
		"vhostHTTP", cfg.VhostHTTPPort,
		"vhostHTTPS", cfg.VhostHTTPSPort,
		"allowPorts", node.AllowPorts,
	)

	return nil
}

// Stop 停止当前实例。没有实例时是空操作。
func (m *Manager) Stop() {
	m.mu.Lock()
	svc, cancel := m.svc, m.cancel
	m.svc, m.cancel = nil, nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if svc != nil {
		// Close 会释放监听端口；给一点时间让现有连接收尾
		done := make(chan struct{})

		go func() {
			_ = svc.Close()
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			m.log.Warn("frps 关闭超时，继续启动新实例")
		}

		m.log.Info("内嵌 frps 已停止")
	}
}

// Running 报告当前是否有实例在跑。
func (m *Manager) Running() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.svc != nil
}

// Ports 返回当前实例实际监听的端口，用于健康检查。
func (m *Manager) Ports() (bind, httpPort, httpsPort int) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.cfg == nil {
		return 0, 0, 0
	}

	return m.cfg.BindPort, m.cfg.VhostHTTPPort, m.cfg.VhostHTTPSPort
}

// parsePorts 把 "30000-39999,40000" 解析成 frp 的端口范围。
func parsePorts(spec string) ([]types.PortsRange, error) {
	spec = strings.TrimSpace(spec)

	if spec == "" {
		return nil, nil
	}

	var out []types.PortsRange

	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)

		if part == "" {
			continue
		}

		if lo, hi, ok := strings.Cut(part, "-"); ok {
			start, err := strconv.Atoi(strings.TrimSpace(lo))
			if err != nil {
				return nil, fmt.Errorf("端口范围 %q 格式不正确", part)
			}

			end, err := strconv.Atoi(strings.TrimSpace(hi))
			if err != nil {
				return nil, fmt.Errorf("端口范围 %q 格式不正确", part)
			}

			if start < 1 || end > 65535 || start > end {
				return nil, fmt.Errorf("端口范围 %q 超出 1–65535 或起止颠倒", part)
			}

			out = append(out, types.PortsRange{Start: start, End: end})

			continue
		}

		single, err := strconv.Atoi(part)
		if err != nil {
			return nil, fmt.Errorf("端口 %q 不是数字", part)
		}

		if single < 1 || single > 65535 {
			return nil, fmt.Errorf("端口 %q 超出 1–65535", part)
		}

		out = append(out, types.PortsRange{Single: single})
	}

	return out, nil
}

// 让 io 被引用：Run 的日志重定向将来会用到。
var _ io.Writer

// SetPluginAddr 指定登录校验回调的地址。
//
// 面板在启动本机节点之前调用；独立节点不设，frps 就不做这一步校验。
func (m *Manager) SetPluginAddr(addr string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pluginAddr = addr
}
