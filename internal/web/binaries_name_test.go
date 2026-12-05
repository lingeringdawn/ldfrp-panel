package web

import (
	"strings"
	"testing"
)

// Windows 的 release 产物带 .exe 后缀，拼地址时漏掉会一直 404。
func TestExpandSourceWindowsExe(t *testing.T) {
	tmpl := "https://example.com/v{version}/ldfrpd-{os}-{arch}"

	cases := []struct {
		goos, arch, want string
	}{
		{"linux", "amd64", "https://example.com/v1.2.3/ldfrpd-linux-amd64"},
		{"darwin", "arm64", "https://example.com/v1.2.3/ldfrpd-darwin-arm64"},
		{"windows", "amd64", "https://example.com/v1.2.3/ldfrpd-windows-amd64.exe"},
	}

	for _, c := range cases {
		got := expandSource(tmpl, c.goos, c.arch, "1.2.3")
		if got != c.want {
			t.Errorf("expandSource(%s/%s) = %q，期望 %q", c.goos, c.arch, got, c.want)
		}
	}

	// 模板里已经带后缀时不要重复加
	withExt := "https://example.com/{os}-{arch}.exe"
	if got := expandSource(withExt, "windows", "amd64", "1"); !strings.HasSuffix(got, ".exe") || strings.HasSuffix(got, ".exe.exe") {
		t.Errorf("自建模板重复加了后缀：%q", got)
	}
}

// 本地缓存文件名也要带 .exe。
func TestBinaryNameWindows(t *testing.T) {
	if got := binaryName("3.38.4", "windows", "amd64"); got != "ldfrpd-windows-amd64-3.38.4.exe" {
		t.Errorf("binaryName = %q", got)
	}

	if got := binaryName("3.38.4", "linux", "amd64"); got != "ldfrpd-linux-amd64-3.38.4" {
		t.Errorf("binaryName = %q", got)
	}
}
