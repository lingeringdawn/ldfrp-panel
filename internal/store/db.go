// Package store 提供 SQLite 连接与迁移。
//
// 只用标准库的 database/sql 加 modernc.org/sqlite（纯 Go 实现，不需要 cgo），
// 交叉编译时不会因为 CGO_ENABLED=0 而失败。
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// DB 包一层 *sql.DB，方便以后挂监控或调试钩子。
type DB struct {
	*sql.DB
}

// Open 打开数据库并执行未应用的迁移。
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("创建数据库目录失败：%w", err)
	}

	// WAL 让读写互不阻塞；busy_timeout 让并发写自动排队而不是立刻报错。
	dsn := fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)",
		path,
	)

	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败：%w", err)
	}

	// WAL 下多读一写；4 条连接足够面板这种低并发场景，
	// 再往上加收益很小，反而更容易撞上 SQLITE_BUSY。
	raw.SetMaxOpenConns(4)
	raw.SetMaxIdleConns(4)
	raw.SetConnMaxLifetime(time.Hour)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := raw.PingContext(ctx); err != nil {
		raw.Close()

		return nil, fmt.Errorf("连接数据库失败：%w", err)
	}

	db := &DB{DB: raw}

	if err := db.migrate(ctx); err != nil {
		raw.Close()

		return nil, err
	}

	return db, nil
}

// migrate 按文件名顺序执行 migrations 目录里尚未应用的脚本。
func (db *DB) migrate(ctx context.Context) error {
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		)
	`); err != nil {
		return fmt.Errorf("创建迁移表失败：%w", err)
	}

	applied := map[string]bool{}

	rows, err := db.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("读取迁移记录失败：%w", err)
	}

	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()

			return fmt.Errorf("扫描迁移记录失败：%w", err)
		}

		applied[v] = true
	}

	if err := rows.Err(); err != nil {
		rows.Close()

		return fmt.Errorf("遍历迁移记录失败：%w", err)
	}

	rows.Close()

	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("读取迁移目录失败：%w", err)
	}

	names := make([]string, 0, len(entries))

	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}

	sort.Strings(names)

	for _, name := range names {
		version := strings.TrimSuffix(name, ".sql")

		if applied[version] {
			continue
		}

		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("读取迁移 %s 失败：%w", name, err)
		}

		// 每个迁移单独一个事务：失败时整份回滚，不会留下半套表。
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("开启迁移事务失败：%w", err)
		}

		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()

			return fmt.Errorf("执行迁移 %s 失败：%w", name, err)
		}

		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			version,
			Now(),
		); err != nil {
			tx.Rollback()

			return fmt.Errorf("记录迁移 %s 失败：%w", name, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("提交迁移 %s 失败：%w", name, err)
		}
	}

	return nil
}

// Now 返回统一的时间戳格式（UTC，秒级精度）。
//
// 全库只用这一种格式，字符串比较即时间比较，不需要时区转换。
func Now() string {
	return time.Now().UTC().Format("2006-01-02 15:04:05")
}

// Today 返回 UTC 日期，用于按天聚合。
func Today() string {
	return time.Now().UTC().Format("2006-01-02")
}
