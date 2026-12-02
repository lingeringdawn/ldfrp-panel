// Package cert 负责证书的分层获取。
//
// 三种模式，按部署者愿意提供的信息自动选择：
//
//	self   零配置。本地生成一个 CA，按域名动态签发。
//	       用户把根证书导入系统后即为绿锁，不需要任何外部服务。
//	acme   配了域名但没有 DNS API。每个域名单独走 HTTP-01。
//	       不需要任何厂商账号，受 Let's Encrypt 配额约束。
//	dns    配了 DNS API。一张泛域名证书覆盖全部子域名，无配额压力。
//
// 三者的对外接口一致：都返回一个能按 SNI 给证书的 tls.Config。
package cert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// 本地 CA 的文件名。
const (
	caCertFile = "local-ca.crt"
	caKeyFile  = "local-ca.key"
)

// LocalCA 是自签模式下的签发机构。
//
// 只在进程内使用，私钥不离开数据目录（权限 600）。
type LocalCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey

	dir string

	// 已签发证书的缓存。同一域名不重复生成，减少握手时的 CPU 开销。
	mu    sync.RWMutex
	cache map[string]*tls.Certificate
}

// LoadOrCreateCA 读取已有的 CA，没有则生成一套。
//
// 生成后会把根证书路径打出来，方便部署者下载安装。
func LoadOrCreateCA(dir string) (*LocalCA, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建证书目录失败：%w", err)
	}

	certPath := filepath.Join(dir, caCertFile)
	keyPath := filepath.Join(dir, caKeyFile)

	if certPEM, err := os.ReadFile(certPath); err == nil {
		keyPEM, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("CA 私钥缺失：%w", err)
		}

		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return nil, fmt.Errorf("加载 CA 失败：%w", err)
		}

		cert, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, fmt.Errorf("解析 CA 证书失败：%w", err)
		}

		key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("CA 私钥类型不正确")
		}

		return &LocalCA{cert: cert, key: key, dir: dir, cache: map[string]*tls.Certificate{}}, nil
	}

	return generateCA(dir)
}

// generateCA 生成一套新的 CA。
func generateCA(dir string) (*LocalCA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成 CA 私钥失败：%w", err)
	}

	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}

	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "LDFRP Local CA",
			Organization: []string{"LDFRP"},
		},
		// CA 有效期给 10 年：自签场景没有续期机制，
		// 频繁过期会让用户重新导入根证书，体验很差
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
	}

	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("签发 CA 证书失败：%w", err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("解析新建 CA 失败：%w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("编码 CA 私钥失败：%w", err)
	}

	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := os.WriteFile(filepath.Join(dir, caCertFile), certPEM, 0o644); err != nil {
		return nil, fmt.Errorf("写入 CA 证书失败：%w", err)
	}

	if err := os.WriteFile(filepath.Join(dir, caKeyFile), keyPEM, 0o600); err != nil {
		return nil, fmt.Errorf("写入 CA 私钥失败：%w", err)
	}

	return &LocalCA{cert: cert, key: key, dir: dir, cache: map[string]*tls.Certificate{}}, nil
}

// Certificate 返回 CA 证书，供签发时作为父证书。
func (c *LocalCA) Certificate() *x509.Certificate { return c.cert }

// PrivateKey 返回 CA 私钥。
func (c *LocalCA) PrivateKey() *ecdsa.PrivateKey { return c.key }

// CertPEM 返回根证书的 PEM 文本，供节点下载导入。
func (c *LocalCA) CertPEM() ([]byte, error) {
	return os.ReadFile(c.CertPath())
}

// CertPath 返回根证书路径，供「下载根证书」入口使用。
func (c *LocalCA) CertPath() string {
	return filepath.Join(c.dir, caCertFile)
}

// Sign 为指定域名签发证书。
//
// IP 会被放进 IPAddresses，DNS 名字放进 DNSNames：
// 面板既可能用域名访问，也可能直接用 IP，两种都要能用。
func (c *LocalCA) Sign(hosts []string) (*tls.Certificate, error) {
	if len(hosts) == 0 {
		return nil, fmt.Errorf("没有可签发的域名")
	}

	key := c.cacheKey(hosts)

	c.mu.RLock()
	if cert, ok := c.cache[key]; ok {
		c.mu.RUnlock()

		return cert, nil
	}
	c.mu.RUnlock()

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成叶子私钥失败：%w", err)
	}

	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}

	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: hosts[0],
		},
		// 叶子证书给 2 年：比 CA 短，但不至于像 ACME 那样
		// 60 天就要续一次（自签续期没有自动化，越少越好）
		NotBefore:   time.Now().Add(-time.Hour),
		NotAfter:    time.Now().AddDate(2, 0, 0),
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

	der, err := x509.CreateCertificate(rand.Reader, tpl, c.cert, &leafKey.PublicKey, c.key)
	if err != nil {
		return nil, fmt.Errorf("签发域名证书失败：%w", err)
	}

	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("解析新签证书失败：%w", err)
	}

	cert := &tls.Certificate{
		Certificate: [][]byte{der, c.cert.Raw},
		PrivateKey:  leafKey,
		Leaf:        leaf,
	}

	c.mu.Lock()
	c.cache[key] = cert
	c.mu.Unlock()

	return cert, nil
}

// cacheKey 把域名集合拼成稳定的缓存键。
func (c *LocalCA) cacheKey(hosts []string) string {
	key := ""

	for _, h := range hosts {
		key += h + "|"
	}

	return key
}

// randomSerial 生成一个随机的证书序列号。
func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)

	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, fmt.Errorf("生成序列号失败：%w", err)
	}

	return n, nil
}
