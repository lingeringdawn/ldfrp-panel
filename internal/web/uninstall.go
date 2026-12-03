package web

import (
	"net/http"
	"strings"
)

// 卸载的便捷入口。
//
// 安装脚本本身支持 --uninstall，但那条命令要带 --panel 之类的参数，
// 而卸载恰恰是最不该依赖面板地址的场景：机器要退租了、面板已经连不上、
// 账号被删了——这时候还得先找到面板地址才行，很荒诞。
//
// 所以另开三个不带参数的入口。它们返回的是同一份安装脚本，
// 只把 UNINSTALL 的默认值改成 1——清理逻辑必须和安装逻辑对齐
// （同样的目录、同样的服务名），两份代码迟早会走散。

// uninstallNodeScript 输出节点卸载脚本。
func (s *Server) uninstallNodeScript(w http.ResponseWriter, r *http.Request) {
	body := s.nodeScriptBody()
	body = strings.Replace(body, `UNINSTALL=""`, `UNINSTALL="1"`, 1)

	writeScript(w, body)
}

// uninstallAgentScript 输出 Linux / macOS 客户端卸载脚本。
func (s *Server) uninstallAgentScript(w http.ResponseWriter, r *http.Request) {
	body := s.agentScriptBody()
	body = strings.Replace(body, "UNINSTALL=0", "UNINSTALL=1", 1)

	writeScript(w, body)
}

// uninstallAgentPS1 输出 Windows 卸载脚本。
func (s *Server) uninstallAgentPS1(w http.ResponseWriter, r *http.Request) {
	body := s.agentPS1Body()

	// PowerShell 的脚本用环境变量控制，把它顶到判断之前
	body = "if (-not $env:LDFRP_UNINSTALL) { $env:LDFRP_UNINSTALL = \"1\" }\n" + body

	writeScript(w, body)
}

// writeScript 以纯文本返回脚本。
func writeScript(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	_, _ = w.Write([]byte(body))
}
