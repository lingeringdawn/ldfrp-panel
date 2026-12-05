package web

import (
	_ "embed"
	"net/http"
)

// 面板安装脚本。
//
// 节点和设备早就能一条命令装好，面板自己反而要手工下载二进制、写配置、
// 敲一份 systemd 单元。这个脚本补上那一环。
//
// 正文放在 scripts/install-panel.sh：它同时作为 release 资产发布，
// 首次安装的人从发布页取；已经装了面板的机器也可以访问 /install-panel.sh
// 拿同一份。两处共用一个文件，不会改了一处忘另一处。

//go:embed install_panel.sh
var panelInstallScript string

// installPanelScript 输出面板安装脚本。
func (s *Server) installPanelScript(w http.ResponseWriter, r *http.Request) {
	writeScript(w, panelInstallScript)
}
