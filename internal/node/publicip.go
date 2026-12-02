package node

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 公网地址探测。
//
// 为什么需要：控制台看到的是连接的对端地址（RemoteAddr），但有两种情况
// 那个地址是错的：
//
//	同机部署   对端是 127.0.0.1，客户端拿到的地址没法用
//	NAT 后面   对端是内网地址（10.x / 172.16.x / 192.168.x）
//
// 云厂商还有个更麻烦的：Azure 上服务器访问自己的公网 IP 会被 hairpin NAT
// 挡住（实测直接超时），所以「同机部署时用公网 IP 连自己」这条路不通。
//
// 解法是节点自己探一次公网出口 IP 报上去，控制台优先用它。

// ipServices 是探测公网 IP 的候选服务。
//
// 放多个是为了容错：任何一个不通就换下一个，全都不通也没关系——
// 控制台会退回用 RemoteAddr。
var ipServices = []string{
	"https://api.ipify.org",
	"https://ifconfig.me/ip",
	"https://ipinfo.io/ip",
	"https://icanhazip.com",
}

// DetectPublicIP 尽力探测本机的公网出口地址。
//
// 探不到返回空串，调用方不要把它当成错误——这只是个加分项。
func DetectPublicIP(ctx context.Context) string {
	client := &http.Client{Timeout: 4 * time.Second}

	for _, svc := range ipServices {
		if ctx.Err() != nil {
			return ""
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, svc, nil)
		if err != nil {
			continue
		}

		req.Header.Set("User-Agent", "ldfrpd")

		resp, err := client.Do(req)
		if err != nil {
			continue
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
		_ = resp.Body.Close()

		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}

		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) != nil {
			return ip
		}
	}

	return ""
}

// EffectivePanelURL 在「同机部署」时把面板地址换成本机回环。
//
// 场景：控制台和节点在同一台云服务器上，用户拿到的部署命令里
// panel-url 写的是公网 IP。节点去连这个地址会撞上 hairpin NAT——
// 数据包发出去绕回自己，云厂商的网关通常直接丢弃（Azure 实测超时）。
//
// 判断方式：panel-url 的主机名是 IP、且等于本机探测到的公网 IP，
// 就换成 127.0.0.1（端口不变）。只在确实相等时才换，
// 不影响「控制台在别的机器上」的正常情况。
func EffectivePanelURL(ctx context.Context, panelURL string) string {
	u, err := url.Parse(panelURL)
	if err != nil || u.Host == "" {
		return panelURL
	}

	host := u.Hostname()
	if !IsPublicIP(host) {
		return panelURL
	}

	self := DetectPublicIP(ctx)
	if self == "" || self != host {
		return panelURL
	}

	// 保留原端口
	port := u.Port()
	if port == "" {
		port = "80"

		if u.Scheme == "https" {
			port = "443"
		}
	}

	u.Host = net.JoinHostPort("127.0.0.1", port)

	return u.String()
}

// IsPublicIP 判断地址是否是可用的公网地址。
//
// 环回、私有网段、链路本地都算「不可用」——它们没法作为对外地址下发给客户端。
func IsPublicIP(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil {
		return false
	}

	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return false
	}

	return true
}
