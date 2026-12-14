package agent

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// 卸载时的本机清理。
//
// 这些操作都是「能删就删，删不掉记一笔」：卸载过程中断在半路，
// 用户至少还能看到剩下的东西在哪，而不是卡住不动。

// removeServiceUnits 删掉注册过的服务定义，返回实际删掉的个数。
//
// 三套托管方式都试一遍：装的时候是按当前环境选一种，
// 但用户之后可能改过运行方式（比如从用户级换到系统级）。
func removeServiceUnits(log *slog.Logger) int {
	removed := 0

	switch runtime.GOOS {
	case "linux":
		units := []string{
			"/etc/systemd/system/ldfrpd-agent.service",
			"/lib/systemd/system/ldfrpd-agent.service",
		}

		if home, err := os.UserHomeDir(); err == nil {
			units = append(units,
				filepath.Join(home, ".config/systemd/user/ldfrpd-agent.service"))
		}

		for _, unit := range units {
			if _, err := os.Stat(unit); err != nil {
				continue
			}

			// 先停再删：还在跑的话，删了定义也没用
			stopUnit(unit, log)

			if err := os.Remove(unit); err != nil {
				log.Warn("删除服务定义失败", "unit", unit, "err", err)
			} else {
				log.Info("已删除服务定义", "unit", unit)
				removed++
			}
		}

		// 让 systemd 忘掉刚删掉的定义
		runQuiet("systemctl", "daemon-reload")
		runQuiet("systemctl", "--user", "daemon-reload")

	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return removed
		}

		plist := filepath.Join(home, "Library/LaunchAgents/com.ldfrp.agent.plist")
		if _, err := os.Stat(plist); err == nil {
			runQuiet("launchctl", "unload", plist)

			if err := os.Remove(plist); err != nil {
				log.Warn("删除启动项失败", "err", err)
			} else {
				log.Info("已删除启动项", "path", plist)
				removed++
			}
		}

	case "windows":
		// Windows 用的是启动文件夹里的快捷方式，没有服务定义
		startup := filepath.Join(os.Getenv("APPDATA"),
			"Microsoft", "Windows", "Start Menu", "Programs", "Startup", "LDFRP Agent.lnk")

		if _, err := os.Stat(startup); err == nil {
			if err := os.Remove(startup); err != nil {
				log.Warn("删除启动项失败", "err", err)
			} else {
				log.Info("已删除启动项")
				removed++
			}
		}
	}

	return removed
}

// stopUnit 按服务定义的路径判断该停系统级还是用户级。
func stopUnit(unit string, log *slog.Logger) {
	name := "ldfrpd-agent"

	if filepath.IsAbs(unit) && !isUserUnit(unit) {
		runQuiet("systemctl", "stop", name)
		runQuiet("systemctl", "disable", name)

		return
	}

	runQuiet("systemctl", "--user", "stop", name)
	runQuiet("systemctl", "--user", "disable", name)

	_ = log
}

// isUserUnit 判断这个定义是不是用户级的。
func isUserUnit(unit string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}

	return len(unit) > len(home) && unit[:len(home)] == home
}

// stateDir 返回程序使用的数据目录。
//
// 这个值会被 os.RemoveAll 直接删掉，所以不能无条件采信：LDFRP_DATA 是
// 环境变量，误设成 / 或 /etc 就是一场事故。只接受两类位置——用户主目录
// 之下的路径，以及安装脚本用的那两个固定系统目录。
//
// 对不上就返回空串，卸载流程会跳过删目录这一步，数据留着让用户自己处理。
func stateDir(self string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}

	if dir := os.Getenv("LDFRP_DATA"); dir != "" && allowedDataDir(home, dir) {
		return dir
	}

	dir := filepath.Join(home, ".ldfrp")
	if _, err := os.Stat(dir); err == nil {
		return dir
	}

	_ = self

	return ""
}

// allowedDataDir 判断某个路径是否可以安全地整个删掉。
func allowedDataDir(home, dir string) bool {
	clean := filepath.Clean(dir)

	// 安装脚本写死的系统级目录，精确匹配
	switch clean {
	case "/var/lib/ldfrp", "/var/lib/ldfrp-agent", "/var/lib/ldfrp-node":
		return true
	}

	absHome, err := filepath.Abs(home)
	if err != nil {
		return false
	}

	absDir, err := filepath.Abs(clean)
	if err != nil {
		return false
	}

	rel, err := filepath.Rel(absHome, absDir)
	if err != nil {
		return false
	}

	// 家目录本身和它的父级都不算：. 会把整个 home 删掉
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}

	return true
}

// runQuiet 跑一条命令，不管结果。
//
// 卸载路径上这些命令失败都很正常：没有 systemd、不是 root、
// 服务本来就没起。失败不该中断清理。
func runQuiet(name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil

	_ = cmd.Run()
}
