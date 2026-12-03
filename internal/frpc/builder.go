package frpc

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/fatedier/frp/pkg/config/v1"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// Build 把节点与隧道渲染成 frpc 配置结构体。
//
// 结构体用于内嵌 frpc 客户端（agent 侧）；需要文本时走 Render。
func Build(node *store.Node, frpUser string, tunnels []*store.Tunnel) *v1.ClientConfig {
	loginFailExit := false

	tcpMux := true

	cfg := &v1.ClientConfig{
		ClientCommonConfig: v1.ClientCommonConfig{
			ServerAddr: node.IP,
			ServerPort: node.BindPort,
			User:       frpUser,
			Auth: v1.AuthClientConfig{
				Method: "token",
				Token:  node.FrpToken,
			},
			Transport: v1.ClientTransportConfig{
				// TCP 多路复用：一条连接承载所有隧道，弱网下表现明显更好
				TCPMux: &tcpMux,
			},
			Log: v1.LogConfig{
				To:    "console",
				Level: "info",
			},
			// 登录失败不直接退出：对面网络抖一下就退出会让 agent 反复重启
			LoginFailExit: &loginFailExit,
		},
	}

	for _, t := range tunnels {
		pxy := buildProxy(t)

		if pxy == nil {
			continue
		}

		cfg.Proxies = append(cfg.Proxies, v1.TypedProxyConfig{
			Type:            t.Type,
			ProxyConfigurer: pxy,
		})
	}

	return cfg
}

// Render 生成 frpc.toml 文本。
//
// 手写而不是 toml.Marshal(v1.ClientConfig)：frp 的结构体只打了 json tag，
// 没有 toml tag，通用序列化器会输出 ServerAddr 这种 Go 字段名，
// frpc 根本无法解析。手写的另一个好处是输出顺序稳定，便于人工比对。
func Render(node *store.Node, frpUser string, tunnels []*store.Tunnel) string {
	var b strings.Builder

	b.WriteString("# 由 LDFRP 面板生成，手工修改会被覆盖\n\n")
	fmt.Fprintf(&b, "serverAddr = %s\n", quote(node.IP))
	fmt.Fprintf(&b, "serverPort = %d\n", node.BindPort)

	if frpUser != "" {
		fmt.Fprintf(&b, "user = %s\n", quote(frpUser))
	}

	if node.FrpToken != "" {
		b.WriteString("auth.method = \"token\"\n")
		fmt.Fprintf(&b, "auth.token = %s\n", quote(node.FrpToken))
	}

	b.WriteString("transport.tcpMux = true\n")
	b.WriteString("loginFailExit = false\n")
	b.WriteString("log.level = \"info\"\n")

	for _, t := range tunnels {
		b.WriteString("\n[[proxies]]\n")
		fmt.Fprintf(&b, "name = %s\n", quote(t.Name))
		fmt.Fprintf(&b, "type = %s\n", quote(t.Type))
		fmt.Fprintf(&b, "localIP = %s\n", quote(t.LocalIP))
		fmt.Fprintf(&b, "localPort = %d\n", t.LocalPort)

		switch t.Type {
		case store.TypeTCP, store.TypeUDP:
			if t.RemotePort != nil {
				fmt.Fprintf(&b, "remotePort = %d\n", *t.RemotePort)
			}
		case store.TypeHTTP:
			if t.Domain != nil && *t.Domain != "" {
				fmt.Fprintf(&b, "customDomains = [%s]\n", quote(*t.Domain))
			}

			// 路径路由与 Host 重写只有 http 支持
			if t.Locations != nil && *t.Locations != "" {
				fmt.Fprintf(&b, "locations = [%s]\n", quote(*t.Locations))
			}

			if t.HostHeader != nil && *t.HostHeader != "" {
				fmt.Fprintf(&b, "hostHeaderRewrite = %s\n", quote(*t.HostHeader))
			}
		case store.TypeHTTPS:
			if t.Domain != nil && *t.Domain != "" {
				fmt.Fprintf(&b, "customDomains = [%s]\n", quote(*t.Domain))
			}

			// 注意：HTTPSProxyConfig 没有 Locations / HostHeaderRewrite 字段，
			// frps 对 https 只做 SNI 直通，看不到路径与请求头
		}

		if t.UseEncryption {
			b.WriteString("transport.useEncryption = true\n")
		}

		if t.UseCompression {
			b.WriteString("transport.useCompression = true\n")
		}
	}

	return b.String()
}

// buildProxy 把一条隧道翻译成 frp 的代理配置结构体。
func buildProxy(t *store.Tunnel) v1.ProxyConfigurer {
	base := v1.ProxyBaseConfig{
		Name: t.Name,
		Type: t.Type,
		ProxyBackend: v1.ProxyBackend{
			LocalIP:   t.LocalIP,
			LocalPort: t.LocalPort,
		},
		Transport: v1.ProxyTransport{
			UseEncryption:  t.UseEncryption,
			UseCompression: t.UseCompression,
		},
	}

	switch t.Type {
	case store.TypeTCP:
		cfg := &v1.TCPProxyConfig{ProxyBaseConfig: base}

		if t.RemotePort != nil {
			cfg.RemotePort = *t.RemotePort
		}

		return cfg

	case store.TypeUDP:
		cfg := &v1.UDPProxyConfig{ProxyBaseConfig: base}

		if t.RemotePort != nil {
			cfg.RemotePort = *t.RemotePort
		}

		return cfg

	case store.TypeHTTP:
		cfg := &v1.HTTPProxyConfig{ProxyBaseConfig: base}

		if t.Domain != nil {
			cfg.CustomDomains = []string{*t.Domain}
		}

		if t.Locations != nil && *t.Locations != "" {
			cfg.Locations = []string{*t.Locations}
		}

		if t.HostHeader != nil {
			cfg.HostHeaderRewrite = *t.HostHeader
		}

		return cfg

	case store.TypeHTTPS:
		cfg := &v1.HTTPSProxyConfig{ProxyBaseConfig: base}

		if t.Domain != nil {
			cfg.CustomDomains = []string{*t.Domain}
		}

		return cfg
	}

	return nil
}

// quote 输出 TOML 基本字符串。
func quote(v string) string {
	return strconv.Quote(v)
}
