package web

import (
	"crypto/tls"
	"testing"

	"github.com/lingeringdawn/ldfrp-panel/internal/config"
)

// 明文访问时的限制判定：没 TLS 且没显式 --insecure 才算锁定。
func TestInsecureLocked(t *testing.T) {
	cases := []struct {
		name     string
		tls      bool
		insecure bool
		want     bool
	}{
		{"有 TLS", true, false, false},
		{"有 TLS 且声明调试", true, true, false},
		{"无 TLS 但声明调试", false, true, false},
		{"无 TLS 未声明调试", false, false, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{cfg: &config.Config{Insecure: c.insecure}}
			if c.tls {
				s.tlsCfg = &tls.Config{}
			}

			if got := s.insecureLocked(); got != c.want {
				t.Errorf("期望 %v，得到 %v", c.want, got)
			}
		})
	}
}
