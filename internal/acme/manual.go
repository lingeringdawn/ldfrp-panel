package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
)

// DNS-01 手动验证签发。
//
// 签发泛域名证书只能用 DNS-01：Let's Encrypt 不对 HTTP-01 发通配符。
// 而 DNS-01 必须往 DNS 里写一条 TXT 记录——要么程序调服务商 API，
// 要么人工加。这里走后者：把记录内容告诉部署者，他自己去加，
// 加完回来点一下验证。
//
// 好处是面板不持有任何 DNS 凭据。代价是每 90 天续期时要再操作一次。

// TXT 记录的等待上限。
//
// 各家 DNS 生效时间差异很大：Cloudflare 几秒、阿里云几十秒、
// DNSPod 可能几分钟。给足余量，但也不能无限等。
const (
	dnsPropagationTimeout = 10 * time.Minute
	dnsPollInterval       = 5 * time.Second
)

// PendingTXT 是一次待验证的申请。
type PendingTXT struct {
	// Domain 是申请证书的主域名，形如 *.frp.example.com
	Domain string
	// Names 是这张证书覆盖的全部名字
	Names []string
	// RecordName 是 TXT 记录的完整名字
	RecordName string
	// RecordShort 是多数 DNS 面板里该填的短名（去掉 Domain 后缀部分）
	RecordShort string
	// Value 是 TXT 记录的值
	Value string
	// Records 是这次需要添加的全部 TXT 记录，按记录名分组。
	// 多域名时不同名字可能落在不同的记录名下，只给一条会让用户加漏。
	Records []TXTRecord

	// Created 是本次申请的发起时间
	Created time.Time

	order     *acme.Order
	authzURLs []string
	challenges map[string]*pendingAuthz // authzURL → 域名与它的 dns-01 challenge
}

// TXTRecord 是一条要添加的 DNS 记录。
type TXTRecord struct {
	// Name 是完整的记录名
	Name string
	// Short 是多数 DNS 面板里该填的短名
	Short string
	// Value 是记录值
	Value string
}

// pendingAuthz 把一条授权和它的域名放在一起。
//
// 每个名字的记录名不一样：*（泛域名）和不带通配符的那个虽然同在
// _acme-challenge.<后缀> 下，但前缀不同的名字就落在别的记录名上了。
type pendingAuthz struct {
	name string
	chal *acme.Challenge
}

// DNSIssuer 负责用 DNS-01 手动验证申请证书。
type DNSIssuer struct {
	client   *acme.Client
	cacheDir string
	email    string

	// singleName 为真时只申请裸域名，不带泛域名（面板证书用）
	singleName bool

	mu      sync.Mutex
	pending *PendingTXT
}

// NewDNSIssuer 创建签发器。
//
// caURL 留空时用 Let's Encrypt 生产环境；调试时传 staging 地址，
// 避免把生产环境的速率限额用光。
func NewDNSIssuer(cacheDir, email, caURL string) (*DNSIssuer, error) {
	key, err := loadOrCreateAccountKey(filepath.Join(cacheDir, "acme-account.key"))
	if err != nil {
		return nil, err
	}

	if caURL == "" {
		caURL = acme.LetsEncryptURL
	}

	return &DNSIssuer{
		client: &acme.Client{
			Key:          key,
			DirectoryURL: caURL,
		},
		cacheDir: cacheDir,
		email:    strings.TrimSpace(email),
	}, nil
}

// NewPanelIssuer 创建只申请裸域名（不带泛域名）的签发器。
//
// 面板自己的证书只需要一个名字。走泛域名那套会多一条授权、多一个
// TXT 值，而页面上只显示一条，用户加完以为齐了，实际上永远等不到。
func NewPanelIssuer(cacheDir, email, caURL string) (*DNSIssuer, error) {
	d, err := NewDNSIssuer(cacheDir, email, caURL)
	if err != nil {
		return nil, err
	}

	d.singleName = true

	return d, nil
}

// loadOrCreateAccountKey 读取已有的 ACME 账户密钥，没有就生成一套。
//
// 复用同一个账户很重要：每次申请都注册新账户会很快撞上
// Let's Encrypt 的账户限额。
func loadOrCreateAccountKey(path string) (*ecdsa.PrivateKey, error) {
	if raw, err := os.ReadFile(path); err == nil {
		block, _ := pem.Decode(raw)
		if block != nil {
			if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
				return key, nil
			}
		}
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		return nil, err
	}

	return key, nil
}

// ensureAccount 注册（或复用）ACME 账户。
func (d *DNSIssuer) ensureAccount(ctx context.Context) error {
	// 邮箱可选：不填也能签发和续期，只是 CA 没法在出问题时通知你。
	// 到期提醒由面板自己的自检负责，所以不依赖这一项。
	acct := &acme.Account{}

	if d.email != "" {
		acct.Contact = []string{"mailto:" + d.email}
	}

	_, err := d.client.Register(ctx, acct, func(string) bool { return true })
	if err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return err
	}

	return nil
}

// Start 发起一次申请，返回需要部署者添加的 TXT 记录。
//
// 这里只建订单、取 challenge、算好 TXT 值，不通知验证——
// 要等部署者把记录加上并生效。
func (d *DNSIssuer) Start(ctx context.Context, suffix string) (*PendingTXT, error) {
	suffix = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(suffix), "*."), ".")

	if suffix == "" {
		return nil, errors.New("隧道域名后缀为空")
	}

	// 泛域名本身 + 裸后缀：这样用户既可以用子域，也可以直接用后缀访问。
	//
	// 不限定层级：后缀是 example.com 就是 *.example.com，
	// 是 frp.example.com 就是 *.frp.example.com，更深的同理。
	//
	// 面板自己的证书走同样的流程，但它只要一个名字：带上泛域名会多出
	// 一条授权、多一个 TXT 值，加漏一个就一直等不到验证通过。
	names := []string{"*." + suffix, suffix}

	if d.singleName {
		names = []string{suffix}
	}

	return d.startWithNames(ctx, names)
}

// StartNames 用给定的名字列表发起一次申请。
//
// 一张证书可以带多个名字：面板统一入口时，它既要管自己的域名，
// 也要管各节点的隧道后缀。
func (d *DNSIssuer) StartNames(ctx context.Context, names []string) (*PendingTXT, error) {
	clean := make([]string, 0, len(names))

	for _, n := range names {
		n = strings.TrimSpace(n)
		if n != "" {
			clean = append(clean, n)
		}
	}

	if len(clean) == 0 {
		return nil, errors.New("没有要申请的名字")
	}

	return d.startWithNames(ctx, clean)
}

// startWithNames 是 Start 和 StartNames 的共同实现。
func (d *DNSIssuer) startWithNames(ctx context.Context, names []string) (*PendingTXT, error) {

	if err := d.ensureAccount(ctx); err != nil {
		return nil, fmt.Errorf("注册 ACME 账户失败：%w", err)
	}

	ids := make([]acme.AuthzID, 0, len(names))
	for _, n := range names {
		ids = append(ids, acme.AuthzID{Type: "dns", Value: n})
	}

	order, err := d.client.AuthorizeOrder(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("创建证书订单失败：%w", err)
	}

	p := &PendingTXT{
		Domain:     names[0],
		Names:      names,
		Created:    time.Now(),
		order:      order,
		authzURLs:  order.AuthzURLs,
		challenges: make(map[string]*pendingAuthz),
	}

	// 每个待验证的名字各有一条 challenge，TXT 记录名相同、值不同
	values := make([]string, 0, len(order.AuthzURLs))

	for _, url := range order.AuthzURLs {
		authz, err := d.client.GetAuthorization(ctx, url)
		if err != nil {
			return nil, fmt.Errorf("获取验证信息失败：%w", err)
		}

		var chal *acme.Challenge

		for _, c := range authz.Challenges {
			if c.Type == "dns-01" {
				chal = c

				break
			}
		}

		if chal == nil {
			return nil, fmt.Errorf("%s 没有可用的 DNS 验证方式", authz.Identifier.Value)
		}

		p.challenges[url] = &pendingAuthz{name: authz.Identifier.Value, chal: chal}
		values = append(values, d.txtValue(chal.Token))
	}

	// 记录名是 _acme-challenge.<去掉了通配符的名字>。
	// 多个名字可能落在不同的记录名下，按记录名分组列出来。
	base := strings.TrimPrefix(strings.TrimPrefix(names[0], "*."), ".")
	p.RecordName = "_acme-challenge." + base
	p.RecordShort = "_acme-challenge"
	p.Value = strings.Join(values, "\n")

	grouped := make(map[string][]string)
	recordOrder := make([]string, 0, len(p.challenges))

	for _, pa := range p.challenges {
		record := "_acme-challenge." + strings.TrimPrefix(strings.TrimPrefix(pa.name, "*."), ".")

		if _, seen := grouped[record]; !seen {
			recordOrder = append(recordOrder, record)
		}

		grouped[record] = append(grouped[record], d.txtValue(pa.chal.Token))
	}

	for _, record := range recordOrder {
		p.Records = append(p.Records, TXTRecord{
			Name:  record,
			Short: "_acme-challenge",
			Value: strings.Join(grouped[record], "\n"),
		})
	}

	d.mu.Lock()
	d.pending = p
	d.mu.Unlock()

	return p, nil
}

// txtValue 算出某个 challenge 对应的 TXT 记录值。
//
// 规范定义：TXT 值 = base64url(sha256(keyAuthorization))，
// 其中 keyAuthorization = token + "." + base64url(sha256(账户公钥))。
func (d *DNSIssuer) txtValue(token string) string {
	// 直接用库的实现：DNS-01 的 TXT 值是
	// base64url(sha256(token + "." + JWK 指纹))，
	// 自己拼容易在指纹算法（RFC 7638）上出错，一旦错了验证必然失败。
	v, err := d.client.DNS01ChallengeRecord(token)
	if err != nil {
		return ""
	}

	return v
}

// Pending 返回当前待验证的申请，没有则返回 nil。
func (d *DNSIssuer) Pending() *PendingTXT {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.pending == nil {
		return nil
	}

	if time.Since(d.pending.Created) > dnsPropagationTimeout {
		d.pending = nil

		return nil
	}

	return d.pending
}

// Cancel 放弃当前申请。
func (d *DNSIssuer) Cancel() {
	d.mu.Lock()
	d.pending = nil
	d.mu.Unlock()
}

// Finish 在部署者确认记录已添加后完成验证并取回证书。
//
// 它不会盲目信任「已添加」这句话：先自己查 DNS，确认记录真的生效了
// 才通知 Let's Encrypt。否则验证一次失败就要重新排队。
func (d *DNSIssuer) Finish(ctx context.Context) (*tls.Certificate, error) {
	d.mu.Lock()
	p := d.pending
	d.mu.Unlock()

	if p == nil {
		return nil, errors.New("没有待验证的申请")
	}

	// 逐条等待记录生效。每条用自己的记录名——不同名字的 TXT 记在
	// 不同位置，全用第一条的记录名会一直等不到。
	for url, pa := range p.challenges {
		record := "_acme-challenge." + strings.TrimPrefix(strings.TrimPrefix(pa.name, "*."), ".")

		if err := waitForTXT(ctx, record, d.txtValue(pa.chal.Token)); err != nil {
			return nil, err
		}

		if _, err := d.client.Accept(ctx, pa.chal); err != nil {
			return nil, fmt.Errorf("提交验证失败：%w", err)
		}

		if _, err := d.client.WaitAuthorization(ctx, url); err != nil {
			return nil, fmt.Errorf("验证未通过：%w", err)
		}
	}

	// 生成密钥和 CSR
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		DNSNames: p.Names,
	}, key)
	if err != nil {
		return nil, err
	}

	// CreateOrderCert 返回的已经是 DER 列表：第一张是站点证书，
	// 后面是中间证书。这里不需要再做 PEM 解码——按 PEM 处理会全部
	// 解不出来，最后拿到一条空链。
	chain, _, err := d.client.CreateOrderCert(ctx, p.order.FinalizeURL, csr, true)
	if err != nil {
		return nil, fmt.Errorf("获取证书失败：%w", err)
	}

	if len(chain) == 0 {
		return nil, errors.New("证书内容为空")
	}

	cert := &tls.Certificate{
		Certificate: chain,
		PrivateKey:  key,
		Leaf:        nil,
	}

	if leaf, err := x509.ParseCertificate(chain[0]); err == nil {
		cert.Leaf = leaf
	}

	// 证书拿到就落盘，同时清掉待验证状态
	if err := d.saveCert(cert); err != nil {
		return nil, err
	}

	d.mu.Lock()
	d.pending = nil
	d.mu.Unlock()

	return cert, nil
}

// saveCert 把证书和私钥写到缓存目录。
func (d *DNSIssuer) saveCert(cert *tls.Certificate) error {
	dir := filepath.Join(d.cacheDir, "tunnel")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	var certPEM []byte

	for _, der := range cert.Certificate {
		certPEM = append(certPEM, pem.EncodeToMemory(&pem.Block{
			Type: "CERTIFICATE", Bytes: der,
		})...)
	}

	keyDER, err := x509.MarshalECPrivateKey(cert.PrivateKey.(*ecdsa.PrivateKey))
	if err != nil {
		return err
	}

	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := os.WriteFile(filepath.Join(dir, "fullchain.pem"), certPEM, 0o600); err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(dir, "privkey.pem"), keyPEM, 0o600)
}

var _ = pkix.Name{}
