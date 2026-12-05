package web

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// 面板自更新的界面部分：查最新版本、下载替换、退出重启。

// panelUpdateStatus 组装设置页要显示的信息。
func (s *Server) panelUpdateStatus() map[string]any {
	return map[string]any{
		"Version": s.version,
		// 能不能更新取决于程序有没有写权限：容器里经常是只读的
		"Writable": canReplaceSelf(),
	}
}

// canReplaceSelf 判断当前程序能不能被换掉。
//
// 判的是所在目录而不是文件本身：正在运行的二进制即使 root 也写不进去
// （ETXTBSY），但替换走的是先把旧文件挪走、再把新文件放进来，只需要
// 目录可写。
func canReplaceSelf() bool {
	self, err := currentExecutable()
	if err != nil {
		return false
	}

	f, err := os.CreateTemp(filepath.Dir(self), ".update-probe-*")
	if err != nil {
		return false
	}

	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)

	return true
}

// panelUpdateCheck 查一次最新版本，直接在页面上给出结论。
func (s *Server) panelUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	// 查发布页可能慢，但不能跟着请求的 context 走——用户一刷新就白查
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rel, err := s.latestRelease(ctx)
	if err != nil {
		setFlash(w, flashErr, "检查更新失败："+err.Error())
		s.renderAfter(w, r, "/admin/settings")

		return
	}

	switch compareVersion(s.version, rel.Tag) {
	case 0:
		setFlash(w, flashOK, "已经是最新版本（"+s.version+"）")

	case -1:
		// 有新版本：把版本号存起来，应用的时候只认这一个，避免重复查。
		//
		// 存不进去就不要提示「可以更新」——那样点下去只会找不到待更新版本。
		if err := s.settings.Set(ctx, "panel.update_pending", rel.Tag); err != nil {
			s.log.Error("记录待更新版本失败", "err", err, "tag", rel.Tag)

			setFlash(w, flashErr, "发现新版本 "+rel.Tag+"，但记录待更新版本失败，暂时无法自动更新")
			s.renderAfter(w, r, "/admin/settings")

			return
		}

		setFlash(w, flashOK, "发现新版本 "+rel.Tag+"，确认后点「立即更新」")

	default:
		setFlash(w, flashOK, "当前版本 "+s.version+" 比发布页上的更新")
	}

	s.renderAfter(w, r, "/admin/settings")
}

// panelUpdateApply 下载并替换，然后退出让服务管理器拉起新版本。
func (s *Server) panelUpdateApply(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	tag := s.settings.Get("panel.update_pending")
	if tag == "" {
		setFlash(w, flashErr, "先点「检查更新」，确认有新版本再更新")
		s.renderAfter(w, r, "/admin/settings")

		return
	}

	if compareVersion(s.version, tag) >= 0 {
		setFlash(w, flashErr, "当前版本已经不落后")
		s.renderAfter(w, r, "/admin/settings")

		return
	}

	self, err := currentExecutable()
	if err != nil {
		setFlash(w, flashErr, "拿不到程序路径："+err.Error())
		s.renderAfter(w, r, "/admin/settings")

		return
	}

	// 下载和替换都不能跟着请求走：请求随时会被浏览器断掉，
	// 而这几步一旦开始就必须做完，否则机器上留下半个文件。
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()

	newFile, err := s.downloadRelease(ctx, tag)
	if err != nil {
		setFlash(w, flashErr, "下载失败："+err.Error())
		s.renderAfter(w, r, "/admin/settings")

		return
	}

	if err := applyUpdate(self, newFile); err != nil {
		_ = os.Remove(newFile)

		setFlash(w, flashErr, "替换失败："+err.Error())
		s.renderAfter(w, r, "/admin/settings")

		return
	}

	// 清掉待更新标记。这里失败不要紧：新版本已经在跑了，
	// 标记留着也只是下次检查更新时被覆盖。
	_ = s.settings.Set(ctx, "panel.update_pending", "")

	s.log.Info("面板已更新，准备退出等待服务管理器拉起", "from", s.version, "to", tag)

	setFlash(w, flashOK, fmt.Sprintf("已换成 %s，面板正在重启，稍等几秒重新打开", tag))
	s.renderAfter(w, r, "/admin/settings")

	// 先把响应发出去，再退出——不然浏览器只会看到一个断开的连接
	go func() {
		time.Sleep(1500 * time.Millisecond)
		os.Exit(0)
	}()
}
