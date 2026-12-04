package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// 面板自更新。
//
// 和设备的更新是同一套路：下载新版本、换掉正在跑的程序、退出让服务
// 管理器拉起。区别只有一个——这里换的是面板自己，所以替换完成之后
// 必须走到退出那一步，否则新程序永远不生效。

// updateRelease 是从发布页取回的最新版本信息。
type updateRelease struct {
	Tag   string
	Notes string
	URL   string
}

// latestRelease 查发布页上的最新版本。
func (s *Server) latestRelease(ctx context.Context) (*updateRelease, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com/repos/lingeringdawn/ldfrp-panel/releases/latest", nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ldfrp-panel")

	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err == nil && resp.StatusCode == http.StatusOK {
		var payload struct {
			TagName string `json:"tag_name"`
			Body    string `json:"body"`
		}

		err := json.NewDecoder(resp.Body).Decode(&payload)
		resp.Body.Close()

		if err == nil && payload.TagName != "" {
			return &updateRelease{Tag: payload.TagName, Notes: payload.Body}, nil
		}
	} else if err == nil {
		resp.Body.Close()
	}

	// API 在国内经常连不上或者被限流。换个不依赖 API 的办法：
	// releases/latest 会 302 到具体的 tag，从 Location 里就能读出来。
	return latestReleaseByRedirect(ctx)
}

// latestReleaseByRedirect 靠 releases/latest 的重定向取版本号。
func latestReleaseByRedirect(ctx context.Context) (*updateRelease, error) {
	const target = "https://github.com/lingeringdawn/ldfrp-panel/releases/latest"

	client := &http.Client{
		Timeout: 15 * time.Second,
		// 不自动跟随：要看的就是这一跳的 Location
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上发布页：%w", err)
	}

	defer resp.Body.Close()

	loc := resp.Header.Get("Location")
	if loc == "" {
		return nil, fmt.Errorf("发布页返回 HTTP %d，也没有跳转地址", resp.StatusCode)
	}

	// 形如 https://github.com/.../releases/tag/v3.35.2
	_, tag, ok := strings.Cut(loc, "/releases/tag/")
	if !ok || tag == "" {
		return nil, fmt.Errorf("跳转地址里没有版本号：%s", loc)
	}

	if i := strings.IndexAny(tag, "?#"); i >= 0 {
		tag = tag[:i]
	}

	return &updateRelease{Tag: tag}, nil
}

// compareVersion 比较两个版本号，返回 -1 / 0 / 1。
//
// 只认主.次.修订三段，前缀 v 可省。有第四段（预发布）时按字符串比较，
// 稳定版视为更新。
func compareVersion(a, b string) int {
	pa, preA := parseVersion(a)
	pb, preB := parseVersion(b)

	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}

			return 1
		}
	}

	switch {
	case preA == "" && preB == "":
		return 0
	case preA == "":
		return 1
	case preB == "":
		return -1
	case preA == preB:
		return 0
	case preA < preB:
		return -1
	default:
		return 1
	}
}

// parseVersion 拆出版本号的三段数字和预发布标记。
func parseVersion(v string) ([3]int, string) {
	var out [3]int

	v = strings.TrimPrefix(strings.TrimSpace(v), "v")

	core, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")

	for i := 0; i < 3 && i < len(parts); i++ {
		n, _ := strconv.Atoi(parts[i])
		out[i] = n
	}

	return out, pre
}

// downloadRelease 把指定版本的二进制拉到临时文件里。
//
// 官方地址排第一，后面两个是镜像——和装机脚本用的是同一批来源。
func (s *Server) downloadRelease(ctx context.Context, tag string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	name := fmt.Sprintf("ldfrpd-%s-%s", runtime.GOOS, runtime.GOARCH)
	official := fmt.Sprintf("https://github.com/lingeringdawn/ldfrp-panel/releases/download/%s/%s", tag, name)

	sources := []string{
		official,
		"https://ghfast.top/" + official,
		"https://gh-proxy.com/" + official,
	}

	dir := s.cfg.DataDir

	tmp, err := os.CreateTemp(dir, ".update-*")
	if err != nil {
		return "", err
	}

	path := tmp.Name()
	_ = tmp.Close()

	var errs []string

	for _, src := range sources {
		if err := fetchTo(ctx, src, path); err != nil {
			errs = append(errs, fmt.Sprintf("%s：%v", src, err))

			continue
		}

		return path, nil
	}

	_ = os.Remove(path)

	return "", fmt.Errorf("下载失败（%s）", strings.Join(errs, "；"))
}

// fetchTo 把一个地址拉到本地文件。
func fetchTo(ctx context.Context, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	resp, err := (&http.Client{Timeout: 8 * time.Minute}).Do(req)
	if err != nil {
		return err
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}

	defer f.Close()

	if _, err := io.Copy(f, resp.Body); err != nil {
		return err
	}

	return f.Sync()
}

// applyUpdate 用新文件替换当前程序。调用方在成功后应当退出。
func applyUpdate(self, newFile string) error {
	old := self + ".old"

	_ = os.Remove(old)

	if err := os.Rename(self, old); err != nil {
		return fmt.Errorf("挪开旧程序失败：%w", err)
	}

	// 新文件是下载到临时目录的，可能是 0600；不补上执行位，
	// 换过去之后服务管理器拉起会直接报 permission denied。
	if err := os.Chmod(newFile, 0o755); err != nil {
		_ = os.Rename(old, self)

		return fmt.Errorf("设置执行权限失败：%w", err)
	}

	if err := os.Rename(newFile, self); err != nil {
		_ = os.Rename(old, self)

		// 跨文件系统时 rename 会失败。这里的应对是把新文件复制过去，
		// 而不是报错了事——两边不在同一个分区是很常见的情况。
		if copyErr := copyFile(newFile, self, 0o755); copyErr != nil {
			return fmt.Errorf("放入新程序失败：%w", err)
		}
	}

	_ = os.Remove(old)

	return nil
}

// copyFile 把 src 复制到 dst 并设置权限。
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}

	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}

	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)

		return err
	}

	if err := out.Sync(); err != nil {
		out.Close()

		return err
	}

	return out.Close()
}

// currentExecutable 返回正在运行的程序路径。
func currentExecutable() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}

	return filepath.EvalSymlinks(self)
}
