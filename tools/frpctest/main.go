// 一个临时的 frpc 测试客户端。
//
// 用来验证「节点入口 → frps → frpc → 后端」这条链路是否真的通，
// 不参与发布。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/fatedier/frp/client"
	frpconfig "github.com/fatedier/frp/pkg/config"
	"github.com/fatedier/frp/pkg/config/source"
	"github.com/fatedier/frp/pkg/policy/security"
)

func main() {
	cfgPath := flag.String("config", "frpc.toml", "frpc 配置路径")
	flag.Parse()

	// frp 0.72 起 Service 只吃「配置来源聚合器」。代理列表要先用
	// ReplaceAll 塞进内存源，再包进聚合器——直接把文件路径给它，
	// Load 出来会是空的（表现为「登录成功但 0 条代理」）。
	result, err := frpconfig.LoadClientConfigResult(*cfgPath, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败：", err)
		os.Exit(1)
	}

	cfgSource := source.NewConfigSource()

	if err := cfgSource.ReplaceAll(result.Proxies, result.Visitors); err != nil {
		fmt.Fprintln(os.Stderr, "装载代理失败：", err)
		os.Exit(1)
	}

	aggregator := source.NewAggregator(cfgSource)

	svc, err := client.NewService(client.ServiceOptions{
		Common:                 result.Common,
		ConfigSourceAggregator: aggregator,
		UnsafeFeatures:         security.NewUnsafeFeatures(nil),
		ConfigFilePath:         *cfgPath,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "创建服务失败：", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("frpc 已启动：%s:%d，代理 %d 条，访问者 %d 条\n",
		result.Common.ServerAddr, result.Common.ServerPort, len(result.Proxies), len(result.Visitors))

	if err := svc.Run(ctx); err != nil && err != context.Canceled {
		fmt.Fprintln(os.Stderr, "运行失败：", err)
		os.Exit(1)
	}
}
