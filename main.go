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
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"os/signal"
	"syscall"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/acme"
	"github.com/lingeringdawn/ldfrp-panel/internal/agent"
	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
	"github.com/lingeringdawn/ldfrp-panel/internal/cert"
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

	// 设置里启用了本机节点就激活面板自己的节点功能。
	// 这里失败不阻断面板启动：面板本身还能用，只是这台机器不对外服务。
	if err := srv.StartLocal(logger); err != nil {
		logger.Warn("本机节点未能激活", "err", err)
	}

	defer srv.StopLocal()

	// ---- 证书 ----
	//
	// 控制台自己的 HTTPS 只有一种来源：ACME。
	//
	// 没配域名时只跑 HTTP，不用自签证书兜底：浏览器不信任自签证书，
	// 访问者要先装一张根证书才能访问，这与「把面板地址发给别人」的用法冲突。
	certCfg, err := setupCert(ctx, cfg, srv, logger)
	if err != nil {
		return err
	}

	switch {
	case cfg.Insecure:
		logger.Warn("面板已禁用 TLS（-insecure），仅建议本地调试")

	case certCfg == nil:
		// setupCert 已经说明了原因，这里不重复

	default:
		srv.SetTLSConfig(certCfg)
	}

	// ---- 后台维护 ----
	go housekeeping(ctx, logger, db, settings, sessions,
		store.NewLoginAttempts(db), store.NewDeployTokens(db))

	// 下一步该干什么，这里说清楚。启动日志是部署者一定会看到的地方，
	// 让他自己去猜「然后呢」不合适。
	logger.Info("浏览器打开控制台", "地址", consoleURL(cfg))

	if initialPass != "" {
		logger.Info("用下面这组账密登录，登录后请立即修改密码",
			"账号", orNone(cfg.AdminUser), "密码", initialPass)
	}

	logger.Info("之后在「节点」页启用本机节点或添加远程节点，节点提供真正的穿透出口")

	return srv.Start(ctx)
}

// listenPort 取出监听地址里的端口部分。
func listenPort(addr string) string {
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i+1:]
	}

	return ""
}

// consoleURL 拼出控制台的访问地址，用来在启动时告诉部署者打开哪个。
func consoleURL(cfg *config.Config) string {
	host := cfg.Domain
	if host == "" {
		// 没配域名就不知道从哪个地址访问：启动时探测公网 IP 要多等一次
		// 网络请求，不如把这个位置留出来
		host = "<这台机器的地址>"
	}

	port := ""
	if i := strings.LastIndex(cfg.Listen, ":"); i >= 0 {
		port = cfg.Listen[i:]
	}

	scheme := "http"
	if cfg.Domain != "" {
		scheme = "https"
	}

	// 443 / 80 不用写端口
	if (scheme == "https" && port == ":443") || (scheme == "http" && port == ":80") {
		port = ""
	}

	return scheme + "://" + host + port
}

// setupCert 按配置选择证书来源。
func setupCert(ctx context.Context, cfg *config.Config, srv *web.Server, log *slog.Logger) (*tls.Config, error) {
	var (
		mode     cert.Mode
		acmeCfg  *tls.Config
		acmeHTTP http.Handler
		hosts    []string
	)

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
			"怎么配", "在配置文件的 domain 里填上，或者跑 ldfrpd init 重新引导")

		return nil, nil
	}

	// 证书校验只有两条路：80 端口的 HTTP-01、443 端口的 TLS-ALPN-01。
	// 监听在其他端口时两条都走不通，申请必然失败——而失败信息只有一句
	// no viable challenge type found，看到的人不知道该怎么办。
	if port := listenPort(cfg.Listen); port != "80" && port != "443" {
		log.Warn("端口不是 80 或 443，证书申请会失败",
			"当前", cfg.Listen,
			"原因", "Let's Encrypt 只能从 80 或 443 校验域名归属",
			"怎么办", "把配置文件里的 listen 改成 ':443'，或者去掉 domain 只跑 HTTP")
	}

	{
		mode = cert.ModeACME

		mgr, err := acme.New(acme.Options{
			CacheDir:   cfg.CertDir(),
			Email:      cfg.ACMEEmail,
			Decision:   srv.CertDecision,
			UseStaging: cfg.ACMEStaging,
		})

		if err != nil {
			log.Warn("ACME 初始化失败，控制台只能走 HTTP", "err", err)

			return nil, nil
		} else {
			if n, err := mgr.Preload(ctx); err == nil && n > 0 {
				log.Info("已加载缓存的证书", "count", n)
			}

			acmeCfg = mgr.TLSConfig()
			acmeHTTP = mgr.HTTPHandler(http.NotFoundHandler())
		}
	}

	provider, err := cert.New(cert.Options{
		Mode:       mode,
		CertDir:    cfg.CertDir(),
		Hosts:      hosts,
		ACMEConfig: acmeCfg,
	})
	if err != nil {
		return nil, fmt.Errorf("初始化证书失败：%w", err)
	}

	if acmeHTTP != nil {
		srv.SetACMEHTTP(acmeHTTP)
	}

	log.Info("控制台启用了 ACME 自动证书", "domain", cfg.Domain)

	return provider.TLSConfig(), nil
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
) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()

	runOnce(ctx, log, db, settings, sessions, attempts, tokens)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce(ctx, log, db, settings, sessions, attempts, tokens)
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

var _ = errors.Is
