package web

import (
	"os"
	"testing"
)

// 脚本正文放在 scripts/install-panel.sh，随二进制嵌入的是
// internal/web/install_panel.sh。两份内容必须完全一致——改了一处
// 忘了另一处，发布的脚本和面板提供的就是两个东西了。
func TestInstalledPanelScriptMatchesSource(t *testing.T) {
	src, err := os.ReadFile("../../scripts/install-panel.sh")
	if err != nil {
		t.Fatalf("读不到 scripts/install-panel.sh：%v", err)
	}

	if string(src) != panelInstallScript {
		t.Fatal("scripts/install-panel.sh 与 internal/web/install_panel.sh 不一致，" +
			"改完记得复制一份到 internal/web/")
	}
}
