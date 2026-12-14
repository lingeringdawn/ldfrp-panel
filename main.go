// ldfrpd 是 LDFRP 面板的单二进制入口。
//
// 同一个二进制有两种角色：
//
//	panel（默认）  控制台：用户、隧道、节点管理、证书
//	node           出口：内嵌 frps + 入口，由控制台通过心跳下发配置
//
// 面板不承载任何穿透流量，节点不存业务数据。两者之间只有一条
// 由节点主动发起的 HTTP 连接，所以节点不需要开放管理端口。
package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/agent"
	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
	"github.com/lingeringdawn/ldfrp-panel/internal/certstore"
	"github.com/lingeringdawn/ldfrp-panel/internal/config"
	"github.com/lingeringdawn/ldfrp-panel/internal/hub"
	"github.com/lingeringdawn/ldfrp-panel/internal/node"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
	"github.com/lingeringdawn/ldfrp-panel/internal/view"
	"github.com/lingeringdawn/ldfrp-panel/internal/web"
)

// version 由构建脚本注入：-ldflags "-X main.version=1.0.0"
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "启动失败：", err)
		os.Exit(1)
	}
}

func run() error {
	// 不需要建数据目录的命令，先于任何初始化处理
	for _, arg := range os.Args[1:] {
		switch arg {
		case "-version", "--version":
			fmt.Println(version)

			return nil

		case "init":
			_, err := config.RunInit(os.Stdin, os.Stdout)

			return err
		}
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: logLevel(),
	}))
	slog.SetDefault(logger)

	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// ---- 客户端角色 ----
	if cfg.Mode == config.ModeAgent {
		logger.Info("以客户端模式启动",
			"version", version,
			"panel", cfg.PanelURL,
			"data", cfg.DataDir,
		)

		return agent.Run(ctx, cfg, version, logger)
	}

	// ---- 节点角色 ----
	if cfg.Mode == config.ModeNode {
		logger.Info("以节点模式启动",
			"version", version,
			"panel", cfg.PanelURL,
			"data", cfg.DataDir,
		)

		return node.Run(ctx, cfg, version, logger)
	}

	// ---- 面板角色 ----
	logger.Info("启动控制台",
		"version", version,
		"listen", cfg.Listen,
		"data", cfg.DataDir,
		"domain", orNone(cfg.Domain),
	)

	// 命令行维护动作：清掉某个账号的两步验证后退出。
	// 需要在打开数据库之前拦住，否则会跑起完整的服务。
	if cfg.Reset2FAUser != "" {
		return resetTOTP(cfg)
	}

	db, err := store.Open(cfg.DBPath())
	if err != nil {
		return fmt.Errorf("初始化数据库失败：%w", err)
	}
	defer db.Close()

	settings := store.NewSettings(db)

	if err := settings.EnsureDefaults(ctx); err != nil {
		return fmt.Errorf("初始化设置失败：%w", err)
	}

	// 隧道域名后缀：命令行给了就以它为准，方便部署时一次配好
	if cfg.TunnelDomain != "" {
		if err := settings.Set(ctx, "tunnel.domain_suffix", cfg.TunnelDomain); err != nil {
			return fmt.Errorf("保存隧道域名失败：%w", err)
		}
	}

	// 面板域名可以在界面里改，配置文件没写就取数据库里那份。
	//
	// 配置文件优先：写了就按写的来，方便用配置管理工具统一部署。
	if cfg.Domain == "" {
		cfg.Domain = settings.Get("site.domain")
	}

	// 监听端口延后到证书就绪再定（见下方 setupCert 之后），这里只补域名。

	groups := store.NewGroups(db)

	if err := groups.EnsureDefaults(ctx); err != nil {
		return fmt.Errorf("初始化用户组失败：%w", err)
	}

	sessions := auth.NewManager(db)
	events := hub.New()

	renderer, err := view.New(func() string {
		return settings.Get("site.timezone")
	})
	if err != nil {
		return fmt.Errorf("加载模板失败：%w", err)
	}

	srv := web.New(cfg, db, settings, sessions, renderer, events, version, logger)

	// 隧道证书：由部署者提供（面板引导签发，或他自己放进来）。
	// 没有证书时节点只跑 TCP/UDP 和 HTTP，HTTPS 隧道会不可用。
	if st, err := certstore.New(cfg.CertDir()); err != nil {
		logger.Warn("初始化隧道证书仓库失败", "err", err)
	} else {
		srv.SetTunnelCerts(st)
	}

	// 初始管理员：管理侧只认这个账号，不靠注册产生
	var initialPass string

	if created, pass, err := srv.EnsureAdmin(ctx, logger); err != nil {
		return fmt.Errorf("初始化管理员失败：%w", err)
	} else if created {
		initialPass = pass
		fmt.Fprintf(os.Stderr, "\n  管理员账号已创建\n    账号：%s\n    密码：%s\n  请登录后立即修改密码。\n\n",
			orNone(cfg.AdminUser), pass)
		logger.Info("已创建初始管理员", "user", orNone(cfg.AdminUser))
	}

	// 面板签证书时要判断域名归不归自己管：面板域名，加上各节点的隧道后缀
	srv.SetHostSuffixes(func() []string { return srv.TunnelSuffixes(ctx) })

	// 面板证书：DNS-01 手动申请，文件存在 <data>/panel-cert/
	srv.SetPanelCerts(web.NewPanelCerts(cfg.PanelCertDir(), cfg.Domain, cfg.ACMEEmail, cfg.ACMEURL()))
	// 面板证书只管面板域名。隧道域名用节点自己的证书，两者分开：
	// 换面板域名不必重签隧道证书，反之亦然。443 会按 SNI 自动挑。

	// ---- 证书 ----
	//
	// 控制台自己的 HTTPS 只有一种来源：ACME。
	//
	// 没配域名时只跑 HTTP，不用自签证书兜底：浏览器不信任自签证书，
	// 访问者要先装一张根证书才能访问，这与「把面板地址发给别人」的用法冲突。
	//
	// 放在启动本机节点之前：证书校验要靠节点入口的 80 端口代答，
	// 入口起来时就得拿到那个 handler，否则它一开始就是残缺的。
	certCfg, err := setupCert(ctx, cfg, srv, logger)
	if err != nil {
		return err
	}

	// 现在才知道该听哪个端口。
	//
	// 有证书就收在 443，那张证书绑的就是这个域名，换个端口没意义。
	// 没证书时 443 上只能跑明文，浏览器访问 https 会握手失败——所以
	// 有域名时退到 80，让 http://域名 直接能用。
	//
	// 显式配了 listen 就尊重配置，这里只在留空时兜底。
	if cfg.Listen == "" {
		switch {
		case cfg.Domain != "" && certCfg != nil:
			cfg.Listen = ":443"
		case cfg.Domain != "":
			cfg.Listen = ":80"
		default:
			cfg.Listen = ":0"
		}
	}

	// 有证书时另外补一个 80：http 要能进来，跳到 https 或交给隧道。
	// 没证书时 listen 本身就是 80，再补就撞了。
	if cfg.Domain != "" && certCfg != nil && cfg.HTTPListen == "" {
		cfg.HTTPListen = ":80"
	}

	switch {
	case cfg.Insecure:
		logger.Warn("面板已禁用 TLS（-insecure），仅建议本地调试")

	case certCfg == nil:
		// setupCert 已经说明了原因，这里不重复

	default:
		srv.SetTLSConfig(certCfg)
	}

	// 设置里启用了本机节点就激活面板自己的节点功能。
	// 这里失败不阻断面板启动：面板本身还能用，只是这台机器不对外服务。
	// 登录校验的回调端点要先起来：本机节点启动时 frps 就得知道去哪问。
	if err := srv.StartInternalHandler(); err != nil {
		logger.Warn("内部回调端点未能启动，设备撤销后的登录校验将不生效", "err", err)
	}

	if err := srv.StartLocal(logger); err != nil {
		logger.Warn("本机节点未能激活", "err", err)
	}

	// 本机节点也跑心跳周期：报活、采流量、刷新入口能力。
	// 少了它，节点页的最后在线会停在启动那一刻，流量也永远不增长。
	srv.StartLocalHeartbeat(ctx)

	defer srv.StopLocal()

	// ---- 后台维护 ----
	go housekeeping(ctx, logger, db, settings, sessions,
		store.NewLoginAttempts(db), store.NewDeployTokens(db), store.NewProxySeen(db))

	// 下一步该干什么，这里说清楚。启动日志是部署者一定会看到的地方，
	// 让他自己去猜「然后呢」不合适。
	// 没有域名时端口是系统分配的，但分配一次就记住：每次重启换端口
	// 等于每次都让用户去翻日志找新地址。
	if cfg.Listen == ":0" {
		if saved := settings.Get("panel.listen"); saved != "" {
			cfg.Listen = saved
		}
	}

	// 访问地址不在这里打印：此刻还没开始监听，端口是 0 的话拼出来就是
	// 「http://<地址>:0」，等于没给。地址由 Start 在监听成功后按实际
	// 端口输出（见 start.go 的「控制台已就绪」）。
	//
	// 这里只说清楚证书状况——它决定用户该用 http 还是 https。
	if cfg.Domain != "" && certCfg == nil {
		logger.Warn("面板还没有证书，只能按 http 访问",
			"地址", "http://"+cfg.Domain,
			"怎么申请", "登录后在「设置」页申请，签发后重启切到 https")
	}

	if initialPass != "" {
		logger.Info("用下面这组账密登录，登录后请立即修改密码",
			"账号", orNone(cfg.AdminUser), "密码", initialPass)
	}

	logger.Info("之后在「节点」页启用本机节点或添加远程节点，节点提供真正的穿透出口")

	return srv.Start(ctx)
}

// setupCert 按配置选择证书来源。
func setupCert(ctx context.Context, cfg *config.Config, srv *web.Server, log *slog.Logger) (*tls.Config, error) {
	var hosts []string

	if cfg.Domain != "" {
		hosts = append(hosts, cfg.Domain)
	}

	// 域名是硬条件：没有域名就申请不到公信证书，面板只能跑 HTTP。
	// 邮箱不是——它只用于接收 CA 的通知，到期提醒由面板自己的自检
	// 负责，所以留空也能签发。
	if cfg.Domain == "" {
		// 没有域名时只提供 HTTP。
		//
		// 这里不用自签证书：浏览器不信任它，访问者要先装一张根证书才能访问，
		// 这与「把面板地址发给别人」的用法冲突。没有证书时只提供 HTTP，
		// TLS 交给前面的反向代理。
		log.Warn("控制台只提供 HTTP 访问",
			"原因", "没有配置面板域名",
			"影响", "公网访问会不安全，浏览器也会提示",
			"怎么配", "登录后在「设置」页填写面板域名，重启生效")

		return nil, nil
	}

	// 证书用 DNS-01 手动申请，不像隧道证书那样需要 80 / 443。
	//
	// 面板通常不占这两个端口——它们留给节点接隧道。之前用 autocert 的
	// HTTP-01 / TLS-ALPN-01，面板装在非标端口时两条路都走不通，只能报
	// no viable challenge type found，而没证书又登不进界面上开节点，
	// 绕成一个死循环。
	cert, err := srv.PanelCerts().Load()
	if err != nil {
		log.Warn("面板证书读取失败，先按 HTTP 提供", "err", err)

		return nil, nil
	}

	if cert == nil {
		log.Warn("面板还没有证书，当前按 HTTP 提供",
			"怎么申请", "登录后在「设置」页申请，按提示到 DNS 服务商加一条 TXT",
			"注意", "没有证书时不要把这个地址暴露到公网")

		return nil, nil
	}

	log.Info("已加载面板证书", "domain", cfg.Domain)

	// 443 上的证书按 SNI 现取，不在这里一次性塞死。
	//
	// 面板证书和隧道证书是分开的两套：前者只管面板域名，后者管各节点的
	// 隧道后缀。任何一边签了新的，握手时就能用上，不必重启。
	panelCert := *cert

	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			host := strings.ToLower(strings.TrimSuffix(hello.ServerName, "."))

			// 面板自己：直接用刚读到的那张
			if host == "" || host == strings.ToLower(cfg.Domain) {
				return &panelCert, nil
			}

			// 隧道域名：找对应节点的证书
			if c := srv.HostCertificate(host); c != nil {
				return c, nil
			}

			// 兜底给面板证书：SNI 不认识时至少能握手，不至于直接失败
			return &panelCert, nil
		},
	}, nil
}

// resetTOTP 清除某个账号的两步验证后退出。
//
// 手机丢了、认证器被删了，用户自己进不来，只能由部署者在本机执行。
// 这是两步验证唯一的后门，所以必须能在没有面板界面的情况下用。
func resetTOTP(cfg *config.Config) error {
	db, err := store.Open(cfg.DBPath())
	if err != nil {
		return fmt.Errorf("打开数据库失败：%w", err)
	}
	defer func() { _ = db.Close() }()

	n, err := store.NewUsers(db).ResetTOTPByName(context.Background(), cfg.Reset2FAUser)
	if err != nil {
		return fmt.Errorf("清除失败：%w", err)
	}

	if n == 0 {
		return fmt.Errorf("账号 %q 不存在", cfg.Reset2FAUser)
	}

	fmt.Printf("已清除 %s 的两步验证，下次登录只需密码。\n", cfg.Reset2FAUser)

	return nil
}

// housekeeping 定期清理过期数据。
func housekeeping(
	ctx context.Context,
	log *slog.Logger,
	db *store.DB,
	settings *store.Settings,
	sessions *auth.Manager,
	attempts *store.LoginAttempts,
	tokens *store.DeployTokens,
	proxies *store.ProxySeen,
) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()

	runOnce(ctx, log, db, settings, sessions, attempts, tokens, proxies)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce(ctx, log, db, settings, sessions, attempts, tokens, proxies)
		}
	}
}

func runOnce(
	ctx context.Context,
	log *slog.Logger,
	db *store.DB,
	settings *store.Settings,
	sessions *auth.Manager,
	attempts *store.LoginAttempts,
	tokens *store.DeployTokens,
	proxies *store.ProxySeen,
) {
	resetMonthlyTraffic(ctx, log, db, settings)

	if n, err := sessions.Cleanup(ctx); err != nil {
		log.Warn("清理过期会话失败", "err", err)
	} else if n > 0 {
		log.Info("已清理过期会话", "count", n)
	}

	if n, err := attempts.Cleanup(ctx); err != nil {
		log.Warn("清理登录记录失败", "err", err)
	} else if n > 0 {
		log.Info("已清理登录失败记录", "count", n)
	}

	if err := tokens.Cleanup(ctx); err != nil {
		log.Warn("清理部署令牌失败", "err", err)
	}

	// 代理存活记录只用来判断「此刻在不在跑」，过期就没意义了
	if err := proxies.Cleanup(ctx, 1); err != nil {
		log.Warn("清理代理存活记录失败", "err", err)
	}
}

// resetMonthlyTraffic 在每个自然月第一次运行时清零当月已用。
//
// 超额的用户靠这个恢复：下发的配置里没有隧道，重置后下一次心跳
// 就会重新拿到配置。
func resetMonthlyTraffic(ctx context.Context, log *slog.Logger, db *store.DB, settings *store.Settings) {
	// 按配置的时区算月份，不按服务器。
	// 服务器在 UTC 时，北京时间 12-01 00:30 还是 UTC 的 11-30，
	// 用 UTC 算会让月度重置晚整整一天。
	month := time.Now().In(view.Timezone(settings.Get("site.timezone"))).Format("2006-01")

	if settings.Get("traffic.reset_month") == month {
		return
	}

	n, err := store.NewUsers(db).ResetMonthlyTraffic(ctx)
	if err != nil {
		log.Warn("重置月流量失败", "err", err)

		return
	}

	if err := settings.Set(ctx, "traffic.reset_month", month); err != nil {
		log.Warn("记录重置月份失败", "err", err)
	}

	log.Info("已重置当月流量", "month", month, "users", n)
}

func logLevel() slog.Level {
	switch os.Getenv("LDFRP_LOG") {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func orNone(v string) string {
	if v == "" {
		return "(未设置)"
	}

	return v
}
