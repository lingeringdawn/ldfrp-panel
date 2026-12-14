// Package config 负责加载运行参数。
//
// 面板的绝大部分设置都存在数据库里、网页上改即时生效；
// 只有启动本身需要的几项走命令行或环境变量。
package config

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Config 是进程启动所需的最小配置。
type Config struct {
	// Listen 是控制台的后备监听地址，例如 0.0.0.0:8443。
	//
	// 正常部署下用户通过 HTTPAddr / HTTPSAddr 访问；
	// 这两个端口被占用时，仍然可以从这里进控制台改配置。
	Listen string
	// HTTPListen 是面板的明文监听地址。配了域名时用它接 80 端口：
	// 证书校验、HTTP 隧道、以及到 HTTPS 的跳转都走这里。
	HTTPListen string

	// HTTPAddr 是统一 HTTP 入口，默认 :80。
	//
	// 面板在这里同时做三件事：ACME HTTP-01 校验、
	// HTTP 隧道反向代理、以及把访问重定向到 HTTPS。
	// 留空表示不监听。
	HTTPAddr string

	// HTTPSAddr 是统一 HTTPS 入口，默认 :443。
	//
	// 面板在这里终止 TLS 并按域名分流：面板域名走控制台，
	// 隧道域名反代到本机 frps。留空表示不监听。
	HTTPSAddr string

	// DataDir 存放 SQLite 数据库、证书缓存和运行时文件。
	DataDir string

	// Domain 是面板对外域名，用于自动证书与生成访问地址。
	Domain string

	// ACMEEmail 是证书注册邮箱，留空表示不启用自动证书。
	ACMEEmail string

	// ACMECA 可指向 Let's Encrypt 的 staging 环境，便于调试。
	ACMECA string

	// ACMEStaging 表示使用测试环境签证书（有速率限制豁免，但浏览器不认）
	ACMEStaging bool

	// Insecure 为 true 时控制台走明文 HTTP，仅供本地调试。
	Insecure bool

	// Demo 为 true 时启动后不加载 frps，便于只调界面。
	Demo bool

	// ---- 运行角色 ----
	//
	// 同一个二进制按 --mode 装配不同模块：
	//   panel → 控制台（Web + API + 数据库 + 证书），默认
	//   node  → 节点（内嵌 frps + 入口 + 管理 API，无数据库）
	Mode string

	// NodeMode 是 Mode=="node" 的便捷判断。
	NodeMode bool

	// PanelURL 是控制台地址，节点所有通信都主动发往这里。
	PanelURL string

	// AdminUser / AdminPassword 是初始管理员账号。
	//
	// 管理员不通过注册产生：管理侧只认部署时提供的这个账号。
	AdminUser     string
	AdminPassword string

	// NodeToken 是控制台生成的部署令牌，仅在首次注册时使用。
	NodeToken string

	// NodeName 是部署时指定的节点名，也只在首次注册时生效。
	// 留空则由控制台按编号命名，之后改名去面板的节点页。
	NodeName string

	// NodeStatus 打印节点状态后退出。
	NodeStatus bool

	// Reset2FAUser 非空时执行「清除两步验证」后退出，不进任何正常流程。
	// 放在这里而不是独立子命令：它需要读配置才知道数据库在哪。
	Reset2FAUser string

	// DeviceToken 是客户端首次绑定用的令牌。
	DeviceToken string

	// ForcePair 表示忽略本地已有身份，强制用令牌重新绑定。
	//
	// 场景：用户换了账号、令牌泄露要换，或者设备记录在面板上被删了
	// 而本地还留着旧身份。
	ForcePair bool

	// OncePair 表示绑定成功后立即退出。
	//
	// 安装脚本用它先验证令牌有效，再去注册服务——
	// 避免装完服务才发现码过期了。
	OncePair bool

	// 部署阶段指定的端口。为 -1 表示没指定，用控制台默认值。
	//
	// 机器上已有 nginx 之类占用 80/443 时，装节点时就要能改，
	// 否则入口起不来、只能等装完再去控制台改。
	BindPort int
	// AllowPorts 是 TCP / UDP 隧道可用的端口段，仅节点用
	AllowPorts     string
	VhostHTTPPort  int
	VhostHTTPSPort int
	EntryHTTPPort  int
	EntryHTTPSPort int

	// TunnelDomain 是隧道的域名后缀，例如 frp.example.com。
	//
	// 用户建 HTTP/HTTPS 隧道时按它自动分配子域名，
	// 控制台也按它签发泛域名证书下发给各节点。
	TunnelDomain string

	// NodeSourceURL 是节点二进制的发布源模板。
	//
	// 占位符：{os} {arch} {version}。留空表示只用控制台分发。
	// 配了之后安装脚本会优先从这里下——架构最全，也不占控制台带宽。
	NodeSourceURL string
}

// visitedFlags 返回命令行上显式出现过的参数名。
//
// 用它实现「命令行覆盖配置文件」：只有用户没传的参数才从文件里取，
// 避免配置文件把临时调试用的参数盖掉。
func visitedFlags(fs *flag.FlagSet) map[string]bool {
	out := map[string]bool{}

	fs.Visit(func(f *flag.Flag) {
		out[f.Name] = true
	})

	return out
}

// 两种运行角色。
//
// 面板不带 frps：节点是独立进程，由面板通过管理接口控制。
// 本机节点与远程节点走同一条路径，代码里没有分支。
const (
	ModePanel = "panel"
	ModeNode  = "node"
	ModeAgent = "agent"
)

// normalizeMode 统一角色名，并兼容旧的布尔开关。
func normalizeMode(v string, legacyNode bool) string {
	if legacyNode {
		return ModeNode
	}

	switch strings.ToLower(strings.TrimSpace(v)) {
	case ModeNode, "node-only":
		return ModeNode
	case ModeAgent, "client":
		return ModeAgent
	default:
		return ModePanel
	}
}

// defaultDataDir 挑一个可用的默认数据目录。
//
// 优先用户主目录；systemd 系统服务没有 $HOME，这时按角色退到不同的目录。
//
// 节点和面板必须分开：两者都回退到 /var/lib/ldfrp 时，在同一台机器上
// 卸载节点那条 rm -rf 会把面板的数据库和证书一起删掉。安装脚本一直显式
// 传 --data，但有人手写单元文件时就会踩到。
func defaultDataDir(mode string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".ldfrp")
	}

	if runtime.GOOS == "linux" {
		if mode == ModeNode {
			return "/var/lib/ldfrp-node"
		}

		return "/var/lib/ldfrp"
	}

	return filepath.Join(os.TempDir(), "ldfrp")
}

// DBPath 返回 SQLite 文件路径。
func (c *Config) DBPath() string {
	return filepath.Join(c.DataDir, "ldfrp.db")
}

// AgentStateFile 返回客户端身份与配置的存放路径。
func (c *Config) AgentStateFile() string {
	return filepath.Join(c.DataDir, "agent-state.json")
}

// NodeStateFile 返回节点身份与配置的存放路径。
func (c *Config) NodeStateFile() string {
	return filepath.Join(c.DataDir, "node-state.json")
}

// CertDir 返回证书缓存目录。
func (c *Config) CertDir() string {
	return filepath.Join(c.DataDir, "certs")
}

// PanelCertDir 是面板自己那张证书的目录。
func (c *Config) PanelCertDir() string {
	return filepath.Join(c.DataDir, "panel-cert")
}

// ACMEURL 返回 ACME 目录地址，按是否用测试环境选择。留空即生产环境。
func (c *Config) ACMEURL() string {
	if c.ACMEStaging {
		return "https://acme-staging-v02.api.letsencrypt.org/directory"
	}

	return ""
}

// Load 解析命令行参数并校验。
func Load(args []string) (*Config, error) {
	fs := flag.NewFlagSet("ldfrpd", flag.ContinueOnError)

	var (
		listen     = fs.String("listen", envOr("LDFRP_LISTEN", ""), "控制台监听地址，留空按是否有域名选 443 或 80")
		httpListen = fs.String("http-listen", envOr("LDFRP_HTTP_LISTEN", ""), "明文监听地址，配了域名时用它接 80 端口")
		dataDir    = fs.String("data", envOr("LDFRP_DATA", ""), "数据目录，默认 ~/.ldfrp")
		// 域名、ACME 邮箱、隧道后缀、下载源写在配置文件里，由首次启动的
		// 交互引导填写。命令行只保留启动必需的参数。
		confPath = fs.String("config", envOr("LDFRP_CONFIG", ""), "配置文件路径")
		insecure = fs.Bool("insecure", envBool("LDFRP_INSECURE"), "使用明文 HTTP（仅调试）")
		demo     = fs.Bool("demo", envBool("LDFRP_DEMO"), "只启动界面，不加载 frps")

		mode     = fs.String("mode", envOr("LDFRP_MODE", "panel"), "运行角色：panel / node")
		nodeMode = fs.Bool("node", envBool("LDFRP_NODE"), "等价于 --mode node（便捷开关）")
		panelURL = fs.String("panel-url", envOr("LDFRP_PANEL_URL", ""), "控制台地址")
		// 节点和客户端共用 --token：语义按角色区分，
		// 但形态一样（面板生成的一次性令牌），没必要用两个名字
		tokenFlag = fs.String("token", envOr("LDFRP_TOKEN", ""), "令牌：节点用部署令牌，客户端用绑定令牌")
		nameFlag  = fs.String("name", envOr("LDFRP_NAME", ""), "节点名：留空则按控制台的编号命名")
		nodeStat  = fs.Bool("node-status", false, "打印节点状态后退出")
		reset2FA  = fs.String("reset-2fa", "", "清除指定账号的两步验证后退出")

		oncePair  = fs.Bool("once-pair", false, "绑定成功后立即退出")
		forcePair = fs.Bool("force-pair", false, "忽略本地已有身份，强制重新绑定")

		bindPort   = fs.Int("bind-port", envInt("LDFRP_BIND_PORT", -1), "frps 服务端口")
		allowPorts = fs.String("allow-ports", envOr("LDFRP_ALLOW_PORTS", ""), "给 TCP/UDP 隧道用的端口段，例如 30000-39999")
		adminUser  = fs.String("admin-user", envOr("LDFRP_ADMIN_USER", "admin"), "管理员账号名")
		adminPass  = fs.String("admin-password", envOr("LDFRP_ADMIN_PASSWORD", ""), "管理员初始密码；不填则首次启动时随机生成并打印")
		vhostHTTP  = fs.Int("vhost-http-port", envInt("LDFRP_VHOST_HTTP_PORT", -1), "frps HTTP vhost 端口")
		vhostHTTPS = fs.Int("vhost-https-port", envInt("LDFRP_VHOST_HTTPS_PORT", -1), "frps HTTPS vhost 端口")
		entryHTTP  = fs.Int("entry-http-port", envInt("LDFRP_ENTRY_HTTP_PORT", -1), "节点 HTTP 入口端口")
		entryHTTPS = fs.Int("entry-https-port", envInt("LDFRP_ENTRY_HTTPS_PORT", -1), "节点 HTTPS 入口端口")
	)

	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	// 配置文件先解析一遍，供下面按「命令行优先」的规则填充
	var fileCfg *File

	if *confPath != "" {
		f, err := LoadFile(*confPath)
		if err != nil {
			return nil, err
		}

		fileCfg = f
	}

	cfg := &Config{
		Listen:     strings.TrimSpace(*listen),
		HTTPListen: strings.TrimSpace(*httpListen),
		DataDir:    strings.TrimSpace(*dataDir),
		Insecure:   *insecure,
		Demo:       *demo,

		Mode:      normalizeMode(*mode, *nodeMode),
		NodeMode:  normalizeMode(*mode, *nodeMode) == ModeNode,
		PanelURL:  strings.TrimSpace(*panelURL),
		NodeToken: strings.TrimSpace(*tokenFlag),
		NodeName:  strings.TrimSpace(*nameFlag),

		NodeStatus:   *nodeStat,
		Reset2FAUser: strings.TrimSpace(*reset2FA),
		DeviceToken:  strings.TrimSpace(*tokenFlag),
		OncePair:     *oncePair,
		ForcePair:    *forcePair,

		BindPort:       *bindPort,
		AllowPorts:     strings.TrimSpace(*allowPorts),
		AdminUser:      strings.TrimSpace(*adminUser),
		AdminPassword:  *adminPass,
		VhostHTTPPort:  *vhostHTTP,
		VhostHTTPSPort: *vhostHTTPS,
		EntryHTTPPort:  *entryHTTP,
		EntryHTTPSPort: *entryHTTPS,

		NodeSourceURL: fileNodeSourceURL(fileCfg),
	}

	// 配置文件里的值只在命令行没显式指定时生效
	if fileCfg != nil {
		applyFile(cfg, fileCfg, visitedFlags(fs))
		cfg.Mode = normalizeMode(cfg.Mode, cfg.Mode == ModeNode)
		cfg.NodeMode = cfg.Mode == ModeNode
	}

	// 没指定监听地址时按有没有域名选默认：
	//
	//   有域名   ：443（HTTPS），浏览器里直接输域名就能进
	//   没有域名 ：随机端口，启动时打印出来
	//
	// 这里不决定监听端口：域名可能来自面板设置，那要等数据库读出来才
	// 知道。留空交给 main，读完设置再定（有域名 443，没有由系统分配）。
	if cfg.Listen == "" {
		cfg.Listen = ""
	}

	if cfg.DataDir == "" {
		cfg.DataDir = defaultDataDir(cfg.Mode)
	}

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败：%w", err)
	}

	if err := os.MkdirAll(cfg.CertDir(), 0o700); err != nil {
		return nil, fmt.Errorf("创建证书目录失败：%w", err)
	}

	// 监听地址允许为空：域名可能来自面板设置，要等数据库读出来才知道
	// 该不该收在 443。真正的默认值在 main 里定，这里只保证不是空跑。

	// 面板的访问域名有两种用法，分开看：
	//
	//   只给域名          面板在反向代理/入口后面，自己不终止 TLS。
	//                     域名只用于告诉入口「哪个 Host 该转给面板」。
	//   域名 + 邮箱       面板自己走 ACME 申请证书，独立对外提供 HTTPS。
	//
	// 所以不能要求两者同时提供——那样就没法只用入口分流了。

	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}

	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}

	return fallback
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))

	return v == "1" || v == "true" || v == "yes"
}

// fileNodeSourceURL 从配置文件里取下载源地址。
//
// 它不是启动参数：下载源属于「这套部署的具体情况」，由首次启动的
// 交互引导问一遍，之后改配置文件即可。
func fileNodeSourceURL(f *File) string {
	if f == nil {
		return ""
	}

	return strings.TrimSpace(f.NodeSourceURL)
}
