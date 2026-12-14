package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// csrfCookie 在未登录时承载 CSRF token（双重提交方案）。
const csrfCookie = "ldfrp_csrf"

// pageData 是所有页面模板共用的基础数据。
type pageData map[string]any

// newPage 构造基础页面数据：站点信息、当前用户、CSRF token。
func (s *Server) newPage(w http.ResponseWriter, r *http.Request, title, active string) pageData {
	d := pageData{
		"Title":    title,
		"SiteName": s.settings.GetDefault("site.name", "LDFRP"),
		"Active":   active,
		"CSRF":     s.csrfToken(w, r),
		"User":     nil,
		"IsAdmin":  false,
		"FlashOK":  "",
		"FlashErr": "",
		"Year":     time.Now().Year(),
		// 管理侧还是用户侧，导航按它切换
		"AdminView": "0",
		// 静态资源的版本标记：内容变了 URL 就变，浏览器不会用旧文件
		"AssetVersion": s.assetVersion,
	}

	// 管理侧的页面全在 /admin 下，一个前缀就够判断
	if strings.HasPrefix(r.URL.Path, "/admin") {
		d["AdminView"] = "1"
	}

	if u := userFrom(r); u != nil {
		d["User"] = u
		d["IsAdmin"] = s.groups.IsAdmin(r.Context(), u.GroupName)
		// 待审核的账号能登录，但建不了隧道。不给这个提示的话，
		// 用户会在界面上到处试，最后才发现是在等审核。
		d["PendingApproval"] = !u.Active()
	}

	if msg := takeFlash(w, r, flashOK); msg != "" {
		d["FlashOK"] = msg
	}

	if msg := takeFlash(w, r, flashErr); msg != "" {
		d["FlashErr"] = msg
	}

	return d
}

// render 渲染页面。
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, d pageData) {
	s.view.Render(w, status, name, d)
}

// flash 用一次性 cookie 传提示消息，避免跳转后丢失。
const (
	flashOK  = "ldfrp_ok"
	flashErr = "ldfrp_err"
)

func setFlash(w http.ResponseWriter, kind, msg string) {
	http.SetCookie(w, &http.Cookie{
		Name:     kind,
		Value:    base64.RawURLEncoding.EncodeToString([]byte(msg)),
		Path:     "/",
		MaxAge:   30,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func takeFlash(w http.ResponseWriter, r *http.Request, kind string) string {
	c, err := r.Cookie(kind)
	if err != nil || c.Value == "" {
		return ""
	}

	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return ""
	}

	// 读一次就清掉
	http.SetCookie(w, &http.Cookie{Name: kind, Value: "", Path: "/", MaxAge: -1})

	return string(raw)
}

// csrfToken 返回当前请求可用的 CSRF token。
//
// 已登录用会话里的值，与登录态绑定；未登录用 cookie 天然生成一个，
// 走双重提交（cookie 与表单值必须一致）。
func (s *Server) csrfToken(w http.ResponseWriter, r *http.Request) string {
	if sess := sessionFrom(r); sess != nil {
		return sess.CSRFToken
	}

	if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) >= 20 {
		return c.Value
	}

	token := randomString(32)

	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   24 * 3600,
		HttpOnly: true,
		Secure:   s.TLSEnabled(),
		SameSite: http.SameSiteLaxMode,
	})

	return token
}

// verifyCSRF 校验表单里的 _csrf。
func (s *Server) verifyCSRF(r *http.Request) bool {
	submitted := r.PostFormValue("_csrf")

	if submitted == "" {
		return false
	}

	if sess := sessionFrom(r); sess != nil {
		return auth.VerifyCSRF(sess, submitted)
	}

	c, err := r.Cookie(csrfCookie)
	if err != nil || c.Value == "" {
		return false
	}

	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(submitted)) == 1
}

func randomString(n int) string {
	buf := make([]byte, n)

	if _, err := rand.Read(buf); err != nil {
		// crypto/rand 失败说明系统出了问题，直接 panic 比返回弱随机更安全
		panic("生成随机数失败：" + err.Error())
	}

	return base64.RawURLEncoding.EncodeToString(buf)
}

// ---- 登录 ----

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if sessionFrom(r) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)

		return
	}

	d := s.newPage(w, r, "登录", "")
	d["RegistrationOpen"] = s.settings.Bool("registration.enabled", false)
	d["Identifier"] = r.URL.Query().Get("identifier")

	s.render(w, r, http.StatusOK, "login", d)
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "表单格式错误", http.StatusBadRequest)

		return
	}

	if !s.verifyCSRF(r) {
		http.Error(w, "表单已过期，请刷新页面重试", http.StatusForbidden)

		return
	}

	identifier := strings.TrimSpace(r.PostFormValue("identifier"))
	password := r.PostFormValue("password")
	ip := clientIP(r)

	if identifier == "" || password == "" {
		setFlash(w, flashErr, "填写账号和密码")
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	// 登录限流：同一账号 + IP 连续失败会被短暂锁定
	if wait, blocked := s.loginBlocked(r.Context(), identifier, ip); blocked {
		setFlash(w, flashErr, "尝试次数过多，请在 "+humanDuration(wait)+"后重试")
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	user, err := s.findUserForLogin(r.Context(), identifier)

	switch {
	case errors.Is(err, store.ErrNotFound):
		_ = s.recordLoginFailure(r.Context(), identifier, ip)

		setFlash(w, flashErr, auth.ErrInvalidCredentials.Error())
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	case err != nil:
		s.log.Error("登录查询失败", "err", err)
		setFlash(w, flashErr, "服务器内部错误，稍后重试")
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	if !auth.VerifyPassword(user.PasswordHash, password) {
		_ = s.recordLoginFailure(r.Context(), identifier, ip)

		setFlash(w, flashErr, auth.ErrInvalidCredentials.Error())
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	// 待审核的账号允许登录，只是进去之后什么都做不了。
	//
	// 挡在登录之外的话，用户不知道该找谁、也不会一直重试——
	// 让他进来看到「账号待管理员放行」比只给一句「账号不可用」清楚。
	// 只有被明确禁用的才拒绝。
	if user.Status == store.StatusDisabled {
		setFlash(w, flashErr, auth.ErrAccountInactive.Error())
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	_ = s.clearLoginFailures(r.Context(), identifier, ip)

	// 开了两步验证：密码正确只是第一步，先挂起等动态码。
	// 这里不能建会话——建了就等于认证通过，第二步形同虚设。
	if s.startTwoFA(w, r, user, safeNext(r.URL.Query().Get("next"))) {
		return
	}

	sess, err := s.sessions.Create(r.Context(), user.ID, ip, r.UserAgent())
	if err != nil {
		s.log.Error("创建会话失败", "err", err)
		setFlash(w, flashErr, "登录失败，稍后重试")
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	_ = s.users.TouchLogin(r.Context(), user.ID)

	// 登录后换一个新的 CSRF token：旧 token 可能已经在页面上暴露过
	s.setSessionCookie(w, sess.ID, int(auth.SessionTTL.Seconds()))

	target := safeNext(r.URL.Query().Get("next"))
	if target == "" {
		// 管理员直接进管理侧：登录后该看到节点和账号，
		// 而不是自己那条空着的隧道列表
		target = "/"

		if s.groups.IsAdmin(r.Context(), user.GroupName) {
			target = "/admin"
		}
	}

	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if sess := sessionFrom(r); sess != nil && s.verifyCSRF(r) {
		_ = s.sessions.Destroy(r.Context(), sess.ID)
	}

	s.clearSessionCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// findUserForLogin 支持用账号名或邮箱登录。
func (s *Server) findUserForLogin(ctx context.Context, identifier string) (*store.User, error) {
	if strings.Contains(identifier, "@") {
		u, err := s.users.FindByEmail(ctx, identifier)

		if err == nil {
			return u, nil
		}

		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}

		return nil, store.ErrNotFound
	}

	u, err := s.users.FindByUsername(ctx, identifier)

	if err == nil {
		return u, nil
	}

	if errors.Is(err, store.ErrNotFound) {
		return nil, store.ErrNotFound
	}

	return nil, err
}

// safeNext 只允许站内相对路径，避免开放重定向。
func safeNext(v string) string {
	if v == "" {
		return ""
	}

	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") {
		return ""
	}

	return v
}
