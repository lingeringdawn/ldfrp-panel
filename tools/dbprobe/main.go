// 开发用的数据库工具：查看内容或执行一条 SQL。
package main

import (
	"context"
	"strings"
	"flag"
	"fmt"
	"os"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

func main() {
	exec := flag.String("exec", "", "执行一条 SQL")
	query := flag.String("query", "", "执行一条查询并打印结果")
	flag.Parse()

	if flag.NArg() < 1 {
		fmt.Println("用法: dbprobe [-exec SQL] <db 路径>")
		return
	}

	db, err := store.Open(flag.Arg(0))
	if err != nil {
		fmt.Println("打开失败:", err)
		return
	}
	defer db.Close()

	ctx := context.Background()

	if *query != "" {
		rows, err := db.QueryContext(ctx, *query)
		if err != nil {
			fmt.Println("查询失败:", err)
			return
		}
		defer rows.Close()

		cols, _ := rows.Columns()
		fmt.Println(strings.Join(cols, " | "))

		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				break
			}
			parts := make([]string, len(cols))
			for i, v := range vals {
				switch t := v.(type) {
				case []byte:
					parts[i] = string(t)
				case nil:
					parts[i] = "NULL"
				default:
					parts[i] = fmt.Sprint(t)
				}
			}
			fmt.Println(strings.Join(parts, " | "))
		}

		return
	}

	if *exec != "" {
		res, err := db.ExecContext(ctx, *exec)
		if err != nil {
			fmt.Println("执行失败:", err)
			return
		}

		n, _ := res.RowsAffected()
		fmt.Printf("影响行数: %d\n", n)

		return
	}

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
		fmt.Printf("  %-12s group=%-10s status=%-8s used=%d/%d MB\n",
			u.Username, u.GroupName, u.Status, u.TrafficUsedMB, u.TrafficLimitMB)
	}

	_ = os.Stdout
}
