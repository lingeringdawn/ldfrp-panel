package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 设备页与令牌。
//
// 令牌走 cookie 传递：生成后重定向回页面显示一次。
// 不用 session 存是因为它只活 10 分钟，而且「读一次就删」
// 的语义用 cookie 表达最直接。

// devicesPage 展示当前用户的设备。
func (s *Server) devicesPage(w http.ResponseWriter, r *http.Request) {
	s.renderDevices(w, r, true)
}

// renderDevices 渲染设备页。checkStale 控制要不要顺带停用离线设备。
//
// 普通访问传 true：它必须和页面上的「在线」判定用同一个窗口，否则会
// 出现「显示离线却还是启用」这种自相矛盾的样子。
//
// 用户刚点过「启动」时传 false：设备本来就还离线，再查一遍等于立刻把它
// 停回去，用户会看到自己点的按钮毫无作用。
func (s *Server) renderDevices(w http.ResponseWriter, r *http.Request, checkStale bool) {
	if checkStale {
		if n, err := s.devices.DisableStale(r.Context(), store.DeviceOnlineWindow); err != nil {
			s.log.Warn("标记离线设备失败", "err", err)
		} else if n > 0 {
			s.log.Info("已自动停用离线设备", "count", n)
		}
	}

	ctx := r.Context()
	user := userFrom(r)

	list, err := s.devices.ListByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("读取设备失败", "err", err)
		http.Error(w, "读取设备失败", http.StatusInternalServerError)

		return
	}

	// 每台设备带上它的隧道数，删除时要用
	type row struct {
		Device  any
		Tunnels int
	}

	rows := make([]map[string]any, 0, len(list))

	for _, d := range list {
		var ts []*store.Tunnel

		if got, err := s.tunnels.ListByDevice(ctx, user.ID, d.ID); err == nil {
			ts = got
		}

		// 隧道列表也带上：设备页要能直接启停，不必再跳到隧道页去找
		tunnelRows := make([]map[string]any, 0, len(ts))

		for _, t := range ts {
			share := ""

			if n, err := s.nodes.Find(ctx, t.NodeID); err == nil && n != nil {
				share = n.ShareURL(t)
			}

			tunnelRows = append(tunnelRows, map[string]any{
				"Tunnel":    t,
				"TypeLabel": strings.ToUpper(t.Type),
				"ShareURL":  share,
			})
		}

		rows = append(rows, map[string]any{
			"Device":     d,
			"Tunnels":    len(ts),
			"TunnelList": tunnelRows,
			"Online":     d.Online(store.DeviceOnlineWindow),
			"Revoked":    d.RevokedAt != nil,
			"Disabled":   d.Disabled(),
			"LastSeen":   humanAgo(d.LastSeenAt),
			// 排序不能用 LastSeen：那是「不到一分钟」这种相对描述，
			// 按文本排会乱。给它一份原始时间戳。
			"LastSeenRaw": rawTime(d.LastSeenAt),
			// 客户端版本落后于面板时提示更新
			"Outdated": d.AgentVersion != "" && d.AgentVersion != s.version,
		})
	}

	d := s.newPage(w, r, "设备", "devices")
	d["Devices"] = rows
	d["Count"] = len(rows)
	d["Token"] = user.FrpUser
	d["PanelURL"] = s.publicURL(r)
	d["StartCommand"] = popDeviceStartCommand(w, r)

	// 刚生成的命令：生成完直接显示，只显示这一次
	if cmd := r.URL.Query().Get("cmd"); cmd != "" {
		d["AgentCommand"] = cmd
		d["CommandTitle"] = r.URL.Query().Get("title")
		d["CommandHint"] = r.URL.Query().Get("hint")
		d["WindowsCommand"] = s.windowsAgentCommand(r, cmd)
	}

	limit := s.deviceLimit(r)
	d["Limit"] = limit
	d["CanAdd"] = limit < 0 || len(list) < limit

	s.render(w, r, http.StatusOK, "devices", d)
}

// devicePairCreate 生成令牌。
func (s *Server) devicePairCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	// 配对令牌能让任意机器开始接收隧道配置。明文环境下会话可被嗅探，
	// 拿到它就能把用户流量引到自己的机器上，所以直接不给。
	if s.pairLocked(w) {
		return
	}

	ctx := r.Context()
	user := userFrom(r)

	// 从引导页来的请求，处理完要回到引导页继续下一步；
	// 跳去设备页会让人以为引导被中断了
	fromSetup := r.PostFormValue("from") == "setup"
	back := func() {
		if fromSetup {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)

			return
		}

		s.renderAfter(w, r, "/devices")
	}

	count, err := s.devices.CountByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("统计设备失败", "err", err)
		setFlash(w, flashErr, "服务器内部错误")
		back()

		return
	}

	if limit := s.deviceLimit(r); limit >= 0 && count >= limit {
		setFlash(w, flashErr, "设备数量已达上限，先删除不用的设备")
		back()

		return
	}

	name := strings.TrimSpace(r.PostFormValue("name"))

	token, _, err := s.deviceTokens.Create(ctx, user.ID, name)
	if err != nil {
		s.log.Error("生成设备令牌失败", "err", err)
		setFlash(w, flashErr, "生成失败")
		back()

		return
	}

	// 令牌直接跟着跳转走，不需要在页面之间用 cookie 传递：
	// 用户拿到的是完整命令，本来就不该看到令牌本身
	base := s.publicURL(r)
	cmd := "curl -fsSL " + base + "/install-agent.sh | sh -s -- --panel=" + base + " --token=" + token

	// 标题和说明也要传：模板里这两处是变量，不传就渲染成空白，
	// 用户只会看到一段没有上下文的命令
	q := url.Values{}
	q.Set("cmd", cmd)
	q.Set("title", "接下来：在那台机器上执行下面的命令")
	q.Set("hint", "复制整行粘贴执行，不需要改动任何内容。这条命令只显示这一次，10 分钟内有效。")

	if fromSetup {
		q.Set("from", "setup")
	}

	http.Redirect(w, r, "/devices?"+q.Encode(), http.StatusSeeOther)
}

// deviceDelete 删除设备，有隧道绑定时不允许。
func (s *Server) deviceDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	// 设备上还挂着隧道时先解绑再删除。
	//
	// device_id 是 ON DELETE SET NULL，删设备时隧道会变成无主状态；
	// 显式解绑让归属关系明确，也避免链路指向一台已删除的机器。
	if ts, err := s.tunnels.ListByDevice(ctx, user.ID, id); err == nil && len(ts) > 0 {
		if err := s.tunnels.ReleaseDevice(ctx, id); err != nil {
			s.log.Warn("解绑设备上的隧道失败", "err", err)
		} else {
			s.log.Info("删除设备前已解绑隧道", "device_id", id, "tunnels", len(ts))
		}
	}

	// 先确认这台设备属于当前用户，避免越权删别人的
	dev, err := s.devices.Find(ctx, id)
	if err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	// 用户勾了「卸载并删除」：先让那台机器把自己拆掉，再删记录。
	//
	// 顺序不能反：记录一删，设备令牌就失效，指令再也送不过去，
	// 机器上会留下一个连不上任何东西的进程。
	if r.PostFormValue("uninstall") == "1" {
		s.commands.set(id, "uninstall", cmdPending, "", "")

		if !s.publishCommand(id, "uninstall", nil) {
			// 不在线就只删记录：这时候给不了指令，
			// 拦着不让删只会让人没法清理一条碍眼的记录
			s.commands.clear(id)
			s.log.Info("设备离线，只删除记录", "device", dev.Name)
		}
	}

	if err := s.devices.Delete(ctx, id); err != nil {
		s.log.Error("删除设备失败", "err", err)
		setFlash(w, flashErr, "删除失败")
	}

	s.renderAfter(w, r, "/devices")
}

// deviceUpgrade 生成「只更新程序、保留身份」的命令。
//
// 不消耗令牌：升级换个二进制就行，身份本来就在本机。
func (s *Server) deviceUpgrade(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	user := userFrom(r)

	if dev, err := s.devices.Find(r.Context(), id); err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	// 在线设备直接下发指令：它的程序就在那儿，没理由让用户复制命令。
	//
	// 明文环境下不走这条路：下发的指令会让设备替换自身程序，会话被偷
	// 就等于拿到远程执行。改为给离线命令，用户自己到机器上跑。
	dev, _ := s.devices.Find(r.Context(), id)

	if s.insecureLocked() {
		title, hint := s.fallbackHint(dev)

		base := s.publicURL(r)
		cmd := "curl -fsSL " + base + "/install-agent.sh | sh -s -- --panel=" + base + " --upgrade"

		q := url.Values{}
		q.Set("cmd", cmd)
		q.Set("title", title)
		q.Set("hint", "当前面板未启用 HTTPS，升级不再实时下发。"+hint+" 执行这条命令会换成新版本，已绑定的隧道不受影响。")

		http.Redirect(w, r, "/devices?"+q.Encode(), http.StatusSeeOther)

		return
	}

	// 先记为「已下发」，设备回报后再更新。状态显示在设备行里。
	s.commands.set(id, "update", cmdPending, "", s.version)

	// 更新包的内容哈希一并下发。客户端原样比对，只检查「文件够不够大」
	// 挡不住被换掉的整个文件。
	payload := map[string]any{
		"version":      s.version,
		"download_url": s.publicURL(r) + "/dl/" + agentTarget(dev),
	}

	if target := strings.SplitN(agentTarget(dev), "/", 2); len(target) == 2 {
		if sum, err := s.binaries.Sum(r.Context(), target[0], target[1]); err != nil {
			s.log.Warn("计算更新包哈希失败，本次不带校验值", "err", err)
		} else {
			payload["download_sha256"] = sum
		}
	}

	if s.publishCommand(id, "update", payload) {
		s.renderAfter(w, r, "/devices")

		return
	}

	// 事件通道没建立：状态回退，改为给命令
	s.commands.clear(id)

	// 不在线：事件流没建立，只能给命令
	base := s.publicURL(r)
	cmd := "curl -fsSL " + base + "/install-agent.sh | sh -s -- --panel=" + base + " --upgrade"

	title, hint := s.fallbackHint(dev)

	q := url.Values{}
	q.Set("cmd", cmd)
	q.Set("title", title)
	q.Set("hint", hint+" 执行这条命令会换成新版本，已绑定的隧道不受影响。")

	http.Redirect(w, r, "/devices?"+q.Encode(), http.StatusSeeOther)
}

// deviceRebind 生成「换一套身份」的命令。
//
// 需要新令牌：本地身份会被丢弃，用新令牌重新换一套。
func (s *Server) deviceRebind(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	dev, err := s.devices.Find(ctx, id)
	if err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	if s.pairLocked(w) {
		return
	}

	token, _, err := s.deviceTokens.Create(ctx, user.ID, dev.Name)
	if err != nil {
		s.log.Error("生成设备令牌失败", "err", err)
		setFlash(w, flashErr, "生成失败")

		s.renderAfter(w, r, "/devices")

		return
	}

	// 重新绑定是给「设备连不上面板」准备的恢复手段：
	// 本地身份损坏、密钥失效、记录被删都属于这种情况，此时设备必离线。
	// 在线设备不需要它——能连上说明密钥就是好的，换掉只会制造
	// 「旧身份已废、新身份未生效」的中间状态。
	base := s.publicURL(r)
	cmd := "curl -fsSL " + base + "/install-agent.sh | sh -s -- --panel=" + base +
		" --token=" + token + " --rebind"

	title, hint := s.fallbackHint(dev)

	q := url.Values{}
	q.Set("cmd", cmd)
	q.Set("title", title)
	q.Set("hint", hint+" 执行后这台机器会换一个身份重新连上，程序不用重新下载。")

	http.Redirect(w, r, "/devices?"+q.Encode(), http.StatusSeeOther)
}

// deviceRevoke 吊销设备的令牌，设备需要重新绑定。
func (s *Server) deviceRevoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	user := userFrom(r)

	// 同上：确认归属
	if dev, err := s.devices.Find(r.Context(), id); err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	if err := s.devices.Revoke(r.Context(), id); err != nil {
		s.log.Error("吊销设备失败", "err", err)
		setFlash(w, flashErr, "吊销失败")
	}

	// 光把控制台这边的记录标掉不够：设备手里的 frp 令牌还能连上节点，
	// 隧道照常工作。
	//
	// 每台设备有自己的 frp 用户，撤销之后 frps 下次收到它登录时会来
	// 问一句，这边回答「不认」——只影响这一台，同节点其他设备不受影响。
	// 已经建立的那条连接由客户端自己收尾：心跳会连续被拒，它会把隧道
	// 停掉并清掉本地缓存的配置。

	s.renderAfter(w, r, "/devices")
}

// deviceLimit 返回当前用户的设备上限，-1 表示不限。
func (s *Server) deviceLimit(r *http.Request) int {
	user := userFrom(r)
	if user == nil {
		return 0
	}

	q, err := s.groups.Quota(r.Context(), user.GroupName)
	if err != nil {
		return 0
	}

	return q.DeviceLimit
}

// agentTarget 由设备上报的平台推出下载路径的 {os}/{arch}。
//
// 设备在注册时上报的是 "linux/amd64" 这种形式；缺信息时按 linux/amd64 兜底，
// 面板分发的默认产物就是这个。
func agentTarget(dev *store.Device) string {
	if dev == nil || dev.Platform == "" {
		return "linux/amd64"
	}

	parts := strings.SplitN(dev.Platform, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "linux/amd64"
	}

	return parts[0] + "/" + parts[1]
}

// deviceUninstall 卸载这台设备上的客户端。
//
// 在线直接下发——它自己就是那把要拆的工具，没必要让用户再复制命令；
// 离线就只能给命令，而且这时候命令要短：不带面板地址的那种。
func (s *Server) deviceUninstall(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	user := userFrom(r)

	dev, err := s.devices.Find(r.Context(), id)
	if err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)
		return
	}

	if s.insecureLocked() {
		base := s.publicURL(r)

		cmd := "curl -fsSL " + base + "/uninstall-agent.sh | sh"
		if dev.Platform != "" && strings.HasPrefix(dev.Platform, "windows") {
			cmd = `$env:LDFRP_UNINSTALL="1"; irm ` + base + `/uninstall-agent.ps1 | iex`
		}

		title, hint := s.fallbackHint(dev)

		q := url.Values{}
		q.Set("cmd", cmd)
		q.Set("title", title)
		q.Set("hint", "当前面板未启用 HTTPS，卸载不再实时下发。"+hint+" 执行后会停掉服务、删掉程序和数据目录。")

		http.Redirect(w, r, "/devices?"+q.Encode(), http.StatusSeeOther)

		return
	}

	s.commands.set(id, "uninstall", cmdPending, "", "")

	if s.publishCommand(id, "uninstall", nil) {
		s.renderAfter(w, r, "/devices")

		return
	}

	// 离线：回退状态，给出命令
	s.commands.clear(id)

	base := s.publicURL(r)

	cmd := "curl -fsSL " + base + "/uninstall-agent.sh | sh"
	if dev.Platform != "" && strings.HasPrefix(dev.Platform, "windows") {
		cmd = `$env:LDFRP_UNINSTALL="1"; irm ` + base + `/uninstall-agent.ps1 | iex`
	}

	title, hint := s.fallbackHint(dev)

	q := url.Values{}
	q.Set("cmd", cmd)
	q.Set("title", title)
	q.Set("hint", hint+" 执行后会停掉服务、删掉程序和数据目录。")

	http.Redirect(w, r, "/devices?"+q.Encode(), http.StatusSeeOther)
}

// fallbackHint 说明为什么没能直接下发指令。
//
// 「在线」有两个意思：心跳还在（设备活着），控制通道通着（能立刻指挥）。
// 只说「设备当前不在线」会和页面上那行「在线」自相矛盾——用户看到的
// 是这个矛盾，而不是真正的原因。
func (s *Server) fallbackHint(dev *store.Device) (title, hint string) {
	if dev.Online(store.DeviceOnlineWindow) {
		return "控制通道没有建立",
			"这台设备最近还有联系，但下发指令用的连接没接上（通常是在重连）。稍等几秒再点一次，或者直接在那台机器上执行下面的命令。"
	}

	return "设备当前不在线，需要在那台机器上执行",
		"设备连不上面板，无法直接下发指令。"
}

// deviceToggle 停用或恢复一台设备。
//
// 停用不是撤销：身份和配置都留着，心跳会告诉客户端把 frpc 停下来，
// 恢复之后继续用，不需要重新绑定。
func (s *Server) deviceToggle(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	user := userFrom(r)

	dev, err := s.devices.Find(r.Context(), id)
	if err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	disabled := dev.DisabledAt == nil

	if err := s.devices.SetDisabled(r.Context(), id, disabled); err != nil {
		s.log.Error("停用设备失败", "err", err)
		setFlash(w, flashErr, "操作失败")

		s.renderAfter(w, r, "/devices")

		return
	}

	if disabled {
		setFlash(w, flashOK, "已停用，客户端会断开")
		s.renderAfter(w, r, "/devices")

		return
	}

	// 恢复（启用）。设备在线时它下一次心跳就会照常跑隧道；
	// 离线时改标记只是让它下次上线时愿意跑——但没有人去启动它，
	// 所以给一条命令让人在设备上执行。
	if !dev.Online(store.DeviceOnlineWindow) {
		setDeviceStartCommand(w, agentStartCommand(dev.Platform, s.publicURL(r)))
		setFlash(w, flashOK, "已恢复。设备当前不在线，用下面的命令把它启动起来")

		// 不走 renderAfter：那会重新触发离线检查，把刚恢复的又停回去
		carryFlashCookies(w, r)
		s.renderDevices(w, r, false)

		return
	}

	setFlash(w, flashOK, "已恢复")
	s.renderAfter(w, r, "/devices")
}
