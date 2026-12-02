package web

import (
	"net/http"

	"github.com/lingeringdawn/ldfrp-panel/internal/cert"
	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
	"github.com/lingeringdawn/ldfrp-panel/internal/selfcheck"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// diagnosticsPage 展示部署自检结果。
//
// 这个页面的目标不是「列一堆指标」，而是把「现象和原因之间距离很远」
// 的那些问题摊开：为什么隧道不通、为什么证书报警、为什么域名连不上。
func (s *Server) diagnosticsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	report := selfcheck.RunPanel(ctx, selfcheck.PanelOptions{
		Config:   s.selfCheckConfig(r),
		Settings: s.settings,
		Nodes:    s.nodes,
		Tunnels:  s.tunnels,
		Version:  s.version,
	})

	// 节点侧的结果单独成组：它们描述的是另一台机器的状态，
	// 和控制台自己的检查混在一起会让人以为都在本机
	type nodeGroup struct {
		Name   string
		Online bool
		At     string
		Checks []diag.Check
	}

	var groups []nodeGroup

	if list, err := s.nodes.List(ctx); err == nil {
		for _, n := range list {
			checks, at := s.nodes.Checks(ctx, n.ID)
			if len(checks) == 0 {
				continue
			}

			groups = append(groups, nodeGroup{
				Name: n.Name, Online: n.Online(), At: at, Checks: checks,
			})
		}
	}

	d := s.newPage(w, r, "自检", "diagnostics")
	d["Report"] = report
	d["Checks"] = report.Checks
	d["Summary"] = report.Summary()
	d["OKCount"] = report.OKCount
	d["WarnCount"] = report.WarnCount
	d["FailCount"] = report.FailCount
	d["NodeGroups"] = groups

	s.render(w, r, http.StatusOK, "diagnostics", d)
}

// selfCheckConfig 把控制台配置转成自检需要的最小集合。
func (s *Server) selfCheckConfig(r *http.Request) selfcheck.PanelConfig {
	mode := "manual"

	if s.localCA != nil {
		mode = "self"
	}

	if s.cfg.Domain != "" && s.cfg.ACMEEmail != "" {
		mode = "acme"
	}

	caFile := ""

	if s.localCA != nil {
		caFile = s.localCA.CertPath()
	}

	return selfcheck.PanelConfig{
		Listen:       s.cfg.Listen,
		DataDir:      s.cfg.DataDir,
		Domain:       s.cfg.Domain,
		ACMEEmail:    s.cfg.ACMEEmail,
		Insecure:     s.cfg.Insecure,
		CAFile:       caFile,
		CertMode:     mode,
		HTTPAddr:     s.cfg.HTTPAddr,
		HTTPSAddr:    s.cfg.HTTPSAddr,
		PublicURL:    s.publicURL(r),
		TunnelDomain: s.settings.Get("tunnel.domain_suffix"),
	}
}

// 引用一下 cert 与 store，保持导入稳定（配置里会用到它们的类型）。
var (
	_ = cert.ModeSelf
	_ = store.StatusActive
)
