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
			platform: "windows/amd64",
			want:     []string{`%LOCALAPPDATA%\ldfrp\ldfrpd.exe`, "--mode agent", panel, `%USERPROFILE%\.ldfrp`},
			reject:   []string{"systemctl", "launchctl"},
		},
		{
			platform: "linux/amd64",
			want:     []string{"systemctl start ldfrpd-agent"},
			reject:   []string{"%LOCALAPPDATA%", "launchctl"},
		},
		{
			platform: "darwin/arm64",
			want:     []string{"launchctl", "com.ldfrp.agent.plist"},
			reject:   []string{"%LOCALAPPDATA%", "systemctl"},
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
