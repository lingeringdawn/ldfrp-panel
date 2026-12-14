package web

import (
	"net/http"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
)

// 个人页上的两步验证设置。
//
// 流程：start 生成密钥并显示 → 用户扫码 → enable 用一次动态码确认。
// 中间状态（已生成密钥但未启用）记在用户的 TOTPSecret 里，TOTPEnabled
// 仍为 0，所以这个阶段登录不受影响。

// profile2faStart 生成一条新密钥，进入「待确认」状态。
func (s *Server) profile2faStart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	if user.TOTPOn() {
		setFlash(w, flashErr, "两步验证已经开启，如需重置请先关闭")
		s.renderAfter(w, r, "/profile")

		return
	}

	secret, err := auth.NewTOTPSecret()
	if err != nil {
		s.log.Error("生成两步验证密钥失败", "err", err)
		setFlash(w, flashErr, "生成失败，稍后重试")
		s.renderAfter(w, r, "/profile")

		return
	}

	// 只写入密钥，不启用：用户得先用认证器扫一次、输对一次码
	if err := s.users.SetTOTP(ctx, user.ID, secret, false); err != nil {
		s.log.Error("保存两步验证密钥失败", "err", err)
		setFlash(w, flashErr, "保存失败，稍后重试")
		s.renderAfter(w, r, "/profile")

		return
	}

	setFlash(w, flashOK, "密钥已生成，扫码后输入验证码完成开启")
	s.renderAfter(w, r, "/profile")
}

// profile2faEnable 用一次动态码确认并正式启用。
func (s *Server) profile2faEnable(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	if user.TOTPSecret == "" {
		setFlash(w, flashErr, "请先生成密钥")
		s.renderAfter(w, r, "/profile")

		return
	}

	if user.TOTPOn() {
		setFlash(w, flashErr, "两步验证已经开启")
		s.renderAfter(w, r, "/profile")

		return
	}

	if !auth.VerifyTOTP(user.TOTPSecret, r.PostFormValue("code"), time.Now()) {
		setFlash(w, flashErr, "验证码不正确，确认手机时间是否准确")
		s.renderAfter(w, r, "/profile")

		return
	}

	if err := s.users.SetTOTP(ctx, user.ID, user.TOTPSecret, true); err != nil {
		s.log.Error("启用两步验证失败", "err", err)
		setFlash(w, flashErr, "保存失败，稍后重试")
		s.renderAfter(w, r, "/profile")

		return
	}

	s.log.Info("两步验证已启用", "user", user.Username)
	setFlash(w, flashOK, "两步验证已启用，下次登录需要输入动态码")
	s.renderAfter(w, r, "/profile")
}

// profile2faDisable 关闭两步验证，需要密码加当前动态码。
//
// 只验动态码不够：手机在别人手里时，对方也能关掉它。密码和码都要。
func (s *Server) profile2faDisable(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	if !user.TOTPOn() {
		setFlash(w, flashErr, "两步验证尚未开启")
		s.renderAfter(w, r, "/profile")

		return
	}

	if !auth.VerifyPassword(user.PasswordHash, r.PostFormValue("password")) {
		setFlash(w, flashErr, "密码不正确")
		s.renderAfter(w, r, "/profile")

		return
	}

	if !auth.VerifyTOTP(user.TOTPSecret, strings.TrimSpace(r.PostFormValue("code")), time.Now()) {
		setFlash(w, flashErr, "验证码不正确")
		s.renderAfter(w, r, "/profile")

		return
	}

	if err := s.users.SetTOTP(ctx, user.ID, "", false); err != nil {
		s.log.Error("关闭两步验证失败", "err", err)
		setFlash(w, flashErr, "保存失败，稍后重试")
		s.renderAfter(w, r, "/profile")

		return
	}

	s.log.Info("两步验证已关闭", "user", user.Username)
	setFlash(w, flashOK, "两步验证已关闭")
	s.renderAfter(w, r, "/profile")
}
