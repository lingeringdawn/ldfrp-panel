// 一次性的数据库查看工具，仅开发时使用。
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: dbprobe <db 路径>")
		return
	}

	db, err := store.Open(os.Args[1])
	if err != nil {
		fmt.Println("打开失败:", err)
		return
	}
	defer db.Close()

	ctx := context.Background()

	groups, err := store.NewGroups(db).List(ctx)
	if err != nil {
		fmt.Println("查询用户组失败:", err)
		return
	}

	fmt.Println("用户组:")
	for _, g := range groups {
		fmt.Printf("  %-12s tunnel=%d device=%d traffic=%d level=%d admin=%v\n",
			g.Name, g.TunnelLimit, g.DeviceLimit, g.TrafficLimitMB, g.Level, g.IsAdmin)
	}

	users, err := store.NewUsers(db).List(ctx)
	if err != nil {
		fmt.Println("查询用户失败:", err)
		return
	}

	fmt.Println("用户:")
	for _, u := range users {
		fmt.Printf("  %-12s group=%-10s status=%s\n", u.Username, u.GroupName, u.Status)
	}
}
