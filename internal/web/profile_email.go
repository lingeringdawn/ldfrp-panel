package web

import (
	"net/http"
	"net/mail"
	"strings"
)

// profileEmail 修改账号邮箱。
//
// 邮箱只是资料：登录用用户名，系统里也没有找回密码的入口，所以这里
// 不需要再验证一次密码。唯一要处理的是 users.email 的唯一约束——
// 被别的账号占了要给出明确的提示，而不是丢一句「保存失败」。
//
// 允许清空：注册时邮箱就是可选的，改回未设置是合理需求。
func (s *Server) profileEmail(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	raw := strings.TrimSpace(r.PostFormValue("email"))

	var value *string

	if raw != "" {
		if len([]rune(raw)) > 191 {
			setFlash(w, flashErr, "邮箱过长")
			s.renderAfter(w, r, "/profile")

			return
		}

		addr, err := mail.ParseAddress(raw)
		if err != nil || addr.Address != raw {
			setFlash(w, flashErr, "邮箱格式不正确")
			s.renderAfter(w, r, "/profile")

			return
		}

		// 被别的账号占了就先拦下来。自己的那个不算冲突——
		// 用户点开改一改再原样保存是很常见的动作。
		if other, err := s.users.FindByEmail(ctx, raw); err == nil && other.ID != user.ID {
			setFlash(w, flashErr, "这个邮箱已被其他账号使用")
			s.renderAfter(w, r, "/profile")

			return
		}

		value = &raw
	}

	if err := s.users.SetEmail(ctx, user.ID, value); err != nil {
		s.log.Error("更新邮箱失败", "user", user.Username, "err", err)
		setFlash(w, flashErr, "保存失败")

		s.renderAfter(w, r, "/profile")

		return
	}

	if value == nil {
		setFlash(w, flashOK, "已清空邮箱")
	} else {
		setFlash(w, flashOK, "邮箱已更新")
	}

	s.renderAfter(w, r, "/profile")
}
