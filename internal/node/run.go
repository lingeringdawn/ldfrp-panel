package node

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/config"
	"github.com/lingeringdawn/ldfrp-panel/internal/frps"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// HeartbeatInterval 是心跳间隔。
//
// 30 秒是权衡后的值：再短会让控制台承载不必要的请求，
// 再长则配置变更要等太久才生效。
const HeartbeatInterval = 30 * time.Second

// Run 以节点模式运行。
//
// 节点的完整生命周期：
//  1. 用上次的配置把 frps 拉起来（控制台不在线也能工作）
//  2. 没有身份时用部署令牌向控制台注册
//  3. 每 30 秒心跳一次，上报状态并领取配置变更
//
// 节点不监听任何管理端口，所有通信都是它主动发起的。
func Run(ctx context.Context, cfg *config.Config, version string, log *slog.Logger) error {
	if cfg.PanelURL == "" {
		return errors.New("节点模式需要 --panel-url 指定控制台地址")
	}

	stateStore := NewStateStore(cfg.NodeStateFile())

	state, err := stateStore.Load()
	if err != nil {
		log.Warn("读取节点状态失败，将重新注册", "err", err)

		state = &State{}
	}

	// frps 与 80/443 入口打包成 Runtime：
	// 同机部署时面板会直接调它，走同一份实现。
	rt := NewRuntime(ctx, log)
	defer rt.Stop()

	mgr := rt.Manager()

	// 自检收集器：把节点侧的启动结果攒起来，随心跳上报
	probe := newProber(cfg.DataDir)

	if state.Spec != nil {
		probe.recordPorts(specPortResults(state.Spec))
	}

	// 先用上次生效的配置启动，不必等控制台
	if state.Spec != nil {
		if err := mgr.Start(ctx, toStoreNode(state.Spec)); err != nil {
			log.Error("用上次的配置启动 frps 失败", "err", err)
			probe.recordFrps(false, 0, err)
		} else {
			probe.recordFrps(true, state.Spec.Version, nil)
			log.Info("已按上次的配置恢复 frps",
				"bind", state.Spec.BindPort,
				"vhostHTTP", state.Spec.VhostHTTPPort,
			)

			// 入口依赖 frps 的 vhost 端口，必须等 frps 起来再启
			entErr := rt.Apply(ctx, state.Spec, state.TLS, log)
			if entErr != nil {
				log.Warn("入口启动失败", "err", entErr)
			}

			probe.recordEntry(entErr, nil, state.Spec.EntryHTTPPort, state.Spec.EntryHTTPSPort)

			if state.TLS != nil {
				probe.recordCert(state.TLS.Version, len(state.TLS.Domains), nil)
			}
		}
	}

	// 同机部署时把面板地址换成本机回环：云厂商的 hairpin NAT
	// 会让「连自己的公网 IP」直接超时
	panelURL := EffectivePanelURL(ctx, cfg.PanelURL)
	if panelURL != cfg.PanelURL {
		log.Info("检测到同机部署，改用本机回环连接控制台",
			"原地址", cfg.PanelURL, "实际", panelURL)
	}

	client := NewClient(panelURL, version)

	host, _ := os.Hostname()

	// 首次启动：用部署令牌注册
	if !state.Registered() {
		if cfg.NodeToken == "" {
			return errors.New("节点尚未注册：请用 --token 指定控制台生成的部署令牌")
		}

		resp, err := client.Register(ctx, cfg.NodeToken, host, cfg.NodeName, portsFromConfig(cfg))
		if err != nil {
			return fmt.Errorf("注册失败：%w", err)
		}

		state.NodeID = resp.NodeID
		state.NodeKey = resp.NodeKey

		if err := stateStore.Save(state); err != nil {
			return fmt.Errorf("保存节点身份失败：%w", err)
		}

		log.Info("节点注册成功", "node_id", resp.NodeID, "hostname", host)

		if resp.TLS != nil {
			state.TLS = resp.TLS
		}

		if resp.Config != nil {
			state.Spec = resp.Config
		}

		if state.Spec != nil {
			probe.recordPorts(specPortResults(state.Spec))

			if err := applySpec(ctx, mgr, state.Spec, log); err != nil {
				log.Error("应用初始配置失败", "err", err)
				probe.recordFrps(false, 0, err)
			} else {
				probe.recordFrps(true, state.Spec.Version, nil)

				entErr := rt.Apply(ctx, state.Spec, state.TLS, log)
				if entErr != nil {
					log.Warn("入口启动失败", "err", entErr)
				}

				probe.recordEntry(entErr, nil, state.Spec.EntryHTTPPort, state.Spec.EntryHTTPSPort)
			}

			if state.TLS != nil {
				probe.recordCert(state.TLS.Version, len(state.TLS.Domains), nil)
			}
		}

		if err := stateStore.Save(state); err != nil {
			log.Warn("保存配置失败", "err", err)
		}
	}

	// 立刻心跳一次，让控制台马上看到节点状态，
	// 不必等第一个 30 秒周期
	beatOnce(ctx, client, state, mgr, probe, host, log)

	log.Info("节点已就绪，开始心跳", "panel", cfg.PanelURL, "interval", HeartbeatInterval.String())

	return heartbeatLoop(ctx, client, stateStore, state, rt, probe, host, log)
}

// specPortResults 把配置里的端口整理成绑定结果。
//
// 启动到这里时端口要么已经绑上、要么已经失败，都是确定的事实，
// 所以全部记为成功即可——真正的失败会由 mgr.Start / ent.start 单独报告。
func specPortResults(s *Spec) []PortResult {
	if s == nil {
		return nil
	}

	// 标上角色：排查时「哪个端口对应哪个用途」比端口号本身更重要
	return []PortResult{
		{Port: s.BindPort, Label: "frpc 接入"},
		{Port: s.VhostHTTPPort, Label: "vhost-http(仅本机)"},
		{Port: s.VhostHTTPSPort, Label: "vhost-https(仅本机)"},
		{Port: s.EntryHTTPPort, Label: "入口-http"},
		{Port: s.EntryHTTPSPort, Label: "入口-https"},
	}
}

// portsFromConfig 把部署参数转成注册请求里的端口。
//
// 全都没指定时返回 nil，让控制台用默认值。
func portsFromConfig(cfg *config.Config) *PortChoice {
	// -1 表示命令行没给这一项
	if cfg.BindPort < 0 && cfg.VhostHTTPPort < 0 && cfg.VhostHTTPSPort < 0 &&
		cfg.EntryHTTPPort < 0 && cfg.EntryHTTPSPort < 0 && cfg.AllowPorts == "" {
		return nil
	}

	choice := &PortChoice{}

	if cfg.BindPort > 0 {
		choice.BindPort = cfg.BindPort
	}

	if cfg.VhostHTTPPort > 0 {
		choice.VhostHTTPPort = cfg.VhostHTTPPort
	}

	if cfg.VhostHTTPSPort > 0 {
		choice.VhostHTTPSPort = cfg.VhostHTTPSPort
	}

	if cfg.EntryHTTPPort > 0 {
		choice.EntryHTTPPort = cfg.EntryHTTPPort
	}

	if cfg.EntryHTTPSPort > 0 {
		choice.EntryHTTPSPort = cfg.EntryHTTPSPort
	}

	choice.AllowPorts = cfg.AllowPorts

	return choice
}

// beatOnce 发一次心跳，失败只记日志。
func beatOnce(
	ctx context.Context,
	client *Client,
	state *State,
	mgr *frps.Manager,
	probe *prober,
	host string,
	log *slog.Logger,
) {
	applied := 0
	if state.Spec != nil {
		applied = state.Spec.Version
	}

	certVersion := 0
	if state.TLS != nil {
		certVersion = state.TLS.Version
	}

	checks := probe.snapshot()
	log.Debug("心跳附带自检结果", "count", len(checks))

	if _, err := client.Heartbeat(ctx, state.NodeKey, HeartbeatRequest{
		FrpsRunning:    mgr.Running(),
		AppliedVersion: applied,
		Hostname:       host,
		CertVersion:    certVersion,
		Checks:         checks,
	}); err != nil {
		log.Warn("首次心跳失败", "err", err)
	}
}

// heartbeatLoop 是节点的主要运行循环。
func heartbeatLoop(
	ctx context.Context,
	client *Client,
	stateStore *StateStore,
	state *State,
	rt *Runtime,
	probe *prober,
	host string,
	log *slog.Logger,
) error {
	ticker := time.NewTicker(HeartbeatInterval)
	defer ticker.Stop()

	// 连续失败次数：用来避免每 30 秒刷一条同样的错误日志
	failures := 0

	for {
		select {
		case <-ctx.Done():
			return nil

		case <-ticker.C:
			applied := 0
			if state.Spec != nil {
				applied = state.Spec.Version
			}

			certVersion := 0
			if state.TLS != nil {
				certVersion = state.TLS.Version
			}

			liveHTTP, liveHTTPS := rt.LivePorts()

			resp, err := client.Heartbeat(ctx, state.NodeKey, HeartbeatRequest{
				FrpsRunning:    rt.Started(),
				AppliedVersion: applied,
				Hostname:       host,
				CertVersion:    certVersion,
				Traffic:        collectTraffic(ctx, rt.Manager(), log),
				Checks:         probe.snapshot(),
				EntryHTTP:      liveHTTP,
				EntryHTTPS:     liveHTTPS,
			})

			if err != nil {
				// 身份不被认了（设备被撤销、节点被删）：重试没有意义，
				// 而且继续跑会把隧道一直挂着——界面上说撤销后立刻断开，
				// 不能只是把面板那边的记录标掉。
				if errors.Is(err, ErrUnauthorized) {
					log.Error("控制台不再认这台设备的身份，停止隧道",
						"原因", "设备可能已被撤销或删除，需要重新添加并绑定")

					rt.Stop()

					return nil
				}

				failures++

				// 前三次每次都记，之后每 10 次记一次：
				// 控制台长时间不可达时不该把日志刷爆
				if failures <= 3 || failures%10 == 0 {
					log.Warn("心跳失败", "err", err, "continuous_failures", failures)
				}

				continue
			}

			if failures > 0 {
				log.Info("与控制台的连接已恢复", "failures", failures)
				failures = 0
			}

			// 配置和证书都可能变，任何一个变了都要重建入口
			changed := false

			if resp.Config != nil {
				log.Info("收到新配置", "version", resp.Config.Version)

				// Runtime 内部会先关入口再换 frps：
				// 入口可能正占着 frps 要绑的端口（比如把 bindPort 改成 443 时）
				if err := rt.Apply(ctx, resp.Config, state.TLS, log); err != nil {
					log.Error("应用新配置失败", "err", err)

					continue
				}

				state.Spec = resp.Config
				changed = true
			}

			if resp.TLS != nil {
				log.Info("收到隧道域名证书", "domains", resp.TLS.Domains)
				state.TLS = resp.TLS
				changed = true
			}

			if !changed {
				continue
			}

			if err := rt.Apply(ctx, state.Spec, state.TLS, log); err != nil {
				log.Warn("入口重启失败", "err", err)
			}

			if err := stateStore.Save(state); err != nil {
				log.Warn("保存配置失败", "err", err)
			}
		}
	}
}

// collectTraffic 从 frps 的 dashboard 读当前累计流量。
//
// 读不到就返回 nil：流量统计失败不该影响心跳本身，
// 否则一个统计问题会让节点显示成离线。
func collectTraffic(ctx context.Context, mgr *frps.Manager, log *slog.Logger) []ProxyTraffic {
	stats, err := mgr.CollectTraffic(ctx)
	if err != nil {
		// 采不到流量意味着配额永远不增长，这属于功能失效，
		// 不能藏在 Debug 级别里。
		log.Warn("采集流量失败，用量不会累加", "err", err)

		return nil
	}

	// frp 的累计只包含已经关闭的连接。长连接一直不断，那部分字节还挂在
	// 本机 socket 上（见 socket_traffic.go），这里补进来才是完整用量。
	//
	// 两个来源不重叠：连接活着时只在 ss 里，关闭那一刻转移到 frp 里。
	active := sampleActiveBytes()

	out := make([]ProxyTraffic, 0, len(stats))

	for _, s := range stats {
		inBytes, outBytes := s.TodayTrafficIn, s.TodayTrafficOut

		// 只有 TCP/UDP 有独立端口；HTTP/HTTPS 靠域名区分，本来就在
		// 每个请求结束时结算，不需要补。
		if s.Conf.RemotePort > 0 {
			if b, ok := active[s.Conf.RemotePort]; ok {
				inBytes += b.In
				outBytes += b.Out
			}
		}

		out = append(out, ProxyTraffic{
			Name:     s.Name,
			FrpUser:  s.User,
			BytesIn:  inBytes,
			BytesOut: outBytes,
		})
	}

	return out
}

// applySpec 把配置应用到内嵌 frps。
func applySpec(ctx context.Context, mgr *frps.Manager, spec *Spec, log *slog.Logger) error {
	if spec.BindPort < 1 || spec.BindPort > 65535 {
		return fmt.Errorf("配置里的 bindPort 不合法：%d", spec.BindPort)
	}

	if err := mgr.Start(ctx, toStoreNode(spec)); err != nil {
		return err
	}

	log.Info("frps 已按新配置运行",
		"bind", spec.BindPort,
		"vhostHTTP", spec.VhostHTTPPort,
		"vhostHTTPS", spec.VhostHTTPSPort,
	)

	return nil
}

// toStoreNode 把下发的配置转成 frps 需要的节点结构。
//
// 节点侧不落库：这里的 store.Node 只是一个纯数据结构，
// 用来复用 frps 包已有的配置构造逻辑。
func toStoreNode(s *Spec) *store.Node {
	bindAddr := s.BindAddr
	if bindAddr == "" {
		bindAddr = "0.0.0.0"
	}

	// vhost 只监听 127.0.0.1：节点自己的入口会反代过来，
	// 端口不需要也不应该暴露在公网
	vhostAddr := s.VhostBindAddr
	if vhostAddr == "" {
		vhostAddr = "127.0.0.1"
	}

	return &store.Node{
		Name:           "node",
		IP:             bindAddr,
		VhostBindAddr:  vhostAddr,
		BindPort:       s.BindPort,
		VhostHTTPPort:  s.VhostHTTPPort,
		VhostHTTPSPort: s.VhostHTTPSPort,
		AllowPorts:     s.AllowPorts,
		FrpToken:       s.FrpToken,
		MaxLevel:       99,
		Enabled:        true,
	}
}
