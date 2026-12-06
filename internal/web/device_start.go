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
		// 走安装时生成的启动器：它用 WScript.Shell.Run 的隐藏窗口模式拉起
		// 客户端，不会弹黑框；参数（面板地址、数据目录）也都写在里面了，
		// 用户不必记。
		//
		// 用 wscript 而不是直接把 exe 写在这里，还有一个原因：这条命令要能
		// 原样粘进 PowerShell。PowerShell 里以引号开头的整行会被当成字符串，
		// 直接写 "路径\ldfrpd.exe" --mode ... 会报「意外的标记」。
		return `wscript "%LOCALAPPDATA%\ldfrp\start.vbs"`

	case strings.HasPrefix(platform, "darwin"):
		return `launchctl load ~/Library/LaunchAgents/com.ldfrp.agent.plist`

	default:
		// 安装脚本会按有没有 root 决定装成系统级还是用户级服务，
		// 两种都可能，所以两条都试一遍。
		return `sudo systemctl start ldfrpd-agent 2>/dev/null || systemctl --user start ldfrpd-agent`
	}
}
