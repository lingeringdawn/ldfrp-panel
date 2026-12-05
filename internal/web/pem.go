package web

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

// parseLeaf 解析 DER 形式的证书。
func parseLeaf(der []byte) (*x509.Certificate, error) {
	return x509.ParseCertificate(der)
}

// pemEncodeCert 把 DER 证书编成 PEM。
func pemEncodeCert(der []byte) ([]byte, error) {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

// pemEncodeKey 把私钥编成 PEM。ACME 签出来的都是 ECDSA P-256。
func pemEncodeKey(key any) ([]byte, error) {
	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("不支持的私钥类型：%T", key)
	}

	der, err := x509.MarshalECPrivateKey(ec)
	if err != nil {
		return nil, err
	}

	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), nil
}
