package store

import "testing"

// 编辑用户组时表单只提交配额，端口策略与显示名不在其中。
// 以往这些字段被写成零值：port_mode 为空直接违反表上的 CHECK 约束，
// 保存因此失败；另几项则是静默丢失。
func TestGroupUpdateKeepsPortPolicy(t *testing.T) {
	g := &Group{Name: "vip", TunnelLimit: 5}

	fillPortDefaults(g)

	if g.PortMode != "random" {
		t.Errorf("PortMode = %q，应为 random", g.PortMode)
	}
	if g.PortMin != 30000 || g.PortMax != 39999 {
		t.Errorf("端口范围 = %d-%d，应为 30000-39999", g.PortMin, g.PortMax)
	}

	// 已有值时不能被覆盖
	g2 := &Group{Name: "x", PortMode: "custom", PortMin: 31000, PortMax: 32000}
	fillPortDefaults(g2)

	if g2.PortMode != "custom" || g2.PortMin != 31000 || g2.PortMax != 32000 {
		t.Errorf("已有端口策略被改写：%+v", g2)
	}
}
