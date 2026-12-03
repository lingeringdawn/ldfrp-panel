package web

import (
	"encoding/json"
	"net/http"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 设备回报指令执行结果。
//
// hub 的注释里写的是「指令下发走 SSE，结果回报走普通 POST」：
// 上报是一次性的，用普通请求天然可重试，不用为它维护双向通道。

// agentReportRequest 是设备上报的执行结果。
type agentReportRequest struct {
	Action  string `json:"action"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Version string `json:"version"`
}

// handleAgentReport 接收设备对指令的执行反馈。
func (s *Server) handleAgentReport(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)

	if token == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "message": "缺少设备令牌"})

		return
	}

	dev, err := s.devices.FindByToken(r.Context(), token)
	if err != nil || dev == nil || dev.RevokedAt != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "message": "设备令牌无效"})

		return
	}

	var req agentReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "请求格式错误"})

		return
	}

	// 只接受设备能报的状态。ready 是面板自己判定的，设备不能直接报
	switch req.Status {
	case cmdRunning, cmdSuccess, cmdFailed:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "未知状态"})

		return
	}

	s.commands.set(dev.ID, req.Action, req.Status, req.Message, req.Version)

	s.log.Info("设备回报执行结果",
		"device", dev.Name,
		"action", req.Action,
		"status", req.Status,
		"message", req.Message,
	)

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// deviceStatusItem 是页面轮询时每台设备的状态。
type deviceStatusItem struct {
	DeviceID int64  `json:"device_id"`
	Action   string `json:"action,omitempty"`
	Status   string `json:"status,omitempty"`
	Message  string `json:"message,omitempty"`
	Done     bool   `json:"done"`
	// Busy 为真时这一行的操作按钮要禁掉，避免重复下发
	Busy bool `json:"busy"`
	// Online 是心跳意义上的在线
	Online bool `json:"online"`
	// Controllable 是能不能现在直接下发指令（控制通道通着）
	Controllable bool `json:"controllable"`
	// Uninstalled 表示这台机器上的程序已经被卸掉了
	Uninstalled bool `json:"uninstalled"`
}

// devicesCommandStatus 给页面轮询用。
//
// 返回全部设备而不只是有指令的那些：页面要一起刷新「在线」那一格。
// 只返回有指令的设备，用户就会看到「状态说不在线、列表说在线」——
// 这正是原来那个矛盾的来源。
func (s *Server) devicesCommandStatus(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r)

	devices, err := s.devices.ListByUser(r.Context(), user.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"message": "读取设备失败"})

		return
	}

	states := s.commands.active()

	out := make([]deviceStatusItem, 0, len(devices))
	active := 0

	for _, dev := range devices {
		item := deviceStatusItem{
			DeviceID:     dev.ID,
			Online:       dev.Online(store.NodeOnlineWindow),
			Controllable: s.hub.Online(dev.ID),
		}

		if st, ok := states[dev.ID]; ok {
			item.Action = st.Action
			item.Status = st.Status
			item.Message = st.Message
			item.Done = st.Done()
			item.Busy = !st.Done()

			// 卸载成功之后，这台机器上的程序已经没了。
			// 心跳窗口内它还显示在线，但那是最后一次联系留下的，
			// 不该再告诉用户「可以去操作它」。
			if st.Action == actionUninstall && st.Status == cmdSuccess {
				item.Uninstalled = true
				item.Online = false
				item.Controllable = false
			}
		}

		if item.Busy {
			active++
		}

		out = append(out, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"items": out,
		// 页面据此决定还要不要继续轮询：全部结束就停
		"active": active,
	})
}
