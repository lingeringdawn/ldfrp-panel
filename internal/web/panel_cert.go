package web

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/acme"
)

// 面板自己的证书。
//
// 走 DNS-01 手动验证，和隧道证书同一套流程：面板算出该加的 TXT 记录，
// 用户去 DNS 服务商加上，回来点验证。
//
// 不用 autocert 的 HTTP-01 / TLS-ALPN-01，是因为面板通常不在 80 / 443
// 上——那两个端口要留给节点接隧道。让面板去抢它们会和节点打架，而
// 抢不到时申请必然失败，失败信息还只是一句 no viable challenge type found。

const (
	panelCertFullChain = "fullchain.pem"
	panelCertPrivKey   = "privkey.pem"
)

// panelCerts 管面板自己那张证书的申请与读取。
type panelCerts struct {
	mu      sync.Mutex
	dir     string
	domain  string
	email   string
	caURL   string
	issuer  *acme.DNSIssuer
	pending *acme.PendingTXT

	// extraNames 返回额外要写进证书的域名（各节点的隧道后缀）
	extraNames func() []string
}

// NewPanelCerts 创建面板证书管理器。
func NewPanelCerts(dir, domain, email, caURL string) *panelCerts {
	return &panelCerts{dir: dir, domain: domain, email: email, caURL: caURL}
}

// Path 返回面板证书的存放目录。
func (p *panelCerts) Path() string { return p.dir }

// Load 读取已保存的证书。没有证书时返回 nil, nil。
func (p *panelCerts) Load() (*tls.Certificate, error) {
	certPEM, err := os.ReadFile(filepath.Join(p.dir, panelCertFullChain))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}

		return nil, err
	}

	keyPEM, err := os.ReadFile(filepath.Join(p.dir, panelCertPrivKey))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}

		return nil, err
	}

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("面板证书无法解析：%w", err)
	}

	return &cert, nil
}

// Has 报告是否已经有可用证书。
func (p *panelCerts) Has() bool {
	cert, err := p.Load()

	return err == nil && cert != nil
}

// Status 返回给页面用的状态。
func (p *panelCerts) Status() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := map[string]any{
		"Domain":  p.domain,
		"HasCert": false,
		"Pending": p.pending,
	}

	cert, err := p.Load()
	if err != nil || cert == nil {
		return out
	}

	out["HasCert"] = true

	leaf := cert.Leaf
	if leaf == nil && len(cert.Certificate) > 0 {
		if parsed, err := parseLeaf(cert.Certificate[0]); err == nil {
			leaf = parsed
		}
	}

	if leaf != nil {
		left := int(time.Until(leaf.NotAfter).Hours() / 24)

		out["NotAfter"] = leaf.NotAfter.Format("2006-01-02")
		out["DaysLeft"] = left
		out["Expiring"] = left <= 30
		out["Expired"] = left <= 0
	}

	return out
}

// Start 发起一次 DNS-01 申请，返回要加的 TXT 记录。
func (p *panelCerts) Start(ctx context.Context) (*acme.PendingTXT, error) {
	if p.domain == "" {
		return nil, errors.New("没有配置面板域名")
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.issuer == nil {
		issuer, err := acme.NewPanelIssuer(p.dir, p.email, p.caURL)
		if err != nil {
			return nil, err
		}

		p.issuer = issuer
	}

	names := []string{p.domain}

	// 面板统一入口，隧道流量的 TLS 也在这里终止，所以隧道域名要
	// 一起写进这张证书——分两张就得按 SNI 挑证书，多一层复杂度。
	if p.extraNames != nil {
		for _, suffix := range p.extraNames() {
			suffix = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(suffix), "*."), ".")
			if suffix == "" || suffix == p.domain {
				continue
			}

			names = append(names, "*."+suffix, suffix)
		}
	}

	txt, err := p.issuer.StartNames(ctx, names)
	if err != nil {
		return nil, err
	}

	p.pending = txt

	return txt, nil
}

// Pending 返回当前待验证的申请。
func (p *panelCerts) Pending() *acme.PendingTXT {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.pending
}

// Cancel 放弃当前申请。
func (p *panelCerts) Cancel() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.issuer != nil {
		p.issuer.Cancel()
	}

	p.pending = nil
}

// Finish 校验并落盘证书。
//
// 落盘后需要重启面板才会用上新证书：TLS 配置在启动时就装好了。
func (p *panelCerts) Finish(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.issuer == nil || p.pending == nil {
		return errors.New("没有待验证的申请")
	}

	cert, err := p.issuer.Finish(ctx)
	if err != nil {
		return err
	}

	if err := p.write(cert); err != nil {
		return err
	}

	p.pending = nil

	return nil
}

// write 把证书和私钥写到磁盘。
func (p *panelCerts) write(cert *tls.Certificate) error {
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return err
	}

	var certPEM []byte

	for _, der := range cert.Certificate {
		block, err := pemEncodeCert(der)
		if err != nil {
			return err
		}

		certPEM = append(certPEM, block...)
	}

	keyPEM, err := pemEncodeKey(cert.PrivateKey)
	if err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(p.dir, panelCertFullChain), certPEM, 0o600); err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(p.dir, panelCertPrivKey), keyPEM, 0o600)
}

// Clear 删掉已保存的证书。
func (p *panelCerts) Clear() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.pending = nil

	if p.issuer != nil {
		p.issuer.Cancel()
	}

	for _, name := range []string{panelCertFullChain, panelCertPrivKey} {
		if err := os.Remove(filepath.Join(p.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	return nil
}

// ---- 页面处理器 ----

// panelCertStart 发起面板证书申请。
func (s *Server) panelCertStart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	if s.panelCerts == nil || s.panelCerts.domain == "" {
		setFlash(w, flashErr, "先在配置文件里填上 domain")

		http.Redirect(w, r, "/admin/settings#panel-cert", http.StatusSeeOther)

		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	if _, err := s.panelCerts.Start(ctx); err != nil {
		s.log.Error("申请面板证书失败", "err", err)
		setFlash(w, flashErr, "申请失败："+err.Error())
	} else {
		setFlash(w, flashOK, "已生成验证记录，按下面的内容去 DNS 服务商添加")
	}

	http.Redirect(w, r, "/admin/settings#panel-cert", http.StatusSeeOther)
}

// panelCertVerify 校验 DNS 记录并签发。
func (s *Server) panelCertVerify(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	// 用一个独立的 context：DNS 轮询可能要几分钟，绑在请求上会被
	// 浏览器或中间层的超时提前掐断，表现为一句 context canceled。
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if err := s.panelCerts.Finish(ctx); err != nil {
		s.log.Error("面板证书验证失败", "err", err)
		setFlash(w, flashErr, "验证没通过："+err.Error())
	} else {
		setFlash(w, flashOK, "证书已签发，重启面板后生效：systemctl restart ldfrpd")
	}

	http.Redirect(w, r, "/admin/settings#panel-cert", http.StatusSeeOther)
}

// panelCertCancel 放弃当前申请。
func (s *Server) panelCertCancel(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	s.panelCerts.Cancel()
	setFlash(w, flashOK, "已取消")

	http.Redirect(w, r, "/admin/settings#panel-cert", http.StatusSeeOther)
}

// panelCertClear 删掉面板证书。
//
// 删完重启就会退回 HTTP，所以二次确认里要写清楚。
func (s *Server) panelCertClear(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	if err := s.panelCerts.Clear(); err != nil {
		s.log.Error("清除面板证书失败", "err", err)
		setFlash(w, flashErr, "清除失败："+err.Error())
	} else {
		setFlash(w, flashOK, "已清除，重启面板后会退回 HTTP")
	}

	http.Redirect(w, r, "/admin/settings#panel-cert", http.StatusSeeOther)
}

// Covers 报告面板证书是否覆盖某个隧道后缀。
//
// 面板统一入口时，本机节点的 HTTPS 由面板那张证书提供，节点自己
// 不需要再单独签一份。判断「这台节点有没有证书」得把这里算进去，
// 否则界面上会写着「无证书」，而实际上访问是通的。
func (p *panelCerts) Covers(suffix string) bool {
	if suffix == "" {
		return false
	}

	cert, err := p.Load()
	if err != nil || cert == nil {
		return false
	}

	leaf := cert.Leaf
	if leaf == nil && len(cert.Certificate) > 0 {
		if parsed, perr := parseLeaf(cert.Certificate[0]); perr == nil {
			leaf = parsed
		}
	}

	if leaf == nil {
		return false
	}

	want := "*." + strings.TrimPrefix(strings.TrimPrefix(suffix, "*."), ".")

	for _, name := range leaf.DNSNames {
		n := strings.ToLower(strings.TrimSuffix(name, "."))
		if n == want || n == strings.TrimPrefix(want, "*.") {
			return true
		}
	}

	return false
}

// PanelCertExpiry 返回面板证书的到期信息，供节点页展示。
func (p *panelCerts) Expiry() (notAfter time.Time, daysLeft int, ok bool) {
	cert, err := p.Load()
	if err != nil || cert == nil {
		return time.Time{}, 0, false
	}

	leaf := cert.Leaf
	if leaf == nil && len(cert.Certificate) > 0 {
		if parsed, perr := parseLeaf(cert.Certificate[0]); perr == nil {
			leaf = parsed
		}
	}

	if leaf == nil {
		return time.Time{}, 0, false
	}

	return leaf.NotAfter, int(time.Until(leaf.NotAfter).Hours() / 24), true
}