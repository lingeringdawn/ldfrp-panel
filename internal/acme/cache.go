package acme

import (
	"fmt"
	"os"
	"strings"
)

// readCacheDir 统计缓存目录里已有多少张证书。
//
// autocert.DirCache 的文件名是「域名」或「域名+后缀」，
// 这里只做数量统计，用于启动日志，不解析内容。
func readCacheDir(dir string) (int, error) {
	entries, err := os.ReadDir(dir)

	if os.IsNotExist(err) {
		return 0, nil
	}

	if err != nil {
		return 0, fmt.Errorf("读取证书缓存目录失败：%w", err)
	}

	n := 0

	for _, e := range entries {
		if e.IsDir() {
			continue
		}

		name := e.Name()

		// 跳过临时文件
		if strings.HasSuffix(name, ".tmp") || strings.HasPrefix(name, ".") {
			continue
		}

		n++
	}

	return n, nil
}
