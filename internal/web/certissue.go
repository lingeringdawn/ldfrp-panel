package web

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/node"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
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
func (s *Server) nodeCertificate(ctx context.Context, n *store.Node) (*node.Certificate, error) {
	if n == nil || s.tunnelCerts == nil {
		return nil, nil
	}

	// 后缀跟着节点走：每台节点可以有自己的一套域名。
	suffix := strings.TrimPrefix(strings.TrimPrefix(n.DomainSuffix, "*."), ".")

	if suffix == "" {
		return nil, nil
	}

	if !validCertDomain(suffix) {
		return nil, errText("节点「" + n.Name + "」的域名后缀格式不正确：" + suffix)
	}

	// 证书来源是部署者提供的：要么面板引导他走 DNS-01 签的，
	// 要么他自己申请好放进来。两种都不再由面板自签——
	// 自签的证书浏览器不认，访问者要逐台装根证书，给别人用推不动。
	cert := s.tunnelCerts.Cert(suffix)
	if cert == nil {
		return nil, nil
	}

	leaf := cert.Leaf
	if leaf == nil && len(cert.Certificate) > 0 {
		if parsed, err := x509.ParseCertificate(cert.Certificate[0]); err == nil {
			leaf = parsed
		}
	}

	if leaf == nil {
		return nil, nil
	}

	certPEM, err := pemCertChain(cert)
	if err != nil {
		return nil, err
	}

	keyPEM, err := pemPrivateKey(cert)
	if err != nil {
		return nil, err
	}

	return &node.Certificate{
		Version: s.certVersion(suffix),
		Domains: leaf.DNSNames,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
	}, nil
}

// pemCertChain 把证书链编码成 PEM。
func pemCertChain(cert *tls.Certificate) (string, error) {
	var out []byte

	for _, der := range cert.Certificate {
		out = append(out, pem.EncodeToMemory(&pem.Block{
			Type: "CERTIFICATE", Bytes: der,
		})...)
	}

	if len(out) == 0 {
		return "", errText("证书内容为空")
	}

	return string(out), nil
}

// pemPrivateKey 把私钥编码成 PEM。
func pemPrivateKey(cert *tls.Certificate) (string, error) {
	switch k := cert.PrivateKey.(type) {
	case *ecdsa.PrivateKey:
		der, err := x509.MarshalECPrivateKey(k)
		if err != nil {
			return "", err
		}

		return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), nil
	case *rsa.PrivateKey:
		return string(pem.EncodeToMemory(&pem.Block{
			Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k),
		})), nil
	default:
		return "", errText("私钥类型不支持")
	}
}

// certVersion 是证书的版本号。
//
// 用隧道后缀的哈希做版本：后缀一变，版本就变，节点会自动换证书。
// 不需要额外的自增字段。
func (s *Server) certVersion(suffix string) int {
	v := 0

	for _, r := range suffix {
		v = v*31 + int(r)
	}

	if v < 0 {
		v = -v
	}

	return v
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
