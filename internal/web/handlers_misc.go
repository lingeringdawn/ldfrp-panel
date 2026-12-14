package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 用户名规则：3–20 位字母、数字、下划线，且不以数字开头。
var usernamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{2,19}$`)

// ---- 注册 ----

func (s *Server) registerPage(w http.ResponseWriter, r *http.Request) {
	if sessionFrom(r) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)

		return
	}

	if !s.settings.Bool("registration.enabled", false) {
		http.Error(w, "管理员未开放注册", http.StatusForbidden)

		return
	}

	d := s.newPage(w, r, "注册", "")
	d["Form"] = map[string]string{}

	s.render(w, r, http.StatusOK, "register", d)
}

func (s *Server) registerSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "表单格式错误", http.StatusBadRequest)

		return
	}

	if !s.verifyCSRF(r) {
		http.Error(w, "表单已过期，请刷新页面重试", http.StatusForbidden)

		return
	}

	ctx := r.Context()

	username := strings.TrimSpace(r.PostFormValue("username"))
	email := strings.TrimSpace(r.PostFormValue("email"))
	password := r.PostFormValue("password")
	password2 := r.PostFormValue("password2")

	fail := func(msg string) {
		d := s.newPage(w, r, "注册", "")
		d["Form"] = map[string]string{"username": username, "email": email}
		d["FlashErr"] = msg
		s.render(w, r, http.StatusBadRequest, "register", d)
	}

	if !s.settings.Bool("registration.enabled", false) {
		fail("管理员未开放注册")

		return
	}

	if !usernamePattern.MatchString(username) {
		fail("账号需为 3–20 位字母、数字或下划线，且不能以数字开头")

		return
	}

	if len([]rune(password)) < 8 {
		fail("密码至少 8 位")

		return
	}

	if password != password2 {
		fail("两次输入的密码不一致")

		return
	}

	if email != "" && !strings.Contains(email, "@") {
		fail("邮箱格式不正确")

		return
	}

	exists, err := s.users.ExistsUsername(ctx, username)
	if err != nil {
		s.log.Error("检查用户名失败", "err", err)
		fail("服务器内部错误")

		return
	}

	if exists {
		fail("该账号已被占用")

		return
	}

	if email != "" {
		taken, err := s.users.ExistsEmail(ctx, email)
		if err != nil {
			s.log.Error("检查邮箱失败", "err", err)
			fail("服务器内部错误")

			return
		}

		if taken {
			fail("该邮箱已被占用")

			return
		}
	}

	// 注册通道只产生普通用户。
	//
	// 管理员是部署时用 --admin-password 提供的，不是注册出来的：
	// 面板从装好到第一次被人打开之间的空窗期，公网上任何扫到的人
	// 都能注册成管理员——那个「首个用户是主人」的便利设计只在
	// 本机试用时成立。
	groupName := s.settings.GetDefault("registration.default_group", "default")

	// 注册后的初始状态由「是否需要审核」决定。
	//
	// 之前读的是一个没有界面入口的 registration.default_status，
	// 结果是设置里那个「需要管理员审核」的勾选框完全不起作用：
	// 取消勾选后新用户照样卡在待审核。
	status := "active"
	if s.settings.Bool("registration.need_approval", false) {
		status = "pending"
	}

	quota, err := s.groups.Quota(ctx, groupName)
	if err != nil {
		s.log.Error("读取用户组配额失败", "group", groupName, "err", err)
		fail("服务器内部错误：用户组配置缺失")

		return
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		s.log.Error("生成密码哈希失败", "err", err)
		fail("服务器内部错误")

		return
	}

	var emailPtr *string
	if email != "" {
		emailPtr = &email
	}

	user := &store.User{
		Username:       username,
		Email:          emailPtr,
		PasswordHash:   hash,
		GroupName:      groupName,
		Status:         status,
		TrafficLimitMB: quota.TrafficLimitMB,
		TunnelLimit:    quota.TunnelLimit,
		BandwidthKbps:  quota.BandwidthKbps,
		FrpUser:        "u_" + username,
	}

	id, err := s.users.Create(ctx, user)
	if err != nil {
		s.log.Error("创建用户失败", "err", err)
		fail("注册失败，账号可能已被占用")

		return
	}

	user, err = s.users.FindByID(ctx, id)
	if err != nil {
		fail("注册成功但读取失败，请直接登录")

		return
	}

	// 首个管理员直接登录，省一步
	if user.Active() {
		sess, err := s.sessions.Create(ctx, user.ID, clientIP(r), r.UserAgent())
		if err == nil {
			_ = s.users.TouchLogin(ctx, user.ID)
			s.setSessionCookie(w, sess.ID, int(auth.SessionTTL.Seconds()))
			http.Redirect(w, r, "/", http.StatusSeeOther)

			return
		}
	}

	setFlash(w, flashOK, "注册成功，等待管理员放行后即可使用")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// ---- 首页 ----

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := userFrom(r)

	tunnels, err := s.tunnels.ListByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("读取隧道失败", "err", err)
	}

	devices, err := s.devices.ListByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("读取设备失败", "err", err)
	}

	nodes, err := s.nodes.List(ctx)
	if err != nil {
		s.log.Error("读取节点失败", "err", err)
	}

	nodeByID := map[int64]*store.Node{}
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}

	online := 0

	for _, d := range devices {
		if d.Online(90) {
			online++
		}
	}

	today, err := s.traffic.TodayByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("读取流量失败", "err", err)
	}

	// 每条隧道是不是真的在跑，看的是它有没有出现在节点最近一次上报的
	// 代理列表里。设备在线只说明客户端还活着——frpc 没连上节点、本地
	// 服务没起、隧道被停用，代理都不会出现在 frps 上，隧道照样不通。
	live := map[string]map[string]bool{}

	for _, d := range devices {
		if d.FrpUser == "" {
			continue
		}

		if m, err := s.proxies.Running(ctx, d.FrpUser); err != nil {
			s.log.Warn("读取代理存活记录失败", "err", err)

			continue
		} else {
			live[d.FrpUser] = m
		}
	}

	// 仪表盘只展示最近 5 条
	rows := make([]map[string]any, 0, 5)

	for i, t := range tunnels {
		if i >= 5 {
			break
		}

		var share string

		if n, ok := nodeByID[t.NodeID]; ok {
			share = n.ShareURL(t)
		}

		running := false

		if t.DeviceID != nil {
			// frp 的代理名是「设备的 frp 用户名.隧道名」
			for _, d := range devices {
				if d.ID != *t.DeviceID || d.FrpUser == "" {
					continue
				}

				running = live[d.FrpUser][d.FrpUser+"."+t.Name]

				break
			}
		}

		rows = append(rows, map[string]any{
			"Name":     t.Name,
			"Type":     t.Type,
			"ShareURL": share,
			"Bound":    t.Bound(),
			"Running":  running,
		})
	}

	d := s.newPage(w, r, "", "")
	d["TunnelCount"] = len(tunnels)
	d["TunnelLimit"] = user.TunnelLimit
	d["DeviceCount"] = len(devices)
	d["OnlineCount"] = online
	d["TrafficIn"] = today.BytesIn
	d["TrafficOut"] = today.BytesOut
	d["TrafficLimit"] = user.TrafficLimitMB
	d["RemainingMB"] = user.RemainingMB()
	d["UsedMB"] = user.TrafficUsedMB
	d["Tunnels"] = rows
	d["Pending"] = user.Status == "pending"

	// 把「还没做完的事」直接放在首页：用户在哪一页就看到哪一页的提示
	s.attachSteps(r, d)

	s.render(w, r, http.StatusOK, "home", d)
}

// groupDisplayName 把组的内部标识换成显示名。
//
// 组表里同时存 name（admin）和 display_name（管理员），
// 界面上一律用后者。查不到就退回原值，不至于显示空白。
func (s *Server) groupDisplayName(r *http.Request, name string) string {
	g, err := s.groups.Find(r.Context(), name)
	if err != nil || g == nil || g.DisplayName == "" {
		return name
	}

	return g.DisplayName
}

// ---- 个人资料 ----

func (s *Server) profilePage(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r)

	d := s.newPage(w, r, "账号", "profile")
	d["Profile"] = user
	// 显示中文组名，别把内部标识 admin 直接摆给用户
	d["Group"] = s.groupDisplayName(r, user.GroupName)

	// 两步验证区块的三种状态：未开始 / 已生成密钥待确认 / 已启用
	d["TOTPEnabled"] = user.TOTPOn()
	d["TOTPSecret"] = ""

	if !user.TOTPOn() && user.TOTPSecret != "" {
		d["TOTPSecret"] = user.TOTPSecret
		d["TOTPURI"] = auth.TOTPURI(s.settings.GetDefault("site.name", "LDFRP"), user.Username, user.TOTPSecret)
	}

	s.render(w, r, http.StatusOK, "profile", d)
}

func (s *Server) profilePassword(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "表单格式错误", http.StatusBadRequest)

		return
	}

	if !s.verifyCSRF(r) {
		http.Error(w, "表单已过期，请刷新页面重试", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	oldPass := r.PostFormValue("old_password")
	newPass := r.PostFormValue("new_password")
	newPass2 := r.PostFormValue("new_password2")

	if !auth.VerifyPassword(user.PasswordHash, oldPass) {
		setFlash(w, flashErr, "当前密码不正确")
		s.renderAfter(w, r, "/profile")

		return
	}

	if len([]rune(newPass)) < 8 {
		setFlash(w, flashErr, "新密码至少 8 位")
		s.renderAfter(w, r, "/profile")

		return
	}

	if newPass != newPass2 {
		setFlash(w, flashErr, "两次输入的新密码不一致")
		s.renderAfter(w, r, "/profile")

		return
	}

	hash, err := auth.HashPassword(newPass)
	if err != nil {
		s.log.Error("生成密码哈希失败", "err", err)
		setFlash(w, flashErr, "服务器内部错误")

		s.renderAfter(w, r, "/profile")

		return
	}

	if err := s.users.UpdatePassword(ctx, user.ID, hash); err != nil {
		s.log.Error("更新密码失败", "err", err)
		setFlash(w, flashErr, "保存失败")

		s.renderAfter(w, r, "/profile")

		return
	}

	// 改密码后所有会话失效，包括当前这个；让用户用新密码重登
	_ = s.sessions.DestroyForUser(ctx, user.ID)
	s.clearSessionCookie(w)

	setFlash(w, flashOK, "密码已更新，请用新密码重新登录")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// ---- 登录限流辅助 ----

func (s *Server) loginBlocked(ctx context.Context, identifier, ip string) (time.Duration, bool) {
	return s.attempts.Blocked(ctx, strings.ToLower(identifier), ip)
}

func (s *Server) recordLoginFailure(ctx context.Context, identifier, ip string) error {
	locked := s.attempts.Fail(ctx, strings.ToLower(identifier), ip)

	if locked {
		s.log.Warn("登录失败次数过多，已临时锁定", "identifier", identifier, "ip", ip)
	}

	return nil
}

func (s *Server) clearLoginFailures(ctx context.Context, identifier, ip string) error {
	return s.attempts.Reset(ctx, strings.ToLower(identifier), ip)
}

// humanDuration 把时长转成「几分钟」这样的说明。
func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return "不到一分钟"
	}

	m := int(d.Minutes())

	if m < 60 {
		return fmt.Sprintf("%d 分钟", m)
	}

	return fmt.Sprintf("%d 小时", m/60)
}
