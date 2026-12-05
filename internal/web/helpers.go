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

// nodeRebindCookie 承载「节点重新绑定」时要粘贴的命令。
//
// 命令里含新密钥，和部署命令一样只在跳转后的页面上显示一次。
// 单独用一个 cookie 而不是复用部署命令的：两者文案不同，
// 混在一起会让页面上出现「部署命令」标题下写着重新绑定的步骤。
const nodeRebindCookie = "ldfrp_rebind"

// setRebindCommand 把重新绑定的命令放进 cookie。
func setRebindCommand(w http.ResponseWriter, command string) {
	http.SetCookie(w, &http.Cookie{
		Name:     nodeRebindCookie,
		Value:    base64.RawURLEncoding.EncodeToString([]byte(command)),
		Path:     "/admin/nodes",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   300,
	})
}

// popRebindCommand 取出并清除重新绑定的命令。
func popRebindCommand(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(nodeRebindCookie)
	if err != nil {
		return ""
	}

	// 读到就删，刷新页面不会再显示一次
	http.SetCookie(w, &http.Cookie{
		Name:     nodeRebindCookie,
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

// deviceStartCookie 承载「离线设备怎么启动」的命令。
const deviceStartCookie = "ldfrp_devstart"

// setDeviceStartCommand 把启动命令放进 cookie。
func setDeviceStartCommand(w http.ResponseWriter, command string) {
	http.SetCookie(w, &http.Cookie{
		Name:     deviceStartCookie,
		Value:    base64.RawURLEncoding.EncodeToString([]byte(command)),
		Path:     "/devices",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   300,
	})
}

// popDeviceStartCommand 取出并清除启动命令。
func popDeviceStartCommand(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(deviceStartCookie)
	if err != nil {
		return ""
	}

	http.SetCookie(w, &http.Cookie{
		Name:     deviceStartCookie,
		Value:    "",
		Path:     "/devices",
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
