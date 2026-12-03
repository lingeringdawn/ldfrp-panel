package selfcheck

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
)

// 面板和本机节点抢端口。
//
// 本机节点就是面板进程自己激活的那套 frps + 入口。它的入口端口
// 和面板控制台的监听端口在同一个网络命名空间里，撞上就起不来——
// 表现为「保存设置后节点离线」，而日志里只有一句 bind: address already in use。
//
// 这类冲突靠用户自己排很难：面板明明起来了，节点却连不上，
// 两边看都不像有问题。所以提前算一遍。

// checkLocalPortConflict 检查本机节点的入口端口是否和面板自己的监听冲突。
func checkLocalPortConflict(r *diag.Report, cfg PanelConfig) {
	if !cfg.LocalNodeEnabled {
		return
	}

	panelPorts := map[int]string{}

	// 面板控制台的监听（:8443 这种）
	if p := portOf(cfg.Listen); p > 0 {
		panelPorts[p] = "面板控制台（--listen）"
	}

	// 面板的统一 HTTP / HTTPS 入口
	if p := portOf(cfg.HTTPAddr); p > 0 {
		panelPorts[p] = "面板的 HTTP 入口（--http）"
	}

	if p := portOf(cfg.HTTPSAddr); p > 0 {
		panelPorts[p] = "面板的 HTTPS 入口（--https）"
	}

	nodePorts := map[int]string{}

	if cfg.LocalEntryHTTP > 0 {
		nodePorts[cfg.LocalEntryHTTP] = "本机节点的 HTTP 入口"
	}

	if cfg.LocalEntryHTTPS > 0 {
		nodePorts[cfg.LocalEntryHTTPS] = "本机节点的 HTTPS 入口"
	}

	if cfg.LocalBindPort > 0 {
		nodePorts[cfg.LocalBindPort] = "本机节点的 frpc 接入端口"
	}

	var conflicts []string

	for port, who := range nodePorts {
		if other, ok := panelPorts[port]; ok {
			conflicts = append(conflicts, fmt.Sprintf("%d（%s 与 %s）", port, who, other))
		}
	}

	if len(conflicts) == 0 {
		r.OKCheck("local-port", "面板和本机节点的端口",
			"没有重叠，各自能正常监听")

		return
	}

	// 面板配了域名时，本机节点的入口会兼任反向代理：
	// 入口占住 80 / 443，按 Host 把面板域名转给面板、其余转给 frps。
	// 这种情况下端口重叠反而是预期的，不需要改。
	if cfg.Domain != "" {
		r.OKCheck("local-port", "面板和本机节点的端口",
			fmt.Sprintf("入口兼做反向代理：%s 转到面板，其余转到隧道；80 / 443 只有一个进程在占", cfg.Domain))

		return
	}

	r.Fail("local-port", "面板和本机节点的端口",
		"有端口被两边同时占用："+strings.Join(conflicts, "；"),
		"同一个端口只能被一个进程监听，节点会起不来",
		"解法一：在配置文件里给面板配 domain，让本机节点的入口兼做反向代理，按域名分流",
		"解法二：在「节点」页的本机节点里换入口端口，或者把面板的 --listen / --http / --https 挪到别的端口",
		"对外服务的入口建议留在 80 / 443：换成非标准端口后，隧道的访问地址要带上端口号")
}

// checkEntryPort 提示入口端口不在 80/443 时的实际影响。
//
// 不是错误：前面套了反向代理或 CDN 时，节点用非标准端口是正常的。
// 但如果什么都没套，用户访问时就必须带端口，那种别扭值得提前说清。
func checkEntryPort(r *diag.Report, cfg PanelConfig) {
	if !cfg.LocalNodeEnabled {
		return
	}

	var notes []string

	if cfg.LocalEntryHTTP > 0 && cfg.LocalEntryHTTP != 80 {
		notes = append(notes, fmt.Sprintf("HTTP 用 %d", cfg.LocalEntryHTTP))
	}

	if cfg.LocalEntryHTTPS > 0 && cfg.LocalEntryHTTPS != 443 {
		notes = append(notes, fmt.Sprintf("HTTPS 用 %d", cfg.LocalEntryHTTPS))
	}

	if len(notes) == 0 {
		return
	}

	r.Warn("entry-port", "对外访问的端口",
		"本机节点的入口不在标准端口上："+strings.Join(notes, "、"),
		"访问隧道时会带上端口号，比如 http://abc.你的域名:8080",
		"如果前面套了反向代理或 CDN 把 80 / 443 转发进来，那这是正常的",
		"否则建议把入口改回 80 / 443，对外地址更干净")
}

// portOf 从 ":8443"、"127.0.0.1:8443"、"0.0.0.0:80" 这类地址里取出端口。
func portOf(addr string) int {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return 0
	}

	i := strings.LastIndex(addr, ":")

	if i < 0 || i == len(addr)-1 {
		return 0
	}

	p, err := strconv.Atoi(addr[i+1:])
	if err != nil || p <= 0 || p > 65535 {
		return 0
	}

	return p
}
