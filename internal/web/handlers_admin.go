package web

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 管理后台：用户、用户组、站点设置。
//
// 这几页只给管理员用，中间件已经保证身份，处理函数里不再重复判断。

// adminUsersPage 列出全部用户。
func (s *Server) adminUsersPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	list, err := s.users.List(ctx)
	if err != nil {
		s.log.Error("读取用户失败", "err", err)
		http.Error(w, "读取用户失败", http.StatusInternalServerError)

		return
	}

	groups, err := s.groups.List(ctx)
	if err != nil {
		s.log.Error("读取用户组失败", "err", err)
	}

	// 下拉框显示中文组名，提交时用内部标识
	type groupOption struct {
		Name        string
		DisplayName string
	}

	groupOpts := make([]groupOption, 0, len(groups))
	labels := make(map[string]string, len(groups))

	for _, g := range groups {
		label := g.DisplayName
		if label == "" {
			label = g.Name
		}

		labels[g.Name] = label
		groupOpts = append(groupOpts, groupOption{Name: g.Name, DisplayName: label})
	}

	rows := make([]map[string]any, 0, len(list))

	for _, u := range list {
		count, _ := s.tunnels.CountByUser(ctx, u.ID)

		rows = append(rows, map[string]any{
			"User":       u,
			"Tunnels":    count,
			"Over":       u.OverTraffic(),
			"Remain":     u.RemainingMB(),
			"Limit":      u.TunnelLimit,
			"GroupLabel": labels[u.GroupName],
		})
	}

	d := s.newPage(w, r, "用户", "admin-users")
	d["Users"] = rows
	d["GroupOptions"] = groupOpts
	d["Me"] = userFrom(r)
	d["Count"] = len(list)

	s.render(w, r, http.StatusOK, "admin_users", d)
}

// adminUserUpdate 修改用户的组、状态、配额。
func (s *Server) adminUserUpdate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	ctx := r.Context()

	u, err := s.users.FindByID(ctx, id)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	// 不能把自己禁掉或降级，否则可能把自己锁在门外
	self := userFrom(r)

	if v := strings.TrimSpace(r.PostFormValue("group")); v != "" && v != u.GroupName {
		if u.ID == self.ID {
			setFlash(w, flashErr, "不能修改自己的用户组")

			s.renderAfter(w, r, "/admin/users")

			return
		}

		quota, err := s.groups.Quota(ctx, v)
		if err != nil {
			setFlash(w, flashErr, "用户组不存在")

			s.renderAfter(w, r, "/admin/users")

			return
		}

		if err := s.users.ApplyGroupQuota(ctx, u.ID, v, quota); err != nil {
			s.log.Error("修改用户组失败", "err", err)
			setFlash(w, flashErr, "保存失败")

			s.renderAfter(w, r, "/admin/users")

			return
		}
	}

	if v := strings.TrimSpace(r.PostFormValue("status")); v != "" && v != u.Status {
		if u.ID == self.ID {
			setFlash(w, flashErr, "不能修改自己的账号状态")

			s.renderAfter(w, r, "/admin/users")

			return
		}

		if err := s.users.SetStatus(ctx, u.ID, v); err != nil {
			s.log.Error("修改用户状态失败", "err", err)
			setFlash(w, flashErr, "保存失败")

			s.renderAfter(w, r, "/admin/users")

			return
		}

		// 禁用后立刻把该用户的会话全部踢掉，不等它自然过期
		if v != store.StatusActive {
			if err := s.sessions.DestroyForUser(ctx, u.ID); err != nil {
				s.log.Warn("清理用户会话失败", "err", err)
			}
		}
	}

	setFlash(w, flashOK, "已保存")
	s.renderAfter(w, r, "/admin/users")
}

// adminUserResetTraffic 把某个用户当月流量清零。
func (s *Server) adminUserResetTraffic(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	if err := s.users.ResetTraffic(r.Context(), id); err != nil {
		s.log.Error("重置流量失败", "err", err)
		setFlash(w, flashErr, "操作失败")
	} else {
		setFlash(w, flashOK, "已重置当月流量")
	}

	s.renderAfter(w, r, "/admin/users")
}

// adminGroupsPage 列出用户组。
func (s *Server) adminGroupsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	list, err := s.groups.List(ctx)
	if err != nil {
		s.log.Error("读取用户组失败", "err", err)
		http.Error(w, "读取用户组失败", http.StatusInternalServerError)

		return
	}

	counts, err := s.users.CountByGroup(ctx)
	if err != nil {
		s.log.Warn("统计用户组人数失败", "err", err)
	}

	rows := make([]map[string]any, 0, len(list))

	for _, g := range list {
		rows = append(rows, map[string]any{
			"Group": g,
			"Users": counts[g.Name],
			"Admin": g.IsAdmin,
		})
	}

	d := s.newPage(w, r, "用户组", "admin-groups")
	d["Groups"] = rows
	d["Count"] = len(list)

	s.render(w, r, http.StatusOK, "admin_groups", d)
}

// adminGroupSave 新建或更新用户组。
func (s *Server) adminGroupSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()

	name := strings.ToLower(strings.TrimSpace(r.PostFormValue("name")))

	if !usernamePattern.MatchString(name) {
		setFlash(w, flashErr, "组名需为 3–20 位字母、数字或下划线")
		s.renderAfter(w, r, "/admin/groups")

		return
	}

	g := &store.Group{
		Name:           name,
		TunnelLimit:    atoiOr(r.PostFormValue("tunnel_limit"), 5),
		DeviceLimit:    atoiOr(r.PostFormValue("device_limit"), 3),
		TrafficLimitMB: int64(atoiOr(r.PostFormValue("traffic_limit_mb"), 1024)),
		InboundKbps:    atoiOr(r.PostFormValue("inbound_kbps"), 0),
		OutboundKbps:   atoiOr(r.PostFormValue("outbound_kbps"), 0),
		Level:          atoiOr(r.PostFormValue("level"), 10),
	}

	existing, err := s.groups.Find(ctx, name)

	switch {
	case err == nil && existing != nil:
		// 管理员组不允许改配额：它是兜底角色
		if existing.IsAdmin {
			setFlash(w, flashErr, "管理员组不能修改")
			s.renderAfter(w, r, "/admin/groups")

			return
		}

		g.IsAdmin = existing.IsAdmin

		// 表单只提交配额字段。其余几项（显示名、端口范围、端口模式）
		// 不继承的话会被写成零值：port_mode 为空直接违反数据库约束，
		// 另外两项则是悄悄清掉了原有配置。
		g.DisplayName = existing.DisplayName
		g.PortMin = existing.PortMin
		g.PortMax = existing.PortMax
		g.PortMode = existing.PortMode

		if err := s.groups.Update(ctx, g); err != nil {
			s.log.Error("更新用户组失败", "err", err)
			setFlash(w, flashErr, "保存失败")
		} else {
			setFlash(w, flashOK, "已保存")
		}

	default:
		if _, err := s.groups.Create(ctx, g); err != nil {
			s.log.Error("创建用户组失败", "err", err)
			setFlash(w, flashErr, "创建失败，可能是组名重复")
		} else {
			setFlash(w, flashOK, "已创建")
		}
	}

	s.renderAfter(w, r, "/admin/groups")
}

// adminGroupDelete 删除用户组。
func (s *Server) adminGroupDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	name := r.PathValue("name")

	if s.groups.IsAdmin(ctx, name) {
		setFlash(w, flashErr, "管理员组不能删除")
		s.renderAfter(w, r, "/admin/groups")

		return
	}

	counts, _ := s.users.CountByGroup(ctx)

	if counts[name] > 0 {
		setFlash(w, flashErr, fmt.Sprintf("该组下还有 %d 个用户，无法删除", counts[name]))
		s.renderAfter(w, r, "/admin/groups")

		return
	}

	if err := s.groups.Delete(ctx, name); err != nil {
		s.log.Error("删除用户组失败", "err", err)
		setFlash(w, flashErr, "删除失败")
	} else {
		setFlash(w, flashOK, "已删除")
	}

	s.renderAfter(w, r, "/admin/groups")
}

// adminSettingsPage 展示站点设置。
func (s *Server) adminSettingsPage(w http.ResponseWriter, r *http.Request) {
	d := s.newPage(w, r, "设置", "admin-settings")
	d["Settings"] = s.settings.All()
	d["TimezoneOptions"] = timezoneOptions(s.settings.Get(timezoneSettingKey))
	d["NowLocal"] = s.nowLocal().Format("2006-01-02 15:04:05 MST")
	d["PanelCert"] = s.panelCertStatus()
	d["Update"] = s.panelUpdateStatus()

	s.render(w, r, http.StatusOK, "admin_settings", d)
}

// adminSettingsSave 保存站点设置。
func (s *Server) adminSettingsSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	// 只接受白名单键，避免表单里塞入任意设置项
	allowed := []string{
		"site.name",
		"site.domain",
		"site.timezone",
		"registration.enabled",
		"registration.need_approval",
		"tunnel.domain_suffix",
	}

	values := map[string]string{}

	for _, key := range allowed {
		v, ok := r.PostForm[key]
		if !ok {
			continue
		}

		values[key] = strings.TrimSpace(v[0])
	}

	// 复选框没勾选时不会提交，这里显式补 false
	for _, key := range []string{"registration.enabled", "registration.need_approval"} {
		if _, ok := values[key]; !ok {
			values[key] = "0"
		} else {
			values[key] = "1"
		}
	}

	if v, ok := values["tunnel.domain_suffix"]; ok {
		values["tunnel.domain_suffix"] = store.NormalizeDomain(v)
	}

	if err := s.settings.SetMany(r.Context(), values); err != nil {
		s.log.Error("保存设置失败", "err", err)
		setFlash(w, flashErr, "保存失败")

		s.renderAfter(w, r, "/admin/settings")

		return
	}

	// 域名改了就点明重启后从哪进——不提醒的话，用户重启完还在敲旧地址。
	if domain, changed := values["site.domain"]; changed && domain != s.cfg.Domain {
		if domain == "" {
			setFlash(w, flashOK, "设置已保存。重启后按日志里的地址访问")
		} else {
			setFlash(w, flashOK, "设置已保存。重启后打开 "+s.entryAfterRestart(domain))
		}
	} else {
		setFlash(w, flashOK, "设置已保存")
	}

	s.renderAfter(w, r, "/admin/settings")
}

// entryAfterRestart 描述重启之后的访问入口。
//
// 有域名时端口会收到 443（或 80），地址里不写端口；证书还没签发就只能
// 走 http，这一点要如实说，否则用户会照着 https 去开然后握手失败。
func (s *Server) entryAfterRestart(domain string) string {
	scheme := "http"

	// 只看当前进程有没有启用 TLS 会漏一种情况：证书刚签发、还没重启。
	// 那时重启后就会加载它，提示该说 https。
	if s.TLSEnabled() || (s.panelCerts != nil && s.panelCerts.Has()) {
		scheme = "https"
	}

	return scheme + "://" + domain
}

// adminRestart 重启面板进程。
//
// 这里是让进程自己退出：systemd 的 Restart=always 会把它拉起来，新进程
// 重新读配置和设置。不调 systemctl 是因为面板没有那个权限，也不需要。
func (s *Server) adminRestart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	domain := s.settings.Get("site.domain")
	if domain == "" {
		domain = s.cfg.Domain
	}

	if domain != "" {
		setFlash(w, flashOK, "正在重启，稍后打开 "+s.entryAfterRestart(domain))
	} else {
		setFlash(w, flashOK, "正在重启，稍后按日志里的地址访问")
	}

	s.renderAfter(w, r, "/admin/settings")

	// 先把响应发出去再退出，不然浏览器只会看到一个断开的连接
	go func() {
		time.Sleep(1500 * time.Millisecond)
		os.Exit(0)
	}()
}

// adminUserDelete 删除一个用户。
//
// 管理员不在可删范围内，另外也不能删自己。
func (s *Server) adminUserDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	ctx := r.Context()

	target, err := s.users.FindByID(ctx, id)
	if err != nil || target == nil {
		setFlash(w, flashErr, "找不到这个用户")
		adminRedirect(w, r, "/admin/users")

		return
	}

	if me := userFrom(r); me != nil && me.ID == id {
		setFlash(w, flashErr, "不能删除当前登录的账号")
		adminRedirect(w, r, "/admin/users")

		return
	}

	// 管理员一律不能删。
	//
	// 只拦「最后一个管理员」不够：管理员之间互相删可以一路删到只剩一个，
	// 中途误删一个也是要重建账号、重新分组的麻烦事。这个身份本来就该
	// 由部署或提权产生，不该被后台的删除按钮改掉。
	if target.GroupName == "admin" {
		setFlash(w, flashErr, "管理员账号不能删除")
		adminRedirect(w, r, "/admin/users")

		return
	}

	if err := s.users.Delete(ctx, id); err != nil {
		s.log.Error("删除用户失败", "user_id", id, "err", err)
		setFlash(w, flashErr, "删除失败")

		adminRedirect(w, r, "/admin/users")

		return
	}

	s.log.Info("已删除用户", "user_id", id, "username", target.Username)
	setFlash(w, flashOK, "已删除用户 "+target.Username)

	adminRedirect(w, r, "/admin/users")
}

// adminRedirect 回到后台的一个页面。
func adminRedirect(w http.ResponseWriter, r *http.Request, path string) {
	http.Redirect(w, r, path, http.StatusSeeOther)
}
