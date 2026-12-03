package web

import (
	"sync"
	"time"
)

// 设备指令状态。
//
// 面板下发「更新到新版本」这类指令后，要知道那台机器执行到哪一步了：
// 下载成功没有、替换成功没有、最后有没有连回来。
//
// 原来点完只弹一条「已通知设备更新」，之后什么都看不到——
// 用户只能盯着列表里的版本号猜。现在把过程记下来，页面就地显示。
//
// 状态放内存：这本质是「正在进行的操作」，面板重启后没人在等它了，
// 保留反而会显示一个永远不会变的状态。

// 指令状态取值。
const (
	cmdPending = "pending" // 已下发，设备还没回应
	cmdRunning = "running" // 设备开始执行
	cmdSuccess = "success" // 执行完成
	cmdFailed  = "failed"  // 执行失败
)

// commandTTL 是状态保留时长。
//
// 成功后保留一段时间让用户看到结果，然后自然消失；
// 太久了这条记录会一直挂在那儿，看起来像还在进行。
const commandTTL = 3 * time.Minute

// CommandState 是一台设备当前的指令状态。
type CommandState struct {
	DeviceID int64
	Action   string
	Status   string
	Message  string
	Version  string
	Started  time.Time
	Updated  time.Time
}

// Done 表示这次操作已经结束（无论成败）。
func (c *CommandState) Done() bool {
	return c.Status == cmdSuccess || c.Status == cmdFailed
}

// commandBoard 记录每台设备当前的指令状态。
type commandBoard struct {
	mu    sync.RWMutex
	state map[int64]*CommandState
}

// set 写入或更新一台设备的状态。
func (b *commandBoard) set(deviceID int64, action, status, message, version string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == nil {
		b.state = make(map[int64]*CommandState)
	}

	cur, ok := b.state[deviceID]
	if !ok || cur.Action != action {
		cur = &CommandState{
			DeviceID: deviceID,
			Action:   action,
			Started:  time.Now(),
		}

		b.state[deviceID] = cur
	}

	cur.Status = status
	cur.Version = version

	if message != "" {
		cur.Message = message
	}

	cur.Updated = time.Now()
}

// get 读一台设备的状态，过期的当作没有。
func (b *commandBoard) get(deviceID int64) *CommandState {
	b.mu.RLock()
	defer b.mu.RUnlock()

	cur, ok := b.state[deviceID]
	if !ok {
		return nil
	}

	if time.Since(cur.Updated) > commandTTL {
		return nil
	}

	// 返回副本：调用方在模板里读，不该看到并发改写
	copied := *cur

	return &copied
}

// active 返回所有还没结束的状态，用于页面轮询。
func (b *commandBoard) active() map[int64]*CommandState {
	b.mu.Lock()
	defer b.mu.Unlock()

	out := make(map[int64]*CommandState, len(b.state))

	for id, cur := range b.state {
		if time.Since(cur.Updated) > commandTTL {
			delete(b.state, id)

			continue
		}

		copied := *cur
		out[id] = &copied
	}

	return out
}

// clear 清掉一台设备的状态（比如设备被删除时）。
func (b *commandBoard) clear(deviceID int64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	delete(b.state, deviceID)
}
