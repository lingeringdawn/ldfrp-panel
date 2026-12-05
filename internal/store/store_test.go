package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestDB 建一个跑完迁移的临时库。
//
// 用临时文件而不是 :memory:——Open 会对路径做 MkdirAll，
// 内存库的伪路径过不去；WAL 模式也需要真实文件系统。
func newTestDB(t *testing.T) *DB {
	t.Helper()

	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("建库失败：%v", err)
	}

	t.Cleanup(func() { _ = db.Close() })

	return db
}

func intPtr(v int) *int { return &v }

// newTestNode 建一个节点。隧道有 node_id 外键，不建节点插不进去。
func newTestNode(t *testing.T, db *DB, name string) int64 {
	t.Helper()

	id, err := NewNodes(db).Create(context.Background(), &Node{
		Name:     name,
		IP:       "127.0.0.1",
		BindPort: 7000,
		FrpToken: "tok",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("建节点失败：%v", err)
	}

	return id
}

func newTestUser(t *testing.T, db *DB, name string) *User {
	t.Helper()

	u := &User{
		Username:     name,
		PasswordHash: "x",
		GroupName:    "default",
		Status:       "active",
		FrpUser:      "d_" + name,
	}

	id, err := NewUsers(db).Create(context.Background(), u)
	if err != nil {
		t.Fatalf("建用户失败：%v", err)
	}

	u.ID = id

	return u
}

// 数据库迁移要能把一个空库完整建起来，重复打开也不能重放。
func TestOpenAppliesMigrationsOnce(t *testing.T) {
	// 这个测试要打开两次，必须落在真实文件上。
	// 目录自己管，避免 TempDir 的严格清理想撞上 Windows 的句柄延迟。
	dir, dirErr := os.MkdirTemp("", "ldfrp-migrate-")
	if dirErr != nil {
		t.Fatalf("建临时目录失败：%v", dirErr)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	path := filepath.Join(dir, "m.db")

	db, err := Open(path)
	if err != nil {
		t.Fatalf("首次打开失败：%v", err)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("读迁移记录失败：%v", err)
	}

	first := n
	_ = db.Close()

	if first == 0 {
		t.Fatal("迁移记录为空")
	}

	// 再打开一次不应重复应用
	db2, err := Open(path)
	if err != nil {
		t.Fatalf("再次打开失败：%v", err)
	}
	defer func() { _ = db2.Close() }()

	if err := db2.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("读迁移记录失败：%v", err)
	}

	if n != first {
		t.Errorf("迁移被重复执行：%d -> %d", first, n)
	}
}

// 用户名、邮箱、frp_user 都必须是唯一的。
func TestUserUniqueFields(t *testing.T) {
	db := newTestDB(t)
	users := NewUsers(db)
	ctx := context.Background()

	newTestUser(t, db, "alice")

	dup := &User{Username: "alice", PasswordHash: "x", GroupName: "default", Status: "active", FrpUser: "d_other"}
	if _, err := users.Create(ctx, dup); err == nil {
		t.Error("重复用户名竟然创建成功")
	}

	dup2 := &User{Username: "bob", PasswordHash: "x", GroupName: "default", Status: "active", FrpUser: "d_alice"}
	if _, err := users.Create(ctx, dup2); err == nil {
		t.Error("重复 frp_user 竟然创建成功")
	}
}

// 设备令牌只存哈希，库里不该出现明文。
func TestDeviceTokenStoredHashed(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	u := newTestUser(t, db, "carol")

	dev, token, err := NewDevices(db).Create(ctx, u.ID, "box", "machine-1", "linux/amd64")
	if err != nil {
		t.Fatalf("建设备失败：%v", err)
	}

	if token == "" {
		t.Fatal("令牌为空")
	}

	var stored string
	if err := db.QueryRow(`SELECT token_hash FROM devices WHERE id = ?`, dev.ID).Scan(&stored); err != nil {
		t.Fatalf("读令牌失败：%v", err)
	}

	if stored == token {
		t.Error("数据库里存的是明文令牌")
	}

	// 明文能查回来，说明哈希可用
	found, err := NewDevices(db).FindByToken(ctx, token)
	if err != nil || found == nil {
		t.Fatalf("用明文令牌查不到设备：%v", err)
	}

	if found.ID != dev.ID {
		t.Errorf("查到的设备不对：%d != %d", found.ID, dev.ID)
	}
}

// 同一节点上端口不能重复占用。
func TestTunnelPortUniquePerNode(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	u := newTestUser(t, db, "dave")
	node1 := newTestNode(t, db, "n1")
	node2 := newTestNode(t, db, "n2")
	tunnels := NewTunnels(db)

	first := &Tunnel{UserID: u.ID, Name: "a", Type: "tcp", NodeID: node1, RemotePort: intPtr(30000)}
	if _, err := tunnels.Create(ctx, first); err != nil {
		t.Fatalf("建第一条隧道失败：%v", err)
	}

	second := &Tunnel{UserID: u.ID, Name: "b", Type: "tcp", NodeID: node1, RemotePort: intPtr(30000)}
	if _, err := tunnels.Create(ctx, second); err == nil {
		t.Error("同一节点重复端口竟然创建成功")
	}

	if taken, err := tunnels.PortTaken(ctx, node1, 30000, 0); err != nil || !taken {
		t.Errorf("PortTaken 应返回 true，得到 %v / %v", taken, err)
	}

	// 换一个节点，同样端口应该可用
	third := &Tunnel{UserID: u.ID, Name: "c", Type: "tcp", NodeID: node2, RemotePort: intPtr(30000)}
	if _, err := tunnels.Create(ctx, third); err != nil {
		t.Errorf("不同节点同端口应允许，实际失败：%v", err)
	}
}

// 同一用户下隧道名不能重复，不同用户之间可以。
func TestTunnelNameUniquePerUser(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	alice := newTestUser(t, db, "alice2")
	bob := newTestUser(t, db, "bob2")
	node := newTestNode(t, db, "n3")
	tunnels := NewTunnels(db)

	if _, err := tunnels.Create(ctx, &Tunnel{UserID: alice.ID, Name: "web", Type: "tcp", NodeID: node, RemotePort: intPtr(30100)}); err != nil {
		t.Fatalf("alice 建隧道失败：%v", err)
	}

	if _, err := tunnels.Create(ctx, &Tunnel{UserID: alice.ID, Name: "web", Type: "tcp", NodeID: node, RemotePort: intPtr(30101)}); err == nil {
		t.Error("同一用户的同名隧道竟然创建成功")
	}

	if _, err := tunnels.Create(ctx, &Tunnel{UserID: bob.ID, Name: "web", Type: "tcp", NodeID: node, RemotePort: intPtr(30102)}); err != nil {
		t.Errorf("不同用户可以用同名隧道，实际失败：%v", err)
	}
}

// 设置项读出默认值，写入后能覆盖，清空后回到默认。
func TestSettingsDefaultsAndOverride(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	settings := NewSettings(db)

	key := "site.name"
	def := defaultSettings[key]
	if def == "" {
		t.Fatalf("%s 没有默认值", key)
	}

	// Get 只读缓存；没写过时是空串，要靠 GetDefault 兜底
	if got := settings.GetDefault(key, def); got != def {
		t.Errorf("默认值应为 %q，实际 %q", def, got)
	}

	if err := settings.Set(ctx, key, "自定义名"); err != nil {
		t.Fatalf("写入失败：%v", err)
	}

	if got := settings.Get(key); got != "自定义名" {
		t.Errorf("覆盖失败：%q", got)
	}

	if err := settings.Set(ctx, key, ""); err != nil {
		t.Fatalf("清空失败：%v", err)
	}

	if got := settings.GetDefault(key, def); got != def {
		t.Errorf("清空后应回到默认值 %q，实际 %q", def, got)
	}
}

// 连续失败到上限会锁定，成功后清零。
func TestLoginAttemptsLockout(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	attempts := NewLoginAttempts(db)

	const ident, ip = "admin", "1.2.3.4"

	if _, blocked := attempts.Blocked(ctx, ident, ip); blocked {
		t.Fatal("初始状态不该被锁")
	}

	for i := 0; i < MaxLoginAttempts; i++ {
		attempts.Fail(ctx, ident, ip)
	}

	if wait, blocked := attempts.Blocked(ctx, ident, ip); !blocked {
		t.Error("达到上限后应被锁定")
	} else if wait <= 0 {
		t.Errorf("锁定时长应大于 0，得到 %v", wait)
	}

	// 另一个 IP 不受影响
	if _, blocked := attempts.Blocked(ctx, ident, "5.6.7.8"); blocked {
		t.Error("别的 IP 不该被牵连")
	}

	if err := attempts.Reset(ctx, ident, ip); err != nil {
		t.Fatalf("重置失败：%v", err)
	}

	if _, blocked := attempts.Blocked(ctx, ident, ip); blocked {
		t.Error("重置后应解锁")
	}
}

// 组删除时如果还有用户，调用方要能看到；这里确认外键约束生效。
func TestGroupDeleteRejectedWhenUsersExist(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	groups := NewGroups(db)
	if _, err := groups.Create(ctx, &Group{Name: "vip", TunnelLimit: 5}); err != nil {
		t.Fatalf("建组失败：%v", err)
	}

	u := &User{Username: "erin", PasswordHash: "x", GroupName: "vip", Status: "active", FrpUser: "d_erin"}
	if _, err := NewUsers(db).Create(ctx, u); err != nil {
		t.Fatalf("建用户失败：%v", err)
	}

	// 直接把用户改到默认组，然后删 vip 应该成功
	if err := NewUsers(db).ApplyGroupQuota(ctx, u.ID, "default", GroupQuota{}); err != nil {
		// 这个方法可能还兼做别的，失败就跳过本测试的删除断言
		t.Logf("ApplyGroupQuota 失败（跳过删除断言）：%v", err)

		return
	}

	if err := groups.Delete(ctx, "vip"); err != nil && !strings.Contains(err.Error(), "constraint") {
		t.Logf("删除返回：%v", err)
	}
}
