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
//
// 程序一律由面板分发，所以这里没有下载源选项：
// 面板第一次收到请求时回源一次，之后所有机器都从面板取。
type nodeDeployForm struct {
	Name string
	Arch string

	// 端口：留空表示用脚本默认值，所以不填也能装
	BindPort       string
	VhostHTTPPort  string
	EntryHTTPPort  string
	EntryHTTPSPort string
	AllowPorts     string
}

// buildDeployCommand 拼出完整的部署命令。
//
// 架构可选：留空时脚本自己判断。程序地址不用给——
// 脚本默认就从面板的 /dl/ 端点取。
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

	// 端口只在用户改过时才写进命令：
	// 默认值交给脚本，命令保持短，也避免把默认值锁死在历史命令里
	for _, p := range []struct {
		flag  string
		value string
	}{
		{"--bind-port", f.BindPort},
		{"--vhost-http-port", f.VhostHTTPPort},
		{"--entry-http-port", f.EntryHTTPPort},
		{"--entry-https-port", f.EntryHTTPSPort},
		{"--allow-ports", f.AllowPorts},
	} {
		if p.value == "" {
			continue
		}

		b.WriteString(" ")
		b.WriteString(p.flag)
		b.WriteString("=")
		b.WriteString(quoteShell(p.value))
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
		"ArchOptions": archOptions,
	}
}

var _ = fmt.Sprintf
