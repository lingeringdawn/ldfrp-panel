package view

import (
	"net/http"
	"strings"
	"testing"
)

// 隧道列表里「停用 / 启用」只该给管理员。
//
// 对使用者来说隧道能不能跑取决于绑定的设备，这个开关对他们没有意义，
// 留着反而容易被误解成「停了隧道等于停了服务」。
func TestTunnelsTemplateHidesToggleForNormalUser(t *testing.T) {
	r, err := New(func() string { return "Asia/Shanghai" })
	if err != nil {
		t.Fatalf("构建渲染器失败：%v", err)
	}

	// 只给出判断权限和循环需要的字段，其余缺失的键会渲染成零值
	// —— 这段断言只关心启停按钮在不在。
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

	normal := map[string]any{}
	for k, v := range base {
		normal[k] = v
	}

	normal["IsAdmin"] = false

	admin := map[string]any{}
	for k, v := range base {
		admin[k] = v
	}

	admin["IsAdmin"] = true

	out, err := r.RenderString("tunnels", normal)
	if err != nil {
		t.Fatalf("渲染普通用户视图失败：%v", err)
	}

	if strings.Contains(out, "/toggle") {
		t.Error("普通用户不该看到隧道启停按钮")
	}

	if !strings.Contains(out, "/delete") {
		t.Error("普通用户仍应能删除自己的隧道")
	}

	out, err = r.RenderString("tunnels", admin)
	if err != nil {
		t.Fatalf("渲染管理员视图失败：%v", err)
	}

	if !strings.Contains(out, "/toggle") {
		t.Error("管理员应能看到隧道启停按钮")
	}
}

var _ = http.StatusOK
