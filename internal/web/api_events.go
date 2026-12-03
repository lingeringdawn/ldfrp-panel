package web

import (
	"fmt"
	"net/http"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/hub"
)

// 设备事件流。
//
// 面板要设备「更新到新版本」「换一个身份」「拉一次配置」时，不能等它
// 下次心跳轮询——心跳 20 秒一次，用户点了更新还要盯着看，体验是断的。
//
// 也不能让面板主动连设备：设备在 NAT 后面，只有它连得出来。
//
// 所以用 SSE：设备建立一条长连接，面板随时往里写。
// 选 SSE 不选 WebSocket 的理由见 internal/hub。

// sseKeepAlive 是心跳注释的间隔。
//
// 中间设备（nginx、云负载均衡）通常 60 秒没数据就断，这里留足余量。
// 注释行以冒号开头，SSE 规范规定客户端要忽略它。
const sseKeepAlive = 25 * time.Second

// agentEvents 是设备的事件订阅端点。
//
// 认证走设备令牌，和心跳一致。连接建立后一直挂着，直到设备断开
// 或面板关闭。
func (s *Server) agentEvents(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)

	if token == "" {
		http.Error(w, "缺少设备令牌", http.StatusUnauthorized)

		return
	}

	dev, err := s.devices.FindByToken(r.Context(), token)
	if err != nil || dev == nil {
		http.Error(w, "设备令牌无效", http.StatusUnauthorized)

		return
	}

	if dev.RevokedAt != nil {
		http.Error(w, "设备已被撤销", http.StatusForbidden)

		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "服务器不支持流式响应", http.StatusInternalServerError)

		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	// 关掉 nginx 的缓冲，否则事件会攒着一起发
	h.Set("X-Accel-Buffering", "no")

	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")

	flusher.Flush()

	events := s.hub.Subscribe(dev.ID)
	defer s.hub.Unsubscribe(dev.ID, events)

	keepAlive := time.NewTicker(sseKeepAlive)
	defer keepAlive.Stop()

	ctx := r.Context()

	for {
		select {
		case <-ctx.Done():
			return

		case ev := <-events:
			// SSE 帧：event 行给客户端按类型分派，data 行是负载
			fmt.Fprintf(w, "event: %s\n", ev.Type)

			if len(ev.Data) > 0 {
				fmt.Fprintf(w, "data: %s\n", ev.Data)
			}

			fmt.Fprint(w, "\n")

			flusher.Flush()

		case <-keepAlive.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// publishCommand 给某台设备下发一条控制指令。
//
// 返回 false 表示设备当前没有事件连接——调用方据此决定
// 是退回「给用户一条命令」还是直接提示设备离线。
func (s *Server) publishCommand(deviceID int64, kind string, payload map[string]any) bool {
	body := map[string]any{
		"action": kind,
	}

	for k, v := range payload {
		body[k] = v
	}

	ev, err := hub.NewEvent(hub.TypeCommand, body)
	if err != nil {
		s.log.Error("构造设备指令失败", "err", err, "action", kind)

		return false
	}

	return s.hub.Publish(deviceID, ev)
}
