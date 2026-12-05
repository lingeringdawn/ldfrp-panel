package node

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"github.com/lingeringdawn/ldfrp-panel/internal/frps"
)

// Runtime 是节点侧真正干活的部件：frps 加 80/443 入口。
//
// 抽出来是因为它有两种用法：
//
//	独立部署  node.Run 在拿到控制台下发的配置后调用它
//	同机部署  面板自己调用它，跳过令牌、注册、心跳这些跨网络环节
//
// 两种情况下跑的是同一份代码，区别只在「配置从哪来」：
// 独立的从控制台下发，同机的直接从数据库取。
type Runtime struct {
	// 本机节点兼做面板的反向代理时用到
	panelHost    string
	panelHandler http.Handler

	// 面板申请证书时，80 端口上的 ACME 校验也要由入口代答：
	// 面板自己在 8443 上，够不到 80。
	acmeHTTP http.Handler

	mgr *frps.Manager
	ent *entry

	// applied 是当前生效的配置版本，用来跳过重复应用
	applied int
	spec    *Spec

	// liveHTTP / liveHTTPS 是入口实际绑定成功的端口，0 表示没起来
	liveHTTP  int
	liveHTTPS int

	// 入口顺带转发面板时，配置变化要能重建
	mu sync.Mutex
}

// NewRuntime 创建一个运行时。ctx 决定它的生命周期。
func NewRuntime(ctx context.Context, log *slog.Logger) *Runtime {
	return &Runtime{
		mgr: frps.New(ctx, log),
		ent: &entry{},
	}
}

// Apply 按配置启动或重启 frps 与入口。
//
// 已经应用过的版本直接返回：心跳每 30 秒一次，重复 apply 会白白
// 重启 frps，把正在连着的客户端全踢掉。
// SetPanel 让本机节点的入口顺带把面板自己的域名转发给面板。
//
// 面板和节点在同一台机器上时会抢 80 / 443：入口要占，控制台也想占。
// 让入口兼任反向代理就只有一个进程碰这两个端口——Host 是面板域名时
// 转给面板，其余照旧转给 frps。
//
// handler 为 nil 时退回纯节点行为（全部转给 frps）。
func (r *Runtime) SetPanel(host string, handler http.Handler) {
	r.mu.Lock()
	r.panelHost = host
	r.panelHandler = handler
	r.mu.Unlock()
}

// SetACMEHandler 让入口代答面板的 ACME HTTP-01 校验。
//
// 面板监听的不是 80 端口，证书校验的请求会先到入口；不接这一段的话，
// 面板配了域名也申请不到证书，只能报 no viable challenge type found。
func (r *Runtime) SetACMEHandler(h http.Handler) {
	r.mu.Lock()
	r.acmeHTTP = h
	r.mu.Unlock()
}

func (r *Runtime) Apply(ctx context.Context, spec *Spec, cert *Certificate, log *slog.Logger) error {
	if spec == nil {
		return fmt.Errorf("没有可用的配置")
	}

	if r.spec != nil && r.spec.Version == spec.Version {
		return nil
	}

	// 先停入口再停 frps：入口反代到 frps 的 vhost，
	// 反过来会让最后几个请求打到已经关掉的端口上。
	r.ent.stop()

	if err := applySpec(ctx, r.mgr, spec, log); err != nil {
		return err
	}

	r.mu.Lock()
	ph, phandler, ach := r.panelHost, r.panelHandler, r.acmeHTTP
	r.mu.Unlock()

	if err := r.ent.start(ctx, r.mgr, cert, spec, ph, phandler, ach, func(live map[string]int) {
		r.mu.Lock()
		r.liveHTTP = live["HTTP"]
		r.liveHTTPS = live["HTTPS"]
		r.mu.Unlock()
	}, log); err != nil {
		return err
	}

	r.spec = spec
	r.applied = spec.Version

	return nil
}

// Stop 释放端口。
func (r *Runtime) Stop() {
	r.ent.stop()
	r.mgr.Stop()
}

// Started 报告 frps 是否已经跑起来。
func (r *Runtime) Started() bool {
	return r.spec != nil
}

// AppliedVersion 返回当前生效的配置版本。
func (r *Runtime) AppliedVersion() int {
	return r.applied
}

// Ports 返回实际监听的 HTTP / HTTPS vhost 端口。
func (r *Runtime) Ports() (bindPort, httpPort, httpsPort int) {
	return r.mgr.Ports()
}

// Manager 暴露 frps 管理器给需要读取运行状态的调用方。
func (r *Runtime) Manager() *frps.Manager {
	return r.mgr
}

// LivePorts 返回入口实际绑定成功的端口，0 表示没起来。
//
// 控制台靠它判断这台节点能跑哪几种隧道：配置里写了 80 不等于 80 真的
// 绑上了，80 被别的服务占着是常事。
func (r *Runtime) LivePorts() (httpPort, httpsPort int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.liveHTTP, r.liveHTTPS
}

// SetPluginAddr 指定 frps 登录校验的回调地址。
//
// 面板在启动本机节点之前调用；节点独立运行时没有面板可问，不设置。
func (r *Runtime) SetPluginAddr(addr string) {
	r.mgr.SetPluginAddr(addr)
}
