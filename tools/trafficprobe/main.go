// 验证「启动 frps → 读 dashboard → 拿到流量」这条链路。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/frps"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx := context.Background()

	mgr := frps.New(ctx, log)
	defer mgr.Stop()

	node := &store.Node{
		Name:          "probe",
		IP:            "127.0.0.1",
		BindPort:      17770,
		VhostHTTPPort: 17870,
		AllowPorts:    "30000-39999",
		Enabled:       true,
	}

	if err := mgr.Start(ctx, node); err != nil {
		fmt.Println("启动 frps 失败:", err)
		return
	}

	time.Sleep(2 * time.Second)

	addr, user, pass := mgr.DashboardURL()
	fmt.Printf("dashboard: %s (user=%s, pass=%d 字符)\n", addr, user, len(pass))

	stats, err := mgr.CollectTraffic(ctx)
	if err != nil {
		fmt.Println("采集失败:", err)
		return
	}

	fmt.Printf("采集成功，代理数 %d\n", len(stats))

	for _, s := range stats {
		fmt.Printf("  %s user=%s in=%d out=%d\n", s.Name, s.User, s.TodayTrafficIn, s.TodayTrafficOut)
	}
}
