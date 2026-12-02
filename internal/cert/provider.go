package cert

import (
	"crypto/tls"
	"fmt"
	"net"
	"strings"
)

// Mode 是证书获取方式。
type Mode string

const (
	// ModeSelf 用本地 CA 动态签发，零外部依赖。
	ModeSelf Mode = "self"
	// ModeACME 每个域名单独走 ACME HTTP-01，需要域名与 80 端口。
	ModeACME Mode = "acme"
	// ModeManual 由部署者提供证书文件。
	ModeManual Mode = "manual"
)

// Provider 把不同来源的证书统一成 tls.Config。
type Provider struct {
	mode  Mode
	local *LocalCA

	// acme 非空时优先使用它；自签作为兜底
	acme *tls.Config

	// hosts 是面板自己的域名，SNI 匹配不到时用它兜底
	hosts []string

	// manualCert / manualKey 是手工证书文件路径
	manualCert string
	manualKey  string
}

// Options 是创建 Provider 的参数。
type Options struct {
	Mode Mode

	// CertDir 存放本地 CA 与手工证书
	CertDir string

	// Hosts 是面板的全部访问域名
	Hosts []string

	// ACMEConfig 由 acme 包构造；Mode 为 acme 时必填
	ACMEConfig *tls.Config

	// ManualCert / ManualKey 是手工证书文件路径
	ManualCert string
	ManualKey  string
}

// New 按模式创建证书提供者。
func New(opts Options) (*Provider, error) {
	p := &Provider{
		mode:  opts.Mode,
		hosts: normalizeHosts(opts.Hosts),
	}

	if p.mode == "" {
		p.mode = ModeSelf
	}

	switch p.mode {
	case ModeSelf:
		ca, err := LoadOrCreateCA(opts.CertDir)
		if err != nil {
			return nil, err
		}

		p.local = ca

		return p, nil

	case ModeACME:
		if opts.ACMEConfig == nil {
			return nil, fmt.Errorf("ACME 模式需要证书配置")
		}

		// 同时准备本地 CA：ACME 签不出来时至少还能加密
		ca, err := LoadOrCreateCA(opts.CertDir)
		if err != nil {
			return nil, err
		}

		p.local = ca
		p.acme = opts.ACMEConfig

		return p, nil

	case ModeManual:
		if opts.ManualCert == "" || opts.ManualKey == "" {
			return nil, fmt.Errorf("手工证书模式需要同时提供证书与私钥")
		}

		if _, err := tls.LoadX509KeyPair(opts.ManualCert, opts.ManualKey); err != nil {
			return nil, fmt.Errorf("加载手工证书失败：%w", err)
		}

		p.manualCert = opts.ManualCert
		p.manualKey = opts.ManualKey

		return p, nil
	}

	return nil, fmt.Errorf("未知的证书模式：%s", p.mode)
}

// TLSConfig 返回可直接用于 http.Server 的配置。
func (p *Provider) TLSConfig() *tls.Config {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		// TLS-ALPN-01 校验需要这个协议标识
		NextProtos: []string{"h2", "http/1.1"},
	}

	switch p.mode {
	case ModeManual:
		cfg.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			pair, err := tls.LoadX509KeyPair(p.manualCert, p.manualKey)
			if err != nil {
				return nil, fmt.Errorf("重新加载手工证书失败：%w", err)
			}

			return &pair, nil
		}
	case ModeACME:
		// 先把请求交给 ACME；它签不出来（比如 DNS 未生效）
		// 时退回本地 CA，至少保证连接是加密的
		base := p.acme.GetCertificate

		cfg.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if base != nil {
				if cert, err := base(hello); err == nil {
					return cert, nil
				}
			}

			return p.selfSigned(hello)
		}

		cfg.NextProtos = append(cfg.NextProtos, p.acme.NextProtos...)
	default:
		cfg.GetCertificate = p.selfSigned
	}

	return cfg
}


// selfSigned 用本地 CA 为握手里的域名现场签一张。
func (p *Provider) selfSigned(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if p.local == nil {
		return nil, fmt.Errorf("本地 CA 未初始化")
	}

	host := strings.ToLower(strings.TrimSpace(hello.ServerName))

	if host == "" {
		// 直接用 IP 访问时没有 SNI，退到连接地址
		if hello.Conn != nil {
			if addr, ok := hello.Conn.LocalAddr().(*net.TCPAddr); ok {
				host = addr.IP.String()
			}
		}
	}

	if host == "" {
		host = "localhost"
	}

	// 把面板自己的域名一并放进 SAN，
	// 这样用同一个 IP、不同域名访问都不会报错
	hosts := []string{host}

	for _, h := range p.hosts {
		if h != host {
			hosts = append(hosts, h)
		}
	}

	return p.local.Sign(hosts)
}

// Mode 返回当前模式。
func (p *Provider) Mode() Mode { return p.mode }

// LocalCA 返回本地 CA，手工模式之外都可能用到。
func (p *Provider) LocalCA() *LocalCA { return p.local }

// normalizeHosts 统一域名格式。
func normalizeHosts(in []string) []string {
	out := make([]string, 0, len(in))

	for _, h := range in {
		h = strings.ToLower(strings.TrimSpace(h))
		h = strings.TrimSuffix(h, ".")

		if h != "" {
			out = append(out, h)
		}
	}

	return out
}
