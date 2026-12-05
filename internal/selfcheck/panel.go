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

	// LocalIP 是本机公网地址，用于核对域名解析是否指向自己。
	// 为空时只检查域名能否解析。
	LocalIP string

	// CertStatus 查询某个域名后缀的证书状态。
	// 为 nil 时跳过证书检查（比如只跑部分检查的场合）。
	CertStatus func(suffix string) (has bool, notAfter string, daysLeft int)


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
	// HasCert 表示面板证书是否已经签发到本地。有域名不等于有证书：
	// 证书要在「设置」页单独申请。
	HasCert      bool
	PublicURL    string
	TunnelDomain string


	// 本机节点：启用时检查它和面板自己的端口有没有重叠
	LocalNodeEnabled bool
	LocalEntryHTTP   int
	LocalEntryHTTPS  int
	LocalBindPort    int
}

// RunPanel 跑一遍控制台侧的自检。
func RunPanel(ctx context.Context, o PanelOptions) *diag.Report {
	r := diag.New()

	checkDataDir(r, o.Config)
	checkCert(r, o.Config)
	checkLocalPorts(r, o.Config)
	checkTunnelDomain(ctx, r, o)
	checkTunnelCert(ctx, r, o)
	checkNodes(ctx, r, o)
	// 端口探测放在节点检查之后：先让用户知道节点在不在线，
	// 再谈「在线但端口连不上」
	if list, err := o.Nodes.List(ctx); err == nil {
		checkNodePorts(ctx, r, list)
	}
	checkTunnelDNS(ctx, r, o)
	checkPanelDNS(ctx, r, o)
	checkChinaHTTP(r, o)

	return r
}

// checkDataDir 检查数据目录。
//
// systemd 服务没有 $HOME，程序无法推出默认目录，只会报「无法确定用户主目录」，
// 这个说法与数据目录的关系并不直观。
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
	case "acme":
		if cfg.HasCert {
			r.OKCheck("cert", "访问时的安全提示",
				fmt.Sprintf("已为 %s 配置受信任的证书", orNone(cfg.Domain)))

			return
		}

		// 有域名但证书还没签发：旧版本会在这里直接报「已自动申请」，
		// 而用户打开浏览器看到的却是证书警告。
		r.Warn("cert", "访问时的安全提示",
			fmt.Sprintf("%s 已配置，但证书尚未签发", orNone(cfg.Domain)),
			"访问时将出现证书警告，部分浏览器会直接拦截",
			"在「设置」页申请面板证书，按提示添加 DNS 记录并完成验证")

	case "http":
		r.Warn("cert", "访问时的安全提示",
			"面板只提供 HTTP，浏览器会把连接标记为不安全",
			"没有配置面板域名，申请不到浏览器信任的证书",
			"在「设置」页填写面板域名，将该域名的 A 记录指向本机公网地址，然后重启面板",
			"或者在前面加一层反向代理，由它负责 TLS")

	default:
		r.OKCheck("cert", "访问时的安全提示", "已装好正式证书")
	}
}

// checkTunnelDomain 检查隧道域名后缀。
func checkTunnelDomain(ctx context.Context, r *diag.Report, o PanelOptions) {
	if o.Nodes == nil {
		return
	}

	list, err := o.Nodes.List(ctx)
	if err != nil || len(list) == 0 {
		return
	}

	var configured, missing []string

	for _, n := range list {
		suffix := strings.TrimPrefix(strings.TrimPrefix(n.DomainSuffix, "*."), ".")

		if suffix != "" {
			configured = append(configured, n.Name+" → *."+suffix)

			continue
		}

		// 只有启用的节点才需要：停用的节点本来就不提供隧道
		if n.Enabled {
			missing = append(missing, n.Name)
		}
	}

	if len(missing) > 0 {
		r.Warn("tunnel-domain", "隧道域名",
			"以下节点未设置域名后缀："+strings.Join(missing, "、"),
			"这些节点无法提供 HTTP / HTTPS 隧道，只能建 TCP 和 UDP",
			"在「节点」页为它们填写后缀，例如 node1.example.com",
			"该后缀的泛解析需要指向对应节点，否则访问无法到达")

		return
	}

	if len(configured) == 0 {
		return
	}

	r.OKCheck("tunnel-domain", "隧道域名", strings.Join(configured, "；"))
}

// checkTunnelCert 逐节点检查隧道证书。
//
// 每台节点有自己的域名后缀和证书，所以要分开报：只抽查一台会漏掉
// 「A 的证书快到期、B 的还没配」这种情况。
func checkTunnelCert(ctx context.Context, r *diag.Report, o PanelOptions) {
	if o.CertStatus == nil {
		return
	}

	list, err := o.Nodes.List(ctx)
	if err != nil {
		return
	}

	for _, n := range list {
		suffix := strings.TrimPrefix(strings.TrimPrefix(n.DomainSuffix, "*."), ".")

		if suffix == "" {
			continue
		}

		has, notAfter, daysLeft := o.CertStatus(suffix)

		id := "tunnel-cert-" + fmt.Sprint(n.ID)
		title := "隧道证书（" + n.Name + "）"


		switch {
		case !has:
			r.Fail(id, title,
				"还没有证书",
				"这台节点上的 HTTP / HTTPS 隧道无法提供可信的 TLS",
				"在「节点」页展开这台节点，在「隧道证书」里申请")

		case daysLeft <= 0:
			r.Fail(id, title,
				fmt.Sprintf("证书 %s 已过期", notAfter),
				"访问这台节点上的隧道会看到证书错误",
				"在「节点」页展开这台节点，在「隧道证书」里重新验证")

		case daysLeft <= 30:
			r.Warn(id, title,
				fmt.Sprintf("证书 %s 到期，还有 %d 天", notAfter, daysLeft),
				"泛域名证书只能用 DNS 验证续期",
				"在「节点」页展开这台节点，在「隧道证书」里重新验证")

		default:
			r.OKCheck(id, title,
				fmt.Sprintf("有效期至 %s（%d 天），覆盖 *.%s", notAfter, daysLeft, suffix))
		}
	}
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
			"面板本身不转发流量，需要至少一个节点才能建立隧道",
			"在「节点」页添加节点，把生成的命令拿到有公网 IP 的机器上执行")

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
			"面板地址或端口变更后，节点需要同步更新配置，否则无法建立连接")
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
// 但域名解析到别处（比如 CDN，或者尚未配置 DNS），
// 用户访问自然是连不上。
func checkTunnelDNS(ctx context.Context, r *diag.Report, o PanelOptions) {
	list, err := o.Nodes.List(ctx)
	if err != nil || len(list) == 0 {
		return
	}

	// 逐台节点检查：每台有自己的后缀和地址，解析必须指向自己那台。
	// 只抽查一台会漏掉「A 配对了、B 还指着旧服务器」这种情况。
	for _, n := range list {
		if !n.Enabled || !n.Online() {
			continue
		}

		suffix := strings.TrimPrefix(strings.TrimPrefix(n.DomainSuffix, "*."), ".")

		if suffix == "" {
			continue
		}

		checkNodeDNS(ctx, r, n, suffix)
	}
}

// checkNodeDNS 检查某台节点的域名解析。
func checkNodeDNS(ctx context.Context, r *diag.Report, sample *store.Node, suffix string) {
	probe := "selfcheck-probe." + suffix
	want := sample.Address()

	id := "dns-" + fmt.Sprint(sample.ID)
	title := "隧道域名有没有指向 " + sample.Name

	resolveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	addrs, err := net.DefaultResolver.LookupHost(resolveCtx, probe)
	if err != nil {
		r.Warn(id, title,
			fmt.Sprintf("试了一个域名 %s，解析不出来", probe),
			"这个域名还没配解析，或者刚配好还没生效",
			diag.FixDNS("*."+suffix, want)...)

		return
	}

	for _, a := range addrs {
		if a == want {
			r.OKCheck(id, title,
				fmt.Sprintf("已指向节点 %s，访问能到得了", want))

			return
		}
	}

	// 指向别处有两种可能，这里不猜是哪一种、也不点名任何服务商：
	// 要么配错了，要么刻意让域名经过某个反向代理 / CDN。
	//
	// 第二种情况下证书由代理层提供，访问者不用装任何东西；
	// 第一种则是访问必然 404。两种都需要部署者自己判断，
	// 所以把两条路都摆出来，而不是替他下一个结论。
	if len(addrs) > 0 {
		r.Warn(id, title,
			fmt.Sprintf("域名指向的是 %s，但这台节点在 %s", strings.Join(addrs, "、"), want),
			"如果是刻意经过反向代理或 CDN，那这是正常的：回源地址要指向节点，证书由代理层提供，访问者不用另装东西",
			"如果不是，那域名指错了地方：可能还指着旧服务器",
			"确认办法：在那台节点上 curl -H 'Host: "+probe+"' http://127.0.0.1 看有没有响应")

		return
	}

	r.Warn(id, title,
		fmt.Sprintf("域名指向的是 %s，但节点实际在 %s", strings.Join(addrs, "、"), want),
		"域名指错了地方：可能还指着旧服务器",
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

// checkLocalPorts 检查本机节点与面板的端口关系。
func checkLocalPorts(r *diag.Report, cfg PanelConfig) {
	checkLocalPortConflict(r, cfg)
	checkEntryPort(r, cfg)
}
// checkPanelDNS 检查面板域名的解析是否指向本机。
//
// 域名填上之后，面板会按它提供 HTTPS，但能不能访问取决于 DNS 有没有
// 指过来。这一步不检查的话，用户会看到「已启动 HTTPS」却在浏览器里打不开。
func checkPanelDNS(ctx context.Context, r *diag.Report, o PanelOptions) {
	// 没有域名时不在这里重复提醒：证书那一项已经说过，
	// 这里只负责「填了域名但解析不对」。
	domain := o.Config.Domain
	if domain == "" {
		return
	}

	resolveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	addrs, err := net.DefaultResolver.LookupHost(resolveCtx, domain)
	if err != nil || len(addrs) == 0 {
		r.Warn("panel-dns", "面板域名解析",
			fmt.Sprintf("%s 没有解析记录", domain),
			"配置域名后需要添加一条 A 记录指向本机，否则无法通过该域名访问",
			diag.FixDNS(domain, o.LocalIP)...)

		return
	}

	// 没有本机地址可比对时，能解析出来就算通过
	if o.LocalIP == "" {
		r.OKCheck("panel-dns", "面板域名解析", domain+" → "+strings.Join(addrs, ", "))

		return
	}

	for _, a := range addrs {
		if a == o.LocalIP {
			r.OKCheck("panel-dns", "面板域名解析", domain+" → "+o.LocalIP)

			return
		}
	}

	r.Warn("panel-dns", "面板域名解析",
		fmt.Sprintf("%s 解析到 %s", domain, strings.Join(addrs, ", ")),
		fmt.Sprintf("与本机公网地址 %s 不一致，访问会落到别处", o.LocalIP),
		diag.FixDNS(domain, o.LocalIP)...)
}