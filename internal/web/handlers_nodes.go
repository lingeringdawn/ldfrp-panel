package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/node"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// nodesPage 展示节点列表与添加表单。
func (s *Server) nodesPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	list, err := s.nodes.List(ctx)
	if err != nil {
		s.log.Error("读取节点失败", "err", err)
		http.Error(w, "读取节点失败", http.StatusInternalServerError)

		return
	}

	rows := make([]map[string]any, 0, len(list))

	for _, n := range list {
		count, _ := s.tunnels.CountByNode(ctx, n.ID)

		rows = append(rows, map[string]any{
			"Node":      n,
			"Online":    n.Online(),
			"Synced":    n.Synced(),
			"Tunnels":   count,
			"Types":     strings.Join(n.Types(), ", "),
			"Address":   n.Address(),
			"Heartbeat": humanAgo(n.HeartbeatAt),
			"Cert":      s.nodeCertView(n),
		})
	}

	d := s.newPage(w, r, "节点", "nodes")
	d["LocalEnabled"] = s.LocalEnabled()
	d["LocalRunning"] = s.LocalRunning()
	d["NodeEmptyHint"] = s.nodeEmptyHint()
	d["NextNodeName"] = s.nextNodeName(ctx)

	d["Nodes"] = rows
	d["Count"] = len(list)

	// 证书操作之后不跳转，直接重新渲染这一页；展开哪一台从表单里带过来
	d["ExpandID"] = expandID(r)

	// 刚生成的部署命令只在生成的那一次显示
	d["DeployCommand"] = popDeployCommand(w, r)
	d["RebindCommand"] = popRebindCommand(w, r)
	d["PanelURL"] = s.publicURL(r)

	for k, v := range s.installPageData(r) {
		d[k] = v
	}

	s.render(w, r, http.StatusOK, "nodes", d)
}

// nodeTokenCreate 生成部署令牌并回到列表页。
//
// 令牌明文只在这一次响应里出现，之后库里只剩哈希，
// 所以页面上要提示「关掉就再也看不到了」。
func (s *Server) nodeTokenCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	user := userFrom(r)
	name := strings.TrimSpace(r.PostFormValue("name"))

	if name == "" {
		name = s.nextNodeName(r.Context())
	}

	token, _, err := s.deployTokens.Create(r.Context(), name, user.ID)
	if err != nil {
		s.log.Error("生成部署令牌失败", "err", err)
		setFlash(w, flashErr, "生成失败")

		s.renderAfter(w, r, "/admin/nodes")

		return
	}

	form := nodeDeployForm{
		Name:           name,
		Arch:           strings.TrimSpace(r.PostFormValue("arch")),
		BindPort:       strings.TrimSpace(r.PostFormValue("bind_port")),
		VhostHTTPPort:  strings.TrimSpace(r.PostFormValue("vhost_http_port")),
		EntryHTTPPort:  strings.TrimSpace(r.PostFormValue("entry_http_port")),
		EntryHTTPSPort: strings.TrimSpace(r.PostFormValue("entry_https_port")),
		AllowPorts:     strings.TrimSpace(r.PostFormValue("allow_ports")),
	}

	// 校验架构取值，避免拼出脚本不认识的参数
	if !validArchChoice(form.Arch) {
		form.Arch = ""
	}

	command := buildDeployCommand(s.publicURL(r), token, form)
	setDeployCommand(w, command)

	s.renderAfter(w, r, "/admin/nodes")
}

// nodeUpdate 修改节点参数并让节点重新拉配置。
func (s *Server) nodeUpdate(w http.ResponseWriter, r *http.Request) {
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

	n, err := s.nodes.Find(ctx, id)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	before := *n

	// 节点名只用于显示（日志、自检提示、隧道列表），没有唯一约束，
	// 也不参与关联查询，所以可以随便改。但要洗掉控制字符——名字会被
	// 拼进 systemd 的 unit 文件，换行能往里面插指令。
	if v := store.CleanNodeName(r.PostFormValue("name")); v != "" {
		n.Name = v
	}

	bindPort := atoiOr(r.PostFormValue("bind_port"), n.BindPort)
	if bindPort < 1 || bindPort > 65535 {
		setFlash(w, flashErr, "bindPort 必须在 1–65535 之间")
		s.renderAfter(w, r, "/admin/nodes")

		return
	}

	n.BindPort = bindPort
	n.VhostHTTPPort = clampPort(atoiOr(r.PostFormValue("vhost_http_port"), n.VhostHTTPPort))
	n.VhostHTTPSPort = clampPort(atoiOr(r.PostFormValue("vhost_https_port"), n.VhostHTTPSPort))

	if v := strings.TrimSpace(r.PostFormValue("allow_ports")); v != "" {
		n.AllowPorts = v
	}

	if v := strings.TrimSpace(r.PostFormValue("public_ip")); v != "" {
		n.PublicIP = v
	}

	// 域名后缀跟着节点走：填了就更新，留空表示清掉（这台节点只跑 TCP/UDP）
	if _, ok := r.PostForm["domain_suffix"]; ok {
		n.DomainSuffix = store.NormalizeDomain(r.PostFormValue("domain_suffix"))
	}

	if _, ok := r.PostForm["subdomain_length"]; ok {
		n.SubdomainLength = atoiOr(r.PostFormValue("subdomain_length"), n.SubdomainLength)
	}

	// Update 会把 config_version 加一，节点下次心跳就会拿到新配置
	if err := s.nodes.Update(ctx, n); err != nil {
		s.log.Error("更新节点失败", "err", err)
		setFlash(w, flashErr, "保存失败")

		s.renderAfter(w, r, "/admin/nodes")

		return
	}

	// 本机节点没有心跳那条链路，改完就地重新应用
	if n.IsLocal {
		s.notifyLocalNode()

		if bindPort != before.BindPort {
			setFlash(w, flashOK, fmt.Sprintf("已保存并应用。客户端连接端口改成 %d 了，记得在云防火墙放行它", bindPort))
		} else {
			setFlash(w, flashOK, "已保存并应用")
		}

		s.renderAfter(w, r, "/admin/nodes")

		return
	}

	setFlash(w, flashOK, "已保存，节点将在下次心跳时应用")
	s.renderAfter(w, r, "/admin/nodes")
}

// nodeToggle 启用或停用节点。
func (s *Server) nodeToggle(w http.ResponseWriter, r *http.Request) {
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

	n, err := s.nodes.Find(ctx, id)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	n.Enabled = !n.Enabled

	if err := s.nodes.Update(ctx, n); err != nil {
		s.log.Error("切换节点状态失败", "err", err)
		setFlash(w, flashErr, "操作失败")
	} else if n.Enabled {
		setFlash(w, flashOK, "节点已启用")
	} else {
		setFlash(w, flashOK, "节点已停用")
	}

	s.renderAfter(w, r, "/admin/nodes")
}

// nodeDelete 删除节点。
func (s *Server) nodeDelete(w http.ResponseWriter, r *http.Request) {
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

	count, err := s.tunnels.CountByNode(ctx, id)
	if err == nil && count > 0 {
		setFlash(w, flashErr, fmt.Sprintf("该节点上还有 %d 条隧道，需先删除隧道", count))
		s.renderAfter(w, r, "/admin/nodes")

		return
	}

	if err := s.nodes.Delete(ctx, id); err != nil {
		s.log.Error("删除节点失败", "err", err)
		setFlash(w, flashErr, "删除失败")
	} else {
		setFlash(w, flashOK, "节点已删除")
	}

	s.renderAfter(w, r, "/admin/nodes")
}

// specOf 把节点记录转成下发给节点的配置。
func specOf(n *store.Node, version int) *node.Spec {
	return &node.Spec{
		Version:        version,
		BindAddr:       "0.0.0.0",
		BindPort:       n.BindPort,
		VhostHTTPPort:  n.VhostHTTPPort,
		VhostHTTPSPort: n.VhostHTTPSPort,
		AllowPorts:     n.AllowPorts,
		FrpToken:       n.FrpToken,
		EntryHTTPPort:  n.EntryHTTPPort,
		EntryHTTPSPort: n.EntryHTTPSPort,
	}
}

// humanAgo 把心跳时间转成「多久之前」。
func humanAgo(v *string) string {
	if v == nil || *v == "" {
		return "从未"
	}

	t, err := store.ParseTime(*v)
	if err != nil {
		return "未知"
	}

	return humanDuration(time.Since(t))
}

// rawTime 取出可直接用来排序的时间字符串。
//
// 表头排序默认拿单元格的文本比，而「不到一分钟」「3 分钟前」这类
// 相对描述按文本排是乱的。这类列让模板带上 data-sort，值是原始时间，
// 格式统一（2006-01-02 15:04:05），字典序即时间序。
func rawTime(v *string) string {
	if v == nil {
		return ""
	}

	return *v
}

// validArchChoice 检查架构是否是允许的取值（空表示自动检测）。
func validArchChoice(v string) bool {
	switch v {
	case "", "amd64", "arm64", "arm":
		return true
	}

	return false
}

// atoiOr 解析整数，失败时返回默认值。
func atoiOr(v string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}

	return n
}

// clampPort 把端口限制在合法范围，0 表示不启用。
func clampPort(v int) int {
	if v <= 0 {
		return 0
	}

	if v > 65535 {
		return 65535
	}

	return v
}

// publicURL 推断控制台对外的访问地址，用于拼部署命令。
func (s *Server) publicURL(r *http.Request) string {
	if s.cfg.Domain != "" {
		scheme := "http"
		if s.TLSEnabled() {
			scheme = "https"
		}

		// 监听在非标准端口上时要把端口带上：只写域名的话，节点和
		// 设备会去连 443，而那是隧道入口，跟面板不是一回事。
		return scheme + "://" + s.cfg.Domain + portSuffix(s.cfg.Listen)
	}

	scheme := "http"
	if s.TLSEnabled() {
		scheme = "https"
	}

	host := r.Host
	if host == "" {
		host = s.cfg.Listen
	}

	return scheme + "://" + host
}

// nodeCertView 汇总一台节点的隧道证书状态，供节点页展示。
func (s *Server) nodeCertView(n *store.Node) map[string]any {
	suffix := store.NormalizeDomain(n.DomainSuffix)

	v := map[string]any{
		"Suffix":  suffix,
		"HasCert": false,
		"Email":   s.settings.Get("tunnel.acme_email"),
	}

	if suffix == "" || s.tunnelCerts == nil {
		return v
	}

	st := s.tunnelCerts.Status(suffix)

	v["HasCert"] = st.HasCert
	v["Source"] = string(st.Source)
	v["Expiring"] = st.Expiring()
	v["Expired"] = st.Expired()
	v["DaysLeft"] = st.DaysLeft

	if st.HasCert {
		v["NotAfter"] = st.NotAfter.Format("2006-01-02")
	}

	if p := s.tunnelCerts.PendingACME(suffix); p != nil {
		v["Pending"] = map[string]any{
			"RecordName":  p.RecordName,
			"RecordShort": p.RecordShort,
			"Values":      strings.Split(p.Value, "\n"),
		}
	}

	return v
}

// portSuffix 从监听地址里取出 :端口，标准端口（80 / 443）省掉。
func portSuffix(addr string) string {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return ""
	}

	port := addr[i:]
	if port == ":80" || port == ":443" {
		return ""
	}

	return port
}

// expandID 取出当前应该展开的节点。
//
// 证书操作提交之后直接重渲染页面，不跳转——跳回列表顶部会让人以为操作
// 没生效，而且刚展开的那一行又收起来了。展开哪台跟着表单走。
func expandID(r *http.Request) int64 {
	raw := r.URL.Query().Get("expand")

	if raw == "" {
		_ = r.ParseForm()
		raw = r.PostFormValue("expand")
	}

	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}

	return id
}
