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
		r.Fail("data-dir", "面板的存放位置",
			"没有指定面板把数据存在哪里",
			"启动时没有给 -data 参数，程序又推断不出一个可靠的位置",
			"启动时加上参数指定目录，例如：-data /var/lib/ldfrp")

		return
	}

	// 真的写一次，而不是只看权限位：ACL、只读挂载都能骗过权限判断
	probe := cfg.DataDir + "/.selfcheck"

	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		r.Fail("data-dir", "面板的存放位置",
			fmt.Sprintf("目录 %s 写不进去", cfg.DataDir),
			"目录可能不存在、没有写权限，或者磁盘已经满了",
			"创建目录并给当前用户写权限：mkdir -p "+cfg.DataDir+" && chown -R $(id -u):$(id -g) "+cfg.DataDir,
			"顺便看一眼磁盘空间：df -h "+cfg.DataDir)

		return
	}

	_ = os.Remove(probe)

	r.OKCheck("data-dir", "面板的存放位置", "可以正常写入")
}

// checkCert 检查证书配置。
func checkCert(r *diag.Report, cfg PanelConfig) {
	if cfg.Insecure {
		r.Warn("cert", "面板访问方式",
			"当前通过普通 HTTP 访问，流量没有加密",
			"启动时带了 -insecure 参数，只适合在本机或内网临时使用",
			"正式使用时去掉 -insecure 重新启动面板",
			"想让浏览器不报警告，再配上域名和邮箱，面板会自动申请受信任的证书")

		return
	}

	switch cfg.CertMode {
	case "self":
		r.Warn("cert", "访问时的安全提示",
			"面板用的是自己生成的证书，浏览器第一次打开会提示「不安全」",
			"这个证书不是权威机构签发的，浏览器默认不认识它",
			diag.FixCert(cfg.CAFile)...)

	case "acme":
		r.OKCheck("cert", "访问时的安全提示",
			fmt.Sprintf("已为 %s 自动申请受信任的证书，浏览器直接就是绿锁", orNone(cfg.Domain)))

	default:
		r.OKCheck("cert", "访问时的安全提示", "已装好正式证书")
	}
}

// checkTunnelDomain 检查隧道域名后缀。
func checkTunnelDomain(r *diag.Report, cfg PanelConfig) {
	if cfg.TunnelDomain == "" {
		r.Warn("tunnel-domain", "隧道域名",
			"还没设置隧道用的域名",
			"之后建 HTTP / HTTPS 隧道时得手动想一个域名，也没法自动配好证书",
			"去「设置」页填上，比如 frp.你的域名.com",
			"填完记得把这个域名指向节点的公网地址，否则访问会打不开")

		return
	}

	r.OKCheck("tunnel-domain", "隧道域名", cfg.TunnelDomain)
}

// checkNodes 检查节点健康状况。
func checkNodes(ctx context.Context, r *diag.Report, o PanelOptions) {
	list, err := o.Nodes.List(ctx)
	if err != nil {
		r.Fail("nodes", "节点", "读不到节点列表", "面板的存放位置写不进去", "检查一下磁盘是不是满了或者没权限")

		return
	}

	if len(list) == 0 {
		r.Fail("nodes", "节点",
			"还没有任何节点",
			"面板本身不负责转发流量，必须有一台节点在跑，隧道才能通",
			"去「节点」页点「添加节点」，把生成的命令贴到一台有公网 IP 的机器上执行")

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
			fmt.Sprintf("这些节点联系不上了：%s", strings.Join(offline, "、")),
			"可能是那台机器上的程序停了、机器本身断网，或者它连不到面板所在的地址",
			"到那台机器上确认程序还在跑：systemctl status ldfrpd-node",
			"看它最近报了什么错：journalctl -u ldfrpd-node -n 50",
			"如果面板地址或端口改过，那台机器也要跟着改，否则它会一直连不上")
	}

	if len(unsynced) > 0 {
		r.Warn("nodes-unsync", "节点配置是否生效",
			fmt.Sprintf("这些节点还在用旧配置：%s", strings.Join(unsynced, "、")),
			"刚改完配置需要等一小会儿同步，如果一直这样就是同步失败了",
			"等 30 秒再看；还是不行就到那台机器上看日志里有没有报错")
	}

	if len(offline) == 0 && len(unsynced) == 0 {
		r.OKCheck("nodes", "节点", fmt.Sprintf("%d 个节点全部在线且配置已生效（判定依据：%d 秒内有心跳）",
			len(list), store.NodeOnlineWindow))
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
		r.Warn("dns", "隧道域名有没有指向节点",
			fmt.Sprintf("试了一个域名 %s，解析不出来", probe),
			"这个域名还没配解析，或者刚配好还没生效",
			diag.FixDNS("*."+o.Config.TunnelDomain, want)...)

		return
	}

	for _, a := range addrs {
		if a == want {
			r.OKCheck("dns", "隧道域名有没有指向节点",
				fmt.Sprintf("已指向节点 %s，访问能到得了", want))

			return
		}
	}

	r.Warn("dns", "隧道域名有没有指向节点",
		fmt.Sprintf("域名指向的是 %s，但节点实际在 %s", strings.Join(addrs, "、"), want),
		"域名指错了地方：可能还指着旧服务器，或者被 CDN 接管了",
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
	r.Warn("icp", "中国大陆服务器的 http 访问",
		"节点同时开着 HTTP 和 HTTPS 两个入口",
		"大陆的服务器会拦截未备案域名的普通 http 请求，请求还没到服务就被挡回去了；https 不受影响，因为运营商看不到里面访问的是哪个域名",
		"把隧道地址统一用 https 那条（隧道列表里已经给出）",
		"只用 TCP / UDP 隧道的话不受影响，可以照常用")
}

func orNone(v string) string {
	if v == "" {
		return "(未设置)"
	}

	return v
}
