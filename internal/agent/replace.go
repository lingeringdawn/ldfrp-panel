package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// 平台相关的文件操作。
//
// 替换正在运行的程序在 Linux 和 Windows 上完全不同：
//
//	Linux   可以先删掉旧的再改名进来——进程还持有 inode，不影响运行
//	Windows 运行中的 exe 不能被改名或删除，必须由外部在退出后替换

// replaceSelf 用新文件替换当前程序。
//
// 调用方在成功后应当退出，让服务管理器拉起新版本。
func replaceSelf(self, newFile string) error {
	// 先把旧文件挪开，再把新文件放到原位置。
	// 直接 Rename 到已存在的路径在 Windows 上会失败，挪开这一步两边都要。
	old := self + ".old"

	_ = os.Remove(old) // 上次升级残留的，删不掉也不影响

	if err := os.Rename(self, old); err != nil {
		// Linux 上运行中的可执行文件允许被 Rename；
		// 这里失败通常意味着没有目录写权限。
		return fmt.Errorf("挪开旧程序失败（%s）：%w", runtime.GOOS, err)
	}

	if err := os.Rename(newFile, self); err != nil {
		// 新文件没放上去，把旧的挪回来，别让机器上没有程序可用
		_ = os.Rename(old, self)

		return fmt.Errorf("放入新程序失败（%s）：%w", runtime.GOOS, err)
	}

	// 旧文件在 Linux 上要等进程退出才真正释放，这里只管尽力删
	_ = os.Remove(old)

	return nil
}

// dirOf 返回文件所在目录。
func dirOf(path string) string {
	return filepath.Dir(path)
}
