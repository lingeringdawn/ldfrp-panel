package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/hub"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

var (
	tunnelNamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)
	domainPattern     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
)

// tunnelsPage 展示当前用户的隧道与创建表单。
// typeLabels 把隧道类型枚举转成界面上显示的写法。
//
// 直接拼 "tcp,udp,http" 是给机器看的，摆在下拉框旁边
// 只会让人猜这是不是某种要填的配置值。
// backPath 决定操作完成后回哪一页。
//
// 同一条隧道在用户侧和管理侧都能操作，表单带 back 说明是从哪边点进来的。
// 只认白名单里的值：这是直接跳转目标，不能让请求随便指定去哪。
func backPath(r *http.Request) string {
	switch r.PostFormValue("back") {
	case "/admin/tunnels":
		return "/admin/tunnels"
	default:
		return "/tunnels"
	}
}

func typeLabels(types []string) string {
	names := make([]string, 0, len(types))

	for _, t := range types {
		switch t {
		case "tcp":
			names = append(names, "TCP")
		case "udp":
			names = append(names, "UDP")
		case "http":
			names = append(names, "HTTP")
		case "https":
			names = append(names, "HTTPS")
		default:
			names = append(names, strings.ToUpper(t))
		}
	}

	return "支持 " + strings.Join(names, " / ")
}
func (s *Server) tunnelsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := userFrom(r)

	list, err := s.tunnels.ListByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("读取隧道失败", "err", err)
		http.Error(w, "读取隧道失败", http.StatusInternalServerError)

		return
	}

	nodes, err := s.nodes.ListVisible(ctx, s.groups.LevelOf(ctx, user.GroupName))
	if err != nil {
		s.log.Error("读取节点失败", "err", err)
	}

	nodeByID := map[int64]*store.Node{}
	nodeRows := make([]map[string]any, 0, len(nodes))

	for _, n := range nodes {
		nodeByID[n.ID] = n
		nodeRows = append(nodeRows, map[string]any{
			"ID":    n.ID,
			"Name":  n.Name,
			"Types": typeLabels(n.Types()),
			// TypeList 是给脚本用的原始值，不能拿 Types 那个：它是
			// 「TCP、UDP」这种给人看的，拆开还得再处理一遍分隔符。
			"TypeList": strings.Join(n.Types(), ","),
			"Suffix":   store.NormalizeDomain(n.DomainSuffix),
			"HTTP":     n.VhostHTTPPort > 0,
			"HTTPS":    n.VhostHTTPSPort > 0,
		})
	}

	devices, err := s.devices.ListByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("读取设备失败", "err", err)
	}

	deviceRows := make([]map[string]any, 0, len(devices))

	for _, d := range devices {
		deviceRows = append(deviceRows, map[string]any{
			"ID":     d.ID,
			"Name":   d.Name,
			"Online": d.Online(90),
		})
	}

	rows := make([]map[string]any, 0, len(list))

	for _, t := range list {
		var share string

		if n, ok := nodeByID[t.NodeID]; ok {
			share = n.ShareURL(t)
		}

		deviceName := ""
		deviceOnline := false

		if t.DeviceID != nil {
			for _, d := range devices {
				if d.ID == *t.DeviceID {
					deviceName = d.Name
					deviceOnline = d.Online(90)
				}
			}
		}

		rows = append(rows, map[string]any{
			"Tunnel":       t,
			"ShareURL":     share,
			"DeviceName":   deviceName,
			"DeviceOnline": deviceOnline,
			"TypeLabel":    strings.ToUpper(t.Type),
			"Bound":        t.Bound(),
			"Enabled":      t.Enabled,
			// 模板里不能比较 *int64 和 int64，转成 0 表示未绑定
			"BoundDevice": boundDeviceID(t),
		})
	}

	d := s.newPage(w, r, "隧道", "tunnels")
	d["Tunnels"] = rows
	d["Nodes"] = nodeRows
	d["Devices"] = deviceRows
	d["Count"] = len(list)
	d["Limit"] = user.TunnelLimit
	d["CanCreate"] = user.CanCreateTunnel(len(list))
	// 页面提示用：把各节点的后缀带上，让用户知道哪个节点用哪个域名
	suffixByNode := map[int64]string{}

	for _, n := range nodes {
		suffixByNode[n.ID] = store.NormalizeDomain(n.DomainSuffix)
	}

	d["SuffixByNode"] = suffixByNode
	d["DomainSuffix"] = s.settings.Get("tunnel.domain_suffix")

	// 只要有一台节点配了后缀，HTTP/HTTPS 隧道就有地方可去
	hasSuffix := false

	for _, n := range nodes {
		if store.NormalizeDomain(n.DomainSuffix) != "" {
			hasSuffix = true

			break
		}
	}

	d["HasAnySuffix"] = hasSuffix
	d["Approved"] = user.Active()

	d["HasDevice"] = len(devices) > 0

	s.render(w, r, http.StatusOK, "tunnels", d)
}

// tunnelCreate 新建隧道。
func (s *Server) tunnelCreate(w http.ResponseWriter, r *http.Request) {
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

	fail := func(msg string) {
		setFlash(w, flashErr, msg)
		s.renderAfter(w, r, "/tunnels")
	}

	if !user.Active() {
		fail("账号尚未放行，暂时不能创建隧道")

		return
	}

	// 超额后连新隧道都不让建：已有的会被心跳停掉，
	// 再允许新建只会让人以为「超额了还能用」
	if user.OverTraffic() {
		fail(fmt.Sprintf("本月流量已超额（%d / %d MB），下月自动恢复",
			user.TrafficUsedMB, user.TrafficLimitMB))

		return
	}

	count, err := s.tunnels.CountByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("统计隧道失败", "err", err)
		fail("服务器内部错误")

		return
	}

	if !user.CanCreateTunnel(count) {
		fail(fmt.Sprintf("隧道数量已达上限（%d 条）", user.TunnelLimit))

		return
	}

	typ := strings.TrimSpace(r.PostFormValue("type"))

	nodeID, _ := strconv.ParseInt(r.PostFormValue("node_id"), 10, 64)

	node, err := s.nodes.Find(ctx, nodeID)
	if err != nil || !node.Enabled {
		fail("所选节点不可用")

		return
	}

	if !node.Supports(typ) {
		fail(fmt.Sprintf("该节点不支持 %s 隧道", strings.ToUpper(typ)))

		return
	}

	if s.groups.LevelOf(ctx, user.GroupName) > node.MaxLevel {
		fail("你的用户组不能使用该节点")

		return
	}

	name := strings.TrimSpace(r.PostFormValue("name"))

	if !tunnelNamePattern.MatchString(name) {
		fail("隧道名称需为 3–32 位字母、数字或下划线")

		return
	}

	taken, err := s.tunnels.NameTaken(ctx, user.ID, name, 0)
	if err != nil {
		s.log.Error("检查隧道名失败", "err", err)
		fail("服务器内部错误")

		return
	}

	if taken {
		fail("已存在同名隧道")

		return
	}

	localPort := atoiOr(r.PostFormValue("local_port"), 0)
	if localPort < 1 || localPort > 65535 {
		fail("本地端口必须在 1–65535 之间")

		return
	}

	localIP := strings.TrimSpace(r.PostFormValue("local_ip"))
	if localIP == "" {
		localIP = "127.0.0.1"
	}

	tunnel := &store.Tunnel{
		UserID:         user.ID,
		NodeID:         node.ID,
		Name:           name,
		Type:           typ,
		LocalIP:        localIP,
		LocalPort:      localPort,
		UseEncryption:  r.PostFormValue("use_encryption") == "1",
		UseCompression: r.PostFormValue("use_compression") == "1",
		Enabled:        true,
	}

	// 绑定设备
	//
	// 选中的设备不存在或者不属于自己时必须报错：静默丢掉的话，隧道会
	// 建出来但绑不上设备，访问不通，而界面上看不出哪里不对。
	if v := strings.TrimSpace(r.PostFormValue("device_id")); v != "" && v != "0" {
		deviceID, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			fail("设备参数不正确")

			return
		}

		dev, derr := s.devices.Find(ctx, deviceID)
		if derr != nil || dev == nil || dev.UserID != user.ID {
			fail("找不到这台设备，或者它不属于你")

			return
		}

		tunnel.DeviceID = &deviceID
	}

	// 需要一个挂起的隧道对象来做域名与端口校验
	if err := s.assignEndpoint(ctx, r, user, node, tunnel); err != nil {
		fail(err.Error())

		return
	}

	if _, err := s.tunnels.Create(ctx, tunnel); err != nil {
		s.log.Error("创建隧道失败", "err", err)
		fail("创建失败，域名或端口可能已被占用")

		return
	}

	// 通知设备重新拉配置
	s.notifyDevice(tunnel.DeviceID)
	s.notifyLocalNode()

	setFlash(w, flashOK, "隧道已创建")
	s.renderAfter(w, r, "/tunnels")
}

// tunnelDelete 删除隧道。
func (s *Server) tunnelDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	tunnel, err := s.tunnels.Find(ctx, id)
	// 管理员可以删任何人的隧道（管理面板的隧道页走这条路径），
	// 普通用户只能删自己的。err != nil 时 tunnel 是 nil，保持短路求值。
	if err != nil || (tunnel.UserID != user.ID && !s.groups.IsAdmin(ctx, user.GroupName)) {
		http.NotFound(w, r)
		return
	}

	back := backPath(r)

	if err := s.tunnels.Delete(ctx, id); err != nil {
		s.log.Error("删除隧道失败", "err", err)
		setFlash(w, flashErr, "删除失败")

		s.renderAfter(w, r, back)

		return
	}

	s.notifyDevice(tunnel.DeviceID)
	s.notifyLocalNode()

	setFlash(w, flashOK, "隧道已删除")
	s.renderAfter(w, r, back)
}

// tunnelBind 把隧道绑定到某台设备，或解绑。
func (s *Server) tunnelBind(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	tunnel, err := s.tunnels.Find(ctx, id)
	if err != nil || tunnel.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	var target *int64

	if v := strings.TrimSpace(r.PostFormValue("device_id")); v != "" && v != "0" {
		deviceID, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			http.NotFound(w, r)

			return
		}

		dev, derr := s.devices.Find(ctx, deviceID)
		if derr != nil || dev.UserID != user.ID {
			setFlash(w, flashErr, "设备不存在")
			s.renderAfter(w, r, "/tunnels")

			return
		}

		target = &deviceID
	}

	// 一条隧道只能在一台设备上运行，换绑时旧设备也要通知
	old := tunnel.DeviceID

	if err := s.tunnels.Bind(ctx, id, target); err != nil {
		s.log.Error("绑定隧道失败", "err", err)
		setFlash(w, flashErr, "绑定失败")

		s.renderAfter(w, r, "/tunnels")

		return
	}

	s.notifyDevice(old)
	s.notifyDevice(target)
	s.notifyLocalNode()

	msg := "已解绑"
	if target != nil {
		msg = "已绑定到设备"
	}

	setFlash(w, flashOK, msg)
	s.renderAfter(w, r, "/tunnels")
}

// assignEndpoint 为隧道分配远端端口或域名。
//
// 规则：
//   - tcp/udp 必须有远端端口，留空则从节点端口池里挑一个空闲的
//   - http/https 必须有域名，留空则按后缀自动生成
func (s *Server) assignEndpoint(ctx context.Context, r *http.Request, user *store.User, node *store.Node, t *store.Tunnel) error {
	if store.NeedsRemotePort(t.Type) {
		raw := strings.TrimSpace(r.PostFormValue("remote_port"))
		port := atoiOr(raw, 0)

		if port == 0 {
			auto, err := s.pickFreePort(ctx, node)
			if err != nil {
				return err
			}

			port = auto
		}

		if port < 1 || port > 65535 {
			return errText("远程端口必须在 1–65535 之间")
		}

		if !portInRanges(port, node.AllowPorts) {
			return errText(fmt.Sprintf("该节点的可用端口范围是 %s", node.AllowPorts))
		}

		taken, err := s.tunnels.PortTaken(ctx, node.ID, port, 0)
		if err != nil {
			return errText("检查端口占用失败")
		}

		if taken {
			return errText("该远程端口已被其他隧道占用")
		}

		t.RemotePort = &port

		return nil
	}

	if !store.NeedsDomain(t.Type) {
		return nil
	}

	domain := store.NormalizeDomain(r.PostFormValue("domain"))

	// 后缀跟着节点走：每台节点可以有自己的一套域名。
	// 用全局设置会串台——域名解析在 DNS 层，它不知道隧道建在哪台机器上。
	suffix := store.NormalizeDomain(node.DomainSuffix)

	if domain == "" {
		if suffix == "" {
			return errText("填写域名（管理员可在设置里配置自动分配后缀）")
		}

		generated, err := s.generateDomain(ctx, node, suffix)
		if err != nil {
			return err
		}

		domain = generated
	}

	if !domainPattern.MatchString(domain) {
		return errText("域名格式不正确")
	}

	if len(domain) > 191 {
		return errText("域名过长")
	}

	if suffix != "" && !strings.HasSuffix(domain, "."+suffix) {
		return errText(fmt.Sprintf("域名必须以 .%s 结尾", suffix))
	}

	taken, err := s.tunnels.DomainTaken(ctx, node.ID, domain, 0)
	if err != nil {
		return errText("检查域名占用失败")
	}

	if taken {
		return errText("该域名已被其他隧道占用")
	}

	t.Domain = &domain

	// 只有 http 支持路径路由与 Host 重写
	if store.SupportsLocations(t.Type) {
		if v := strings.TrimSpace(r.PostFormValue("locations")); v != "" {
			if len(v) > 255 {
				return errText("URL 路由不能超过 255 个字符")
			}

			t.Locations = &v
		}
	}

	if store.SupportsHostHeader(t.Type) {
		if v := strings.TrimSpace(r.PostFormValue("host_header")); v != "" {
			if len(v) > 191 {
				return errText("Host 重写不能超过 191 个字符")
			}

			t.HostHeader = &v
		}
	}

	return nil
}

// pickFreePort 在节点允许的端口范围里挑一个空闲端口。
func (s *Server) pickFreePort(ctx context.Context, node *store.Node) (int, error) {
	used, err := s.tunnels.UsedPorts(ctx, node.ID)
	if err != nil {
		return 0, errText("读取已用端口失败")
	}

	ranges := parseRanges(node.AllowPorts)

	for _, rg := range ranges {
		for p := rg[0]; p <= rg[1]; p++ {
			if !used[p] {
				return p, nil
			}
		}
	}

	return 0, errText("该节点没有空闲端口了")
}

// generateDomain 自动生成一个未被占用的子域名。
func (s *Server) generateDomain(ctx context.Context, node *store.Node, suffix string) (string, error) {
	n := node.SubdomainLength
	if n == 0 {
		n = 6
	}

	if n < 4 {
		n = 4
	}

	if n > 32 {
		n = 32
	}

	for attempt := 0; attempt < 8; attempt++ {
		// 必须补点号：suffix 是 "frp.example.com"，直接拼会得到
		// "abc123frp.example.com"，后面按 "."+suffix 校验必然失败
		candidate := randomString(n/2) + "." + suffix
		candidate = strings.ToLower(strings.ReplaceAll(candidate, "_", ""))

		if len(candidate) > 191 {
			continue
		}

		taken, err := s.tunnels.DomainTaken(ctx, node.ID, candidate, 0)
		if err != nil {
			return "", errText("检查域名占用失败")
		}

		if !taken {
			return candidate, nil
		}
	}

	return "", errText("自动分配域名失败，请手动填写")
}

// notifyLocalNode 让本机节点立即应用新配置。
//
// 独立节点靠心跳的 30 秒周期感知变化；本机节点没必要等那么久，
// 隧道一建好就该能用。
func (s *Server) notifyLocalNode() {
	if !s.LocalRunning() {
		return
	}

	go s.ReloadLocal(context.Background(), s.log)
}

// notifyNode 让某个节点尽快应用最新配置。
//
// 节点靠心跳周期感知变化，但换了令牌这种事不能等——本机节点直接
// 重载，远端节点下一次心跳就会拿到新配置。
func (s *Server) notifyNode(nodeID int64) {
	s.local.mu.Lock()
	isLocal := s.local.node != nil && s.local.node.ID == nodeID
	s.local.mu.Unlock()

	if isLocal {
		s.notifyLocalNode()
	}
}

// notifyDevice 通知某台设备配置有变化，让它重新拉取。
func (s *Server) notifyDevice(deviceID *int64) {
	if deviceID == nil || s.hub == nil {
		return
	}

	if !s.hub.Online(*deviceID) {
		// 设备不在线：下次心跳时会比对配置版本，不需要额外处理
		return
	}

	if ev, err := newRefreshEvent(); err == nil {
		s.hub.Publish(*deviceID, ev)
	}
}

// ---- 端口范围工具 ----

// parseRanges 把 "30000-39999,40001" 解析成 [起,止] 列表。
func parseRanges(spec string) [][2]int {
	var out [][2]int

	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)

		if part == "" {
			continue
		}

		if lo, hi, ok := strings.Cut(part, "-"); ok {
			start, err1 := strconv.Atoi(strings.TrimSpace(lo))
			end, err2 := strconv.Atoi(strings.TrimSpace(hi))

			if err1 == nil && err2 == nil && start >= 1 && end <= 65535 && start <= end {
				out = append(out, [2]int{start, end})
			}

			continue
		}

		if single, err := strconv.Atoi(part); err == nil && single >= 1 && single <= 65535 {
			out = append(out, [2]int{single, single})
		}
	}

	return out
}

// portInRanges 判断端口是否落在允许范围内。
func portInRanges(port int, spec string) bool {
	for _, rg := range parseRanges(spec) {
		if port >= rg[0] && port <= rg[1] {
			return true
		}
	}

	return false
}

// newRefreshEvent 生成一条「配置已变更」事件。
func newRefreshEvent() (hub.Event, error) {
	return hub.NewEvent(hub.TypeRefresh, map[string]any{"reason": "tunnel-changed"})
}

// tunnelToggle 启用或停用一条隧道。
//
// 停用不等于删除：端口和域名留着，只是不再下发给设备。
// 用户想临时关掉一个服务、又不想丢掉配置时用它。
func (s *Server) tunnelToggle(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	back := backPath(r)
	ctx := r.Context()
	user := userFrom(r)

	tunnel, err := s.tunnels.Find(ctx, id)
	if err != nil || tunnel.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	// 启停用归管理员。对使用者来说隧道能不能跑，取决于它绑定的设备
	// 有没有在运行；隧道的 enabled 只是管理员临时下掉一条配置用的开关。
	if !s.groups.IsAdmin(ctx, user.GroupName) {
		setFlash(w, flashErr, "隧道启停由管理员负责，需要停止请在设备页停用")
		s.renderAfter(w, r, back)

		return
	}
	want := !tunnel.Enabled

	if err := s.tunnels.SetEnabled(ctx, id, want); err != nil {
		s.log.Error("切换隧道状态失败", "err", err)
		setFlash(w, flashErr, "操作失败")

		s.renderAfter(w, r, back)

		return
	}

	// 设备要立刻按新配置重建代理，不能等下一次心跳
	s.notifyDevice(tunnel.DeviceID)
	s.notifyLocalNode()

	if want {
		setFlash(w, flashOK, "已启用 "+tunnel.Name)
	} else {
		setFlash(w, flashOK, "已停用 "+tunnel.Name)
	}

	s.renderAfter(w, r, "/tunnels")
}

// boundDeviceID 把可能为空的归属设备转成 0 或它的 ID。
//
// 模板的 eq 要求两边类型一致，而 DeviceID 是 *int64；
// 直接比较会得到 "incompatible types for comparison"。
func boundDeviceID(t *store.Tunnel) int64 {
	if t.DeviceID == nil {
		return 0
	}

	return *t.DeviceID
}
