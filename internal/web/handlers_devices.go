package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// 设备页与令牌。
//
// 令牌走 cookie 传递：生成后重定向回页面显示一次。
// 不用 session 存是因为它只活 10 分钟，而且「读一次就删」
// 的语义用 cookie 表达最直接。

// devicesPage 展示当前用户的设备。
func (s *Server) devicesPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := userFrom(r)

	list, err := s.devices.ListByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("读取设备失败", "err", err)
		http.Error(w, "读取设备失败", http.StatusInternalServerError)

		return
	}

	// 每台设备带上它的隧道数，删除时要用
	type row struct {
		Device  any
		Tunnels int
	}

	rows := make([]map[string]any, 0, len(list))

	for _, d := range list {
		n := 0

		if ts, err := s.tunnels.ListByDevice(ctx, user.ID, d.ID); err == nil {
			n = len(ts)
		}

		rows = append(rows, map[string]any{"Device": d, "Tunnels": n})
	}

	d := s.newPage(w, r, "设备", "devices")
	d["Rows"] = rows
	d["Token"] = user.FrpUser
	d["PanelURL"] = s.publicURL(r)

	// 刚生成的安装命令：生成完直接显示，只显示这一次
	if cmd := r.URL.Query().Get("cmd"); cmd != "" {
		d["AgentCommand"] = cmd
	}

	limit := s.deviceLimit(r)
	d["Limit"] = limit
	d["CanAdd"] = limit < 0 || len(list) < limit

	s.render(w, r, http.StatusOK, "devices", d)
}

// devicePairCreate 生成令牌。
func (s *Server) devicePairCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	// 从引导页来的请求，处理完要回到引导页继续下一步；
	// 跳去设备页会让人以为引导被中断了
	fromSetup := r.PostFormValue("from") == "setup"
	back := func() {
		if fromSetup {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)

			return
		}

		http.Redirect(w, r, "/devices", http.StatusSeeOther)
	}

	count, err := s.devices.CountByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("统计设备失败", "err", err)
		setFlash(w, flashErr, "服务器内部错误")
		back()

		return
	}

	if limit := s.deviceLimit(r); limit >= 0 && count >= limit {
		setFlash(w, flashErr, "设备数量已达上限，请先删除不用的设备")
		back()

		return
	}

	name := strings.TrimSpace(r.PostFormValue("name"))

	token, _, err := s.deviceTokens.Create(ctx, user.ID, name)
	if err != nil {
		s.log.Error("生成设备令牌失败", "err", err)
		setFlash(w, flashErr, "生成失败")
		back()

		return
	}

	// 令牌直接跟着跳转走，不需要在页面之间用 cookie 传递：
	// 用户拿到的是完整命令，本来就不该看到令牌本身
	base := s.publicURL(r)
	cmd := "curl -fsSL " + base + "/install-agent.sh | sh -s -- --panel=" + base + " --token=" + token

	http.Redirect(w, r, "/devices?cmd="+url.QueryEscape(cmd), http.StatusSeeOther)
}

// deviceDelete 删除设备，有隧道绑定时不允许。
func (s *Server) deviceDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	if ts, err := s.tunnels.ListByDevice(ctx, user.ID, id); err == nil && len(ts) > 0 {
		setFlash(w, flashErr, "这台设备上还有隧道，先删掉隧道再删设备")
		http.Redirect(w, r, "/devices", http.StatusSeeOther)

		return
	}

	// 先确认这台设备属于当前用户，避免越权删别人的
	if dev, err := s.devices.Find(ctx, id); err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	if err := s.devices.Delete(ctx, id); err != nil {
		s.log.Error("删除设备失败", "err", err)
		setFlash(w, flashErr, "删除失败")
	}

	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}

// deviceRevoke 吊销设备的令牌，设备需要重新绑定。
func (s *Server) deviceRevoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	user := userFrom(r)

	// 同上：确认归属
	if dev, err := s.devices.Find(r.Context(), id); err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	if err := s.devices.Revoke(r.Context(), id); err != nil {
		s.log.Error("吊销设备失败", "err", err)
		setFlash(w, flashErr, "吊销失败")
	}

	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}

// deviceLimit 返回当前用户的设备上限，-1 表示不限。
func (s *Server) deviceLimit(r *http.Request) int {
	user := userFrom(r)
	if user == nil {
		return 0
	}

	q, err := s.groups.Quota(r.Context(), user.GroupName)
	if err != nil {
		return 0
	}

	return q.DeviceLimit
}


