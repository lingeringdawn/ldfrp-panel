package web

import (
	"net/http"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// adminTunnels 是管理侧的隧道总览：所有用户的隧道都在这一页。
//
// 用户面板里的隧道页只管自己的那几条，管理员在那里和普通用户看到的
// 完全一样，一个按钮都不多。要动别人的隧道，到这边来。
func (s *Server) adminTunnels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	tunnels, err := s.tunnels.ListAll(ctx)
	if err != nil {
		s.log.Error("读取隧道失败", "err", err)
		http.Error(w, "读取隧道失败", http.StatusInternalServerError)

		return
	}

	users, err := s.users.List(ctx)
	if err != nil {
		s.log.Error("读取用户失败", "err", err)
	}

	nodes, err := s.nodes.List(ctx)
	if err != nil {
		s.log.Error("读取节点失败", "err", err)
	}

	devices, err := s.devices.ListAll(ctx)
	if err != nil {
		s.log.Error("读取设备失败", "err", err)
	}

	userByID := map[int64]*store.User{}
	for _, u := range users {
		userByID[u.ID] = u
	}

	nodeByID := map[int64]*store.Node{}
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}

	deviceByID := map[int64]*store.Device{}
	for _, d := range devices {
		deviceByID[d.ID] = d
	}

	// 哪条代理此刻真的在 frps 上，判定方式和用户首页一致
	live := map[string]map[string]bool{}

	for _, d := range devices {
		if d.FrpUser == "" {
			continue
		}

		if m, err := s.proxies.Running(ctx, d.FrpUser); err != nil {
			s.log.Warn("读取代理存活记录失败", "err", err)

			continue
		} else {
			live[d.FrpUser] = m
		}
	}

	rows := make([]map[string]any, 0, len(tunnels))

	for _, t := range tunnels {
		var share string

		if n, ok := nodeByID[t.NodeID]; ok {
			share = n.ShareURL(t)
		}

		owner := ""
		if u, ok := userByID[t.UserID]; ok {
			owner = u.Username
		}

		nodeName := ""
		if n, ok := nodeByID[t.NodeID]; ok {
			nodeName = n.Name
		}

		deviceName := ""
		running := false

		if t.DeviceID != nil {
			if d, ok := deviceByID[*t.DeviceID]; ok {
				deviceName = d.Name
				running = live[d.FrpUser][d.FrpUser+"."+t.Name]
			}
		}

		rows = append(rows, map[string]any{
			"Tunnel":     t,
			"Owner":      owner,
			"NodeName":   nodeName,
			"DeviceName": deviceName,
			"ShareURL":   share,
			"TypeLabel":  typeLabels([]string{t.Type}),
			"Running":    running,
			"Bound":      t.Bound(),
		})
	}

	d := s.newPage(w, r, "隧道", "admin-tunnels")
	d["Tunnels"] = rows
	d["Total"] = len(rows)

	s.render(w, r, http.StatusOK, "admin_tunnels", d)
}
