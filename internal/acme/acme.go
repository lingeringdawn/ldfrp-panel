// Package acme 负责按域名自动申请与续期证书。
//
// 用标准库的 golang.org/x/crypto/acme/autocert：不引入第三方证书管理库，
// 也不需要 DNS 服务商的 API——每个隧道域名单独走 HTTP-01 / TLS-ALPN-01，
// 泛解析由用户自己的 DNS 提供，证书这边不需要通配符。
package acme

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

// Manager 包装 autocert，并把「这个域名能不能签」的决策交给回调。
type Manager struct {
	inner *autocert.Manager

	// cache 是证书缓存目录
	cache string
}

// Decision 判断某个域名是否允许签发证书。
//
// 返回错误即拒绝。这个回调是安全边界：没有它，任何人都能让面板
// 为任意域名申请证书，既拖垮 ACME 配额也容易被滥用。
type Decision func(ctx context.Context, host string) error

// Options 是创建 Manager 的参数。
type Options struct {
	// CacheDir 存放已签发的证书
	CacheDir string
	// Email 是 ACME 账户邮箱，可留空
	Email string
	// Decision 决定哪些域名可以签
	Decision Decision
	// UseStaging 指向 Let's Encrypt 的测试环境，调试时用
	UseStaging bool
}

// New 创建证书管理器。
func New(opts Options) (*Manager, error) {
	if opts.CacheDir == "" {
		return nil, fmt.Errorf("证书缓存目录不能为空")
	}

	if opts.Decision == nil {
		return nil, fmt.Errorf("必须提供域名决策回调")
	}

	m := &autocert.Manager{
		Prompt: autocert.AcceptTOS,
		Cache:  autocert.DirCache(opts.CacheDir),
		Email:  strings.TrimSpace(opts.Email),
		// HostPolicy 每次握手都会调用，这里直接转发给业务回调
		HostPolicy: func(ctx context.Context, host string) error {
			return opts.Decision(ctx, normalizeHost(host))
		},
	}

	if opts.UseStaging {
		m.Client = &acme.Client{DirectoryURL: "https://acme-staging-v02.api.letsencrypt.org/directory"}
	}

	return &Manager{inner: m, cache: opts.CacheDir}, nil
}

// TLSConfig 返回带 SNI 证书解析的 TLS 配置。
//
// NextProtos 必须包含 acme.ALPNProto：TLS-ALPN-01 校验靠它，
// 否则 80 端口被 frps 占用时就没法签证书了。
func (m *Manager) TLSConfig() *tls.Config {
	cfg := m.inner.TLSConfig()
	cfg.MinVersion = tls.VersionTLS12
	cfg.NextProtos = append(cfg.NextProtos, acme.ALPNProto, "h2", "http/1.1")

	return cfg
}

// HTTPHandler 处理 80 端口上的 ACME HTTP-01 校验。
//
// 面板一般会把 80 让给 frps 的 HTTP 隧道，所以这个 handler 通常不挂；
// 只有在独立部署、80 空闲时才用得上。
func (m *Manager) HTTPHandler(fallback http.Handler) http.Handler {
	return m.inner.HTTPHandler(fallback)
}

// Preload 预热证书缓存，启动时调用一次。
//
// 只读缓存目录里已有的证书，不会主动去申请——避免启动时被
// 一堆域名拖着打 ACME 接口。
func (m *Manager) Preload(ctx context.Context) (int, error) {
	entries, err := readCacheDir(m.cache)
	if err != nil {
		return 0, err
	}

	return entries, nil
}

// normalizeHost 去掉端口、统一小写，便于比较。
func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))

	if i := strings.LastIndexByte(host, ':'); i > 0 && !strings.HasSuffix(host, "]") {
		// 只有在「冒号后全是数字」时才当作端口，避免把 IPv6 拆坏
		if isAllDigits(host[i+1:]) {
			host = host[:i]
		}
	}

	return strings.TrimSuffix(host, ".")
}

func isAllDigits(v string) bool {
	if v == "" {
		return false
	}

	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
	}

	return true
}

// 证书缓存预热用。
var preloadMu sync.Mutex

// PreloadTimeout 限制预热耗时。
const PreloadTimeout = 10 * time.Second
