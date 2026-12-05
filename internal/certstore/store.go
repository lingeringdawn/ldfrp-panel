package certstore

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/acme"
)

// 隧道证书的存放与取用。
//
// 隧道域名必须给访问者一张「浏览器天然信任」的证书，否则每个访问者
// 都要往自己机器里装根证书——给对方一个地址还要教他装证书，
// 这个要求在实际使用中无法满足。
//
// 证书按「域名后缀」分开存：每个节点可以有自己的后缀，因为域名解析
// 发生在 DNS 层，它不知道隧道建在哪台机器上。多个节点共用一个后缀时，
// 「解析指向 A、隧道却在 B」必然发生。
//
// 每个后缀各自有两种来路：
//
//	acme    面板引导部署者加一条 TXT 记录，走 DNS-01 签泛域名证书
//	upload  部署者自己用 acme.sh 之类签好，把证书和私钥放进来
//
// 两条路都不需要面板持有 DNS API 凭据。

// Source 是证书来源。
type Source string

const (
	// SourceNone 表示还没有证书。
	SourceNone Source = ""
	// SourceACME 表示由面板通过 DNS-01 手动验证签发。
	SourceACME Source = "acme"
	// SourceUpload 表示部署者自己提供。
	SourceUpload Source = "upload"
)

// Status 是某个后缀的证书状况。
type Status struct {
	Suffix    string
	Source    Source
	Names     []string
	NotBefore time.Time
	NotAfter  time.Time
	DaysLeft  int
	HasCert   bool
}

// Expiring 表示证书即将到期，应该提醒部署者。
func (s Status) Expiring() bool {
	return s.HasCert && s.DaysLeft <= 30
}

// Expired 表示证书已经过期。
func (s Status) Expired() bool {
	return s.HasCert && s.DaysLeft <= 0
}

// entry 是一个后缀对应的证书。
type entry struct {
	cert   *tls.Certificate
	source Source
}

// Store 管理各后缀的隧道证书。
type Store struct {
	dir string

	mu      sync.RWMutex
	certs   map[string]*entry
	issuers map[string]*acme.DNSIssuer
	pending map[string]*acme.PendingTXT
}

// New 创建证书仓库，并加载磁盘上已有的证书。
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	s := &Store{
		dir:     dir,
		certs:   make(map[string]*entry),
		issuers: make(map[string]*acme.DNSIssuer),
		pending: make(map[string]*acme.PendingTXT),
	}

	s.loadAll()

	return s, nil
}

// suffixDir 是某个后缀的存放目录。
//
// 后缀里可能有 "."，直接当目录名没问题，但要防住路径穿越。
func (s *Store) suffixDir(suffix string) string {
	safe := strings.ReplaceAll(suffix, "..", "")

	return filepath.Join(s.dir, "tunnel", safe)
}

// loadAll 扫描磁盘，把已有的证书读进内存。
func (s *Store) loadAll() {
	root := filepath.Join(s.dir, "tunnel")

	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}

		suffix := e.Name()

		cert, err := tls.LoadX509KeyPair(
			filepath.Join(root, suffix, "fullchain.pem"),
			filepath.Join(root, suffix, "privkey.pem"),
		)
		if err != nil {
			continue
		}

		if cert.Leaf == nil {
			if leaf, err := x509.ParseCertificate(cert.Certificate[0]); err == nil {
				cert.Leaf = leaf
			}
		}

		s.certs[suffix] = &entry{cert: &cert, source: SourceUpload}
	}
}

// Cert 返回某个后缀的证书，没有则返回 nil。
func (s *Store) Cert(suffix string) *tls.Certificate {
	suffix = normalize(suffix)

	s.mu.RLock()
	defer s.mu.RUnlock()

	if e, ok := s.certs[suffix]; ok {
		return e.cert
	}

	return nil
}

// Status 返回某个后缀的证书状况。
func (s *Store) Status(suffix string) Status {
	suffix = normalize(suffix)

	s.mu.RLock()
	defer s.mu.RUnlock()

	st := Status{Suffix: suffix}

	e, ok := s.certs[suffix]
	if !ok || e.cert == nil || e.cert.Leaf == nil {
		return st
	}

	leaf := e.cert.Leaf

	st.Source = e.source
	st.Names = leaf.DNSNames
	st.NotBefore = leaf.NotBefore
	st.NotAfter = leaf.NotAfter
	st.DaysLeft = int(time.Until(leaf.NotAfter).Hours() / 24)
	st.HasCert = true

	return st
}

// Upload 接收部署者自己提供的证书。
//
// 三项检查：能解析、私钥配对、覆盖这个后缀。最后一项最重要——
// 域名不匹配时浏览器照样报警，等于白配。
func (s *Store) Upload(certPEM, keyPEM, suffix string) error {
	suffix = normalize(suffix)

	if suffix == "" {
		return errors.New("还没有设置隧道域名后缀")
	}

	certPEM = strings.TrimSpace(certPEM)
	keyPEM = strings.TrimSpace(keyPEM)

	if certPEM == "" || keyPEM == "" {
		return errors.New("证书和私钥都要填")
	}

	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return fmt.Errorf("证书或私钥格式不对：%w", err)
	}

	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("解析证书失败：%w", err)
	}

	if time.Now().After(leaf.NotAfter) {
		return fmt.Errorf("这张证书 %s 已经过期", leaf.NotAfter.Format("2006-01-02"))
	}

	if !coversSuffix(leaf.DNSNames, suffix) {
		return fmt.Errorf("证书覆盖的是 %s，用不到 %s 上",
			strings.Join(leaf.DNSNames, "、"), suffix)
	}

	pair.Leaf = leaf

	dir := s.suffixDir(suffix)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(dir, "fullchain.pem"), []byte(certPEM+"\n"), 0o600); err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(dir, "privkey.pem"), []byte(keyPEM+"\n"), 0o600); err != nil {
		return err
	}

	s.mu.Lock()
	s.certs[suffix] = &entry{cert: &pair, source: SourceUpload}
	delete(s.pending, suffix)
	s.mu.Unlock()

	return nil
}

// coversSuffix 判断证书里的名字能不能覆盖这个后缀下的隧道域名。
//
// 后缀本身可以是任意层级：example.com、frp.example.com、
// a.b.example.com 都算合法。
func coversSuffix(names []string, suffix string) bool {
	want := "*." + normalize(suffix)

	for _, n := range names {
		n = normalize(n)

		if n == want || n == normalize(suffix) {
			return true
		}
	}

	return false
}

// Clear 清掉某个后缀的证书。
func (s *Store) Clear(suffix string) {
	suffix = normalize(suffix)

	s.mu.Lock()
	delete(s.certs, suffix)
	delete(s.pending, suffix)
	delete(s.issuers, suffix)
	s.mu.Unlock()

	_ = os.RemoveAll(s.suffixDir(suffix))
}

// StartACME 开始一次申请，返回需要部署者添加的 TXT 记录。
func (s *Store) StartACME(ctx context.Context, suffix, email, caURL string) (*acme.PendingTXT, error) {
	suffix = normalize(suffix)

	if suffix == "" {
		return nil, errors.New("还没有设置隧道域名后缀")
	}

	if err := checkPublicSuffix(suffix); err != nil {
		return nil, err
	}

	issuer, err := acme.NewDNSIssuer(filepath.Join(s.suffixDir(suffix), "acme"), email, caURL)
	if err != nil {
		return nil, err
	}

	p, err := issuer.Start(ctx, suffix)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.issuers[suffix] = issuer
	s.pending[suffix] = p
	s.mu.Unlock()

	return p, nil
}

// PendingACME 返回某个后缀正在等待验证的申请。
func (s *Store) PendingACME(suffix string) *acme.PendingTXT {
	suffix = normalize(suffix)

	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.pending[suffix]
}

// CancelACME 放弃某个后缀的申请。
func (s *Store) CancelACME(suffix string) {
	suffix = normalize(suffix)

	s.mu.Lock()
	if iss := s.issuers[suffix]; iss != nil {
		iss.Cancel()
	}

	delete(s.pending, suffix)
	delete(s.issuers, suffix)
	s.mu.Unlock()
}

// FinishACME 在部署者加好记录后完成验证并落盘。
func (s *Store) FinishACME(ctx context.Context, suffix string) (*tls.Certificate, error) {
	suffix = normalize(suffix)

	s.mu.RLock()
	issuer := s.issuers[suffix]
	s.mu.RUnlock()

	if issuer == nil {
		return nil, errors.New("没有进行中的申请")
	}

	cert, err := issuer.Finish(ctx)
	if err != nil {
		return nil, err
	}

	if err := s.saveCert(suffix, cert); err != nil {
		return nil, err
	}

	if cert.Leaf == nil && len(cert.Certificate) > 0 {
		if leaf, err := x509.ParseCertificate(cert.Certificate[0]); err == nil {
			cert.Leaf = leaf
		}
	}

	s.mu.Lock()
	s.certs[suffix] = &entry{cert: cert, source: SourceACME}
	delete(s.pending, suffix)
	s.mu.Unlock()

	return cert, nil
}

// saveCert 把证书写到这个后缀的目录。
func (s *Store) saveCert(suffix string, cert *tls.Certificate) error {
	dir := s.suffixDir(suffix)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	var certPEM []byte

	for _, der := range cert.Certificate {
		certPEM = append(certPEM, pem.EncodeToMemory(&pem.Block{
			Type: "CERTIFICATE", Bytes: der,
		})...)
	}

	key, ok := cert.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return errors.New("私钥类型不支持")
	}

	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}

	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})

	if err := os.WriteFile(filepath.Join(dir, "fullchain.pem"), certPEM, 0o600); err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(dir, "privkey.pem"), keyPEM, 0o600)
}

// Suffixes 返回所有有证书的后缀，供页面列出。
func (s *Store) Suffixes() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]string, 0, len(s.certs))

	for k := range s.certs {
		out = append(out, k)
	}

	return out
}

// normalize 统一后缀格式。
func normalize(suffix string) string {
	suffix = strings.ToLower(strings.TrimSpace(suffix))
	suffix = strings.TrimPrefix(strings.TrimPrefix(suffix, "*."), ".")
	suffix = strings.Trim(strings.TrimSpace(suffix), ".")

	return suffix
}

// checkPublicSuffix 确认后缀能被公信 CA 签发。
//
// 保留后缀（.local / .test / .invalid 之类）在本地解析里常用，但 CA
// 一定拒绝。提前拦住比等 CA 回一段英文报错要清楚。
func checkPublicSuffix(suffix string) error {
	parts := strings.Split(suffix, ".")

	if len(parts) < 2 {
		return fmt.Errorf("%s 不是完整域名：至少要两段，例如 example.com", suffix)
	}

	switch parts[len(parts)-1] {
	case "local", "localhost", "test", "invalid", "example", "internal", "lan", "home":
		return fmt.Errorf("%s 用的是保留后缀 .%s，公信 CA 不会为它签发证书。换一个真实域名，例如 node1.example.com",
			suffix, parts[len(parts)-1])
	}

	for _, p := range parts {
		if p == "" {
			return fmt.Errorf("%s 格式不正确", suffix)
		}
	}

	return nil
}
