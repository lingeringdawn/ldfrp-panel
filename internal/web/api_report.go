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

// devicesCommandStatus 给页面轮询用：返回所有进行中或刚完成的状态。
//
// 返回 JSON 而不是整页，页面只替换那一格，不刷新整张表。
func (s *Server) devicesCommandStatus(w http.ResponseWriter, r *http.Request) {
	states := s.commands.active()

	type item struct {
		DeviceID int64  `json:"device_id"`
		Action   string `json:"action"`
		Status   string `json:"status"`
		Message  string `json:"message,omitempty"`
		Version  string `json:"version,omitempty"`
		Done     bool   `json:"done"`
	}

	out := make([]item, 0, len(states))
	active := 0

	for id, st := range states {
		out = append(out, item{
			DeviceID: id,
			Action:   st.Action,
			Status:   st.Status,
			Message:  st.Message,
			Version:  st.Version,
			Done:     st.Done(),
		})

		if !st.Done() {
			active++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"items": out,
		// 页面据此决定还要不要继续轮询：全部结束就停
		"active": active,
	})
}

var _ = store.StatusActive
