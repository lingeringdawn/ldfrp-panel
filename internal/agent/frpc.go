package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/fatedier/frp/pkg/config/types"
	"log/slog"
	"os"
	"runtime"
	"sync"

	"github.com/fatedier/frp/client"
	"github.com/fatedier/frp/pkg/config/source"
	v1 "github.com/fatedier/frp/pkg/config/v1"
	"github.com/fatedier/frp/pkg/policy/security"
)

// runner 管理内嵌 frpc 的生命周期。
//
// 配置变化时整个重建：frpc 支持热更新，但隧道的增删走重建路径
// 更简单可靠——一条隧道配错不该拖累其他隧道的重连逻辑。
type runner struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	version int
	keys    string
}

// apply 按配置启动（或重启）frpc。
func (r *runner) apply(ctx context.Context, spec *Spec, frpUser string, log *slog.Logger) error {
	if spec == nil || spec.Node == nil {
		return fmt.Errorf("配置缺少节点信息")
	}

	if len(spec.Tunnels) == 0 {
		// 没有隧道就没必要连 frps，省一个常驻连接
		r.stop()

		return nil
	}

	key := configKey(spec, frpUser)

	r.mu.Lock()

	// 配置没变就不动，避免无谓的重连
	if r.cancel != nil && r.keys == key {
		r.mu.Unlock()

		return nil
	}

	r.stopLocked()
	r.keys = key
	r.version = spec.Version

	runCtx, cancel := context.WithCancel(ctx)
	r.cancel = cancel

	r.mu.Unlock()

	cfg := buildClientConfig(spec, frpUser)

	// 限速在哪一端执行由 mode 决定，两个条件互斥：写 server 就只有服务端
	// 限速。这里把最终值打出来，便于确认没有被 frp 的默认值改掉。
	for _, pc := range cfg.Proxies {
		b := pc.GetBaseConfig()
		if b.Transport.BandwidthLimit.Bytes() > 0 {
			log.Info("隧道限速", "proxy", b.Name,
				"limit", b.Transport.BandwidthLimit.String(),
				"mode", b.Transport.BandwidthLimitMode)
		}
	}

	go func() {
		if err := runFrpc(runCtx, cfg, log); err != nil && runCtx.Err() == nil {
			log.Error("frpc 已停止", "err", err)
		}
	}()

	return nil
}

// stop 停掉当前 frpc。
func (r *runner) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.stopLocked()
}

func (r *runner) stopLocked() {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
		r.keys = ""
	}
}

// configKey 把配置算成一个指纹，用于判断是否需要重建。
func configKey(spec *Spec, frpUser string) string {
	h := sha256.New()

	// FrpToken 必须算进去：节点换令牌后客户端如果认为「配置没变」，
	// 会继续用旧令牌连，直到下次重启或别的改动碰巧触发重建。
	// 表现是隧道一直连不上，日志里只有 frp 的 login 失败。
	fmt.Fprintf(h, "%s|%s|%d|%s|", spec.Node.Addr, frpUser, spec.Node.BindPort, spec.Node.FrpToken)

	// 指纹要覆盖所有会影响 frpc 行为的字段。漏掉一个，改它就等于
	// 没改——算出来还是旧指纹，frpc 不会重建，新配置永远不生效。
	for _, t := range spec.Tunnels {
		fmt.Fprintf(h, "%s,%s,%s,%d,%d,%s,%s,%s,%v,%v,%s;",
			t.Name, t.Type, t.LocalIP, t.LocalPort, t.RemotePort,
			t.Domain, t.Locations, t.HostHeader, t.Encryption, t.Compression,
			t.BandwidthLimit)
	}

	return hex.EncodeToString(h.Sum(nil))
}

// buildClientConfig 把下发的配置转成 frp 的客户端配置结构。
func buildClientConfig(spec *Spec, frpUser string) *v1.ClientConfig {
	loginFailExit := false
	tcpMux := true

	cfg := &v1.ClientConfig{
		ClientCommonConfig: v1.ClientCommonConfig{
			ServerAddr: spec.Node.Addr,
			ServerPort: spec.Node.BindPort,
			User:       frpUser,
			Auth: v1.AuthClientConfig{
				Method: "token",
				Token:  spec.Node.FrpToken,
			},
			Transport: v1.ClientTransportConfig{
				// 多路复用：一条连接承载所有隧道，弱网下重连开销小很多
				TCPMux: &tcpMux,
			},
			Log: v1.LogConfig{
				To:    "console",
				Level: "info",
			},
			// 登录失败不退出：用户机器可能暂时断网，
			// 退出会让服务管理器反复重启
			LoginFailExit: &loginFailExit,
		},
	}

	for _, t := range spec.Tunnels {
		pxy := buildProxy(t)

		if pxy == nil {
			continue
		}

		cfg.Proxies = append(cfg.Proxies, v1.TypedProxyConfig{
			Type:            t.Type,
			ProxyConfigurer: pxy,
		})
	}

	return cfg
}

// buildProxy 把一条隧道翻译成 frp 的代理配置。
func buildProxy(t Tunnel) v1.ProxyConfigurer {
	base := v1.ProxyBaseConfig{
		Name: t.Name,
		Type: t.Type,
		ProxyBackend: v1.ProxyBackend{
			LocalIP:   t.LocalIP,
			LocalPort: t.LocalPort,
		},
		Transport: v1.ProxyTransport{
			UseEncryption:  t.Encryption,
			UseCompression: t.Compression,
		},
	}

	// 限速放在服务端执行：客户端那份配置在用户机器上，改掉就失效了。
	if q, err := types.NewBandwidthQuantity(t.BandwidthLimit); err == nil && q.Bytes() > 0 {
		base.Transport.BandwidthLimit = q
		base.Transport.BandwidthLimitMode = types.BandwidthLimitModeServer
	}

	switch t.Type {
	case "tcp":
		cfg := &v1.TCPProxyConfig{ProxyBaseConfig: base}
		cfg.RemotePort = t.RemotePort

		return cfg

	case "udp":
		cfg := &v1.UDPProxyConfig{ProxyBaseConfig: base}
		cfg.RemotePort = t.RemotePort

		return cfg

	case "http":
		cfg := &v1.HTTPProxyConfig{ProxyBaseConfig: base}

		if t.Domain != "" {
			cfg.CustomDomains = []string{t.Domain}
		}

		// 路径路由与 Host 重写只有 http 支持
		if t.Locations != "" {
			cfg.Locations = []string{t.Locations}
		}

		if t.HostHeader != "" {
			cfg.HostHeaderRewrite = t.HostHeader
		}

		return cfg

	case "https":
		cfg := &v1.HTTPSProxyConfig{ProxyBaseConfig: base}

		if t.Domain != "" {
			cfg.CustomDomains = []string{t.Domain}
		}

		// HTTPS 是 SNI 直通，frps 看不到路径与请求头，
		// 所以这里不能带 Locations / HostHeaderRewrite

		return cfg
	}

	return nil
}

// runFrpc 启动内嵌 frpc，阻塞到 ctx 结束。
func runFrpc(ctx context.Context, cfg *v1.ClientConfig, log *slog.Logger) error {
	cfgSource := source.NewConfigSource()

	if err := cfgSource.ReplaceAll(proxiesOf(cfg), nil); err != nil {
		return fmt.Errorf("装载代理失败：%w", err)
	}

	aggregator := source.NewAggregator(cfgSource)

	svc, err := client.NewService(client.ServiceOptions{
		Common:                 &cfg.ClientCommonConfig,
		ConfigSourceAggregator: aggregator,
		UnsafeFeatures:         security.NewUnsafeFeatures(nil),
	})
	if err != nil {
		return fmt.Errorf("创建 frpc 失败：%w", err)
	}

	log.Info("frpc 已启动",
		"server", fmt.Sprintf("%s:%d", cfg.ServerAddr, cfg.ServerPort),
		"proxies", len(cfg.Proxies),
	)

	return svc.Run(ctx)
}

// proxiesOf 取出配置里的代理列表。
func proxiesOf(cfg *v1.ClientConfig) []v1.ProxyConfigurer {
	out := make([]v1.ProxyConfigurer, 0, len(cfg.Proxies))

	for _, p := range cfg.Proxies {
		out = append(out, p.ProxyConfigurer)
	}

	return out
}

// Platform 返回「系统/架构」，用于向控制台登记。
func Platform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

// MachineID 返回一个稳定的机器标识。
//
// 优先读主机名 + 一个持久化的随机值：主机名可能重复，
// 但加了这个随机值后同一台机器重装前都不会撞。
func MachineID(dataDir string) string {
	path := dataDir + "/machine-id"

	if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
		return string(raw)
	}

	host, _ := os.Hostname()
	seed := fmt.Sprintf("%s|%d|%d", host, os.Getpid(), os.Getppid())

	sum := sha256.Sum256([]byte(seed))
	id := hex.EncodeToString(sum[:16])

	_ = os.WriteFile(path, []byte(id), 0o600)

	return id
}
