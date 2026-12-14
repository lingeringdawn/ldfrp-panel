package web

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 两步验证。
//
// 账号开启后，密码正确只是第一步：先生成一枚短期待验证令牌放进 cookie，
// 用户到 /login/2fa 输完动态码才真正建会话。
//
// 令牌单独存在 login_pending 表里，不复用 sessions——会话一旦存在就代表
// 「已认证」，让未过第二步的请求拿着一张 session 太容易写漏。

const twoFACookie = "ldfrp_2fa"

// startTwoFA 在密码校验通过后挂起登录，返回 true 表示流程已接管。
func (s *Server) startTwoFA(w http.ResponseWriter, r *http.Request, user *store.User, next string) bool {
	if !user.TOTPOn() {
		return false
	}

	token := randomString(32)

	if err := s.pending.Create(r.Context(), user.ID, token); err != nil {
		s.log.Error("创建两步登录令牌失败", "err", err)
		setFlash(w, flashErr, "登录失败，稍后重试")
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return true
	}

	http.SetCookie(w, &http.Cookie{
		Name:     twoFACookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int(store.PendingLoginTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.TLSEnabled(),
		SameSite: http.SameSiteLaxMode,
	})

	target := "/login/2fa"
	if next != "" {
		target += "?next=" + url.QueryEscape(next)
	}

	http.Redirect(w, r, target, http.StatusSeeOther)

	return true
}

// login2faPage 显示动态码输入页。
func (s *Server) login2faPage(w http.ResponseWriter, r *http.Request) {
	if s.pendingUser(w, r) == 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	if sessionFrom(r) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)

		return
	}

	d := s.newPage(w, r, "两步验证", "")
	d["Next"] = safeNext(r.URL.Query().Get("next"))

	s.render(w, r, http.StatusOK, "login_2fa", d)
}

// login2faSubmit 校验动态码并建会话。
func (s *Server) login2faSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "表单格式错误", http.StatusBadRequest)

		return
	}

	// 未登录状态下没有会话，CSRF token 走 cookie
	if !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	userID := s.pendingUser(w, r)
	if userID == 0 {
		setFlash(w, flashErr, "验证已超时，请重新登录")
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	ctx := r.Context()
	ip := clientIP(r)

	user, err := s.users.FindByID(ctx, userID)
	if err != nil || !user.TOTPOn() {
		setFlash(w, flashErr, "账号状态已变化，请重新登录")
		s.clearTwoFACookie(w)
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	code := strings.TrimSpace(r.PostFormValue("code"))
	if !auth.VerifyTOTP(user.TOTPSecret, code, time.Now()) {
		// 和密码错误共用同一套限流：否则六位数字可以被慢慢试
		_ = s.recordLoginFailure(ctx, user.Username, ip)

		setFlash(w, flashErr, "验证码不正确")
		http.Redirect(w, r, "/login/2fa", http.StatusSeeOther)

		return
	}

	// 码对了，作废这枚待验证令牌
	_, _ = s.pending.Consume(ctx, twoFAToken(r))
	s.clearTwoFACookie(w)

	sess, err := s.sessions.Create(ctx, user.ID, ip, r.UserAgent())
	if err != nil {
		s.log.Error("创建会话失败", "err", err)
		setFlash(w, flashErr, "登录失败，稍后重试")
		http.Redirect(w, r, "/login", http.StatusSeeOther)

		return
	}

	_ = s.users.TouchLogin(ctx, user.ID)
	_ = s.clearLoginFailures(ctx, user.Username, ip)

	s.setSessionCookie(w, sess.ID, int(auth.SessionTTL.Seconds()))

	target := safeNext(r.URL.Query().Get("next"))
	if target == "" {
		target = "/"

		if s.groups.IsAdmin(ctx, user.GroupName) {
			target = "/admin"
		}
	}

	http.Redirect(w, r, target, http.StatusSeeOther)
}

// pendingUser 返回当前待验证令牌对应的用户，没有则返回 0。
func (s *Server) pendingUser(w http.ResponseWriter, r *http.Request) int64 {
	token := twoFAToken(r)
	if token == "" {
		return 0
	}

	// 这里只查不消费：页面刷新一次不该让令牌失效，
	// 真正作废发生在验证通过或过期时。
	return s.pending.Peek(r.Context(), token)
}

// twoFAToken 取出待验证 cookie 的值。
func twoFAToken(r *http.Request) string {
	c, err := r.Cookie(twoFACookie)
	if err != nil {
		return ""
	}

	return c.Value
}

// clearTwoFACookie 删除待验证 cookie。
func (s *Server) clearTwoFACookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     twoFACookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.TLSEnabled(),
		SameSite: http.SameSiteLaxMode,
	})
}
