package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// 邮箱可以设、可以改、可以清空；被别的账号占用时要能查出来。
func TestUsersSetEmail(t *testing.T) {
	dir, err := os.MkdirTemp("", "ldfrp-email-")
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
	users := NewUsers(db)

	mk := func(name string) int64 {
		id, err := users.Create(ctx, &User{
			Username:     name,
			PasswordHash: "h",
			GroupName:    "default",
			Status:       "active",
			FrpUser:      "frp_" + name,
		})
		if err != nil {
			t.Fatal(err)
		}

		return id
	}

	a := mk("aaa")
	b := mk("bbb")

	mail := "a@example.com"

	if err := users.SetEmail(ctx, a, &mail); err != nil {
		t.Fatalf("设置邮箱失败：%v", err)
	}

	got, err := users.FindByID(ctx, a)
	if err != nil {
		t.Fatal(err)
	}

	if got.Email == nil || *got.Email != mail {
		t.Errorf("邮箱没存下来：%v", got.Email)
	}

	// 换一个
	mail2 := "a2@example.com"
	if err := users.SetEmail(ctx, a, &mail2); err != nil {
		t.Fatalf("修改邮箱失败：%v", err)
	}

	got, _ = users.FindByID(ctx, a)
	if got.Email == nil || *got.Email != mail2 {
		t.Errorf("邮箱没更新：%v", got.Email)
	}

	// 清空
	if err := users.SetEmail(ctx, a, nil); err != nil {
		t.Fatalf("清空邮箱失败：%v", err)
	}

	got, _ = users.FindByID(ctx, a)
	if got.Email != nil {
		t.Errorf("邮箱应被清空，实际 %v", *got.Email)
	}

	// 唯一约束：b 用了 a 之前的地址不该出错（a 已经清空了），
	// 但两个账号不能同时用同一个
	shared := "same@example.com"

	if err := users.SetEmail(ctx, a, &shared); err != nil {
		t.Fatal(err)
	}

	if err := users.SetEmail(ctx, b, &shared); err == nil {
		t.Error("同一邮箱不该能被两个账号使用")
	}
}
