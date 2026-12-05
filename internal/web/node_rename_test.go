package web

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 节点名改成什么都要存下来，包括本机节点。
func TestNodeRenamePersists(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatalf("建库失败：%v", err)
	}
	defer func() { _ = db.Close() }()

	if err := store.NewGroups(db).EnsureDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}

	nodes := store.NewNodes(db)
	ctx := context.Background()

	id, err := nodes.Create(ctx, &store.Node{
		Name:     "本机",
		IP:       "127.0.0.1",
		BindPort: 7000,
		FrpToken: "tok",
		Enabled:  true,
		IsLocal:  true,
	})
	if err != nil {
		t.Fatalf("建节点失败：%v", err)
	}

	n, err := nodes.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}

	n.Name = "香港一号"

	if err := nodes.Update(ctx, n); err != nil {
		t.Fatalf("改名失败：%v", err)
	}

	got, err := nodes.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}

	if got.Name != "香港一号" {
		t.Errorf("名字没存下来：%q", got.Name)
	}

	// 关联关系靠 id，不靠名字
	if got.ID != id {
		t.Errorf("id 变了：%d -> %d", id, got.ID)
	}
}
