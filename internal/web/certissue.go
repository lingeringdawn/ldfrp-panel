package web

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/node"
)

// 控制台作为 CA 给节点签证书。
//
// 多节点部署时这是必要能力：如果每个节点各自自签，用户要往系统里
// 导入 N 份根证书，没人受得了。统一由控制台签，用户只导入一份。
//
// 签的是泛域名（*.隧道后缀），一张覆盖所有隧道域名，
// 节点换隧道不用重新签。

// nodeCertificate 为节点签发当前生效的证书。
//
// 没有配置隧道域名后缀时返回 nil：节点只能提供 TCP/UDP 隧道，
// 用不上 TLS。
func (s *Server) nodeCertificate(ctx context.Context) (*node.Certificate, error) {
	suffix := strings.TrimSpace(s.settings.Get("tunnel.domain_suffix"))

	if suffix == "" {
		return nil, nil
	}

	suffix = strings.TrimPrefix(strings.TrimPrefix(suffix, "*."), ".")

	if !validCertDomain(suffix) {
		return nil, errText("隧道域名后缀格式不正确：" + suffix)
	}

	domain := "*." + suffix

	certPEM, keyPEM, err := s.signForDomain([]string{domain, suffix})
	if err != nil {
		return nil, err
	}

	return &node.Certificate{
		Version: s.certVersion(),
		Domains: []string{domain, suffix},
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
	}, nil
}

// certVersion 是证书的版本号。
//
// 用隧道后缀的哈希做版本：后缀一变，版本就变，节点会自动换证书。
// 不需要额外的自增字段。
func (s *Server) certVersion() int {
	v := 0

	for _, r := range s.settings.Get("tunnel.domain_suffix") {
		v = v*31 + int(r)
	}

	if v < 0 {
		v = -v
	}

	return v
}

// signForDomain 用控制台的 CA 签发一张证书。
//
// 每次签发都生成新的叶子密钥：私钥不该在多个地方复用，
// 而且节点之间也互相看不到对方的私钥。
func (s *Server) signForDomain(hosts []string) (certPEM, keyPEM string, err error) {
	ca := s.localCA
	if ca == nil {
		return "", "", errors.New("控制台没有可用的 CA：请启用证书")
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", err
	}

	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: hosts[0],
		},
		NotBefore:   time.Now().Add(-time.Hour),
		NotAfter:    time.Now().AddDate(1, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tpl.IPAddresses = append(tpl.IPAddresses, ip)
		} else {
			tpl.DNSNames = append(tpl.DNSNames, h)
		}
	}

	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.Certificate(), &key.PublicKey, ca.PrivateKey())
	if err != nil {
		return "", "", err
	}

	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	// 关键：把 CA 证书也带上，节点可以直接组成完整链
	certPEM += string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Certificate().Raw}))

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", err
	}

	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))

	return certPEM, keyPEM, nil
}

// validCertDomain 粗略校验域名，避免把奇怪的值签进证书。
func validCertDomain(v string) bool {
	if v == "" || len(v) > 191 {
		return false
	}

	if strings.HasPrefix(v, ".") || strings.HasSuffix(v, ".") {
		return false
	}

	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z',
			r >= '0' && r <= '9',
			r == '-', r == '.':
			continue
		default:
			return false
		}
	}

	return strings.Contains(v, ".")
}
