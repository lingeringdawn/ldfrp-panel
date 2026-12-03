package cert

import (
	"crypto/tls"
	"fmt"
	"strings"
)

// 控制台自己 HTTPS 的证书来源。
//
// 只有两种：ACME 自动签发，或部署者提供的证书文件。
//
// 这里曾经有一个「本地 CA 自签」模式作为兜底，现在去掉了：自签证书
// 浏览器不认，任何人访问都要先装一张根证书。对隧道域名来说那是硬伤
// ——给别人的地址不能要求对方装东西。面板自己同样适用这个原则，
// 所以没配域名时就诚实地跑 HTTP，而不是给一个会报警的 HTTPS。

// Mode 是证书获取方式。
type Mode string

const (
	// ModeACME 每个域名单独走 ACME HTTP-01，需要域名与 80 端口。
	ModeACME Mode = "acme"
	// ModeManual 由部署者提供证书文件。
	ModeManual Mode = "manual"
)

// Provider 把不同来源的证书统一成 tls.Config。
type Provider struct {
	mode Mode

	// acme 由 acme 包构造
	acme *tls.Config

	// manualCert / manualKey 是手工证书文件路径
	manualCert string
	manualKey  string
}

// Options 是创建 Provider 的参数。
type Options struct {
	Mode Mode

	// CertDir 存放 ACME 缓存的证书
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
	p := &Provider{mode: opts.Mode}

	switch p.mode {
	case ModeACME:
		if opts.ACMEConfig == nil {
			return nil, fmt.Errorf("ACME 模式需要证书配置")
		}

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
		cfg.GetCertificate = p.acme.GetCertificate
		cfg.NextProtos = append(cfg.NextProtos, p.acme.NextProtos...)
	}

	return cfg
}

// Mode 返回当前模式。
func (p *Provider) Mode() Mode { return p.mode }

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
