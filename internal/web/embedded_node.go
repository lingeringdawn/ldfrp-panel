package web

import (
	"github.com/lingeringdawn/ldfrp-panel/internal/config"
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/node"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 本机节点。
//
// 面板这个二进制里节点功能是完整的，所以「这台机器同时也当节点用」
// 只是把它激活，不是再装一份、也不是另起一个进程。
//
// 对比独立节点，这里少了三件事：
//
//	令牌    不需要，自己给自己签发
//	注册    不需要，直接写一条 is_local 记录
//	心跳    不需要，配置变了直接重新应用
//
// 剩下的是同一份 node.Runtime：frps 加 80/443 入口。

// 设置键。
const (
	setLocalEnabled  = "node.local.enabled"
	setLocalBind     = "node.local.bind_port"
	setLocalVhost    = "node.local.vhost_http_port"
	setLocalHTTPPort = "node.local.entry_http_port"
	setLocalHTTPS    = "node.local.entry_https_port"
	setLocalPorts    = "node.local.allow_ports"
)

// localNode 管理本机节点的运行状态。
type localNode struct {
	mu     sync.Mutex
	rt     *node.Runtime
	node   *store.Node
	ctx    context.Context
	cancel context.CancelFunc
}

// LocalEnabled 报告设置里是否启用了本机节点。
func (s *Server) LocalEnabled() bool {
	return s.settings.Bool(setLocalEnabled, false)
}


// LocalRunning 报告本机节点当前是否在跑。
func (s *Server) LocalRunning() bool {
	s.local.mu.Lock()
	defer s.local.mu.Unlock()

	return s.local.rt != nil
}

// StartLocal 按当前设置激活本机节点。
//
// 已经跑着就先停掉再起：端口可能改过，配置也可能变过。
//
// 注意用的是 s.baseCtx 而不是调用方的 ctx：frps 和入口要长期运行，
// 挂到 HTTP 请求的 ctx 上会在请求结束的瞬间被取消——
// 表现就是「点了启用、日志说已激活、端口却立刻没了」。
func (s *Server) StartLocal(log *slog.Logger) error {
	s.local.mu.Lock()
	defer s.local.mu.Unlock()

	return s.startLocalLocked(log)
}

// startLocalLocked 是 StartLocal 的实现，调用方必须已持有 s.local.mu。
func (s *Server) startLocalLocked(log *slog.Logger) error {
	if s.local.rt != nil {
		s.local.rt.Stop()
		s.local.rt = nil
	}

	// 端口或配置可能改过：旧 ctx 连同它的 frps 一起作废，重新起一个
	if s.local.cancel != nil {
		s.local.cancel()
		s.local.ctx = nil
		s.local.cancel = nil
	}

	if !s.LocalEnabled() {
		return nil
	}

	s.local.ctx, s.local.cancel = context.WithCancel(context.Background())

	ctx := s.local.ctx

	n, err := s.ensureLocalNode(ctx)
	if err != nil {
		return err
	}

	cert, err := s.nodeCertificate(ctx, n)
	if err != nil {
		log.Warn("本机节点取证书失败，先不启用入口 TLS", "err", err)
	}

	rt := node.NewRuntime(ctx, log)

	// 让 frps 在每次设备登录时回来问一句「这台还认不认」，
	// 撤销过的设备就进不来。
	if addr := s.InternalAddr(); addr != "" {
		rt.SetPluginAddr(addr)
	}

	// 让入口顺带转发面板：面板和节点在同一台机器时要抢 80 / 443，
	// 让入口兼任反向代理后只有一个进程占这两个端口。
	//
	// 只在面板自己配了域名时才启用：域名是空的时候入口没法区分
	// 「这是访问面板」还是「这是访问某条隧道」，一律当成面板会把
	// 隧道流量全吃掉。
	if host := s.panelHostForNode(); host != "" {
		rt.SetPanel(host, s.Handler())
	}

	// 面板的证书校验也走这个入口：面板自己不在 80 端口上，
	// 让入口代答 /.well-known/acme-challenge/。
	if s.acmeHTTP != nil {
		rt.SetACMEHandler(s.acmeHTTP)
	}

	spec := specOf(n, n.ConfigVersion)

	// 入口端口按节点配置走，不再强制清零。
	//
	// 以前这里是固定 -1，理由是面板自己也占着 80 / 443。但入口占哪个
	// 端口本来就该由用户决定：面板可能压根没开明文入口，或者节点要
	// 单独对外。默认值给 0（不监听），要开就在节点页填。

	if err := rt.Apply(ctx, spec, cert, log); err != nil {
		rt.Stop()

		return err
	}

	s.markLocalApplied(ctx, n)

	// 记下这台节点实际能对外提供什么。
	//
	// 面板统一入口时，隧道流量走的是面板的 80 / 443，本机节点自己
	// 不监听那两个端口——但能力上它确实支持 HTTP / HTTPS 隧道，
	// 所以按面板的监听端口算，而不是它自己的。
	liveHTTP, liveHTTPS := panelEntryPorts(s.cfg)

	if err := s.nodes.SetLiveEntries(ctx, n.ID, liveHTTP, liveHTTPS); err != nil {
		log.Warn("记录本机节点入口能力失败", "err", err)
	}

	s.local.rt = rt
	s.local.node = n

	log.Info("本机节点已激活",
		"bind", n.BindPort,
		"entryHTTP", n.EntryHTTPPort,
		"entryHTTPS", n.EntryHTTPSPort,
	)

	return nil
}

// StopLocal 停掉本机节点。
func (s *Server) StopLocal() {
	s.local.mu.Lock()
	defer s.local.mu.Unlock()

	if s.local.rt != nil {
		s.local.rt.Stop()
		s.local.rt = nil
	}

	if s.local.cancel != nil {
		s.local.cancel()
		s.local.ctx = nil
		s.local.cancel = nil
	}
}

// ReloadLocal 重新下发配置给本机节点。
//
// 隧道增删、端口调整都走这里：独立节点靠心跳的 30 秒周期感知变化，
// 本机的没必要等——直接重新应用。
func (s *Server) ReloadLocal(ctx context.Context, log *slog.Logger) {
	s.local.mu.Lock()
	rt, current := s.local.rt, s.local.node
	s.local.mu.Unlock()

	if rt == nil {
		return
	}

	n, err := s.nodes.Find(ctx, current.ID)
	if err != nil {
		log.Warn("读取本机节点失败", "err", err)

		return
	}

	cert, err := s.nodeCertificate(ctx, n)
	if err != nil {
		log.Warn("本机节点取证书失败", "err", err)
	}

	spec := specOf(n, n.ConfigVersion)

	// 入口端口按节点配置走，不再强制清零。
	//
	// 以前这里是固定 -1，理由是面板自己也占着 80 / 443。但入口占哪个
	// 端口本来就该由用户决定：面板可能压根没开明文入口，或者节点要
	// 单独对外。默认值给 0（不监听），要开就在节点页填。

	if err := rt.Apply(ctx, spec, cert, log); err != nil {
		log.Warn("本机节点应用配置失败", "err", err)

		return
	}

	s.markLocalApplied(ctx, n)
}

// ensureLocalNode 保证数据库里有且只有一条本机节点记录，端口取自设置。
//
// 端口改了就直接更新那条记录：本机节点的身份不靠令牌，没有「重新注册」的概念。
func (s *Server) ensureLocalNode(ctx context.Context) (*store.Node, error) {
	n, err := s.nodes.Local(ctx)
	if err != nil {
		return nil, err
	}

	suffix := strings.TrimSpace(s.settings.Get("tunnel.domain_suffix"))

	// 记下读到的原值，改完再比一次：没变就不写库。
	//
	// Update 会把配置版本加一，而每次启动都会走到这里。无条件写的话，
	// 版本号一路涨，节点应用的是涨之前的那个号，自检就一直报
	// 「还在用旧配置」。
	var before store.Node

	if n != nil {
		before = *n
	}

	if n == nil {
		n = &store.Node{
			Name:    "本机",
			Enabled: true,
			IsLocal: true,
			MaxLevel: 99,
		}

		// 本机节点的地址就是面板自己
		if ip := s.selfAddress(); ip != "" {
			n.IP = ip
			n.PublicIP = ip
		}
	}

	// 端口只在新建时给一套默认值。已有记录以节点页里保存的为准——
	// 每次启动都用设置覆盖的话，在节点页改过的端口会被打回去。
	//
	// 入口端口默认 0：面板自己就在对外，节点再占 80 / 443 只会抢。
	// 需要节点单独对外时在节点页填。
	if n.ID == 0 {
		n.BindPort = settingInt(s, setLocalBind, 7000)
		n.VhostHTTPPort = settingInt(s, setLocalVhost, 8080)
		n.EntryHTTPPort = settingInt(s, setLocalHTTPPort, 0)
		n.EntryHTTPSPort = settingInt(s, setLocalHTTPS, 0)
		n.AllowPorts = strings.TrimSpace(s.settings.Get(setLocalPorts))

		if n.AllowPorts == "" {
			n.AllowPorts = "30000-39999"
		}

		if n.DomainSuffix == "" {
			n.DomainSuffix = store.NormalizeDomain(s.settings.Get("tunnel.domain_suffix"))
		}
	}

	if n.FrpToken == "" {
		n.FrpToken = randomString(16)
	}

	if n.Name == "" {
		n.Name = "本机"
	}

	n.Enabled = true
	n.IsLocal = true

	_ = suffix

	if n.ID == 0 {
		id, err := s.nodes.Create(ctx, n)
		if err != nil {
			return nil, err
		}

		n.ID = id

		return n, nil
	}

	if sameLocalNode(&before, n) {
		return n, nil
	}

	if err := s.nodes.Update(ctx, n); err != nil {
		return nil, err
	}

	// Update 把版本加了一，重新读回来，后面应用配置时用的是最新号
	if fresh, err := s.nodes.Find(ctx, n.ID); err == nil {
		return fresh, nil
	}

	return n, nil
}

// sameLocalNode 判断本机节点的配置有没有实际变化。
func sameLocalNode(a, b *store.Node) bool {
	return a.IP == b.IP &&
		a.PublicIP == b.PublicIP &&
		a.BindPort == b.BindPort &&
		a.VhostHTTPPort == b.VhostHTTPPort &&
		a.VhostHTTPSPort == b.VhostHTTPSPort &&
		a.EntryHTTPPort == b.EntryHTTPPort &&
		a.EntryHTTPSPort == b.EntryHTTPSPort &&
		a.AllowPorts == b.AllowPorts &&
		a.FrpToken == b.FrpToken &&
		a.DomainSuffix == b.DomainSuffix
}

// selfAddress 猜一个「对外地址」给本机节点用。
//
// 优先公网地址：本机节点也要被外部客户端连。探测不到就退回本地回环，
// 至少自检会明确报出「地址不是公网地址」而不是留空。
func (s *Server) selfAddress() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if ip := node.DetectPublicIP(ctx); ip != "" {
		return ip
	}

	return "127.0.0.1"
}

// settingInt 读一个整数设置，缺省或非法时用 fallback。
func settingInt(s *Server, key string, fallback int) int {
	v := strings.TrimSpace(s.settings.Get(key))
	if v == "" {
		return fallback
	}

	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return fallback
	}

	return n
}



// 本机节点的启用与端口设置。
//
// 保存后立即生效：不需要重启面板，也不需要去那台机器上做任何事。
func (s *Server) nodeLocalSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()

	// 这里只切开关。端口、域名、证书都在节点页按节点保存，
	// 不再从这里写一遍，否则两处数据源会互相覆盖。
	enable := r.PostFormValue("enable") == "1"

	value := "0"
	if enable {
		value = "1"
	}

	if err := s.settings.Set(ctx, setLocalEnabled, value); err != nil {
		s.log.Error("切换本机节点失败", "err", err)
	}

	if err := s.StartLocal(s.log); err != nil {
		setFlash(w, flashErr, "本机节点启动失败："+err.Error())
	} else if enable {
		setFlash(w, flashOK, "本机节点已启用")
	} else {
		setFlash(w, flashOK, "本机节点已停用")
	}

	s.renderAfter(w, r, "/admin/nodes")
}
// panelHostForNode 返回面板自己的访问域名，供入口分流用。
//
// 用配置文件里 domain 那个；没配就返回空，此时入口会把所有请求都当面板
// 处理——那不对，所以空值时不启用面板转发，节点只做节点的事。
func (s *Server) panelHostForNode() string {
	if s.cfg == nil {
		return ""
	}

	return store.NormalizeDomain(s.cfg.Domain)
}
// markLocalApplied 记录本机节点已经用上了当前配置。
//
// 独立节点靠心跳把「已生效的版本」报给面板，本机节点没有心跳这条链路，
// 所以要自己写。不写的话自检会一直报「节点联系不上」和「还在用旧配置」
// ——它就在这个进程里跑着。
func (s *Server) markLocalApplied(ctx context.Context, n *store.Node) {
	hbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := s.nodes.TouchHeartbeat(hbCtx, n.ID, true, s.version, n.ConfigVersion); err != nil {
		s.log.Warn("记录本机节点状态失败", "err", err)

		return
	}
}
// portFromAddr 取出监听地址里的端口号，取不到时返回 0。
func portFromAddr(addr string) int {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return 0
	}

	port, err := strconv.Atoi(addr[i+1:])
	if err != nil {
		return 0
	}

	return port
}
// StartLocalHeartbeat 给本机节点跑一个和远端节点一样的心跳周期。
//
// 本机节点是面板自己起的 frps，不走 HTTP 心跳。但周期里要做的三件事
// 和远端节点完全相同：报活、采流量、更新入口能力。少了它，节点页的
// 「最后在线」会停在启动那一刻，流量也永远不增长。
func (s *Server) StartLocalHeartbeat(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(nodeHeartbeatInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return

			case <-ticker.C:
				s.localHeartbeatOnce(ctx)
			}
		}
	}()
}

// nodeHeartbeatInterval 是本机节点的心跳周期，和远端节点保持一致。
const nodeHeartbeatInterval = 30 * time.Second

// localHeartbeatOnce 走一次心跳。
func (s *Server) localHeartbeatOnce(ctx context.Context) {
	s.local.mu.Lock()
	rt, n := s.local.rt, s.local.node
	s.local.mu.Unlock()

	if rt == nil || n == nil {
		return
	}

	running := rt.Started()

	// 1. 报活：和远端节点心跳效果一样，节点页据此判断在线
	// 本机节点跑的永远是当前这份程序，版本和应用版本直接取当前值
	if err := s.nodes.TouchHeartbeat(ctx, n.ID, running, s.version, n.ConfigVersion); err != nil {
		s.log.Warn("更新本机节点心跳失败", "err", err)
	}

	// 2. 入口能力：frps 重建后端口可能变，跟着刷新一次
	liveHTTP, liveHTTPS := panelEntryPorts(s.cfg)

	if liveHTTP != n.LiveEntryHTTP || liveHTTPS != n.LiveEntryHTTPS {
		if err := s.nodes.SetLiveEntries(ctx, n.ID, liveHTTP, liveHTTPS); err != nil {
			s.log.Warn("更新本机节点入口能力失败", "err", err)
		}
	}

	// 3. 流量：远程节点在心跳里顺带上报，本机节点在这里取
	if s.trafficRec == nil {
		return
	}

	stats, err := rt.Manager().CollectTraffic(ctx)
	if err != nil || len(stats) == 0 {
		return
	}

	list := make([]store.ProxyTraffic, 0, len(stats))
	for _, st := range stats {
		list = append(list, store.ProxyTraffic{
			Name:     st.Name,
			FrpUser:  st.User,
			BytesIn:  st.TodayTrafficIn,
			BytesOut: st.TodayTrafficOut,
		})
	}

	if _, _, err := s.trafficRec.Record(ctx, n.ID, list); err != nil {
		s.log.Warn("记录本机节点流量失败", "err", err)
	}
}
// panelEntryPorts 返回入口实际对外的端口。
//
// 面板自己就是入口，本机节点不再监听 80 / 443，所以这两个端口要按
// 面板的配置算，而不是节点自己的 —— 节点报 0 的话，建 HTTP 隧道时
// 会被判成「这台节点不支持 HTTP」。
//
// 没域名时面板只在 80 上提供 HTTP，HTTPS 那一格报 0。
func panelEntryPorts(cfg *config.Config) (int, int) {
	if cfg == nil {
		return 0, 0
	}

	if cfg.Domain != "" {
		return portFromAddr(cfg.HTTPListen), portFromAddr(cfg.Listen)
	}

	// 没域名：Listen 本身就是那个 HTTP 入口
	return portFromAddr(cfg.Listen), 0
}