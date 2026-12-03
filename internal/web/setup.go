package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 首次使用引导。
//
// 这里把「必须做完才能用」和「想要某个功能才需要配」分开：
//
//	管理员（部署的人）
//	  必做   有节点，否则面板没有任何穿透能力
//	  可选   隧道域名、根证书、创建用户
//
//	普通用户（用隧道的人）
//	  必做   绑定一台设备，否则隧道没有落点
//	  可选   建隧道、装客户端
//
// 两类人的操作完全不同，所以用同一个入口按角色渲染，而不是
// 把一堆步骤塞进同一个清单里让人自己挑。

// setupStep 是引导页里的一步。
type setupStep struct {
	// Num 是显示用的序号
	Num int
	// Title 一句话说清这步做什么
	Title string
	// Why 是「为什么必须有这一步」，不要写成功能描述
	Why string
	// Done 表示已完成
	Done bool
	// Current 表示这是当前应该做的一步
	Current bool
}

// optionalItem 是可选完善的项。
type optionalItem struct {
	Title  string
	Detail string
	Link   string
	Action string
	// Done 为真时显示为已完成，但仍保留入口
	Done bool
}

// setupView 是渲染引导页需要的全部数据。
type setupView struct {
	Role     string // admin / user
	Steps    []setupStep
	Optional []optionalItem
	// AllDone 为真时展示「可以开始用了」
	AllDone bool
	// AdminURL 是管理员侧的命令前缀
	PanelURL string
}

// setupState 计算当前用户的引导状态。
func (s *Server) setupState(ctx context.Context, user *store.User, r *http.Request) (*setupView, error) {
	isAdmin := s.groups.IsAdmin(ctx, user.GroupName)

	v := &setupView{
		Role:     "user",
		PanelURL: s.publicURL(r),
	}

	if isAdmin {
		v.Role = "admin"

		return v, s.adminSetup(ctx, v)
	}

	return v, s.userSetup(ctx, v, user)
}

// adminSetup 计算管理员视角的步骤。
func (s *Server) adminSetup(ctx context.Context, v *setupView) error {
	nodes, err := s.nodes.List(ctx)
	if err != nil {
		return err
	}

	var online int

	for _, n := range nodes {
		if n.Enabled && n.Online() {
			online++
		}
	}

	nodeDone := online > 0

	v.Steps = []setupStep{
		{Num: 1, Title: "管理员账号", Why: "已经完成", Done: true},
		{
			Num:     2,
			Title:   "添加节点",
			Why:     "控制台只负责管理。真正转发流量的是节点，没有节点隧道无法工作。",
			Done:    nodeDone,
			Current: !nodeDone,
		},
		{Num: 3, Title: "开始使用", Why: "节点就绪后即可创建隧道", Done: nodeDone},
	}

	v.AllDone = nodeDone

	// 可选完善项：每一项都对应一个具体功能，不配也能跑
	tunnelDomain := s.settings.Get("tunnel.domain_suffix")

	v.Optional = []optionalItem{
		{
			Title:  "配置隧道域名",
			Detail: "想做 HTTP / HTTPS 隧道（用域名访问）就需要。只用 TCP / UDP 隧道可以跳过。",
			Link:   "/admin/settings",
			Action: "去配置",
			Done:   tunnelDomain != "",
		},
		{
			Title:  "导入根证书",
			Detail: "让浏览器地址栏变成绿锁。不导入也能用，只是每次都会警告。",
			Link:   "/ca.crt",
			Action: "下载根证书",
			Done:   false,
		},
		{
			Title:  "创建用户",
			Detail: "给别人分配账号。自己单独用的话不需要。",
			Link:   "/admin/users",
			Action: "管理用户",
			Done:   false,
		},
		{
			Title:  "设置流量配额",
			Detail: "限制某个用户组每月可用流量，超额自动断开隧道。",
			Link:   "/admin/groups",
			Action: "管理用户组",
			Done:   false,
		},
	}

	return nil
}

// userSetup 计算普通用户视角的步骤。
func (s *Server) userSetup(ctx context.Context, v *setupView, user *store.User) error {
	devices, err := s.devices.ListByUser(ctx, user.ID)
	if err != nil {
		return err
	}

	hasDevice := len(devices) > 0

	v.Steps = []setupStep{
		{
			Num:     1,
			Title:   "绑定一台设备",
			Why:     "隧道跑在你自己那台机器上。面板需要先知道是哪台机器，才能把配置发过去。",
			Done:    hasDevice,
			Current: !hasDevice,
		},
		{
			Num:     2,
			Title:   "创建隧道",
			Why:     "告诉面板你要把哪个本地端口暴露出去。",
			Done:    false,
			Current: hasDevice,
		},
	}

	v.AllDone = hasDevice

	v.Optional = []optionalItem{
		{
			Title:  "用面板自己的客户端",
			Detail: "一条命令装好，开机自启，不用自己配 frpc。已经会用 frpc 的话可以跳过。",
			Link:   "/devices",
			Action: "去设备页",
			Done:   hasDevice,
		},
		{
			Title:  "了解怎么访问",
			Detail: "隧道建好后，面板会给出完整地址。HTTP 隧道通常是这样：https://<子域名>:<端口>",
			Link:   "/tunnels",
			Action: "看隧道列表",
			Done:   false,
		},
	}

	return nil
}

// setupPage 渲染引导页。
func (s *Server) setupPage(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r)

	v, err := s.setupState(r.Context(), user, r)
	if err != nil {
		s.log.Error("计算引导状态失败", "err", err)
		http.Error(w, "内部错误", http.StatusInternalServerError)

		return
	}

	d := s.newPage(w, r, "开始使用", "setup")
	d["View"] = v
	d["Steps"] = v.Steps
	d["Optional"] = v.Optional
	d["Role"] = v.Role
	d["AllDone"] = v.AllDone

	// 管理员需要在这里直接拿到部署命令，省得再来回跳页
	if v.Role == "admin" && !v.AllDone {
		if cmd, err := s.buildNodeCommand(r); err == nil {
			d["NodeCommand"] = cmd
		}
	}

	// 普通用户需要安装命令：这一步直接生成令牌并给出完整命令，
	// 用户复制粘贴即可，不需要理解令牌是什么
	if v.Role == "user" && len(v.Steps) > 0 && !v.Steps[0].Done {
		if cmd := r.URL.Query().Get("cmd"); cmd != "" {
			d["AgentCommand"] = cmd
		} else if token, err := s.issueDeviceToken(r); err == nil {
			base := s.publicURL(r)
			d["AgentCommand"] = fmt.Sprintf(
				"curl -fsSL %s/install-agent.sh | sh -s -- --panel=%s --token=%s",
				base, base, token,
			)
		}

		if cmd, ok := d["AgentCommand"].(string); ok && cmd != "" {
			d["WindowsCommand"] = s.windowsAgentCommand(r, cmd)
		}
	}

	s.render(w, r, http.StatusOK, "setup", d)
}

// windowsAgentCommand 由带令牌的 Linux 命令推出等价的 PowerShell 命令。
//
// 两条命令必须完全等价：用户看的是同一块界面，不该一条能一键跑、
// 另一条还要手动输入面板地址和令牌。
//
// PowerShell 的 irm | iex 没有参数位（iex 执行的是字符串），
// 所以令牌和地址用环境变量在管道前设好，脚本优先读环境变量。
func (s *Server) windowsAgentCommand(r *http.Request, linuxCmd string) string {
	base := s.publicURL(r)
	_ = linuxCmd

	token := ""
	if i := strings.Index(linuxCmd, "--token="); i >= 0 {
		token = linuxCmd[i+len("--token="):]
		if j := strings.IndexAny(token, " \t"); j >= 0 {
			token = token[:j]
		}
	}

	if token == "" {
		return "irm " + base + "/install-agent.ps1 | iex"
	}

	return `$env:LDFRP_PANEL="` + base + `"; ` +
		`$env:LDFRP_TOKEN="` + token + `"; ` +
		`irm ` + base + `/install-agent.ps1 | iex`
}

// issueDeviceToken 为当前用户生成一条设备绑定令牌。
func (s *Server) issueDeviceToken(r *http.Request) (string, error) {
	user := userFrom(r)

	token, _, err := s.deviceTokens.Create(r.Context(), user.ID, "设备")

	return token, err
}

// buildNodeCommand 生成带当前面板地址的节点部署命令。
//
// 用一个一次性的部署令牌：用户可能刷新页面，重复用同一个令牌
// 没有坏处，但令牌 30 分钟就过期，所以每次渲染都新生成一个更稳。
func (s *Server) buildNodeCommand(r *http.Request) (string, error) {
	user := userFrom(r)

	token, _, err := s.deployTokens.Create(r.Context(), "setup-wizard", user.ID)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("curl -fsSL %s/install-node.sh | sh -s -- --panel=%s --token=%s",
		s.publicURL(r), s.publicURL(r), token), nil
}

// setupStatus 供页面轮询：返回当前进度，前端据此决定是否跳转。
func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r)

	v, err := s.setupState(r.Context(), user, r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false})

		return
	}

	done := make([]string, 0, len(v.Steps))

	for _, st := range v.Steps {
		if st.Done {
			done = append(done, st.Title)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"role":     v.Role,
		"all_done": v.AllDone,
		"done":     done,
	})
}

// needsSetup 判断是否应该把请求挡在引导页。
//
// 只放行完成引导所必需的路径，其余全部重定向。
func (s *Server) needsSetup(r *http.Request) bool {
	user := userFrom(r)
	if user == nil {
		return false
	}

	path := r.URL.Path

	for _, p := range []string{"/setup", "/logout", "/profile", "/static/", "/ca.crt"} {
		if strings.HasPrefix(path, p) {
			return false
		}
	}

	ctx := r.Context()

	if s.groups.IsAdmin(ctx, user.GroupName) {
		nodes, err := s.nodes.List(ctx)
		if err != nil {
			return false
		}

		for _, n := range nodes {
			if n.Enabled && n.Online() {
				return false
			}
		}

		return true
	}

	devices, err := s.devices.ListByUser(ctx, user.ID)
	if err != nil {
		return false
	}

	return len(devices) == 0
}

// requireSetup 是挡在引导页前面的中间件。
func (s *Server) requireSetup(h http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if s.needsSetup(r) {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)

			return
		}

		h(w, r)
	})
}
