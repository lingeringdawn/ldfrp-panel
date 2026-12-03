package web

import (
	"net/http"
	"strings"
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

	if s.cfg.Domain != "" && s.cfg.ACMEEmail != "" {
		mode = "acme"
	}

	caFile := ""

	var certHas bool

	var certNotAfter string

	var certDaysLeft int

	// 证书按节点算：取第一台有后缀的节点作为代表。
	// 多节点各有后缀时，自检的证书项只报其中一套，其余靠设置页逐台看。
	if s.tunnelCerts != nil {
		if list, err := s.nodes.List(r.Context()); err == nil {
			for _, n := range list {
				suffix := strings.TrimPrefix(strings.TrimPrefix(n.DomainSuffix, "*."), ".")

				if suffix == "" {
					continue
				}

				st := s.tunnelCerts.Status(suffix)
				certHas = st.HasCert
				certDaysLeft = st.DaysLeft

				if st.HasCert {
					certNotAfter = st.NotAfter.Format("2006-01-02")
				}

				break
			}
		}
	}

	return selfcheck.PanelConfig{
		LocalNodeEnabled: s.LocalEnabled(),
		LocalEntryHTTP:   settingInt(s, setLocalHTTPPort, 80),
		LocalEntryHTTPS:  settingInt(s, setLocalHTTPS, 443),
		LocalBindPort:    settingInt(s, setLocalBind, 7000),
		CertHas:          certHas,
		CertNotAfter: certNotAfter,
		CertDaysLeft: certDaysLeft,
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
	_ = store.StatusActive
)
