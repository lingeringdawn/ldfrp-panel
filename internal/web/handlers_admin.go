package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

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
			"User":    u,
			"Tunnels": count,
			"Over":    u.OverTraffic(),
			"Remain":  u.RemainingMB(),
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

			http.Redirect(w, r, "/admin/users", http.StatusSeeOther)

			return
		}

		quota, err := s.groups.Quota(ctx, v)
		if err != nil {
			setFlash(w, flashErr, "用户组不存在")

			http.Redirect(w, r, "/admin/users", http.StatusSeeOther)

			return
		}

		if err := s.users.ApplyGroupQuota(ctx, u.ID, v, quota); err != nil {
			s.log.Error("修改用户组失败", "err", err)
			setFlash(w, flashErr, "保存失败")

			http.Redirect(w, r, "/admin/users", http.StatusSeeOther)

			return
		}
	}

	if v := strings.TrimSpace(r.PostFormValue("status")); v != "" && v != u.Status {
		if u.ID == self.ID {
			setFlash(w, flashErr, "不能修改自己的账号状态")

			http.Redirect(w, r, "/admin/users", http.StatusSeeOther)

			return
		}

		if err := s.users.SetStatus(ctx, u.ID, v); err != nil {
			s.log.Error("修改用户状态失败", "err", err)
			setFlash(w, flashErr, "保存失败")

			http.Redirect(w, r, "/admin/users", http.StatusSeeOther)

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
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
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

	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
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
		http.Redirect(w, r, "/admin/groups", http.StatusSeeOther)

		return
	}

	g := &store.Group{
		Name:          name,
		TunnelLimit:   atoiOr(r.PostFormValue("tunnel_limit"), 5),
		DeviceLimit:   atoiOr(r.PostFormValue("device_limit"), 3),
		TrafficLimitMB: int64(atoiOr(r.PostFormValue("traffic_limit_mb"), 1024)),
		InboundKbps:   atoiOr(r.PostFormValue("inbound_kbps"), 0),
		OutboundKbps:  atoiOr(r.PostFormValue("outbound_kbps"), 0),
		Level:         atoiOr(r.PostFormValue("level"), 10),
	}

	existing, err := s.groups.Find(ctx, name)

	switch {
	case err == nil && existing != nil:
		// 管理员组不允许改配额：它是兜底角色
		if existing.IsAdmin {
			setFlash(w, flashErr, "管理员组不能修改")
			http.Redirect(w, r, "/admin/groups", http.StatusSeeOther)

			return
		}

		g.IsAdmin = existing.IsAdmin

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

	http.Redirect(w, r, "/admin/groups", http.StatusSeeOther)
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
		http.Redirect(w, r, "/admin/groups", http.StatusSeeOther)

		return
	}

	counts, _ := s.users.CountByGroup(ctx)

	if counts[name] > 0 {
		setFlash(w, flashErr, fmt.Sprintf("该组下还有 %d 个用户，无法删除", counts[name]))
		http.Redirect(w, r, "/admin/groups", http.StatusSeeOther)

		return
	}

	if err := s.groups.Delete(ctx, name); err != nil {
		s.log.Error("删除用户组失败", "err", err)
		setFlash(w, flashErr, "删除失败")
	} else {
		setFlash(w, flashOK, "已删除")
	}

	http.Redirect(w, r, "/admin/groups", http.StatusSeeOther)
}

// adminSettingsPage 展示站点设置。
func (s *Server) adminSettingsPage(w http.ResponseWriter, r *http.Request) {
	d := s.newPage(w, r, "设置", "admin-settings")
	d["Settings"] = s.settings.All()
	d["TimezoneOptions"] = timezoneOptions(s.settings.Get(timezoneSettingKey))
	d["NowLocal"] = s.nowLocal().Format("2006-01-02 15:04:05 MST")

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
	} else {
		setFlash(w, flashOK, "设置已保存")
	}

	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

// adminUserDelete 删除一个用户。
//
// 两道保护：不能删自己（会立刻失去后台），不能删掉最后一个管理员
// （会再也进不来）。两条都是删完才发现就晚了的情况。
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

	if target.GroupName == "admin" {
		n, err := s.users.CountAdmins(ctx)
		if err != nil {
			setFlash(w, flashErr, "删除失败："+err.Error())
			adminRedirect(w, r, "/admin/users")

			return
		}

		if n <= 1 {
			setFlash(w, flashErr, "这是最后一个管理员，删掉就进不了后台了")
			adminRedirect(w, r, "/admin/users")

			return
		}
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