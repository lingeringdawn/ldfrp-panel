package web

import (
	"fmt"
	"net/http"
	"strings"
)

// 命令与令牌的构造。
//
// 部署命令与设备令牌的生成，由节点页、设备页直接调用：
//
//	buildNodeCommand   节点页生成部署命令
//	issueDeviceToken   设备页生成绑定令牌
//	windowsAgentCommand 把 Linux 命令转成等价的 PowerShell 命令

// windowsAgentCommand 由带令牌的 Linux 命令推出等价的 PowerShell 命令。
//
// 两条命令必须完全等价：用户看的是同一块界面，不该一条能一键跑、
// 另一条还要手动输入面板地址和令牌。
//
// PowerShell 的 irm | iex 没有参数位（iex 执行的是字符串），
// 所以令牌和地址用环境变量在管道前设好，脚本优先读环境变量。
func (s *Server) windowsAgentCommand(r *http.Request, linuxCmd string) string {
	base := s.publicURL(r)

	token := ""

	if i := strings.Index(linuxCmd, "--token="); i >= 0 {
		token = linuxCmd[i+len("--token="):]
		if j := strings.IndexAny(token, " \t"); j >= 0 {
			token = token[:j]
		}
	}

	if token == "" {
		return "irm " + base + "/install-agent.ps1 | iex"
	}

	return `$env:LDFRP_PANEL="` + base + `"; ` +
		`$env:LDFRP_TOKEN="` + token + `"; ` +
		`irm ` + base + `/install-agent.ps1 | iex`
}

// issueDeviceToken 为当前用户生成一条设备绑定令牌。
func (s *Server) issueDeviceToken(r *http.Request) (string, error) {
	user := userFrom(r)

	token, _, err := s.deviceTokens.Create(r.Context(), user.ID, "设备")

	return token, err
}

// buildNodeCommand 生成带当前面板地址的节点部署命令。
//
// 用一个一次性的部署令牌：用户可能刷新页面，重复用同一个令牌
// 没有坏处，但令牌 10 分钟就过期，所以每次渲染都新生成一个更稳。
func (s *Server) buildNodeCommand(r *http.Request) (string, error) {
	user := userFrom(r)

	token, _, err := s.deployTokens.Create(r.Context(), s.nextNodeName(r.Context()), user.ID)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("curl -fsSL %s/install-node.sh | sh -s -- --panel=%s --token=%s",
		s.publicURL(r), s.publicURL(r), token), nil
}
