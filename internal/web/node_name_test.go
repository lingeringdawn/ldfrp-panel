package web

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 默认名按编号递增；删掉中间那个之后补洞，而不是继续往后排。
func TestNextNodeName(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	if err := store.NewGroups(db).EnsureDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}

	s := &Server{nodes: store.NewNodes(db)}
	ctx := context.Background()

	if got := s.nextNodeName(ctx); got != "节点1" {
		t.Errorf("空列表应为 节点1，得到 %q", got)
	}

	mk := func(name string) {
		if _, err := s.nodes.Create(ctx, &store.Node{
			Name: name, IP: "127.0.0.1", BindPort: 7000, FrpToken: "t", Enabled: true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	mk("节点1")

	if got := s.nextNodeName(ctx); got != "节点2" {
		t.Errorf("应为 节点2，得到 %q", got)
	}

	mk("节点2")

	if got := s.nextNodeName(ctx); got != "节点3" {
		t.Errorf("应为 节点3，得到 %q", got)
	}

	// 删掉节点2之后，下一个补回 节点2 而不是继续往后
	list, _ := s.nodes.List(ctx)
	for _, n := range list {
		if n.Name == "节点2" {
			_ = s.nodes.Delete(ctx, n.ID)
		}
	}

	if got := s.nextNodeName(ctx); got != "节点2" {
		t.Errorf("删掉后应补回 节点2，得到 %q", got)
	}
}
