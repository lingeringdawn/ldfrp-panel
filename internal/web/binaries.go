package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 二进制分发。
//
// 面板作为分发的唯一点：第一次请求时回源下载并缓存到数据目录，
// 之后所有机器都从面板取。外网只走一次，各机器拿到的版本一致。

// binaryStore 负责缓存并分发程序二进制。
type binaryStore struct {
	dir     string
	version string
	// source 是回源模板，可在配置文件的 node_source_url 里覆盖
	source string
	log    *slog.Logger

	mu       sync.Mutex
	inflight map[string]*sync.WaitGroup

	// sums 缓存每个文件的 sha256。算一次要读完整 25MB，不能每次更新都算。
	sumMu sync.Mutex
	sums  map[string]string
}

// Sum 返回 (goos, arch) 对应二进制的 sha256 十六进制值。
//
// 客户端拿它校验下载内容：只检查「文件大于 1MB」是不够的，中间人换掉
// 整个文件同样能过。注意它只能挡住传输途中被替换——攻击者若能改面板
// 的响应，就能把哈希一起改掉，那种情况需要签名，不是这里能解决的。
func (b *binaryStore) Sum(ctx context.Context, goos, arch string) (string, error) {
	path, err := b.ensure(ctx, goos, arch)
	if err != nil {
		return "", err
	}

	b.sumMu.Lock()
	if v, ok := b.sums[path]; ok {
		b.sumMu.Unlock()
		return v, nil
	}
	b.sumMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()

	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	sum := hex.EncodeToString(h.Sum(nil))

	b.sumMu.Lock()
	if b.sums == nil {
		b.sums = map[string]string{}
	}
	b.sums[path] = sum
	b.sumMu.Unlock()

	return sum, nil
}

// Cleanup 删掉不属于当前版本的缓存。
//
// 每个文件 25MB 左右、每个架构一份，升级几次就会积几百 MB。
// 旧版本不会再被引用（文件名里带版本），留着没有意义。
func (b *binaryStore) Cleanup() {
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		return
	}

	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), "-"+b.version) {
			continue
		}

		path := filepath.Join(b.dir, e.Name())
		if err := os.Remove(path); err == nil {
			b.log.Info("清理旧版本的程序缓存", "file", e.Name())
		}
	}
}

// binaryName 是缓存文件的名字。
//
// 带上版本：面板升级后旧文件不再被引用，不会出现「新面板配旧二进制」。
func binaryName(version, goos, arch string) string {
	name := fmt.Sprintf("ldfrpd-%s-%s-%s", goos, arch, version)

	// Windows 的可执行文件带 .exe 后缀，缓存文件名跟着走
	if goos == "windows" {
		name += ".exe"
	}

	return name
}

// validGoos / validArch 限定允许请求的目标，避免被当成任意文件读取。
var (
	validGoos = map[string]bool{
		"linux": true, "darwin": true, "windows": true,
	}
	validArch = map[string]bool{
		"amd64": true, "arm64": true, "arm": true,
	}
)

// Handle 处理 GET /dl/{os}/{arch}。
func (b *binaryStore) Handle(w http.ResponseWriter, r *http.Request) {
	goos := r.PathValue("os")
	arch := r.PathValue("arch")

	if !validGoos[goos] || !validArch[arch] {
		http.Error(w, "不支持的系统或架构", http.StatusBadRequest)

		return
	}

	// Windows 的可执行文件后缀不同，下载时按无后缀存，
	// 交给安装脚本自己改名，避免路径里出现分叉。
	path, err := b.ensure(r.Context(), goos, arch)
	if err != nil {
		b.log.Error("分发二进制失败", "os", goos, "arch", arch, "err", err)
		http.Error(w, "暂时拿不到这个版本的程序："+err.Error(), http.StatusBadGateway)

		return
	}

	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "读取程序失败", http.StatusInternalServerError)

		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		http.Error(w, "读取程序失败", http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("ldfrpd-%s-%s", goos, arch)))
	// 同一个版本内容不变，但换版本要立刻生效
	w.Header().Set("Cache-Control", "public, max-age=3600")

	http.ServeContent(w, r, "", info.ModTime(), f)
}

// ensure 返回本地缓存路径，必要时回源下载。
//
// 同一目标并发请求时只下载一次，其余等它完成：
// 一次部署常有多台机器同时拉，重复下载既慢又浪费。
func (b *binaryStore) ensure(ctx context.Context, goos, arch string) (string, error) {
	name := binaryName(b.version, goos, arch)
	path := filepath.Join(b.dir, name)

	if _, err := os.Stat(path); err == nil {
		return path, nil
	}

	key := goos + "/" + arch

	b.mu.Lock()

	// 已经有别的请求在下了：等它
	if wg, ok := b.inflight[key]; ok {
		b.mu.Unlock()
		wg.Wait()

		if _, err := os.Stat(path); err == nil {
			return path, nil
		}

		return "", errors.New("下载失败，稍后重试")
	}

	wg := &sync.WaitGroup{}
	wg.Add(1)
	b.inflight[key] = wg

	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.inflight, key)
		b.mu.Unlock()
		wg.Done()
	}()

	b.log.Info("首次请求，回源下载程序", "os", goos, "arch", arch, "version", b.version)

	return b.fetch(ctx, goos, arch, path)
}

// fetch 依次尝试各个来源，成功就落盘。
func (b *binaryStore) fetch(ctx context.Context, goos, arch, path string) (string, error) {
	var errs []string

	for _, src := range b.sources(goos, arch) {
		if err := b.download(ctx, src, path); err != nil {
			errs = append(errs, fmt.Sprintf("%s：%v", src, err))

			continue
		}

		return path, nil
	}

	// 版本对不上是最常见的失败原因：面板跑的是开发版或刚打完还没发布，
	// 发布页上根本没有对应文件，但错误长得很像「网络不通」。
	joined := strings.Join(errs, "；")

	if strings.Contains(joined, "404") {
		return "", fmt.Errorf("发布页上取不到这个版本的文件——面板跑的版本可能还没发布。"+
			"换成已发布的版本，或者等对应的 release 上线后再试（%s）", joined)
	}

	return "", fmt.Errorf("所有来源都失败（%s）", joined)
}

// download 拉一个来源到 path。
//
// 先写临时文件再改名：中途失败不会留下半个文件被当成有效缓存。
func (b *binaryStore) download(ctx context.Context, url, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}

	tmpName := tmp.Name()

	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()

	n, err := io.Copy(tmp, resp.Body)
	if err != nil {
		return err
	}

	// 太小说明拿到的是错误页而不是程序
	if n < 1<<20 {
		return fmt.Errorf("文件只有 %d 字节，不像是程序", n)
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Chmod(tmpName, 0o755); err != nil {
		return err
	}

	return os.Rename(tmpName, path)
}

// sources 给出回源地址，官方地址排前面。
//
// 拿到的永远是同一个 Release 产物，只是换条路走。
// 回源地址的尝试顺序由面板统一处理，装机的机器不需要各自重试。
func (b *binaryStore) sources(goos, arch string) []string {
	tmpl := b.source
	if tmpl == "" {
		tmpl = defaultSourceURL
	}

	official := expandSource(tmpl, goos, arch, b.version)

	return []string{
		official,
		"https://ghfast.top/" + official,
		"https://gh-proxy.com/" + official,
	}
}

// expandSource 把模板里的占位符替换掉。
func expandSource(tmpl, goos, arch, version string) string {
	out := strings.ReplaceAll(tmpl, "{os}", goos)
	out = strings.ReplaceAll(out, "{arch}", arch)
	out = strings.ReplaceAll(out, "{version}", version)

	// release 里 Windows 产物是 ldfrpd-windows-amd64.exe，
	// 少了这个后缀会一直 404。模板里已经写了就不重复加，
	// 自建镜像可能把后缀写进模板。
	if goos == "windows" && !strings.HasSuffix(out, ".exe") {
		out += ".exe"
	}

	return out
}
