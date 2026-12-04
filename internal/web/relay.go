package web

import (
	"context"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
)

// 把隧道流量转给本机节点。
//
// 面板统一占着 80 / 443 之后，本机节点就不需要再对外开端口了：它的
// frps 仍然在内部的 vhost 端口上按 Host 分流，面板只需要把不属于自己的
// 域名原样转过去。远程节点的流量不走这里——它们是独立的一套。

// forwardToNode 尝试把请求转给本机节点的 vhost 端口。
//
// 返回 false 表示当前没有可用的本机节点，调用方按 404 处理。
func (s *Server) forwardToNode(w http.ResponseWriter, r *http.Request, _ bool) bool {
	target := s.localVhostURL()
	if target == nil {
		return false
	}

	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			// Host 头必须原样保留：frps 靠它选隧道
			req.Host = r.Host
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			s.log.Warn("转发到本机节点失败", "host", r.Host, "err", err)
			http.Error(w, "隧道暂时不可用", http.StatusBadGateway)
		},
	}

	proxy.ServeHTTP(w, r)

	return true
}

// localVhostURL 返回本机节点 vhost 端口的地址。没有可用节点时返回 nil。
func (s *Server) localVhostURL() *url.URL {
	s.local.mu.Lock()
	n := s.local.node
	s.local.mu.Unlock()

	if n == nil || n.VhostHTTPPort <= 0 {
		return nil
	}

	return &url.URL{
		Scheme: "http",
		Host:   "127.0.0.1:" + strconv.Itoa(n.VhostHTTPPort),
	}
}

// HostSuffixes 配置当前的隧道域名后缀来源。
//
// 面板签证书时要判断某个域名是否归自己管：面板域名本身，加上各节点
// 配的隧道后缀。
func (s *Server) SetHostSuffixes(fn func() []string) {
	s.hostSuffixes = fn
}

// tunnelSuffixes 从数据库里取各节点配的隧道后缀。
func (s *Server) TunnelSuffixes(ctx context.Context) []string {
	if s.nodes == nil {
		return nil
	}

	list, err := s.nodes.List(ctx)
	if err != nil {
		s.log.Error("读取节点列表失败", "err", err)

		return nil
	}

	out := make([]string, 0, len(list))

	for _, n := range list {
		suffix := strings.TrimPrefix(strings.TrimPrefix(n.DomainSuffix, "*."), ".")
		if suffix != "" {
			out = append(out, suffix)
		}
	}

	return out
}

// tunnelHostExists 判断某个域名是不是某条隧道的访问地址。
//
// 透传只对真正存在的隧道开放：否则任何域名都能借这个口子摸到节点的
// 内部端口。
func (s *Server) tunnelHostExists(ctx context.Context, host string) bool {
	if s.tunnels == nil {
		return false
	}

	t, err := s.tunnels.FindByHost(ctx, host)
	if err != nil || t == nil {
		return false
	}

	return true
}