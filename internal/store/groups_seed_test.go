package store

import (
	"context"
	"path/filepath"
	"testing"
)

// 首次启动会写入两个内置组。这条 SQL 是硬编码的，
// 列数或值数对不上会让面板起不来——必须真跑一次。
func TestEnsureDefaultGroups(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "g.db"))
	if err != nil {
		t.Fatalf("建库失败：%v", err)
	}
	defer func() { _ = db.Close() }()

	if err := NewGroups(db).EnsureDefaults(context.Background()); err != nil {
		t.Fatalf("初始化内置组失败：%v", err)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM groups`).Scan(&n); err != nil {
		t.Fatalf("读组失败：%v", err)
	}

	if n < 2 {
		t.Errorf("应有 admin 和 default 两个组，实际 %d 个", n)
	}

	// 重复执行不应报错，也不应重复插入
	if err := NewGroups(db).EnsureDefaults(context.Background()); err != nil {
		t.Fatalf("重复初始化失败：%v", err)
	}
}
