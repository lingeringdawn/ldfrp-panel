package config

import (
	"runtime"
	"testing"
)

// systemd 下没有 $HOME，节点和面板会走到回退分支。
// 两者必须落到不同目录：共用 /var/lib/ldfrp 时，卸载节点那条
// rm -rf 会把同机面板的数据库和证书一起删掉。
func TestDefaultDataDirSeparatesNodeFromPanel(t *testing.T) {
	// 这条回退分支只对 Linux 有意义：节点是 systemd 服务，只装在 Linux 上。
	// 其他平台两个角色都落到 $HOME/.ldfrp，那里的共用是预期行为。
	if runtime.GOOS != "linux" {
		t.Skip("只验证 Linux 的回退分支")
	}

	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")

	node := defaultDataDir(ModeNode)
	panel := defaultDataDir(ModePanel)

	if node == panel {
		t.Fatalf("节点和面板不该共用数据目录：%s", node)
	}

	if node != "/var/lib/ldfrp-node" {
		t.Errorf("节点的默认目录不对：%s", node)
	}

	if panel != "/var/lib/ldfrp" {
		t.Errorf("面板的默认目录不对：%s", panel)
	}
}
