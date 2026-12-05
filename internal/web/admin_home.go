package web

import (
	"net/http"
)

// 管理侧首页。
//
// 面板有两个入口，看的东西不一样：
//
//	/admin  管理侧：节点、账号、配额、自检。管理员登录后落在这里。
//	/       用户侧：自己的隧道和设备。普通用户只走这一侧，
//	        管理员也能切过去——管理员自己也要穿墙。
//
// 分开的理由是两种关注点混在一页时，两边都得在一堆无关数字里找自己要的。

// adminHome 渲染管理侧概览。
func (s *Server) adminHome(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	nodes, err := s.nodes.List(ctx)
	if err != nil {
		s.log.Error("读取节点失败", "err", err)
	}

	online, offline := 0, 0

	for _, n := range nodes {
		if !n.Enabled {
			continue
		}

		if n.Online() {
			online++
		} else {
			offline++
		}
	}

	users, err := s.users.List(ctx)
	if err != nil {
		s.log.Error("读取用户失败", "err", err)
	}

	pending := 0

	for _, u := range users {
		if u.Status == "pending" {
			pending++
		}
	}

	// 今天的总流量（所有用户合计）
	today, err := s.traffic.SiteToday(ctx)
	if err != nil {
		s.log.Error("读取流量失败", "err", err)
	}

	d := s.newPage(w, r, "管理", "admin-home")
	d["NodeTotal"] = len(nodes)
	d["NodeOnline"] = online
	d["NodeOffline"] = offline
	d["UserTotal"] = len(users)
	d["UserPending"] = pending
	d["TrafficIn"] = today.BytesIn
	d["TrafficOut"] = today.BytesOut
	// 概览只给必要的几列，隧道数单独算一遍
	rows := make([]map[string]any, 0, len(nodes))

	for _, n := range nodes {
		count, _ := s.tunnels.CountByNode(ctx, n.ID)

		rows = append(rows, map[string]any{
			"Node":       n,
			"Name":       n.Name,
			"IsLocal":    n.IsLocal,
			"Address":    n.Address(),
			"Online":     n.Online(),
			"Enabled":    n.Enabled,
			"Synced":     n.Synced(),
			"Heartbeat":  humanAgo(n.HeartbeatAt),
			"Tunnels":    count,
			"BindPort":   n.BindPort,
			"EntryHTTP":  n.EntryHTTPPort,
			"EntryHTTPS": n.EntryHTTPSPort,
			"Cert":       s.nodeCertView(n),
		})
	}

	d["NodeRows"] = rows
	d["Nodes"] = nodes

	// 还没做完的事：节点是管理侧唯一的硬性前置
	var todo []nextStep

	if online == 0 {
		step := nextStep{
			Title:  "添加一台节点",
			Why:    "节点负责把访问请求转给隧道。没有它，用户建了隧道也连不通。",
			Href:   "/admin/nodes#add-node",
			Action: "去节点页",
		}

		if len(nodes) > 0 {
			step.Title = "节点还没连上"
			step.Why = "已有节点记录但都不在线，检查那台机器上的服务是否在运行。"
		}

		todo = append(todo, step)
	}

	if pending > 0 {
		todo = append(todo, nextStep{
			Title:  "有账号等待审核",
			Why:    "审核通过后这些账号才能创建隧道。",
			Href:   "/admin/users",
			Action: "去用户页",
		})
	}

	d["NextSteps"] = todo
	d["HasNextSteps"] = len(todo) > 0

	s.render(w, r, http.StatusOK, "admin_home", d)
}
