package web

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Start 启动控制台监听。
//
// 面板只提供控制台：用户隧道的流量不经过这里，由各个节点自己的入口处理。
// 因此这里只需要一个监听端口，不需要按域名分流。
func (s *Server) Start(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.cfg.Listen,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	if s.tlsCfg != nil {
		srv.TLSConfig = s.tlsCfg
	}

	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}

	var (
		wg   sync.WaitGroup
		errc = make(chan error, 1)
	)

	wg.Add(1)

	go func() {
		defer wg.Done()

		if s.tlsCfg != nil {
			// 用 TLS 包装监听而不是 ListenAndServeTLS：
			// 我们要先拿到 listener 才能打印真实端口（:0 时尤其有用）
			ln = tls.NewListener(ln, s.tlsCfg)
		}

		s.log.Info("控制台已就绪",
			"addr", ln.Addr().String(),
			"tls", s.tlsCfg != nil,
			"domain", s.cfg.Domain,
		)

		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		_ = srv.Shutdown(shutdownCtx)
		wg.Wait()

		return nil
	}
}

// isPanelHost 判断某个域名是不是面板自己的。
//
// 证书签发需要用到：只有面板自己的域名可以无条件签发。
func (s *Server) isPanelHost(host string) bool {
	panel := normalizeRequestHost(s.cfg.Domain)

	if panel == "" {
		return true
	}

	return normalizeRequestHost(host) == panel
}

// CertDecision 判断某个域名是否允许签发证书。
//
// 面板只给自己的域名签：用户隧道跑在各节点上，证书由节点负责。
// 没有这道校验，任何人都能让面板为任意域名申请证书。
func (s *Server) CertDecision(ctx context.Context, host string) error {
	if s.isPanelHost(host) {
		return nil
	}

	return errText("该域名不属于本控制台")
}

// normalizeRequestHost 去掉端口、转小写、去掉结尾的点。
func normalizeRequestHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))

	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}

	return strings.TrimSuffix(h, ".")
}
