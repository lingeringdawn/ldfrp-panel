package selfcheck

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// PanelOptions 是控制台自检需要的输入。
type PanelOptions struct {
	Config   PanelConfig
	Settings *store.Settings
	Nodes    *store.Nodes
	Tunnels  *store.Tunnels
	Version  string
}

// PanelConfig 是控制台自身的关键配置（避免让 selfcheck 依赖 config 包）。
type PanelConfig struct {
	Listen       string
	DataDir      string
	Domain       string
	ACMEEmail    string
	Insecure     bool
	CAFile       string
	CertMode     string
	HTTPAddr     string
	HTTPSAddr    string
	PublicURL    string
	TunnelDomain string
}

// RunPanel 跑一遍控制台侧的自检。
func RunPanel(ctx context.Context, o PanelOptions) *diag.Report {
	r := diag.New()

	checkDataDir(r, o.Config)
	checkCert(r, o.Config)
	checkTunnelDomain(r, o.Config)
	checkNodes(ctx, r, o)
	// 端口探测放在节点检查之后：先让用户知道节点在不在线，
	// 再谈「在线但端口连不上」
	if list, err := o.Nodes.List(ctx); err == nil {
		checkNodePorts(ctx, r, list)
	}
	checkTunnelDNS(ctx, r, o)
	checkChinaHTTP(r, o)

	return r
}

// checkDataDir 检查数据目录。
//
// 这条来自真实事故：systemd 系统服务没有 $HOME，程序推默认目录失败，
// 报「无法确定用户主目录」，但用户完全不理解这跟数据目录有什么关系。
func checkDataDir(r *diag.Report, cfg PanelConfig) {
	if cfg.DataDir == "" {
		r.Fail("data-dir", "数据目录",
			"没有确定的数据目录",
			"程序无法推断默认路径",
			"启动时显式指定：--data /var/lib/ldfrp",
			"systemd 服务不会继承 $HOME，不要依赖用户主目录")

		return
	}

	// 真的写一次，而不是只看权限位：ACL、只读挂载都能骗过权限判断
	probe := cfg.DataDir + "/.selfcheck"

	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		r.Fail("data-dir", "数据目录",
			fmt.Sprintf("%s 不可写：%v", cfg.DataDir, err),
			"目录不存在、权限不足，或所在磁盘只读",
			"创建并授权：mkdir -p "+cfg.DataDir+" && chown -R $(id -u):$(id -g) "+cfg.DataDir,
			"检查磁盘是否已满：df -h "+cfg.DataDir)

		return
	}

	_ = os.Remove(probe)

	r.OKCheck("data-dir", "数据目录", cfg.DataDir+" 可写")
}

// checkCert 检查证书配置。
func checkCert(r *diag.Report, cfg PanelConfig) {
	if cfg.Insecure {
		r.Warn("cert", "控制台加密",
			"当前以明文 HTTP 运行（-insecure）",
			"这个开关只该用于本地调试",
			"去掉 -insecure 重新启动",
			"生产环境请配 --domain 与 --acme-email 使用自动证书")

		return
	}

	switch cfg.CertMode {
	case "self":
		r.Warn("cert", "证书",
			"使用本地自签 CA",
			"自签证书不被系统信任，浏览器会提示不安全",
			diag.FixCert(cfg.CAFile)...)

	case "acme":
		r.OKCheck("cert", "证书",
			fmt.Sprintf("自动证书已启用（%s）", orNone(cfg.Domain)))

	default:
		r.OKCheck("cert", "证书", "已配置手工证书")
	}
}

// checkTunnelDomain 检查隧道域名后缀。
func checkTunnelDomain(r *diag.Report, cfg PanelConfig) {
	if cfg.TunnelDomain == "" {
		r.Warn("tunnel-domain", "隧道域名",
			"没有配置隧道域名后缀",
			"用户建 HTTP/HTTPS 隧道时需要手填域名，也无法自动签发证书",
			"在「设置」里填写，或启动时加 --tunnel-domain frp.example.com")

		return
	}

	r.OKCheck("tunnel-domain", "隧道域名", cfg.TunnelDomain)
}

// checkNodes 检查节点健康状况。
func checkNodes(ctx context.Context, r *diag.Report, o PanelOptions) {
	list, err := o.Nodes.List(ctx)
	if err != nil {
		r.Fail("nodes", "节点", "读取节点失败："+err.Error(), "数据库异常", "检查数据目录权限")

		return
	}

	if len(list) == 0 {
		r.Fail("nodes", "节点",
			"还没有任何节点",
			"控制台本身不提供穿透，必须有节点",
			"在「节点」页点「添加节点」，把生成的命令贴到目标机器执行")

		return
	}

	var offline, unsynced []string

	for _, n := range list {
		if !n.Enabled {
			continue
		}

		if !n.Online() {
			offline = append(offline, n.Name)
		}

		if !n.Synced() {
			unsynced = append(unsynced, n.Name)
		}
	}

	if len(offline) > 0 {
		r.Warn("nodes-offline", "节点在线状态",
			fmt.Sprintf("%d 个节点离线：%s", len(offline), strings.Join(offline, "、")),
			"节点进程没跑、网络不通，或心跳被防火墙挡了",
			"在节点上查看服务：systemctl status ldfrpd-node",
			"查看日志：journalctl -u ldfrpd-node -n 50",
			"确认节点能连到控制台的监听端口")
	}

	if len(unsynced) > 0 {
		r.Warn("nodes-unsync", "节点配置同步",
			fmt.Sprintf("%d 个节点配置未生效：%s", len(unsynced), strings.Join(unsynced, "、")),
			"节点还没到下一次心跳（30 秒一次），或应用配置失败",
			"等 30 秒再看；仍未同步就查节点日志里的「应用配置失败」")
	}

	if len(offline) == 0 && len(unsynced) == 0 {
		r.OKCheck("nodes", "节点", fmt.Sprintf("%d 个节点在线且已同步", len(list)))
	}
}

// checkTunnelDNS 抽查隧道域名是否真的指向节点。
//
// 这是最容易被忽略的一类问题：面板里一切正常，隧道也显示「运行中」，
// 但域名解析到别的地方（比如 CDN，或者干脆还没配 DNS），
// 用户访问自然是连不上。
func checkTunnelDNS(ctx context.Context, r *diag.Report, o PanelOptions) {
	if o.Config.TunnelDomain == "" {
		return
	}

	list, err := o.Nodes.List(ctx)
	if err != nil || len(list) == 0 {
		return
	}

	// 挑一个启用的节点做样本
	var sample *store.Node

	for _, n := range list {
		if n.Enabled && n.Online() {
			sample = n

			break
		}
	}

	if sample == nil {
		return
	}

	// 抽一个探测域名：用 a. 前缀，泛解析存在的话一定能解析到
	probe := "selfcheck-probe." + strings.TrimPrefix(o.Config.TunnelDomain, "*.")
	want := sample.Address()

	resolveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	addrs, err := net.DefaultResolver.LookupHost(resolveCtx, probe)
	if err != nil {
		r.Warn("dns", "隧道域名解析",
			fmt.Sprintf("%s 解析不到", probe),
			"没有配泛解析，或者 DNS 还没生效",
			diag.FixDNS("*."+o.Config.TunnelDomain, want)...)

		return
	}

	for _, a := range addrs {
		if a == want {
			r.OKCheck("dns", "隧道域名解析", fmt.Sprintf("%s → %s", probe, want))

			return
		}
	}

	r.Warn("dns", "隧道域名解析",
		fmt.Sprintf("%s 解析到 %s，但节点地址是 %s", probe, strings.Join(addrs, "、"), want),
		"DNS 指向了别的地方：CDN、旧服务器，或者还没有切过来",
		diag.FixDNS(probe, want)...)
}

// checkChinaHTTP 提示国内服务器的 HTTP 入口会被备案拦截。
//
// 这条是实测发现的：阿里云对未备案域名的明文 HTTP 请求直接返回
// 403 Non-compliance ICP Filing，请求根本到不了服务。
func checkChinaHTTP(r *diag.Report, o PanelOptions) {
	// 没有域名就没有 HTTP 隧道，不涉及
	if o.Config.TunnelDomain == "" {
		return
	}

	list, err := o.Nodes.List(context.Background())
	if err != nil {
		return
	}

	var hasHTTPEntry bool

	for _, n := range list {
		if n.Enabled && n.EntryHTTPPort > 0 && n.EntryHTTPPort != 443 {
			hasHTTPEntry = true
		}
	}

	if !hasHTTPEntry {
		return
	}

	// 只能给通用提醒：判断服务器是否在境内需要外部 IP 库，
	// 这里不引入额外依赖，改为说明清楚现象和应对
	r.Warn("icp", "国内服务器的 HTTP 入口",
		"节点同时开了 HTTP 与 HTTPS 入口",
		"国内服务器对未备案域名会拦截明文 HTTP 请求（返回 403 Non-compliance ICP Filing），请求在到达服务前就被挡掉；HTTPS 不受影响，因为运营商看不到域名",
		"让用户统一走 HTTPS 入口：https://<域名>:<HTTPS端口>",
		"隧道列表里的地址已经按入口端口拼，优先用 https 那条",
		"纯 TCP/UDP 隧道不受影响，可以照常用")
}

func orNone(v string) string {
	if v == "" {
		return "(未设置)"
	}

	return v
}
