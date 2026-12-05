package certstore

import (
	"os"
	"testing"
)

// tempDir 建一个临时目录，清理失败就忽略。
//
// t.TempDir() 的清理是严格的：Windows 上文件句柄释放有延迟，删不掉就
// 直接把测试判失败。临时目录本来会被系统回收，没必要为它报错。
func tempDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "ldfrp-cert-")
	if err != nil {
		t.Fatalf("建临时目录失败：%v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return dir
}
