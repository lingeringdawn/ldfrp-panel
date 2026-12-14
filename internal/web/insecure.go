package web

import "net/http"

// 明文访问时的操作限制。
//
// 没有 TLS 时会话 Cookie 的 Secure 位是 false，浏览器会把它在 HTTP 上
// 原样发出去——链路上任何人拿到就等于拿到完整会话，不需要密码。
//
// 完全禁止访问不现实（内网、调试都要用），但可以让「偷到会话之后能造成
// 多大破坏」变得很小：
//
//   - 会下发到客户端执行的指令（升级、卸载）：不再实时下发，改为在页面上
//     给出离线命令，由用户自己到机器上执行。这两条是唯一能让已绑定设备
//     被远程操纵的入口——升级会替换它的程序，卸载会删掉它。
//
//     其余设备操作不受影响：绑定新设备、重绑、停用、撤销都照常。它们
//     要么不碰已有客户端，要么只是收窄权限，禁掉只会让正常用户加不了
//     设备、坏了没法恢复。
//   - 管理操作（节点、用户、用户组、证书、面板设置、面板更新、重启）：
//     直接拒绝。这类操作改的是面板本身，没有离线替代品。
//   - 只读页面、登录登出、修改自己的密码和邮箱：照常可用。改密码是
//     发现异常后的补救手段，不能一起锁死。
//
// 显式传 --insecure 表示用户明确接受明文，视为调试环境，全部放行。

// insecureLocked 判断当前是否处于「明文且未声明调试」的状态。
func (s *Server) insecureLocked() bool {
	return !s.TLSEnabled() && !s.cfg.Insecure
}

// locked 是给管理操作用的拒绝。
//
// 用 403 而不是重定向：这类请求多半是表单提交，跳回列表页会让人以为
// 「点了但没生效」，不如直接把原因说出来。
func (s *Server) locked(w http.ResponseWriter) {
	http.Error(w, "当前面板未启用 HTTPS，管理操作已禁用。"+
		"给面板配置域名并签发证书后即可恢复；临时调试可显式加 --insecure 启动。",
		http.StatusForbidden)
}

// requireAdminLocked 是 requireAdmin 的加强版：除了管理员身份，还要求
// 连接是加密的。
//
// 所有会改变面板或设备行为的接口都用它。判断放在这里而不是分散在各个
// handler 里，新增接口时只要记得用这个包装就够了。
func (s *Server) requireAdminLocked(h http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		user := userFrom(r)

		if user == nil || !s.groups.IsAdmin(r.Context(), user.GroupName) {
			http.Error(w, "需要管理员权限", http.StatusForbidden)

			return
		}

		if s.insecureLocked() {
			s.locked(w)

			return
		}

		h(w, r)
	})
}
