package certstore

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

// makeCert 造一张指定域名的证书，用于测试。
func makeCert(t *testing.T, names []string, notAfter time.Time) (certPEM, keyPEM string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))

	return certPEM, keyPEM
}

func TestUploadAcceptsMatchingCert(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	certPEM, keyPEM := makeCert(t, []string{"*.node1.example.com", "node1.example.com"},
		time.Now().Add(90*24*time.Hour))

	if err := s.Upload(certPEM, keyPEM, "node1.example.com"); err != nil {
		t.Fatalf("应该接受：%v", err)
	}

	st := s.Status("node1.example.com")
	if !st.HasCert || st.Source != SourceUpload {
		t.Fatalf("状态不对：%+v", st)
	}

	if st.DaysLeft < 80 {
		t.Fatalf("剩余天数不对：%d", st.DaysLeft)
	}
}

func TestUploadRejectsWrongDomain(t *testing.T) {
	s, _ := New(t.TempDir())

	certPEM, keyPEM := makeCert(t, []string{"*.other.com"}, time.Now().Add(90*24*time.Hour))

	err := s.Upload(certPEM, keyPEM, "node1.example.com")
	if err == nil {
		t.Fatal("域名不匹配时应该拒绝")
	}

	if !strings.Contains(err.Error(), "用不到") {
		t.Fatalf("错误信息不通顺：%v", err)
	}
}

func TestUploadRejectsExpired(t *testing.T) {
	s, _ := New(t.TempDir())

	certPEM, keyPEM := makeCert(t, []string{"*.node1.example.com"}, time.Now().Add(-time.Hour))

	if err := s.Upload(certPEM, keyPEM, "node1.example.com"); err == nil {
		t.Fatal("过期证书应该拒绝")
	}
}

func TestUploadRejectsMismatchedKey(t *testing.T) {
	s, _ := New(t.TempDir())

	certPEM, _ := makeCert(t, []string{"*.node1.example.com"}, time.Now().Add(90*24*time.Hour))
	_, otherKey := makeCert(t, []string{"*.x.com"}, time.Now().Add(90*24*time.Hour))

	if err := s.Upload(certPEM, otherKey, "node1.example.com"); err == nil {
		t.Fatal("私钥配不上时应该拒绝")
	}
}

// 后缀支持任意层级：这是用户明确要求的能力。
func TestCoversSuffixAnyDepth(t *testing.T) {
	cases := []struct {
		names  []string
		suffix string
		want   bool
	}{
		// 二级后缀
		{[]string{"*.example.com"}, "example.com", true},
		// 三级后缀
		{[]string{"*.node1.example.com"}, "node1.example.com", true},
		// 四级后缀
		{[]string{"*.a.node1.example.com"}, "a.node1.example.com", true},
		// 泛域名证书覆盖不到更深层，这是 DNS 通配符本身的限制
		{[]string{"*.example.com"}, "node1.example.com", false},
	}

	for _, c := range cases {
		got := coversSuffix(c.names, c.suffix)
		if got != c.want {
			t.Errorf("coversSuffix(%v, %q) = %v；期望 %v", c.names, c.suffix, got, c.want)
		}
	}
}

func TestPersistedAcrossRestart(t *testing.T) {
	dir := t.TempDir()

	s1, _ := New(dir)
	certPEM, keyPEM := makeCert(t, []string{"*.node1.example.com"}, time.Now().Add(90*24*time.Hour))
	if err := s1.Upload(certPEM, keyPEM, "node1.example.com"); err != nil {
		t.Fatal(err)
	}

	s2, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}

	if s2.Cert("node1.example.com") == nil {
		t.Fatal("重启后证书应该还在")
	}

	if !s2.Status("node1.example.com").HasCert {
		t.Fatal("重启后状态应该是有证书")
	}
}

// 两个节点各自的后缀互不干扰——这是多节点部署的基础。
func TestMultipleSuffixesIndependent(t *testing.T) {
	s, _ := New(t.TempDir())

	c1, k1 := makeCert(t, []string{"*.node1.example.com"}, time.Now().Add(90*24*time.Hour))
	c2, k2 := makeCert(t, []string{"*.node2.example.com"}, time.Now().Add(60*24*time.Hour))

	if err := s.Upload(c1, k1, "node1.example.com"); err != nil {
		t.Fatal(err)
	}

	if err := s.Upload(c2, k2, "node2.example.com"); err != nil {
		t.Fatal(err)
	}

	if s.Cert("node1.example.com") == nil || s.Cert("node2.example.com") == nil {
		t.Fatal("两套证书应该各自存在")
	}

	// 清掉一套，另一套不受影响
	s.Clear("node1.example.com")

	if s.Cert("node1.example.com") != nil {
		t.Fatal("清掉之后不该还在")
	}

	if s.Cert("node2.example.com") == nil {
		t.Fatal("清一套不该影响另一套")
	}
}
