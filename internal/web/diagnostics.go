package web

import (
	"net/http"
	"sort"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
	"github.com/lingeringdawn/ldfrp-panel/internal/selfcheck"
)

// 自检页。
//
// 一次自检要发真实网络请求：探测每个节点的接入端口（连不上要等超时）、
// 查一次 DNS。全都串起来要好几种，所以不能在每次打开页面时都跑一遍——
// 那会让这一页明显卡顿，也让「看结果」变成「等结果」。
//
// 改成：结果缓存下来，打开页面先看上次的，需要最新结果时点「重新检查」。

// nodeGroup 是单个节点的检查结果。
//
// 节点侧的结果单独成组：它们描述的是另一台机器的状态，
// 和面板自己的检查混在一起会让人以为都在本机。
type nodeGroup struct {
	Name     string
	Online   bool
	At       string
	Checks   []diag.Check
	Problems []diag.Check
	Passed   []diag.Check
}

// diagnosticsPage 展示自检结果，必要时先跑一次。
func (s *Server) diagnosticsPage(w http.ResponseWriter, r *http.Request) {
	// 带 ?run=1 表示要最新结果（「重新检查」按钮走的路径）
	force := r.URL.Query().Get("run") != ""

	snap := s.diagnostics(force, r)

	s.renderDiagnostics(w, r, snap)
}

// renderDiagnostics 把一份快照渲染成页面。
func (s *Server) renderDiagnostics(w http.ResponseWriter, r *http.Request, snap *diagSnapshot) {
	d := s.newPage(w, r, "自检", "diagnostics")

	d["Report"] = snap.report
	d["Checks"] = snap.report.Checks
	d["Summary"] = snap.report.Summary()
	d["OKCount"] = snap.report.OKCount
	d["WarnCount"] = snap.report.WarnCount
	d["FailCount"] = snap.report.FailCount
	d["NodeGroups"] = snap.groups
	d["RanAt"] = s.formatLocal(snap.at, "15:04:05")
	d["Elapsed"] = snap.elapsed

	// 有问题的排前面：失败 > 留意 > 通过。
	// 通过项铺满一屏会把真正要看的两三条挤到下面。
	d["Problems"] = snap.problems
	d["Passed"] = snap.passed

	s.render(w, r, http.StatusOK, "diagnostics", d)
}

// runDiagnostics 是「重新检查」的入口：跑一次再回到页面。
//
// 用 POST + 重定向，避免刷新页面时重复触发检查。
func (s *Server) runDiagnostics(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	s.diagnostics(true, r)

	http.Redirect(w, r, "/admin/diagnostics", http.StatusSeeOther)
}

// splitChecks 把检查结果按「要不要处理」拆开，并排好顺序。
func splitChecks(checks []diag.Check) (problems, passed []diag.Check) {
	for _, c := range checks {
		if c.Level == diag.LevelOK {
			passed = append(passed, c)
		} else {
			problems = append(problems, c)
		}
	}

	// 失败排在留意前面
	sort.SliceStable(problems, func(i, j int) bool {
		return problems[i].Level == diag.LevelFail && problems[j].Level != diag.LevelFail
	})

	return problems, passed
}

var _ = selfcheck.RunPanel
