package node

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"

	"github.com/lingeringdawn/ldfrp-panel/internal/frps"
	"github.com/lingeringdawn/ldfrp-panel/internal/gateway"
)

// entry 是节点的 80/443 入口。
//
// 节点不只是一个 frps：它还要给用户提供干净的 URL 和 HTTPS。
// 入口负责终止 TLS 并按域名把请求转到本机 frps 的 vhost 端口，
// 所以 frps 的 vhost 只监听 127.0.0.1，不暴露在公网。
type entry struct {
	mu  sync.Mutex
	gw  *gateway.Gateway
	tls *Certificate
}

// 入口的监听地址。
//
// 默认 80/443，与「用户访问不带端口」的目标一致。
// 绑不上（非 root、端口被占）时不影响 TCP/UDP 隧道。
const (
	defaultHTTPAddr  = ":80"
	defaultHTTPSAddr = ":443"
)

// startEntry 按当前 frps 配置与证书启动（或重启）入口。
//
// 每次配置或证书变化都会重建：入口依赖 frps 的 vhost 端口，
// 端口一变旧的 gateway 就失效了。
func (e *entry) start(ctx context.Context, frpsMgr *frps.Manager, cert *Certificate, log *slog.Logger) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	_, httpPort, _ := frpsMgr.Ports()

	if httpPort <= 0 {
		log.Warn("frps 没有启用 HTTP 入口，节点入口不启动")

		return nil
	}

	var tlsCfg *tls.Config

	if cert != nil {
		cfg, err := cert.TLSConfig()
		if err != nil {
			log.Warn("证书不可用，HTTPS 入口将不启动", "err", err)
		} else {
			tlsCfg = cfg
		}
	}

	gw, err := gateway.New(gateway.Options{
		HTTPAddr:   defaultHTTPAddr,
		HTTPSAddr:  defaultHTTPSAddr,
		TLSConfig:  tlsCfg,
		FRPSTarget: net.JoinHostPort("127.0.0.1", strconv.Itoa(httpPort)),
		// 节点没有数据库，全部转给 frps 由它判断域名是否存在
		Lookup: nil,
		Log:    log,
	})

	if err != nil {
		return fmt.Errorf("构造入口失败：%w", err)
	}

	e.gw = gw
	e.tls = cert

	// 入口在自己的 goroutine 里跑，绑定失败只是记日志
	go func() {
		if err := gw.Start(ctx); err != nil {
			log.Warn("入口已停止", "err", err)
		}
	}()

	return nil
}
