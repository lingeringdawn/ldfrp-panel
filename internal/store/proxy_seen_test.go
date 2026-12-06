package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 心跳上报过的代理才算「在跑」；上报停止后超过窗口就自动失效。
func TestProxySeen(t *testing.T) {
	dir, err := os.MkdirTemp("", "ldfrp-seen-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	db, err := Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	if err := NewGroups(db).EnsureDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	seen := NewProxySeen(db)

	// 一次成熟的写入：走 Record，和线上路径一致
	rec := NewTrafficRecorder(db)

	if _, _, err := rec.Record(ctx, 1, []ProxyTraffic{
		{Name: "d_abc.web", FrpUser: "d_abc", BytesIn: 1, BytesOut: 2},
		{Name: "d_abc.tcp", FrpUser: "d_abc", BytesIn: 3, BytesOut: 4},
	}); err != nil {
		t.Fatal(err)
	}

	live, err := seen.Running(ctx, "d_abc")
	if err != nil {
		t.Fatal(err)
	}

	if !live["d_abc.web"] || !live["d_abc.tcp"] {
		t.Errorf("两条都该算在跑：%v", live)
	}

	// 别的用户看不到
	other, err := seen.Running(ctx, "d_other")
	if err != nil {
		t.Fatal(err)
	}

	if len(other) != 0 {
		t.Errorf("别的 frp 用户不该看到这些代理：%v", other)
	}

	// 把它推到窗口之外，应该不再算在跑
	old := time.Now().UTC().Add(-10 * time.Minute).Format("2006-01-02 15:04:05")
	if _, err := db.ExecContext(ctx,
		`UPDATE proxy_seen SET seen_at = ? WHERE frp_user = 'd_abc'`, old); err != nil {
		t.Fatal(err)
	}

	live, err = seen.Running(ctx, "d_abc")
	if err != nil {
		t.Fatal(err)
	}

	if len(live) != 0 {
		t.Errorf("超过窗口不该算在跑：%v", live)
	}

	// 清理：先把它推到保留期之外（1 天），否则刚才是「10 分钟前」，
	// 本来就该留着
	past := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02 15:04:05")
	if _, err := db.ExecContext(ctx,
		`UPDATE proxy_seen SET seen_at = ? WHERE frp_user = 'd_abc'`, past); err != nil {
		t.Fatal(err)
	}

	if err := seen.Cleanup(ctx, 1); err != nil {
		t.Fatal(err)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM proxy_seen`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	if n != 0 {
		t.Errorf("过期记录应被清掉，还剩 %d 条", n)
	}
}

// 上报列表里没有这个代理，就不该冒出「在跑」的记录。
func TestProxySeenIgnoresEmptyNames(t *testing.T) {
	dir, err := os.MkdirTemp("", "ldfrp-seen2-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	db, err := Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	if err := NewGroups(db).EnsureDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	if _, _, err := NewTrafficRecorder(db).Record(ctx, 1, []ProxyTraffic{
		{Name: "", FrpUser: "d_x"},
	}); err != nil {
		t.Fatal(err)
	}

	live, err := NewProxySeen(db).Running(ctx, "d_x")
	if err != nil {
		t.Fatal(err)
	}

	if len(live) != 0 {
		t.Errorf("空名不该被记录：%v", live)
	}
}
