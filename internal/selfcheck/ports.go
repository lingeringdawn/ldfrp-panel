package selfcheck

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 节点端口可达性检测。
//
// 节点必须有公网地址。它就是对外服务的入口：客户端要连它的 frpc 端口，
// 用户要访问它的隧道入口。没有公网地址的节点什么都做不了，
// 所以这里不做「内网节点跳过探测」这种分支——那种东西不存在。
//
// 探测方式：从控制台发起 TCP 连接。控制台和节点之间没有其他链路，
// 能连上就说明外部也能连上（或者至少防火墙没挡这条路径）。

// probeTimeout 是单次探测的超时。
//
// 短一点：被防火墙丢弃时是「一直等」，等满很久会让整个自检页变慢。
const probeTimeout = 3 * time.Second

// checkNodePorts 检查每个节点的对外端口是否可达。
func checkNodePorts(ctx context.Context, r *diag.Report, nodes []*store.Node) {
	var (
		ok        []string
		blocked   []string
		noPublic  []string
	)

	for _, n := range nodes {
		if !n.Enabled {
			continue
		}

		addr := n.Address()

		// 节点地址不是公网 IP：这不是「跳过」，是根本不能用
		if !isPublicAddr(addr) {
			noPublic = append(noPublic, fmt.Sprintf("%s（%s）", n.Name, addr))
			continue
		}

		if portOpen(ctx, addr, n.BindPort) {
			ok = append(ok, fmt.Sprintf("%s:%d", addr, n.BindPort))
		} else {
			blocked = append(blocked, fmt.Sprintf("%s:%d（%s 的 frpc 接入）", addr, n.BindPort, n.Name))
		}
	}

	if len(noPublic) > 0 {
		r.Fail("node-public-addr", "节点的地址",
			"这些节点的地址不是公网地址："+strings.Join(noPublic, "、"),
			"节点要同时被两边访问：客户端要连它，访客也要连它。内网地址外面进不来，所以用不了",
			"把节点装在一台有公网 IP 的机器上",
			"如果面板和节点装在同一台，那台机器本身也得有公网 IP",
			"去「节点」页把这个节点的「对外地址」改成那台机器的公网 IP",
		)
	}

	if len(blocked) > 0 {
		r.Fail("node-ports-open", "节点端口通不通",
			"这些端口从面板这边连不上："+strings.Join(blocked, "、"),
			"云服务商的防火墙把这些端口挡住了。节点程序本身是正常运行的（面板能收到它的状态），所以问题在网络上",
			"去云服务商的控制台，在入站规则里放行这些端口",
			"验证办法：在另一台电脑上执行 curl -v telnet://<节点IP>:<端口>，能连上就是通了",
			"注意：安全组里设成「拒绝」和完全不配置效果一样，都必须显式加一条「允许」",
		)

		return
	}

	if len(ok) > 0 {
		r.OKCheck("node-ports-open", "节点端口通不通", "已确认能从外部连上："+strings.Join(ok, "、"))
	}
}

// portOpen 尝试建立一次 TCP 连接。
func portOpen(ctx context.Context, host string, port int) bool {
	if port <= 0 {
		return false
	}

	c, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	d := net.Dialer{Timeout: probeTimeout}

	conn, err := d.DialContext(c, "tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)))
	if err != nil {
		return false
	}

	_ = conn.Close()

	return true
}

// isPublicAddr 判断地址是否可以对外提供服务。
//
// 环回、私有网段、链路本地、通配地址都不行——它们不具备「外部可访问」的语义。
func isPublicAddr(host string) bool {
	if host == "" {
		return false
	}

	ip := net.ParseIP(host)
	if ip == nil {
		// 域名不做判断：它背后可能就是一个公网地址，探一下才知道
		return true
	}

	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified())
}
