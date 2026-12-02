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
// 这是整个部署里唯一「项目替用户做不到」的事：云防火墙只有账号主人能改。
// 所以除了在安装脚本里说清楚，面板还要主动去探——装完节点立刻告诉用户
// 「这个端口外面连不上」，比让他过半小时才发现隧道不通强得多。
//
// 探测方式：从控制台发起 TCP 连接。这要求节点有公网地址（节点本来就要
// 对外提供 frpc 接入和隧道入口，所以这个前提是成立的）。如果节点在内网、
// 只是反向连控制台，探测会失败——那种情况下探测结果没有参考价值，
// 所以只在节点地址是公网 IP 时才探。

// probeTimeout 是单次探测的超时。
//
// 短一点：被防火墙丢弃时是「一直等」，非要等满很久会让整个自检页变慢。
const probeTimeout = 3 * time.Second

// checkNodePorts 检查每个节点的对外端口是否可达。
func checkNodePorts(ctx context.Context, r *diag.Report, nodes []*store.Node) {
	var (
		reachable []string
		blocked   []string
		skipped   []string
	)

	for _, n := range nodes {
		if !n.Enabled {
			continue
		}

		addr := n.Address()

		// 内网地址探不到不代表有问题，跳过更诚实
		if !isPublicHost(addr) {
			skipped = append(skipped, n.Name)
			continue
		}

		// bind 端口决定客户端能不能连上，是最关键的一个
		if portOpen(ctx, addr, n.BindPort) {
			reachable = append(reachable, fmt.Sprintf("%s:%d", addr, n.BindPort))
		} else {
			blocked = append(blocked, fmt.Sprintf("%s:%d（%s 的 frpc 接入）", addr, n.BindPort, n.Name))
		}
	}

	if len(blocked) > 0 {
		r.Fail("node-ports-open", "节点端口可达性",
			"以下端口从控制台连不上："+strings.Join(blocked, "、"),
			"云防火墙 / 安全组没有放行。节点进程本身在跑（控制台能看到心跳），所以问题一定在网络层",
			"在云控制台把入站规则里加上这些端口",
			"验证：在另一台机器执行 curl -v telnet://<节点IP>:<端口>",
			"注意：安全组改成「拒绝」和「没配置」效果一样，都要显式加允许规则",
		)

		return
	}

	if len(reachable) > 0 {
		detail := "已确认可达：" + strings.Join(reachable, "、")

		if len(skipped) > 0 {
			detail += "（" + strings.Join(skipped, "、") + " 是内网地址，未探测）"
		}

		r.OKCheck("node-ports-open", "节点端口可达性", detail)

		return
	}

	if len(skipped) > 0 {
		r.Warn("node-ports-open", "节点端口可达性",
			"所有节点都是内网地址，无法从外部探测",
			"内网节点只能由同网段的客户端连接",
			"如果需要公网客户端接入，节点必须有公网 IP")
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

// isPublicHost 判断主机名是否值得探测。
//
// 环回、私有网段、通配地址都不具备「从外部访问」的语义。
func isPublicHost(host string) bool {
	if host == "" {
		return false
	}

	ip := net.ParseIP(host)
	if ip == nil {
		// 域名不做判断：可能是动态解析，探一下也无妨
		return true
	}

	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified())
}
