package view

import (
	"strings"
	"testing"
)

// 用户面板里的隧道页对所有人一致：管理员看到的东西和普通用户完全一样，
// 不多出任何按钮。
//
// 要给隧道启停、删别人的隧道，走管理面板的 /admin/tunnels。
func TestTunnelsTemplateSameForEveryone(t *testing.T) {
	r, err := New(func() string { return "Asia/Shanghai" })
	if err != nil {
		t.Fatalf("构建渲染器失败：%v", err)
	}

	tunnel := map[string]any{
		"Tunnel":    map[string]any{"ID": 1, "Name": "web"},
		"TypeLabel": "HTTP",
		"Enabled":   true,
		"ShareURL":  "http://x",
	}

	base := map[string]any{
		"CSRF":         "tok",
		"Tunnels":      []any{tunnel},
		"Nodes":        []any{},
		"Devices":      []any{},
		"AssetVersion": "v",
		"NextNodeName": "",
	}

	render := func(isAdmin bool) string {
		d := map[string]any{}
		for k, v := range base {
			d[k] = v
		}

		d["IsAdmin"] = isAdmin

		out, err := r.RenderString("tunnels", d)
		if err != nil {
			t.Fatalf("渲染失败（IsAdmin=%v）：%v", isAdmin, err)
		}

		return out
	}

	normal := render(false)
	admin := render(true)

	if strings.Contains(normal, "/toggle") {
		t.Error("普通用户不该看到隧道启停按钮")
	}

	if strings.Contains(admin, "/toggle") {
		t.Error("管理员在用户面板里也不该看到隧道启停按钮——两边必须一致")
	}

	if normal != admin {
		t.Error("管理员和普通用户看到的隧道页应当完全一致")
	}

	if !strings.Contains(normal, "/delete") {
		t.Error("用户仍应能删除自己的隧道")
	}
}
