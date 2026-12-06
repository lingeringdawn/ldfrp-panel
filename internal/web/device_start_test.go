package web

import (
	"strings"
	"testing"
)

// 各平台给的启动命令要能直接用，路径和参数都得对。
func TestAgentStartCommand(t *testing.T) {
	const panel = "https://frp.example.com"

	cases := []struct {
		platform string
		want     []string
		reject   []string
	}{
		{
			// Windows 走安装时生成的启动器：它用隐藏模式拉起客户端，
			// 参数（面板地址、数据目录）都写在里面，所以命令本身很短。
			platform: "windows/amd64",
			want:     []string{"wscript", `%LOCALAPPDATA%\ldfrp\start.vbs`},
			reject:   []string{"systemctl", "launchctl", "--mode"},
		},
		{
			platform: "linux/amd64",
			want:     []string{"systemctl start ldfrpd-agent"},
			reject:   []string{"%LOCALAPPDATA%", "launchctl", "wscript"},
		},
		{
			platform: "darwin/arm64",
			want:     []string{"launchctl", "com.ldfrp.agent.plist"},
			reject:   []string{"%LOCALAPPDATA%", "systemctl", "wscript"},
		},
	}

	for _, c := range cases {
		got := agentStartCommand(c.platform, panel)

		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s 的命令里缺少 %q：%s", c.platform, w, got)
			}
		}

		for _, r := range c.reject {
			if strings.Contains(got, r) {
				t.Errorf("%s 的命令里不该出现 %q：%s", c.platform, r, got)
			}
		}

		if strings.Contains(got, "\n") {
			t.Errorf("%s 的命令不该有换行：%s", c.platform, got)
		}
	}
}

// 平台字段为空或没见过的值时，按 Unix 处理——总比给一条 Windows 命令强。
func TestAgentStartCommandUnknownPlatform(t *testing.T) {
	got := agentStartCommand("", "https://x")

	if !strings.Contains(got, "systemctl") {
		t.Errorf("未知平台应回退到 systemd：%s", got)
	}
}

// Windows 的命令必须能被 PowerShell 直接执行。
//
// PowerShell 里以引号开头的整行是字符串而不是命令，所以命令不能以 " 开头。
func TestAgentStartCommandPowerShellSafe(t *testing.T) {
	got := agentStartCommand("windows/amd64", "https://frp.example.com")

	if strings.HasPrefix(got, `"`) {
		t.Errorf("命令以引号开头，粘进 PowerShell 会报语法错误：%s", got)
	}

	if !strings.HasPrefix(got, "wscript ") {
		t.Errorf("Windows 命令应走 wscript 启动器：%s", got)
	}
}
