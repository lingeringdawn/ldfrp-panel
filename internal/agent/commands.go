package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// 指令执行：更新到新版本、换一套身份。
//
// 设备在线时，由面板直接下发指令，不需要在目标机器上手工执行命令。

// handleUpdate 下载新版本并原地替换，然后让进程退出。
//
// 不在这里重启：客户端是作为系统服务跑的（systemd / launchd / 计划任务），
// 退出后由服务管理器拉起新版本。自己 exec 自己要在三个平台上各写一套，
// 而且替换文件时当前进程还占着它（Windows 上直接失败）。
func handleUpdate(ctx context.Context, client *Client, token, version, downloadURL, wantSum string, log *slog.Logger) bool {
	report := func(status, msg string) {
		_ = client.Report(ctx, token, ReportRequest{
			Action:  "update",
			Status:  status,
			Message: msg,
			Version: version,
		})
	}

	if downloadURL == "" {
		log.Warn("更新指令缺少下载地址")
		report("failed", "下载地址为空")

		return false
	}

	if version == "" {
		log.Warn("更新指令缺少目标版本")
		report("failed", "目标版本为空")

		return false
	}

	self, err := os.Executable()
	if err != nil {
		log.Error("取不到自身路径", "err", err)
		report("failed", "取不到程序路径："+err.Error())

		return false
	}

	log.Info("开始下载新版本", "version", version, "url", downloadURL)
	report("running", "正在下载新版本")

	tmp, err := downloadTo(downloadURL, self, wantSum)
	if err != nil {
		log.Error("下载新版本失败", "err", err)
		report("failed", "下载失败："+err.Error())

		return false
	}

	// Linux 上可以先删再改名覆盖运行中的文件；
	// Windows 上运行中的 exe 不能改名，只能等退出后由服务管理器
	// 用别的方式替换——这里如实报错，不假装成功。
	if err := os.Chmod(tmp, 0o755); err != nil {
		log.Warn("设置可执行权限失败", "err", err)
	}

	report("running", "正在替换程序")

	if err := replaceSelf(self, tmp); err != nil {
		log.Error("替换程序失败", "err", err, "os", runtime.GOOS)
		report("failed", "替换失败："+err.Error())

		return false
	}

	// Windows 上没有 systemd 这类东西，进程退出就没人拉起了：
	// 更新成功、程序也换了，但设备从此离线。上一次就是这么挂的。
	// 这里自己启动一个新进程，再把当前进程交给调用方结束。
	//
	// Linux 不这么做——systemd 的 Restart=always 会拉起新版本，
	// 自己再起一个会变成两个进程同时连控制台。
	if runtime.GOOS == "windows" {
		next := exec.Command(self, os.Args[1:]...)
		next.Dir = dirOf(self)

		if err := next.Start(); err != nil {
			log.Error("启动新版本失败", "err", err)
			report("failed", "已替换成 "+version+"，但启动失败："+err.Error())

			return false
		}

		log.Info("新版本已启动", "version", version, "pid", next.Process.Pid)
	}

	log.Info("新版本已就位，退出等待服务管理器拉起", "version", version)
	report("success", "已更新到 "+version+"，正在重启")

	return true // 调用方据此退出
}

// downloadTo 把 URL 下到与目标同目录的临时文件。
//
// 同一分区才能保证后面的 Rename 是原子的；跨分区的 rename 会退化成复制。
func downloadTo(url, near, wantSum string) (string, error) {
	dir := dirOf(near)

	tmp, err := os.CreateTemp(dir, ".update-*")
	if err != nil {
		return "", err
	}

	name := tmp.Name()

	// 成功后这个文件要交给调用方去替换，不能删。
	// 无条件删是之前的写法——函数返回时临时文件已经没了，
	// 后面的 rename 直接报 no such file or directory。
	keep := false

	defer func() {
		tmp.Close()

		if !keep {
			os.Remove(name)
		}
	}()

	resp, err := http.Get(url) //nolint:gosec // 地址来自自己的面板
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// 把服务端写的说明带出来：只有一句 HTTP 502 的话，看到的人
		// 既不知道是面板版本没发布，也不知道该找谁。
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))

		if msg := strings.TrimSpace(string(detail)); msg != "" {
			return "", fmt.Errorf("%s（HTTP %d）", msg, resp.StatusCode)
		}

		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	h := sha256.New()

	n, err := io.Copy(io.MultiWriter(tmp, h), resp.Body)
	if err != nil {
		return "", err
	}

	// 太小说明拿到的是错误页
	if n < 1<<20 {
		return "", fmt.Errorf("文件只有 %d 字节，不像是程序", n)
	}

	// 内容哈希由面板随指令下发。面板没给就拒绝安装——放行等于把这道
	// 校验变成「可被省略的建议」，攻击者只要让指令里不带这个字段就行。
	if wantSum == "" {
		return "", fmt.Errorf("更新指令没有附带内容哈希，拒绝安装")
	}

	got := hex.EncodeToString(h.Sum(nil))

	if !strings.EqualFold(got, wantSum) {
		return "", fmt.Errorf("更新包校验失败：期望 %s，实际 %s", wantSum, got)
	}

	if err := tmp.Close(); err != nil {
		return "", err
	}

	keep = true

	return name, nil
}

// handleRebind 用面板下发的新令牌重新绑定身份。
//
// 只换身份，不换程序：清掉本地设备身份，保留机器标识，
// 下一次心跳前先用新令牌换一套。
func handleRebind(ctx context.Context, client *Client, stateStore *StateStore,
	state *State, oldToken, token string, log *slog.Logger) bool {
	report := func(status, msg string) {
		_ = client.Report(ctx, oldToken, ReportRequest{
			Action: "rebind", Status: status, Message: msg,
		})
	}

	if token == "" {
		log.Warn("重新绑定指令缺少令牌")
		report("failed", "令牌为空")

		return false
	}

	machine := state.MachineID

	// 换一份干净的状态，只留机器标识
	*state = State{MachineID: machine}

	report("running", "正在重新绑定")

	if err := pairWithToken(ctx, client, stateStore, state, token, log); err != nil {
		log.Error("重新绑定失败", "err", err)
		report("failed", "绑定失败："+err.Error())

		return false
	}

	report("success", "已重新绑定")

	return false
}

// pairWithToken 用给定令牌完成绑定并落盘。
func pairWithToken(ctx context.Context, client *Client, stateStore *StateStore,
	state *State, token string, log *slog.Logger) error {
	resp, err := client.Pair(ctx, token, state.MachineID, Platform(), "")
	if err != nil {
		return err
	}

	state.DeviceID = resp.DeviceID
	state.Token = resp.Token
	state.FrpUser = resp.FrpUser

	if err := stateStore.Save(state); err != nil {
		return err
	}

	log.Info("已重新绑定", "device_id", resp.DeviceID)

	return nil
}

// handleUninstall 在设备上执行卸载。
//
// 这件事有个天然的矛盾：程序要删掉自己。做法是先上报，再干活，
// 干完就退出——服务定义已经删了，服务管理器不会再把它拉起来。
//
// 顺序很关键：先回报再动手，否则进程一死状态就永远停在「正在卸载」。
func handleUninstall(ctx context.Context, client *Client, token string, log *slog.Logger) bool {
	report := func(status, msg string) {
		_ = client.Report(ctx, token, ReportRequest{
			Action: "uninstall", Status: status, Message: msg,
		})
	}

	report("running", "正在卸载")
	log.Info("收到卸载指令，开始清理")

	self, err := os.Executable()
	if err != nil {
		log.Error("取不到自身路径", "err", err)
		report("failed", "取不到程序路径")

		return false
	}

	// 先删服务定义：否则进程退出后服务管理器会立刻把它拉回来
	steps := removeServiceUnits(log)

	if dataDir := stateDir(self); dataDir != "" {
		if err := os.RemoveAll(dataDir); err != nil {
			log.Warn("删除数据目录失败", "dir", dataDir, "err", err)
		} else {
			log.Info("已删除数据目录", "dir", dataDir)
			steps++
		}
	}

	report("success", "已卸载，程序将在退出后移除")
	log.Info("清理完成，退出", "steps", steps)

	// 二进制最后删：Linux 上运行中的文件可以先 unlink，
	// 进程继续跑完最后几行再退出；Windows 上删不掉，留给用户手动处理。
	_ = os.Remove(self)

	return true
}
