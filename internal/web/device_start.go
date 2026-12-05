package web

import "strings"

// agentStartCommand 生成在设备本机启动客户端的命令。
//
// 设备离线时点「启动」，只改库里的停用标记没有任何用——客户端不在线，
// 收不到任何东西。这种情况只能给一条命令，让使用者在机器上执行。
//
// 客户端起来后会自动拉起隧道并连回来，不需要额外操作。
func agentStartCommand(platform, panelURL string) string {
	switch {
	case strings.HasPrefix(platform, "windows"):
		// %LOCALAPPDATA% 和 %USERPROFILE% 用 cmd 的写法：这条是给用户
		// 粘进 CMD 或者存成 .bat 的，PowerShell 里同样能识别。
		return `"%LOCALAPPDATA%\ldfrp\ldfrpd.exe" --mode agent --panel-url ` +
			panelURL + ` --data "%USERPROFILE%\.ldfrp"`

	case strings.HasPrefix(platform, "darwin"):
		return `launchctl load ~/Library/LaunchAgents/com.ldfrp.agent.plist`

	default:
		// 安装脚本会按有没有 root 决定装成系统级还是用户级服务，
		// 两种都可能，所以两条都试一遍。
		return `sudo systemctl start ldfrpd-agent 2>/dev/null || systemctl --user start ldfrpd-agent`
	}
}
