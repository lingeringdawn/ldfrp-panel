package web

import (
	"context"
	"net/http"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 引导。
//
// 原来有一个独立的 /setup 页面，未完成时把用户从任何页面拽过去。
// 问题是：它把「你该做什么」和「你要用的功能」割裂了——用户被弹到
// 一个单独的地方做完步骤，再回到真正要操作的页面，中间没有任何关联。
//
// 改成在各自的页面里就地引导：
//
//	首页      列出还没完成的事，点进去直接做
//	节点页    没有节点时说明为什么需要它
//	设备页    没有设备时说明下一步
//	隧道页    没设备也没隧道时把顺序讲清楚
//
// 每个页面只管自己的前置条件，用户在哪一页就得到哪一页的提示。

// nextStep 是一条待完成的事项。
type nextStep struct {
	Title string
	Why   string
	Href  string
	// Action 是按钮上的字
	Action string
}

// pendingSteps 算出当前用户还没完成的事。
//
// 管理员和普通用户要做的事不一样：管理员要先把节点跑起来，
// 普通用户要先把设备登记进来。混在一起会让双方都看到无关的步骤。
func (s *Server) pendingSteps(ctx context.Context, user *store.User) []nextStep {
	var steps []nextStep

	// 待审核的账号还什么都做不了，这时候列下一步只会让人更困惑
	if !user.Active() {
		return nil
	}

	if s.groups.IsAdmin(ctx, user.GroupName) {
		// 管理员：至少要有一个在线节点，否则隧道建了也通不了
		nodes, err := s.nodes.List(ctx)
		if err != nil {
			return nil
		}

		ready := false

		for _, n := range nodes {
			if n.Enabled && n.Online() {
				ready = true

				break
			}
		}

		if !ready {
			step := nextStep{
				Title:  "添加一台节点",
				Why:    "节点负责把访问请求转给隧道。没有它，面板能用但隧道连不通。",
				Href:   "/nodes#add-node",
				Action: "去节点页",
			}

			if len(nodes) > 0 {
				step.Title = "节点还没连上"
				step.Why = "已经有节点记录，但它现在不在线。检查那台机器上的服务是否在运行。"
			}

			steps = append(steps, step)
		}

		return steps
	}

	// 普通用户：设备是隧道的前提
	devices, err := s.devices.ListByUser(ctx, user.ID)
	if err != nil {
		return nil
	}

	if len(devices) == 0 {
		steps = append(steps, nextStep{
			Title:  "添加一台设备",
			Why:    "隧道跑在你自己的机器上，先把它登记进来。",
			Href:   "/devices#add-device",
			Action: "去设备页",
		})
	}

	tunnels, err := s.tunnels.ListByUser(ctx, user.ID)
	if err != nil {
		return steps
	}

	if len(tunnels) == 0 {
		why := "选一个你机器上的端口，把它对外开放。"

		if len(devices) == 0 {
			why = "设备添加好之后，就可以把本地端口开放出去了。"
		}

		steps = append(steps, nextStep{
			Title:  "创建第一条隧道",
			Why:    why,
			Href:   "/tunnels#new-tunnel",
			Action: "去隧道页",
		})
	}

	return steps
}

// attachSteps 把待办塞进页面数据。
func (s *Server) attachSteps(r *http.Request, d map[string]any) {
	user := userFrom(r)
	if user == nil {
		return
	}

	steps := s.pendingSteps(r.Context(), user)
	d["NextSteps"] = steps
	d["HasNextSteps"] = len(steps) > 0
}

// nodeEmptyHint 是节点页空状态需要的说明。
//
// 单独算而不是写死在模板里：本机节点能启用时，那句话完全不同。
func (s *Server) nodeEmptyHint() string {
	if s.LocalEnabled() {
		return "还没有节点。可以在下面启用「本机节点」，让面板这台机器直接对外服务。"
	}

	return "还没有节点。点「添加节点」生成部署命令，或者在本机节点里启用面板自身的节点功能。"
}

// anyNodeOnline 报告是否有可用的节点。
//
// 设备页和隧道页用它决定要不要提示「先去加节点」：
// 没有节点时添设备能成，但隧道一定跑不起来。
func (s *Server) anyNodeOnline(r *http.Request) bool {
	list, err := s.nodes.List(r.Context())
	if err != nil {
		return false
	}

	for _, n := range list {
		if n.Enabled && n.Online() {
			return true
		}
	}

	return false
}