package web

import (
	"context"
	"net/http"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
	"github.com/lingeringdawn/ldfrp-panel/internal/selfcheck"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// diagSnapshot 是一份自检快照。
type diagSnapshot struct {
	report   *diag.Report
	groups   []nodeGroup
	problems []diag.Check
	passed   []diag.Check
	at       time.Time
	elapsed  string
}

// diagnostics 取一份自检结果，force 为真时重新跑。
//
// 缓存放在内存里：面板重启后第一次打开页面会重跑一次，之后都是秒开。
func (s *Server) diagnostics(force bool, r *http.Request) *diagSnapshot {
	s.diagMu.Lock()
	defer s.diagMu.Unlock()

	if !force && s.diagCache != nil {
		return s.diagCache
	}

	ctx := r.Context()

	started := time.Now()

	report := selfcheck.RunPanel(ctx, selfcheck.PanelOptions{
		Config:   s.selfCheckConfig(r),
		Settings: s.settings,
		Nodes:    s.nodes,
		Tunnels:  s.tunnels,
		Version:  s.version,
		LocalIP:  s.localPublicIP(ctx),
		CertStatus: func(suffix string) (bool, string, int) {
			if s.tunnelCerts == nil {
				return false, "", 0
			}

			st := s.tunnelCerts.Status(suffix)
			if !st.HasCert {
				return false, "", 0
			}

			return true, st.NotAfter.Format("2006-01-02"), st.DaysLeft
		},
	})

	var groups []nodeGroup

	if list, err := s.nodes.List(ctx); err == nil {
		for _, n := range list {
			checks, at := s.nodes.Checks(ctx, n.ID)
			if len(checks) == 0 {
				continue
			}

			np, npPassed := splitChecks(checks)

			groups = append(groups, nodeGroup{
				Name:     n.Name,
				Online:   n.Online(),
				At:       s.formatLocalStamp(at, "01-02 15:04:05"),
				Checks:   checks,
				Problems: np,
				Passed:   npPassed,
			})
		}
	}

	problems, passed := splitChecks(report.Checks)

	snap := &diagSnapshot{
		report:   report,
		groups:   groups,
		problems: problems,
		passed:   passed,
		at:       time.Now(),
		elapsed:  time.Since(started).Round(100 * time.Millisecond).String(),
	}

	s.diagCache = snap

	return snap
}

// selfCheckConfig 把控制台配置转成自检需要的最小集合。
func (s *Server) selfCheckConfig(r *http.Request) selfcheck.PanelConfig {
	// 控制台自己的证书只有两种：ACME 自动签发，或者纯 HTTP。
	mode := "http"

	if s.cfg.Domain != "" {
		mode = "acme"
	}

	caFile := ""

	return selfcheck.PanelConfig{
		LocalNodeEnabled: s.LocalEnabled(),
		LocalEntryHTTP:   settingInt(s, setLocalHTTPPort, 80),
		LocalEntryHTTPS:  settingInt(s, setLocalHTTPS, 443),
		LocalBindPort:    settingInt(s, setLocalBind, 7000),
		Listen:           s.cfg.Listen,
		DataDir:          s.cfg.DataDir,
		Domain:           s.cfg.Domain,
		ACMEEmail:        s.cfg.ACMEEmail,
		Insecure:         s.cfg.Insecure,
		CAFile:           caFile,
		CertMode:         mode,
		HasCert:          s.panelCerts != nil && s.panelCerts.Has(),
		PublicURL:        s.publicURL(r),
		TunnelDomain:     s.settings.Get("tunnel.domain_suffix"),
	}
}

// 引用一下 cert 与 store，保持导入稳定（配置里会用到它们的类型）。
var (
	_ = store.StatusActive
)

// localPublicIP 取本机节点的公网地址，用于核对域名解析。
//
// 面板自己不知道对外是哪个地址——多网卡、NAT、弹性 IP 都可能。本机节点
// 注册时记下的那个地址最接近实际，取不到就返回空，只做「能否解析」的判断。
func (s *Server) localPublicIP(ctx context.Context) string {
	n, err := s.nodes.Local(ctx)
	if err != nil || n == nil {
		return ""
	}

	// Address() 会在 public_ip 为空时退回注册地址，多数部署只填了后者
	return n.Address()
}
