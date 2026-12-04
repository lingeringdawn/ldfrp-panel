package web

import (
	"encoding/base64"
	"errors"
	"net/http"
)

// deployTokenCookie 承载刚生成的部署命令。
//
// 命令里含令牌，要在跳转后的页面上显示一次，所以用 cookie 传。
// 只在生成的那一次有效，读到就删。
const deployTokenCookie = "ldfrp_deploy"

// setDeployCommand 把完整部署命令放进 cookie。
//
// 存整条命令而不是只存令牌：架构和部署源是表单里的选择，
// 跳转后就丢了，存命令才能原样回显给用户复制。
func setDeployCommand(w http.ResponseWriter, command string) {
	http.SetCookie(w, &http.Cookie{
		Name:     deployTokenCookie,
		Value:    base64.RawURLEncoding.EncodeToString([]byte(command)),
		Path:     "/admin/nodes",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   300,
	})
}

// popDeployCommand 取出并清除部署命令。
func popDeployCommand(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(deployTokenCookie)
	if err != nil {
		return ""
	}

	// 立刻清除，避免刷新页面又看到一次
	http.SetCookie(w, &http.Cookie{
		Name:     deployTokenCookie,
		Value:    "",
		Path:     "/admin/nodes",
		HttpOnly: true,
		MaxAge:   -1,
	})

	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return ""
	}

	return string(raw)
}

// errText 是一个可直接当 error 用的字符串。
//
// 表单校验里大量需要「返回一句话作为错误」，用 errors.New 每次都要
// 包一层；这里给个短名字，让校验代码读起来更像自然语言。
func errText(msg string) error {
	return errors.New(msg)
}
