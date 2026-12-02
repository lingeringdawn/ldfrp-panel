package node

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
)

// Certificate 是控制台下发给节点的 TLS 证书。
//
// 多节点场景下由控制台统一签发：用户只需要导入一份根证书，
// 所有节点都绿锁。节点自己不碰 ACME，也就不需要每台机器 80 端口
// 对公网开放来做校验。
//
// 用版本号做增量：节点把已装的版本带上来，控制台只在落后时才下发，
// 避免每 30 秒心跳都传一遍 PEM。
type Certificate struct {
	Version int      `json:"version"`
	Domains []string `json:"domains"`
	CertPEM string   `json:"cert_pem"`
	KeyPEM  string   `json:"key_pem"`
}

// Pair 把 PEM 解析成 tls.Certificate，供 gateway 使用。
func (c *Certificate) Pair() (tls.Certificate, error) {
	if c == nil || c.CertPEM == "" {
		return tls.Certificate{}, fmt.Errorf("没有可用证书")
	}

	pair, err := tls.X509KeyPair([]byte(c.CertPEM), []byte(c.KeyPEM))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("证书格式错误：%w", err)
	}

	return pair, nil
}

// TLSConfig 用下发的证书构造 gateway 的 TLS 配置。
//
// 只支持单个证书对：控制台签的是泛域名，一张覆盖所有隧道域名。
func (c *Certificate) TLSConfig() (*tls.Config, error) {
	pair, err := c.Pair()
	if err != nil {
		return nil, err
	}

	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{pair},
		NextProtos:   []string{"h2", "http/1.1"},
	}, nil
}

// Marshal 序列化，用于落盘。
func (c *Certificate) Marshal() ([]byte, error) {
	return json.MarshalIndent(c, "", "  ")
}

// UnmarshalCertificate 反序列化。
func UnmarshalCertificate(raw []byte) (*Certificate, error) {
	var c Certificate

	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}

	return &c, nil
}
