package config

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// 探测这台机器的公网地址，用于在引导时提示「域名该指向哪里」。
//
// 申请证书前需要把域名的 A 记录指向这台机器。云主机的公网地址
// （弹性公网 IP）和网卡上看到的地址不一定相同，这里直接探测出来显示。
//
// 探测不到就不显示，不阻塞流程。

// publicIPServices 是几个查询出口 IP 的服务，按顺序试。
//
// 用多个是因为单个服务偶尔会不可达；任意一个返回就够。
var publicIPServices = []string{
	"https://api.ipify.org",
	"https://ifconfig.me/ip",
	"https://icanhazip.com",
}

// detectPublicIP 尝试取得本机的公网 IPv4 地址。
//
// 拿不到就返回空字符串，调用方按「不知道」处理。
func detectPublicIP() string {
	// 先看网卡上有没有直接配公网地址：有些云主机是直接绑定的，
	// 这种情况不需要往外问。
	if ip := localPublicInterfaceIP(); ip != "" {
		return ip
	}

	client := &http.Client{Timeout: 3 * time.Second}

	for _, svc := range publicIPServices {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, svc, nil)
		if err != nil {
			cancel()

			continue
		}

		resp, err := client.Do(req)
		if err != nil {
			cancel()

			continue
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, 64))

		resp.Body.Close()

		cancel()

		if err != nil {
			continue
		}

		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) != nil && isPublicIP(ip) {
			return ip
		}
	}

	return ""
}

// localPublicInterfaceIP 看网卡上有没有直接配公网地址。
func localPublicInterfaceIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}

	for _, a := range addrs {
		var ip net.IP

		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}

		if ip == nil || ip.IsLoopback() || ip.To4() == nil {
			continue
		}

		if isPublicIP(ip.String()) {
			return ip.String()
		}
	}

	return ""
}

// isPublicIP 判断是不是可路由到公网的地址。
//
// 私有段、链路本地、回环都不算——那些地址写进 DNS 记录没有意义。
func isPublicIP(s string) bool {
	ip := net.ParseIP(s)
	if ip == nil {
		return false
	}

	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}

	// 100.64.0.0/10 是运营商级 NAT 段，云厂商的内网也常用，不算公网
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return false
	}

	return true
}
