package node

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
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

	// cancel 用来停掉当前 gateway。
	// gateway.Start 是阻塞的，靠 context 取消来释放它占的端口。
	cancel context.CancelFunc
}

// 入口的监听地址。
//
// addrOf 把配置里的端口转成监听地址。
//
// 0 和负数都表示「不监听」：入口占哪个端口是用户配的，没配就不占，
// 不能替他去占一个默认端口——那正是和别的服务抢端口的来源。
func addrOf(port int) string {
	if port <= 0 {
		return ""
	}

	return fmt.Sprintf(":%d", port)
}

// startEntry 按当前 frps 配置与证书启动（或重启）入口。
//
// 每次配置或证书变化都会重建：入口依赖 frps 的 vhost 端口，
// 端口一变旧的 gateway 就失效了。
// stop 关闭入口，释放它占用的端口。
//
// 必须能在 frps 重启前调用：节点改端口时可能出现「入口占着 443、
// 而新的 frps 配置也要绑 443」的冲突，不先关入口 frps 就起不来。
func (e *entry) stop() {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}

	e.gw = nil
}

func (e *entry) start(ctx context.Context, frpsMgr *frps.Manager, cert *Certificate, spec *Spec,
	panelHost string, panelHandler http.Handler, acmeHandler http.Handler,
	onListening func(map[string]int), log *slog.Logger) error {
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

	httpAddr := ""
	httpsAddr := ""

	if spec != nil {
		httpAddr = addrOf(spec.EntryHTTPPort)
		httpsAddr = addrOf(spec.EntryHTTPSPort)
	}

	gw, err := gateway.New(gateway.Options{
		HTTPAddr:   httpAddr,
		HTTPSAddr:  httpsAddr,
		TLSConfig:  tlsCfg,
		FRPSTarget: net.JoinHostPort("127.0.0.1", strconv.Itoa(httpPort)),
		// 节点没有数据库，全部转给 frps 由它判断域名是否存在
		Lookup: nil,
		Log:    log,

		// 面板和节点同机时，由入口兼任反向代理：
		// Host 是面板域名就转给面板，其余照旧转给 frps。
		// 这样 80 / 443 只有一个进程在占。
		PanelHost:    panelHost,
		PanelHandler: panelHandler,
		ACMEHTTP:     acmeHandler,
		OnListening:  onListening,
	})

	if err != nil {
		return fmt.Errorf("构造入口失败：%w", err)
	}

	e.gw = gw
	e.tls = cert

	// 每次重建都换一个新 context：旧的要能独立取消，
	// 否则改端口时旧 gateway 还占着端口
	runCtx, cancel := context.WithCancel(ctx)
	e.cancel = cancel

	// 入口在自己的 goroutine 里跑，绑定失败只是记日志
	go func() {
		if err := gw.Start(runCtx); err != nil {
			log.Warn("入口已停止", "err", err)
		}
	}()

	return nil
}
