package web

import (
	"fmt"
	"net/http"
	"strings"
)

// 节点部署命令的生成。
//
// 控制台在这里给管理员两个选择：
//
//	目标架构  留空表示由脚本自动检测（uname -m）
//	部署源    预设几个常用源，也可以直接填自己的镜像地址
//
// 选定后拼进命令里，脚本按参数下载——控制台不参与二进制分发，
// 也就不受自身架构限制。

// SourcePreset 是一个预设的部署源。
type SourcePreset struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// 预设部署源。
//
// GitHub Releases 是默认：不依赖任何特定基础设施。
// 其余是常见镜像形态，管理员可以按需增减。
var sourcePresets = []SourcePreset{
	{
		Name: "GitHub Releases",
		URL:  "https://github.com/lingeringdawn/ldfrp-panel/releases/download/v{version}/ldfrpd-{os}-{arch}",
	},
	{
		Name: "GitHub（latest）",
		URL:  "https://github.com/lingeringdawn/ldfrp-panel/releases/latest/download/ldfrpd-{os}-{arch}",
	},
}

// archOptions 是页面上可选的目标架构。
//
// 空字符串表示「自动检测」：脚本用 uname -m 判断，
// 绝大多数情况下这是最省事的选择。
var archOptions = []struct {
	Value string
	Label string
}{
	{"", "自动检测"},
	{"amd64", "x86_64 / amd64"},
	{"arm64", "ARM64 / aarch64"},
	{"arm", "ARMv7"},
}

// nodeDeployForm 是「添加节点」表单提交的内容。
type nodeDeployForm struct {
	Name   string
	Arch   string
	Source string
}

// buildDeployCommand 拼出完整的部署命令。
//
// 架构和部署源都是可选的：留空时脚本自己判断 / 用控制台配置的默认源，
// 所以最简单的命令只有 panel 和 token 两个参数。
func buildDeployCommand(panelURL, token string, f nodeDeployForm) string {
	var b strings.Builder

	b.WriteString("curl -fsSL ")
	b.WriteString(strings.TrimRight(panelURL, "/"))
	b.WriteString("/install-node.sh | sh -s -- --panel=")
	b.WriteString(panelURL)
	b.WriteString(" --token=")
	b.WriteString(token)

	if f.Arch != "" {
		b.WriteString(" --arch=")
		b.WriteString(f.Arch)
	}

	if f.Source != "" {
		b.WriteString(" --source=")
		b.WriteString(quoteShell(f.Source))
	}

	return b.String()
}

// quoteShell 在值里含特殊字符时加单引号。
//
// 部署源往往是 URL，带 ? 和 & 时如果不加引号，
// shell 会在 & 处截断命令。
func quoteShell(v string) string {
	if v == "" {
		return v
	}

	for _, r := range v {
		switch r {
		case 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm',
			'n', 'o', 'p', 'q', 'r', 's', 't', 'u', 'v', 'w', 'x', 'y', 'z',
			'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'I', 'J', 'K', 'L', 'M',
			'N', 'O', 'P', 'Q', 'R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z',
			'0', '1', '2', '3', '4', '5', '6', '7', '8', '9',
			'-', '_', '.', '/', ':', '@', '%', '+', '=', ',', '~':
			continue
		}

		// 含特殊字符：用单引号包起来，内部的单引号转义
		return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
	}

	return v
}

// installPageData 是节点页需要的模板数据。
func (s *Server) installPageData(r *http.Request) map[string]any {
	return map[string]any{
		"ArchOptions":   archOptions,
		"SourcePresets": sourcePresets,
		"DefaultSource": s.cfg.NodeSourceURL,
	}
}

var _ = fmt.Sprintf
