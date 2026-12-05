package web

import (
	"strings"
	"testing"
)

// Windows 客户端要能像普通软件一样从「设置 → 应用」卸载，
// 所以安装脚本必须写出注册表项和一份独立的卸载批处理。
//
// 这里检查的是脚本模板本身：真正执行要 Windows，但内容缺失
// 在哪个平台上都能查出来。
func TestAgentPS1HasUninstallEntry(t *testing.T) {
	body := agentInstallPS1

	wants := []string{
		// 注册表位置与条目
		`HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\LDFRP-Agent`,
		`"DisplayName"`,
		`"DisplayVersion"`,
		`"Publisher"`,
		`"InstallLocation"`,
		`"DisplayIcon"`,
		`"UninstallString"`,
		// 卸载程序放在独立目录，否则删安装目录时会把正在运行的自己删掉
		`ldfrp-uninstall`,
		`uninstall.cmd`,
		// 批处理要清理的三处
		`LDFRP Agent.lnk`,
		`%LOCALAPPDATA%\ldfrp`,
		`%USERPROFILE%\.ldfrp`,
		// 卸载入口自己也要能收尾（批处理里用 "" 转义内层引号）
		`rmdir /s /q ""%LOCALAPPDATA%\ldfrp-uninstall""`,
	}

	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("脚本里缺少 %q", w)
		}
	}

	// 批处理里有中文提示，编码方式必须明确
	if strings.Contains(body, "-Encoding ASCII") {
		t.Error("不应以 ASCII 写批处理，中文提示会变成问号")
	}

	// 注释里提到过 -Encoding Default 为什么不行，只查实际调用
	if strings.Contains(body, "Set-Content -Path $uninstallCmd -Value $batch -Encoding Default") {
		t.Error("-Encoding Default 在 PowerShell 5.1 是 ANSI、7 是 UTF-8，行为不一致")
	}

	if !strings.Contains(body, "UTF8Encoding $false") {
		t.Error("应以无 BOM 的 UTF-8 写入批处理")
	}

	if !strings.Contains(body, "chcp 65001") {
		t.Error("批处理首行需要 chcp 65001，否则 UTF-8 中文在 cmd 里是乱码")
	}

	// 模板里的换行是 LF，cmd 解析 LF 批处理会把行尾算进命令里。
	// 写入前必须转成 CRLF。
	if !strings.Contains(body, "-join $crlf") {
		t.Error("批处理写入前需要把 LF 换成 CRLF")
	}

	// 卸载分支要一并清掉注册表项，否则「设置 → 应用」里会留下空条目
	if !strings.Contains(body, `Remove-Item "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\LDFRP-Agent"`) {
		t.Error("卸载分支没有清理注册表项")
	}
}
