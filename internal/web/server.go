// Package web 是控制台的 HTTP 层：路由、中间件、页面处理器。
package web

import (
	"context"
	"crypto/tls"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
	"github.com/lingeringdawn/ldfrp-panel/internal/certstore"
	"github.com/lingeringdawn/ldfrp-panel/internal/config"
	"github.com/lingeringdawn/ldfrp-panel/internal/hub"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
	"github.com/lingeringdawn/ldfrp-panel/internal/view"
)

//go:embed static/*
var staticFS embed.FS

// Server 汇集处理器需要的全部依赖。
type Server struct {
	cfg      *config.Config
	db       *store.DB
	settings *store.Settings
	users    *store.Users
	groups   *store.Groups
	devices  *store.Devices
	tunnels  *store.Tunnels
	nodes    *store.Nodes
	traffic  *store.Traffic
	attempts *store.LoginAttempts

	// pending 存放「密码已过、还差动态码」的登录
	pending *store.PendingLogins
	// deployTokens 用于生成与核销节点部署令牌
	deployTokens *store.DeployTokens
	// deviceTokens 用于设备绑定
	deviceTokens *store.DeviceTokens
	// trafficRec 把节点上报的累计流量换算成增量入库
	trafficRec *store.TrafficRecorder

	// proxies 记录每条代理最近一次出现在节点上报里的时间，
	// 用来判断隧道此刻是不是真在跑（设备在线不算）
	proxies *store.ProxySeen
	// version 是程序版本，安装脚本按它决定下载哪个发布版本
	version string
	// binaries 缓存并分发节点与客户端程序
	binaries *binaryStore
	// 自检结果缓存：一次检查要发真实网络请求，不适合每次开页面都跑
	diagMu    sync.Mutex
	diagCache *diagSnapshot
	// 本机节点：激活面板自身的节点功能，不是另一个实例
	local localNode
	// 设备指令状态：下发的操作执行到哪一步了
	commands commandBoard
	// 隧道证书：部署者提供，面板负责校验与下发
	tunnelCerts *certstore.Store
	// 静态资源的内容哈希，页面引用时带上它
	assetVersion string

	sessions *auth.Manager
	view     *view.Renderer
	hub      *hub.Hub

	// tlsCfg 非空时在 443 上启用自动证书与域名分流
	tlsCfg *tls.Config
	// acmeHTTP 处理 80 端口上的 ACME HTTP-01 校验
	acmeHTTP http.Handler

	// panelCerts 管面板自己那张证书
	panelCerts *panelCerts

	// hostSuffixes 返回当前的隧道域名后缀，用于判断某个域名归不归这里签
	hostSuffixes func() []string

	// internalAddr 是只监听回环的内部回调地址，frps 登录校验用
	internalAddr string
	internalMu   sync.Mutex

	log *slog.Logger

	mux *http.ServeMux
}

// New 组装服务器。
func New(
	cfg *config.Config,
	db *store.DB,
	settings *store.Settings,
	sessions *auth.Manager,
	renderer *view.Renderer,
	h *hub.Hub,
	version string,
	log *slog.Logger,
) *Server {
	s := &Server{
		cfg:          cfg,
		db:           db,
		settings:     settings,
		users:        store.NewUsers(db),
		groups:       store.NewGroups(db),
		devices:      store.NewDevices(db),
		tunnels:      store.NewTunnels(db),
		nodes:        store.NewNodes(db),
		traffic:      store.NewTraffic(db),
		attempts:     store.NewLoginAttempts(db),
		pending:      store.NewPendingLogins(db),
		deployTokens: store.NewDeployTokens(db),
		deviceTokens: store.NewDeviceTokens(db),
		trafficRec:   store.NewTrafficRecorder(db),
		proxies:      store.NewProxySeen(db),
		version:      version,
		sessions:     sessions,
		view:         renderer,
		hub:          h,

		log: log,
		mux: http.NewServeMux(),
	}

	// 程序下载：节点和客户端都从这里拿，面板回源一次后长期缓存

	s.binaries = &binaryStore{
		dir:      filepath.Join(cfg.DataDir, "binaries"),
		version:  version,
		source:   cfg.NodeSourceURL,
		log:      log,
		inflight: make(map[string]*sync.WaitGroup),
	}

	// 旧版本的缓存不再需要：文件名里带版本，升级后旧的永远不会被取到
	s.binaries.Cleanup()

	s.routes()

	return s
}

// Handler 返回套好中间件的入口。
func (s *Server) Handler() http.Handler {
	return chain(s.mux,
		s.recoverer,
		s.securityHeaders,
		s.requestLog,
		s.loadSession,
	)
}

// routes 注册全部路由。
//
// Go 1.22 的 ServeMux 原生支持「方法 + 路径」模式，不需要第三方路由库。
func (s *Server) routes() {
	// 静态资源
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic("静态资源目录缺失：" + err.Error())
	}

	// 页面里的引用会带上内容哈希，缓存可以放心设长
	s.assetVersion = assetVersion(sub)

	s.mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServer(http.FS(sub)))))

	// 公开页面
	s.mux.HandleFunc("GET /login", s.loginPage)
	s.mux.HandleFunc("POST /login", s.loginSubmit)
	s.mux.HandleFunc("GET /register", s.registerPage)
	s.mux.HandleFunc("POST /register", s.registerSubmit)
	s.mux.HandleFunc("POST /logout", s.logout)

	// 需要登录

	s.mux.HandleFunc("GET /{$}", s.requireUser(s.home))
	// 管理侧首页：管理员登录后落在这里
	s.mux.HandleFunc("GET /admin", s.requireAdmin(s.adminHome))
	s.mux.HandleFunc("GET /profile", s.requireUser(s.profilePage))
	s.mux.HandleFunc("POST /profile/password", s.requireUser(s.profilePassword))
	s.mux.HandleFunc("POST /profile/email", s.requireUser(s.profileEmail))

	// 两步验证：登录第二步，以及个人页的启用/关闭
	s.mux.HandleFunc("GET /login/2fa", s.login2faPage)
	s.mux.HandleFunc("POST /login/2fa", s.login2faSubmit)
	s.mux.HandleFunc("POST /profile/2fa/start", s.requireUser(s.profile2faStart))
	s.mux.HandleFunc("POST /profile/2fa/enable", s.requireUser(s.profile2faEnable))
	s.mux.HandleFunc("POST /profile/2fa/disable", s.requireUser(s.profile2faDisable))
	s.mux.HandleFunc("GET /admin/tunnels", s.requireAdmin(s.adminTunnels))

	// 设备
	s.mux.HandleFunc("GET /devices", s.requireUser(s.devicesPage))
	// 设备指令状态轮询：只返回状态，不刷新整页
	s.mux.HandleFunc("GET /devices/command-status", s.requireUser(s.devicesCommandStatus))
	s.mux.HandleFunc("POST /devices/pair", s.requireUser(s.devicePairCreate))
	s.mux.HandleFunc("POST /devices/{id}/delete", s.requireUser(s.deviceDelete))
	s.mux.HandleFunc("POST /devices/{id}/upgrade", s.requireUser(s.deviceUpgrade))
	s.mux.HandleFunc("POST /devices/{id}/rebind", s.requireUser(s.deviceRebind))
	s.mux.HandleFunc("POST /devices/{id}/revoke", s.requireUser(s.deviceRevoke))
	s.mux.HandleFunc("POST /devices/{id}/toggle", s.requireUser(s.deviceToggle))
	s.mux.HandleFunc("POST /devices/{id}/uninstall", s.requireUser(s.deviceUninstall))

	// 隧道
	s.mux.HandleFunc("GET /tunnels", s.requireUser(s.tunnelsPage))
	s.mux.HandleFunc("POST /tunnels", s.requireUser(s.tunnelCreate))
	s.mux.HandleFunc("POST /tunnels/{id}/delete", s.requireUser(s.tunnelDelete))
	s.mux.HandleFunc("POST /tunnels/{id}/bind", s.requireUser(s.tunnelBind))
	s.mux.HandleFunc("POST /tunnels/{id}/toggle", s.requireUser(s.tunnelToggle))

	// 管理员
	s.mux.HandleFunc("GET /admin/nodes", s.requireAdmin(s.nodesPage))
	s.mux.HandleFunc("POST /admin/nodes/token", s.requireAdminLocked(s.nodeTokenCreate))
	s.mux.HandleFunc("POST /admin/nodes/{id}/update", s.requireAdminLocked(s.nodeUpdate))
	s.mux.HandleFunc("POST /admin/nodes/{id}/toggle", s.requireAdminLocked(s.nodeToggle))
	s.mux.HandleFunc("POST /admin/nodes/{id}/rebind", s.requireAdminLocked(s.nodeRebind))
	s.mux.HandleFunc("POST /admin/nodes/{id}/delete", s.requireAdminLocked(s.nodeDelete))

	// 管理后台
	s.mux.HandleFunc("GET /admin/users", s.requireAdmin(s.adminUsersPage))
	s.mux.HandleFunc("POST /admin/users/{id}/update", s.requireAdminLocked(s.adminUserUpdate))
	s.mux.HandleFunc("POST /admin/users/{id}/reset", s.requireAdminLocked(s.adminUserResetTraffic))
	s.mux.HandleFunc("POST /admin/users/{id}/delete", s.requireAdminLocked(s.adminUserDelete))
	s.mux.HandleFunc("GET /admin/groups", s.requireAdmin(s.adminGroupsPage))
	s.mux.HandleFunc("POST /admin/groups", s.requireAdminLocked(s.adminGroupSave))
	s.mux.HandleFunc("POST /admin/groups/{name}/delete", s.requireAdminLocked(s.adminGroupDelete))
	s.mux.HandleFunc("GET /admin/traffic", s.requireAdmin(s.adminTrafficPage))
	// 自检对普通用户也有用：他想知道自己的隧道为什么不通
	s.mux.HandleFunc("GET /admin/diagnostics", s.requireAdmin(s.diagnosticsPage))
	s.mux.HandleFunc("POST /admin/update/check", s.requireAdminLocked(s.panelUpdateCheck))
	s.mux.HandleFunc("POST /admin/update/apply", s.requireAdminLocked(s.panelUpdateApply))
	s.mux.HandleFunc("POST /admin/panel-cert/start", s.requireAdminLocked(s.panelCertStart))
	s.mux.HandleFunc("POST /admin/panel-cert/verify", s.requireAdminLocked(s.panelCertVerify))
	s.mux.HandleFunc("POST /admin/panel-cert/cancel", s.requireAdminLocked(s.panelCertCancel))
	s.mux.HandleFunc("POST /admin/panel-cert/clear", s.requireAdminLocked(s.panelCertClear))
	s.mux.HandleFunc("GET /admin/settings", s.requireAdmin(s.adminSettingsPage))
	s.mux.HandleFunc("POST /admin/settings", s.requireAdminLocked(s.adminSettingsSave))
	s.mux.HandleFunc("POST /admin/restart", s.requireAdminLocked(s.adminRestart))

	// 节点的隧道证书：申请 / 验证 / 上传 / 清除
	s.mux.HandleFunc("POST /admin/nodes/{id}/cert/start", s.requireAdminLocked(s.tunnelCertStart))
	s.mux.HandleFunc("POST /admin/nodes/{id}/cert/verify", s.requireAdminLocked(s.tunnelCertVerify))
	s.mux.HandleFunc("POST /admin/nodes/{id}/cert/cancel", s.requireAdminLocked(s.tunnelCertCancel))
	s.mux.HandleFunc("POST /admin/nodes/{id}/cert/upload", s.requireAdminLocked(s.tunnelCertUpload))
	s.mux.HandleFunc("POST /admin/nodes/{id}/cert/clear", s.requireAdminLocked(s.tunnelCertClear))

	// 节点协议：节点主动连控制台，不走会话认证
	s.mux.HandleFunc("POST /api/node/register", s.handleNodeRegister)
	s.mux.HandleFunc("POST /api/node/heartbeat", s.handleNodeHeartbeat)

	// 客户端协议：设备主动连控制台，同样不走会话认证
	s.mux.HandleFunc("POST /api/agent/pair", s.handleAgentPair)
	s.mux.HandleFunc("POST /api/agent/heartbeat", s.handleAgentHeartbeat)
	// 设备事件流：面板主动下发指令的通道
	s.mux.HandleFunc("GET /api/agent/events", s.agentEvents)
	// 设备回报指令执行结果
	s.mux.HandleFunc("POST /api/agent/report", s.handleAgentReport)

	// 节点安装：脚本与二进制都公开，令牌由调用方传参。
	// 二进制就是控制台自己，保证版本一致。
	s.mux.HandleFunc("GET /dl/{os}/{arch}", s.binaries.Handle)
	s.mux.HandleFunc("POST /admin/diagnostics/run", s.requireAdminLocked(s.runDiagnostics))
	// 本机节点：启用面板自身的节点功能
	s.mux.HandleFunc("POST /admin/nodes/local", s.requireAdminLocked(s.nodeLocalSave))
	s.mux.HandleFunc("GET /install-panel.sh", s.installPanelScript)
	s.mux.HandleFunc("GET /install-node.sh", s.installScript)
	s.mux.HandleFunc("GET /install-agent.sh", s.installAgent)
	s.mux.HandleFunc("GET /install-agent.ps1", s.installAgentPS1)

	// 卸载入口：不带参数，面板连不上也能用
	s.mux.HandleFunc("GET /uninstall-node.sh", s.uninstallNodeScript)
	s.mux.HandleFunc("GET /uninstall-agent.sh", s.uninstallAgentScript)
	s.mux.HandleFunc("GET /uninstall-agent.ps1", s.uninstallAgentPS1)

	// 健康检查，给 systemd / 负载均衡用
	s.mux.HandleFunc("GET /healthz", s.healthz)
}

// TLSEnabled 表示控制台是否真的在提供 HTTPS。
//
// cookie 的 Secure 标记要看它：面板跑 HTTP 时如果给 cookie 加 Secure，
// 浏览器不会回传，登录和表单校验都会失败。
func (s *Server) TLSEnabled() bool {
	return s.tlsCfg != nil
}

// SetTLSConfig 注入证书配置。非空时 HTTPS 入口才会启用。
func (s *Server) SetTLSConfig(cfg *tls.Config) {
	s.tlsCfg = cfg
}

// SetPanelCerts 注入面板证书管理器。
func (s *Server) SetPanelCerts(p *panelCerts) {
	s.panelCerts = p
}

// PanelCerts 返回面板证书管理器，供启动流程读取证书路径。
func (s *Server) PanelCerts() *panelCerts { return s.panelCerts }

// SetACMEHTTP 注入 ACME HTTP-01 校验处理器。
//
// 面板自己的监听端口通常不是 80，校验请求会先到本机节点的入口，
// 所以注入之后要让已在运行的入口重新拿一次——否则它还在用旧配置。
func (s *Server) SetACMEHTTP(h http.Handler) {
	s.acmeHTTP = h

	s.local.mu.Lock()
	rt := s.local.rt
	s.local.mu.Unlock()

	if rt != nil {
		rt.SetACMEHandler(h)
	}
}

// healthz 是最小健康检查：只证明进程活着且数据库可读。
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	if err := s.db.PingContext(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)

		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

// cacheStatic 给静态资源加长缓存。
//
// 资源路径带内容哈希（由构建脚本注入）时不担心更新过期；
// 这里先给一天，够减少重复下载。
// cacheStatic 给静态资源加长缓存。
//
// 可以设这么长是因为引用处带了内容哈希（见 assets.go）：
// 文件一变 URL 就变，不会出现「改了代码但浏览器还在跑旧的」。
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		next.ServeHTTP(w, r)
	})
}

// SetTunnelCerts 注入隧道证书仓库。
func (s *Server) SetTunnelCerts(st *certstore.Store) {
	s.tunnelCerts = st
}

// TunnelCerts 返回证书仓库，供设置页操作。
func (s *Server) TunnelCerts() *certstore.Store {
	return s.tunnelCerts
}
