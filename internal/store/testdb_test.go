package store

import (
	"os"
	"path/filepath"
	"testing"
)

// openTestDB 建一个临时库。
//
// 不用 t.TempDir()：它的清理是严格的，删不掉就直接把测试判失败。而
// Windows 上 SQLite 关闭后句柄还会被内核短暂持有，并行跑测试时经常
// 撞上「The directory is not empty」。这里自己管目录，清理失败就忽略
// ——临时目录本来会被系统回收。
func openTestDB(t *testing.T) *DB {
	t.Helper()

	dir, err := os.MkdirTemp("", "ldfrp-store-")
	if err != nil {
		t.Fatalf("建临时目录失败：%v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("打开数据库失败：%v", err)
	}

	t.Cleanup(func() { _ = db.Close() })

	return db
}
