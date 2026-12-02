// Package gateway 是统一入口：监听 80/443，终止 TLS，按域名分流。
//
// 面板和节点共用这套逻辑，区别只在「有没有控制台」：
//
//	面板进程  面板域名 → 控制台 handler，其余 → 本机 frps
//	节点进程  全部 → 本机 frps（节点没有控制台）
//
// 入口抽出来的好处是节点的行为和面板完全一致：
// 不管这个 frps 跑在哪台机器，用户访问体验都一样。
package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Options 是创建入口的参数。
type Options struct {
	// HTTPAddr / HTTPSAddr 是对外监听地址，留空表示不启用该入口。
	HTTPAddr  string
	HTTPSAddr string

	// TLSConfig 非空时 HTTPS 入口才启用。
	TLSConfig *tls.Config

	// FRPSTarget 是本机 frps 的 vhostHTTP 地址，例如 127.0.0.1:18080。
	FRPSTarget string

	// PanelHost 是面板自己的域名。为空表示这是纯节点进程。
	PanelHost string

	// PanelHandler 是控制台处理器。为空表示这是纯节点进程。
	PanelHandler http.Handler

	// Lookup 判断某个域名是不是已知的隧道域名。
	//
	// 面板会传入一个查数据库的实现，未命中的请求直接 404，
	// 不必把无效流量转给 frps；节点没有数据库，传 nil 表示全部转发，
	// 由 frps 自己返回 404。
	Lookup func(ctx context.Context, host string) bool

	// ACMEHTTP 处理 80 端口上的 ACME 校验，可空。
	ACMEHTTP http.Handler

	Log *slog.Logger
}

// Gateway 是统一的 HTTP/HTTPS 入口。
type Gateway struct {
	opts Options
	log  *slog.Logger

	proxy *httputil.ReverseProxy
}

// New 创建入口。
func New(opts Options) (*Gateway, error) {
	if opts.FRPSTarget == "" {
		return nil, errors.New("必须指定 frps 的 vhostHTTP 地址")
	}

	target, err := url.Parse("http://" + opts.FRPSTarget)
	if err != nil {
		return nil, err
	}

	log := opts.Log
	if log == nil {
		log = slog.Default()
	}

	g := &Gateway{opts: opts, log: log}

	// 反代到本机 frps：只做一次，避免每个请求重建
	g.proxy = httputil.NewSingleHostReverseProxy(target)

	original := g.proxy.Director

	g.proxy.Director = func(r *http.Request) {
		// 保留原始 Host：frps 靠它选隧道，改写就全乱了
		host := r.Host

		original(r)
		r.Host = host
	}

	g.proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Warn("转发到 frps 失败", "host", r.Host, "err", err)
		http.Error(w, "隧道暂时不可用", http.StatusBadGateway)
	}

	return g, nil
}

// Start 启动入口，阻塞直到 ctx 结束。
func (g *Gateway) Start(ctx context.Context) error {
	type entry struct {
		name string
		addr string
		h    http.Handler
		tls  bool
	}

	var entries []entry

	if g.opts.HTTPAddr != "" {
		entries = append(entries, entry{"HTTP", g.opts.HTTPAddr, g.httpHandler(), false})
	}

	if g.opts.HTTPSAddr != "" {
		if g.opts.TLSConfig == nil {
			g.log.Warn("未配置证书，HTTPS 入口不启用", "addr", g.opts.HTTPSAddr)
		} else {
			entries = append(entries, entry{"HTTPS", g.opts.HTTPSAddr, g.httpsHandler(), true})
		}
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		servers []*http.Server
		started int
	)

	for _, e := range entries {
		ln, err := net.Listen("tcp", e.addr)

		if err != nil {
			// 端口被占不是致命问题：部署环境千差万别，
			// 80 被别的服务占着是常事，跳过继续起下一个
			g.log.Warn("端口监听失败，跳过该入口", "entry", e.name, "addr", e.addr, "err", err)

			continue
		}

		if e.tls {
			ln = tls.NewListener(ln, g.opts.TLSConfig)
		}

		srv := &http.Server{
			Handler:           e.h,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}

		mu.Lock()
		servers = append(servers, srv)
		started++
		mu.Unlock()

		g.log.Info("入口已就绪", "entry", e.name, "addr", ln.Addr().String())

		wg.Add(1)

		go func(srv *http.Server, ln net.Listener) {
			defer wg.Done()

			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				g.log.Error("入口异常退出", "err", err)
			}
		}(srv, ln)
	}

	if started == 0 {
		return errors.New("没有任何入口启动成功：请检查端口占用，或用 --http / --https 换端口")
	}

	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, srv := range servers {
		_ = srv.Shutdown(shutdownCtx)
	}

	wg.Wait()

	return nil
}

// httpHandler 是 80 端口的处理器。
func (g *Gateway) httpHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := normalizeHost(r.Host)

		// ACME 校验必须原样放行，不能被重定向打断
		if strings.HasPrefix(r.URL.Path, "/.well-known/acme-challenge/") {
			if g.opts.ACMEHTTP != nil {
				g.opts.ACMEHTTP.ServeHTTP(w, r)

				return
			}

			http.NotFound(w, r)

			return
		}

		// 隧道域名直接反代：用户的后端可能根本不支持 TLS，
		// 强制跳 HTTPS 会把本来能用的服务打挂
		if !g.isPanelHost(host) {
			g.serveTunnel(w, r, host)

			return
		}

		// 面板域名：有 HTTPS 就跳过去，避免密码走明文
		if g.opts.HTTPSAddr != "" && g.opts.TLSConfig != nil {
			http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusMovedPermanently)

			return
		}

		g.opts.PanelHandler.ServeHTTP(w, r)
	})
}

// httpsHandler 是 443 端口的处理器。
func (g *Gateway) httpsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := normalizeHost(r.Host)

		if g.opts.PanelHandler != nil && (g.isPanelHost(host) || host == "") {
			g.opts.PanelHandler.ServeHTTP(w, r)

			return
		}

		g.serveTunnel(w, r, host)
	})
}

// serveTunnel 把请求转给本机 frps。
func (g *Gateway) serveTunnel(w http.ResponseWriter, r *http.Request, host string) {
	// 面板有数据库时可以提前拒绝未知域名，避免无效流量打到 frps；
	// 节点没有数据库，交给 frps 自己判断
	if g.opts.Lookup != nil && !g.opts.Lookup(r.Context(), host) {
		http.Error(w, "没有找到对应的隧道", http.StatusNotFound)

		return
	}

	g.proxy.ServeHTTP(w, r)
}

// isPanelHost 判断请求是不是发给面板自己的。
func (g *Gateway) isPanelHost(host string) bool {
	if g.opts.PanelHandler == nil {
		return false
	}

	if g.opts.PanelHost == "" {
		// 没配域名时把一切都当控制台
		return true
	}

	return host == g.opts.PanelHost
}

// normalizeHost 去掉端口并转小写。
func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))

	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}

	return strings.TrimSuffix(host, ".")
}
