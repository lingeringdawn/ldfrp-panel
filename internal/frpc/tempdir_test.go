package frpc

import (
	"os"
	"testing"
)

// tempDir 建一个临时目录，清理失败就忽略。
//
// 同 certstore 的理由：t.TempDir() 在 Windows 上会因为句柄释放延迟而报
// 「directory is not empty」，把无关的测试判失败。
func tempDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "ldfrp-frpc-")
	if err != nil {
		t.Fatalf("建临时目录失败：%v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return dir
}
