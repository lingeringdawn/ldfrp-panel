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
// 配了域名时面板是统一入口：443 收 HTTPS、80 收明文，两个端口都由这里
// 监听，再按 Host 分流——面板自己的域名进控制台，隧道域名转给本机节点。
// 没有域名时只有一个端口，全部当面板处理。
func (s *Server) Start(ctx context.Context) error {
	var (
		wg   sync.WaitGroup
		errc = make(chan error, 2)
	)

	serve := func(addr string, useTLS bool, handler http.Handler) error {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}

		if useTLS {
			ln = tls.NewListener(ln, s.tlsCfg)
		}

		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}

		wg.Add(1)

		go func() {
			defer wg.Done()

			s.log.Info("控制台已就绪",
				"addr", ln.Addr().String(),
				"tls", useTLS,
				"domain", s.cfg.Domain,
			)

			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()

		go func() {
			<-ctx.Done()

			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			_ = srv.Shutdown(shutdownCtx)
		}()

		return nil
	}

	// 443：面板与隧道共用，按 Host 分流
	if err := serve(s.cfg.Listen, s.tlsCfg != nil, s.entryHandler()); err != nil {
		return err
	}

	// 80：证书校验、到 HTTPS 的跳转，以及 HTTP 隧道
	if addr := s.cfg.HTTPListen; addr != "" {
		if err := serve(addr, false, s.plainHandler()); err != nil {
			s.log.Warn("明文端口未能监听，HTTP 隧道和证书校验可能不可用",
				"addr", addr, "err", err)
		}
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		wg.Wait()

		return nil
	}
}

// entryHandler 是 443 上的分流：面板域名给控制台，其余转给本机节点。
func (s *Server) entryHandler() http.Handler {
	panel := s.Handler()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := normalizeRequestHost(r.Host)

		if s.isPanelHost(host) || isIPHost(host) {
			panel.ServeHTTP(w, r)

			return
		}

		if s.forwardToNode(w, r, false) {
			return
		}

		http.NotFound(w, r)
	})
}

// plainHandler 是 80 上的分流：校验请求原样放行，面板域名跳 HTTPS，
// 其余按隧道流量转给本机节点。
func (s *Server) plainHandler() http.Handler {
	panel := s.Handler()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ACME 校验必须原样放行，不能被跳转打断
		if isACMEChallenge(r.URL.Path) && s.acmeHTTP != nil {
			s.acmeHTTP.ServeHTTP(w, r)

			return
		}

		host := normalizeRequestHost(r.Host)

		if s.isPanelHost(host) || isIPHost(host) {
			if s.tlsCfg != nil {
				target := "https://" + host + r.URL.RequestURI()
				http.Redirect(w, r, target, http.StatusMovedPermanently)

				return
			}

			panel.ServeHTTP(w, r)

			return
		}

		if s.forwardToNode(w, r, true) {
			return
		}

		http.NotFound(w, r)
	})
}

// isACMEChallenge 判断是不是证书校验路径。
func isACMEChallenge(path string) bool {
	return len(path) >= len("/.well-known/acme-challenge/") &&
		path[:len("/.well-known/acme-challenge/")] == "/.well-known/acme-challenge/"
}

// isIPHost 判断 Host 是不是纯 IP。用 IP 直连时没法按域名分流，一律当面板。
func isIPHost(host string) bool {
	return net.ParseIP(host) != nil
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
// 面板统一入口后，隧道域名也归它签：面板在 80 端口代答校验，
// 节点自己不对外开端口。
func (s *Server) CertDecision(ctx context.Context, host string) error {
	if s.ownsHost(host) {
		return nil
	}

	return errText("该域名不属于本控制台")
}

// ownsHost 判断某个域名是否属于这里能签发证书的范围。
func (s *Server) ownsHost(host string) bool {
	h := normalizeRequestHost(host)

	if s.isPanelHost(h) {
		return true
	}

	if s.hostSuffixes == nil {
		return false
	}

	for _, suffix := range s.hostSuffixes() {
		suffix = normalizeRequestHost(suffix)
		if suffix == "" {
			continue
		}

		// 后缀本身，以及它的任意层级子域
		if h == suffix || (len(h) > len(suffix) && h[len(h)-len(suffix)-1:] == "."+suffix) {
			return true
		}
	}

	return false
}

// normalizeRequestHost 去掉端口、转小写、去掉结尾的点。
func normalizeRequestHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))

	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}

	return strings.TrimSuffix(h, ".")
}
