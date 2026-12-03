package node

import (
	"context"
	"fmt"
	"log/slog"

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
	mgr *frps.Manager
	ent *entry

	// applied 是当前生效的配置版本，用来跳过重复应用
	applied int
	spec    *Spec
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

	if err := r.ent.start(ctx, r.mgr, cert, spec, log); err != nil {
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
