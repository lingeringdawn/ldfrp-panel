// Package hub 是设备事件中心：把「服务端要推给某台设备的东西」按设备分发。
//
// 传输层用 SSE（Server-Sent Events）而不是 WebSocket：
//   - 指令下发是单向的，SSE 正好；结果回报走普通 POST，天然可重试
//   - 不需要第三方依赖，标准库的 http.Flusher 就够
//   - Go 的 http.Server 在 TLS 下默认启用 HTTP/2，上千个 agent 可以复用少数几条 TCP
//   - 只是普通 HTTP 响应流，穿过 nginx / CDN 不需要特殊配置
package hub

import (
	"encoding/json"
	"sync"
)

// 事件类型。agent 按 type 分派处理。
const (
	// TypeCommand 是控制指令（start / stop / restart / update / uninstall）。
	TypeCommand = "command"
	// TypeRefresh 提示 agent 重新拉取配置（隧道增删改后发）。
	TypeRefresh = "refresh"
	// TypeLog 要求 agent 回传一次日志快照。
	TypeLog = "log"
)

// Event 是一条待推送的消息。
type Event struct {
	Type string
	Data []byte
}

// NewEvent 把任意负载序列化成事件。
func NewEvent(kind string, payload any) (Event, error) {
	if payload == nil {
		return Event{Type: kind}, nil
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return Event{}, err
	}

	return Event{Type: kind, Data: raw}, nil
}

// subscriber 缓冲深度。
//
// 取 16 是因为指令是低频事件；缓冲只是为了避免「写事件时正好在 flush」造成丢包。
// 真的写满说明这条连接已经卡死，丢弃并断开比无限排队更安全。
const subscribeBuffer = 16

// Hub 维护 device_id → 活跃连接 的映射。
type Hub struct {
	mu   sync.RWMutex
	subs map[int64]map[chan Event]struct{}
}

// New 创建事件中心。
func New() *Hub {
	return &Hub{subs: make(map[int64]map[chan Event]struct{})}
}

// Subscribe 为某台设备注册一条连接，返回接收通道。
//
// 调用方必须在连接结束时 Unsubscribe，否则会泄漏。
func (h *Hub) Subscribe(deviceID int64) chan Event {
	ch := make(chan Event, subscribeBuffer)

	h.mu.Lock()
	set, ok := h.subs[deviceID]

	if !ok {
		set = make(map[chan Event]struct{}, 1)
		h.subs[deviceID] = set
	}

	set[ch] = struct{}{}
	h.mu.Unlock()

	return ch
}

// Unsubscribe 注销连接。
//
// 这里不关闭通道：可能还有并发的 Publish 正在写，关闭会 panic。
// 通道在无人引用后由 GC 回收。
func (h *Hub) Unsubscribe(deviceID int64, ch chan Event) {
	h.mu.Lock()
	defer h.mu.Unlock()

	set, ok := h.subs[deviceID]

	if !ok {
		return
	}

	delete(set, ch)

	// 设备已经没有连接了，把空集合删掉，避免 map 无限增长
	if len(set) == 0 {
		delete(h.subs, deviceID)
	}
}

// Publish 把事件推给某台设备的所有连接，返回是否有在线连接。
func (h *Hub) Publish(deviceID int64, ev Event) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	set, ok := h.subs[deviceID]

	if !ok || len(set) == 0 {
		return false
	}

	for ch := range set {
		select {
		case ch <- ev:
		default:
			// 缓冲满了：这条连接读得太慢，丢弃本条。
			// 不在这里关闭通道，交给读端因为收不到心跳而自然超时断开。
		}
	}

	return true
}

// Online 报告某台设备当前是否有连接。
func (h *Hub) Online(deviceID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return len(h.subs[deviceID]) > 0
}

// Count 返回当前连接总数，用于监控面板。
func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()

	n := 0

	for _, set := range h.subs {
		n += len(set)
	}

	return n
}

// Devices 返回当前有连接的设备 ID 列表。
func (h *Hub) Devices() []int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()

	ids := make([]int64, 0, len(h.subs))

	for id, set := range h.subs {
		if len(set) > 0 {
			ids = append(ids, id)
		}
	}

	return ids
}
