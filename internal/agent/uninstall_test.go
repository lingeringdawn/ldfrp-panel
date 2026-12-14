package agent

import (
	"path/filepath"
	"runtime"
	"testing"
)

// 数据目录会被 os.RemoveAll 整个删掉，LDFRP_DATA 不能无条件采信。
func TestAllowedDataDir(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "home", "alice")

	cases := []struct {
		name string
		dir  string
		want bool
	}{
		{"家目录下的常规路径", filepath.Join(home, ".ldfrp"), true},
		{"家目录下的嵌套路径", filepath.Join(home, "custom", "ldfrp"), true},
		// 这三个是安装脚本写死的 Linux 路径，只在 Linux 上匹配
		{"安装脚本用的系统目录", "/var/lib/ldfrp", runtime.GOOS == "linux"},
		{"节点数据目录", "/var/lib/ldfrp-node", runtime.GOOS == "linux"},

		// 以下都不该被接受
		{"根目录", "/", false},
		{"etc", "/etc", false},
		{"var", "/var", false},
		{"家目录本身", home, false},
		{"家目录的父级", filepath.Dir(home), false},
		{"相对路径", "relative/dir", false},
		{"里应外合", filepath.Join(home, "..", "..", "etc"), false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := allowedDataDir(home, c.dir); got != c.want {
				t.Errorf("%q：期望 %v，得到 %v", c.dir, c.want, got)
			}
		})
	}
}
