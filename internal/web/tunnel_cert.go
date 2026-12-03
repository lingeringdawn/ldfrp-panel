package web

import (
	"context"
	"net/http"
	"strings"
)

// 隧道证书的设置与操作。
//
// 隧道域名必须给访问者一张浏览器天然信任的证书。自签做不到这一点
// ——每个访问者都要先往自己机器里装根证书，给别人的地址没法这么要求。
//
// 后缀跟着节点走：每台节点可以有自己的一套域名。域名解析在 DNS 层，
// 它不知道隧道建在哪台机器上，共用一个后缀时「解析指向 A、隧道却在 B」
// 必然发生。所以证书也按后缀分开，一个后缀一张。

// acmeStagingURL 是 Let's Encrypt 的测试环境。
//
// 它签的证书不被浏览器信任，但签发流程和生产完全一致，
// 调试时用它不会消耗生产环境的限额。
const acmeStagingURL = "https://acme-staging-v02.api.letsencrypt.org/directory"

// certNodeView 是设置页里一行节点证书。
type certNodeView struct {
	NodeID   int64
	NodeName string
	Suffix   string
	HasCert  bool
	Source   string
	NotAfter string
	DaysLeft int
	Expiring bool
	Expired  bool
	Names    []string
	Pending  *certPendingView
}

// certPendingView 是等待验证的 TXT 记录。
type certPendingView struct {
	Suffix      string
	RecordName  string
	RecordShort string
	Values      []string
}

// attachTunnelCert 把各节点的证书状态塞进页面数据。
func (s *Server) attachTunnelCert(d map[string]any, r *http.Request) {
	var views []certNodeView

	if s.tunnelCerts != nil {
		if list, err := s.nodes.List(r.Context()); err == nil {
			for _, n := range list {
				suffix := strings.TrimPrefix(strings.TrimPrefix(n.DomainSuffix, "*."), ".")

				v := certNodeView{
					NodeID:   n.ID,
					NodeName: n.Name,
					Suffix:   suffix,
				}

				if suffix != "" {
					st := s.tunnelCerts.Status(suffix)
					v.HasCert = st.HasCert
					v.Source = string(st.Source)
					v.DaysLeft = st.DaysLeft
					v.Expiring = st.Expiring()
					v.Expired = st.Expired()
					v.Names = st.Names

					if st.HasCert {
						v.NotAfter = st.NotAfter.Format("2006-01-02")
					}

					if p := s.tunnelCerts.PendingACME(suffix); p != nil {
						v.Pending = &certPendingView{
							Suffix:      suffix,
							RecordName:  p.RecordName,
							RecordShort: p.RecordShort,
							Values:      strings.Split(p.Value, "\n"),
						}
					}
				}

				views = append(views, v)
			}
		}
	}

	d["CertNodes"] = views
	d["ACMEETail"] = s.settings.Get("tunnel.acme_email")
}

// certSuffixOf 按节点 ID 取出它该用的后缀。
func (s *Server) certSuffixOf(ctx context.Context, nodeID int64) (string, error) {
	n, err := s.nodes.Find(ctx, nodeID)
	if err != nil || n == nil {
		return "", errText("找不到这台节点")
	}

	return strings.TrimPrefix(strings.TrimPrefix(n.DomainSuffix, "*."), "."), nil
}

// nodeIDOf 从表单里取节点 ID。
func nodeIDOf(r *http.Request) int64 {
	return int64(atoiOr(r.PostFormValue("node_id"), 0))
}

// tunnelCertStart 开始一次申请，把 TXT 记录展示出来。
//
// 这一步只建订单、算好记录，不碰验证——要等部署者去 DNS 加上，
// 回来点「开始验证」才继续。
func (s *Server) tunnelCertStart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	if s.tunnelCerts == nil {
		setFlash(w, flashErr, "证书仓库没有初始化")
		redirectSettings(w, r)

		return
	}

	suffix, err := s.certSuffixOf(r.Context(), nodeIDOf(r))
	if err != nil || suffix == "" {
		setFlash(w, flashErr, "这台节点还没有设置隧道域名后缀，先在节点页填上")
		redirectSettings(w, r)

		return
	}

	// 邮箱可选：只用于接收 CA 的通知，到期提醒由面板自己的自检负责。
	email := strings.TrimSpace(r.PostFormValue("acme_email"))
	if email != "" && !strings.Contains(email, "@") {
		setFlash(w, flashErr, "邮箱格式不对。留空也能申请，只是收不到 CA 的通知")
		redirectSettings(w, r)

		return
	}

	if err := s.settings.Set(r.Context(), "tunnel.acme_email", email); err != nil {
		s.log.Warn("保存 ACME 邮箱失败", "err", err)
	}

	// 留空用生产环境；调试时切到 staging，避免耗尽限额。
	caURL := ""
	if s.settings.Bool("tunnel.acme_staging", false) {
		caURL = acmeStagingURL
	}

	if _, err := s.tunnelCerts.StartACME(r.Context(), suffix, email, caURL); err != nil {
		s.log.Error("发起证书申请失败", "suffix", suffix, "err", err)
		setFlash(w, flashErr, "申请失败："+err.Error())
		redirectSettings(w, r)

		return
	}

	setFlash(w, flashOK, "去你的 DNS 服务商添加下面的记录，加好之后回来点「开始验证」")
	redirectSettings(w, r)
}

// tunnelCertVerify 在部署者确认记录已添加后继续验证。
func (s *Server) tunnelCertVerify(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	if s.tunnelCerts == nil {
		setFlash(w, flashErr, "证书仓库没有初始化")
		redirectSettings(w, r)

		return
	}

	suffix, err := s.certSuffixOf(r.Context(), nodeIDOf(r))
	if err != nil || suffix == "" {
		setFlash(w, flashErr, "找不到对应的域名后缀")
		redirectSettings(w, r)

		return
	}

	if s.tunnelCerts.PendingACME(suffix) == nil {
		setFlash(w, flashErr, "没有待验证的申请，请重新点「申请证书」")
		redirectSettings(w, r)

		return
	}

	if _, err := s.tunnelCerts.FinishACME(r.Context(), suffix); err != nil {
		s.log.Error("证书验证失败", "suffix", suffix, "err", err)
		setFlash(w, flashErr, "验证没通过："+err.Error())
		redirectSettings(w, r)

		return
	}

	setFlash(w, flashOK, "证书已签发，节点会在下次心跳时拿到")
	redirectSettings(w, r)
}

// tunnelCertCancel 放弃当前申请。
func (s *Server) tunnelCertCancel(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	if s.tunnelCerts != nil {
		if suffix, err := s.certSuffixOf(r.Context(), nodeIDOf(r)); err == nil && suffix != "" {
			s.tunnelCerts.CancelACME(suffix)
		}
	}

	setFlash(w, flashOK, "已取消这次申请")
	redirectSettings(w, r)
}

// tunnelCertUpload 接收部署者自己的证书。
func (s *Server) tunnelCertUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	if s.tunnelCerts == nil {
		setFlash(w, flashErr, "证书仓库没有初始化")
		redirectSettings(w, r)

		return
	}

	suffix, err := s.certSuffixOf(r.Context(), nodeIDOf(r))
	if err != nil || suffix == "" {
		setFlash(w, flashErr, "这台节点还没有设置隧道域名后缀")
		redirectSettings(w, r)

		return
	}

	err = s.tunnelCerts.Upload(r.PostFormValue("cert_pem"), r.PostFormValue("key_pem"), suffix)
	if err != nil {
		setFlash(w, flashErr, err.Error())
		redirectSettings(w, r)

		return
	}

	setFlash(w, flashOK, "证书已保存，节点会在下次心跳时拿到")
	redirectSettings(w, r)
}

// tunnelCertClear 清掉某台节点的证书。
func (s *Server) tunnelCertClear(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	if s.tunnelCerts != nil {
		if suffix, err := s.certSuffixOf(r.Context(), nodeIDOf(r)); err == nil && suffix != "" {
			s.tunnelCerts.Clear(suffix)
		}
	}

	setFlash(w, flashOK, "证书已清除，这台节点上的 HTTPS 隧道会停止工作")
	redirectSettings(w, r)
}

// redirectSettings 回到设置页的证书区块。
func redirectSettings(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/admin/settings#tunnel-cert", http.StatusSeeOther)
}
