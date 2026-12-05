package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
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

		// 端口是系统分配的话，记下来供下次重启复用。
		// 换端口等于每次都让用户去翻日志找新地址。
		if s.cfg.Listen == ":0" && s.settings != nil {
			if port := addrPort(ln.Addr().String()); port != "" {
				if err := s.settings.Set(context.Background(), "panel.listen", ":"+port); err != nil {
					s.log.Warn("记录监听端口失败", "err", err)
				}
			}
		}

		if useTLS {
			// 不直接用 tls.NewListener：443 上还有 HTTPS 隧道要走
			// 透传，必须按 SNI 把连接分开
			ln = &sniDispatch{
				Listener:    ln,
				tlsCfg:      s.tlsCfg,
				passthrough: s.passthroughTarget,
				log:         s.log,
			}
		}

		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}

		wg.Add(1)

		go func() {
			defer wg.Done()

			scheme := "http"
			if useTLS {
				scheme = "https"
			}

			attrs := []any{
				"addr", ln.Addr().String(),
				"tls", useTLS,
				"domain", s.cfg.Domain,
			}

			// 直接把可访问的地址写出来：随机端口时这是唯一的入口说明，
			// 降级成明文时也要让人看明白该用 http 还是 https。
			if host := s.cfg.Domain; host != "" {
				attrs = append(attrs, "打开", scheme+"://"+host+addrPortSuffix(ln.Addr().String(), scheme))
			} else if port := addrPort(ln.Addr().String()); port != "" {
				attrs = append(attrs, "打开", scheme+"://<这台机器的地址>:"+port)
			}

			s.log.Info("控制台已就绪", attrs...)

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

	// 主入口：有证书是 443，没有就是明文端口，两者都按 Host 分流
	if err := serve(s.cfg.Listen, s.tlsCfg != nil, s.entryHandler()); err != nil {
		// 没域名时默认占 80，被占的情况很常见（机器上已经有 nginx）。
		// 这时候退回系统分配，而不是让整个面板起不来——地址会打日志。
		if s.cfg.Domain != "" || s.cfg.Listen != ":80" {
			return err
		}

		s.log.Warn("80 端口被占用，改用系统分配", "err", err)

		if err := serve(":0", false, s.entryHandler()); err != nil {
			return err
		}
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

// passthroughTarget 判断某个 SNI 要不要原样透传给节点。
//
// 只有 HTTPS 隧道走这条路：它是端到端加密的，面板一旦终止 TLS，
// 那层保护就没了。
func (s *Server) passthroughTarget(sni string) (string, bool) {
	if sni == "" || s.isPanelHost(sni) {
		return "", false
	}

	backend := s.httpsTunnelBackend(sni)
	if backend == "" {
		return "", false
	}

	return backend, true
}

// httpsTunnelBackend 返回某个域名该透传到哪个地址，不需要透传时返回空。
func (s *Server) httpsTunnelBackend(host string) string {
	s.local.mu.Lock()
	n := s.local.node
	s.local.mu.Unlock()

	if n == nil || n.VhostHTTPSPort <= 0 {
		return ""
	}

	// 只有 HTTPS 隧道才透传。HTTP 隧道由面板终止 TLS 后反代，
	// 两者的 vhost 端口不同，混在一起会访问失败。
	if !s.isHTTPSTunnel(host) {
		return ""
	}

	return "127.0.0.1:" + strconv.Itoa(n.VhostHTTPSPort)
}

// addrPort 从监听地址里取出端口。
func addrPort(addr string) string {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return ""
	}

	return addr[i+1:]
}
// addrPortSuffix 返回该显示在地址里的端口后缀，标准端口省掉。
func addrPortSuffix(addr, scheme string) string {
	port := addrPort(addr)
	if port == "" {
		return ""
	}

	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		return ""
	}

	return ":" + port
}
// startInternalHandler 在回环地址上开一个端口，只服务 /api/frp/plugin。
//
// frps 与面板同进程，但它是按「外部 HTTP 插件」的协议来问的，所以要
// 真有一个能连的地址。只听 127.0.0.1，端口由系统分配。
func (s *Server) StartInternalHandler() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/frp/plugin", s.handleFrpPlugin)

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	s.internalMu.Lock()
	s.internalAddr = "http://" + ln.Addr().String()
	s.internalMu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()

	return nil
}

// InternalAddr 返回内部回调的地址，供 frps 配置插件。
func (s *Server) InternalAddr() string {
	s.internalMu.Lock()
	defer s.internalMu.Unlock()

	return s.internalAddr
}