package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 心跳超时的设备会被自动停用；还在心跳的和已撤销的不动。
func TestDisableStale(t *testing.T) {
	dir, err := os.MkdirTemp("", "ldfrp-stale-")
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

	userID, err := NewUsers(db).Create(ctx, &User{
		Username:     "u",
		PasswordHash: "h",
		GroupName:    "default",
		Status:       "active",
		FrpUser:      "u_frp",
	})
	if err != nil {
		t.Fatal(err)
	}

	devs := NewDevices(db)

	mk := func(name, seen string) int64 {
		d, _, err := devs.Create(ctx, userID, name, "mid-"+name, "linux/amd64")
		if err != nil {
			t.Fatal(err)
		}

		// 直接改 last_seen_at：Create 会给一个当前时间
		if _, err := db.ExecContext(ctx,
			`UPDATE devices SET last_seen_at = ? WHERE id = ?`, seen, d.ID); err != nil {
			t.Fatal(err)
		}

		return d.ID
	}

	old := time.Now().UTC().Add(-10 * time.Minute).Format("2006-01-02 15:04:05")
	fresh := Now()

	staleID := mk("stale", old)
	freshID := mk("fresh", fresh)

	n, err := devs.DisableStale(ctx, 60)
	if err != nil {
		t.Fatal(err)
	}

	if n != 1 {
		t.Errorf("应停用 1 台，实际 %d 台", n)
	}

	stale, _ := devs.Find(ctx, staleID)
	if !stale.Disabled() {
		t.Error("超时的设备应被停用")
	}

	freshDev, _ := devs.Find(ctx, freshID)
	if freshDev.Disabled() {
		t.Error("还在心跳的设备不该被停用")
	}

	// 重复调用不该改变已停用的记录
	n, err = devs.DisableStale(ctx, 60)
	if err != nil {
		t.Fatal(err)
	}

	if n != 0 {
		t.Errorf("第二次不该再改动，实际 %d 台", n)
	}
}
