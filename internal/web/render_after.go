package web

import (
	"net/http"
	"strings"
)

// 提交之后直接重画当前页，不跳转。
//
// 跳转有两个副作用：页面回到顶部、折叠或展开的状态丢掉。对「点了保存
// 立刻想看到结果」这种操作来说，这两点都让人以为没生效。
//
// 这里按目标路径分发到对应的页面渲染，地址栏由页面里的脚本改回来，
// 刷新不会重复提交。
//
// 登录、退出、初始化这类「跳走本来就是结果的一部分」的操作不走这里。
func (s *Server) renderAfter(w http.ResponseWriter, r *http.Request, path string) {
	// flash 是用 cookie 传的：写入响应、读自请求。不跳转时这两步挤在
	// 同一个请求里，页面读到的是旧值，提示就丢了。这里把刚写进响应的
	// 那几条回灌到请求上。
	carryFlashCookies(w, r)

	// 带查询串的目标（比如刚生成的安装命令）按原样渲染，路径单独取
	target, _, _ := strings.Cut(path, "?")

	switch target {
	case "/admin":
		s.adminHome(w, r)

	case "/":
		s.home(w, r)

	case "/tunnels":
		s.tunnelsPage(w, r)

	case "/devices":
		s.devicesPage(w, r)

	case "/admin/nodes":
		s.nodesPage(w, r)

	case "/admin/users":
		s.adminUsersPage(w, r)

	case "/admin/groups":
		s.adminGroupsPage(w, r)

	case "/admin/settings":
		s.adminSettingsPage(w, r)

	case "/admin/diagnostics":
		s.diagnosticsPage(w, r)

	case "/profile":
		s.profilePage(w, r)

	default:
		// 不认识的目标还是跳过去，总比什么都不做好
		http.Redirect(w, r, path, http.StatusSeeOther)
	}
}

// carryFlashCookies 把响应里刚设置的 flash cookie 合并进请求。
func carryFlashCookies(w http.ResponseWriter, r *http.Request) {
	fresh := map[string]string{}

	for _, line := range w.Header().Values("Set-Cookie") {
		name, val, ok := splitSetCookie(line)
		if !ok || (name != flashOK && name != flashErr) {
			continue
		}

		fresh[name] = val
	}

	if len(fresh) == 0 {
		return
	}

	// 用请求里现有的 cookie 打底，同名的新值覆盖旧的
	kept := make([]string, 0, 8)

	for _, c := range r.Cookies() {
		if _, replaced := fresh[c.Name]; replaced {
			continue
		}

		kept = append(kept, c.Name+"="+c.Value)
	}

	for name, val := range fresh {
		kept = append(kept, name+"="+val)
	}

	r.Header.Set("Cookie", strings.Join(kept, "; "))
}

// splitSetCookie 从一行 Set-Cookie 里取出名字和值。
func splitSetCookie(line string) (string, string, bool) {
	pair, _, _ := strings.Cut(line, ";")

	name, val, ok := strings.Cut(pair, "=")
	if !ok {
		return "", "", false
	}

	return strings.TrimSpace(name), strings.TrimSpace(val), true
}
