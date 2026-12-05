package web

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// openTestDB 建一个临时库，目录自己管。
//
// t.TempDir() 的清理过于严格：Windows 上 SQLite 关闭后句柄会被内核短暂
// 持有，并行跑测试时经常报「The directory is not empty」并把测试判失败。
func openTestDB(t *testing.T) *store.DB {
	t.Helper()

	dir, err := os.MkdirTemp("", "ldfrp-web-")
	if err != nil {
		t.Fatalf("建临时目录失败：%v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("打开数据库失败：%v", err)
	}

	t.Cleanup(func() { _ = db.Close() })

	return db
}
