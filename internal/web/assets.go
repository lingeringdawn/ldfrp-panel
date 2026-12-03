package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sort"
)

// 静态资源的版本标记。
//
// 内容哈希带在 URL 上：内容一变 URL 就变，浏览器自然重新拉取，
// 因此可以给很长的缓存时间。

// assetVersion 算出 static/ 目录全部文件的内容哈希。
//
// 只算一次，进程活多久就用多久：内嵌的文件在编译时就定了，
// 运行期间不会变。
func assetVersion(fsys fs.FS) string {
	sum := sha256.New()

	names := make([]string, 0, 8)

	_ = fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}

		names = append(names, path)

		return nil
	})

	// 按名字排序：WalkDir 本身是有序的，但这里不依赖它
	sort.Strings(names)

	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			continue
		}

		fmt.Fprintf(sum, "%s:%d:", name, len(raw))
		sum.Write(raw)
	}

	return hex.EncodeToString(sum.Sum(nil))[:12]
}
