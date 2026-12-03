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
	cmdSuccess = "success" // 新版本已就位，进程即将退出
	cmdReady   = "ready"   // 重启完成，已带着新版本重新连上
	cmdFailed  = "failed"  // 执行失败
)

// commandTimeout 是一条指令等多久算没回应。
//
// 设备可能在中途断电、进程被杀、网络断掉——那样它既不会回报成功
// 也不会回报失败，状态会一直停在「正在下载」。超过这个时间就认定
// 它没回应，让用户看到结论而不是无限等待。
const commandTimeout = 60 * time.Second

// commandTTL 是状态保留时长。
//
// 成功后保留一段时间让用户看到结果，然后自然消失；
// 太久了这条记录会一直挂在那儿，看起来像还在进行。
const commandTTL = 3 * time.Minute

// 指令类型。
const actionUninstall = "uninstall"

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
//
// 更新要等到设备带着新版本重新连上（ready）才算完；卸载不用——
// 那台机器上的程序已经被删掉，不会再有下一次心跳来告诉我们什么。
func (c *CommandState) Done() bool {
	if c.Action == actionUninstall {
		return c.Status == cmdSuccess || c.Status == cmdFailed
	}

	return c.Status == cmdReady || c.Status == cmdFailed
}

// Expired 表示这条指令等太久了，设备多半已经没反应。
func (c *CommandState) Expired() bool {
	return !c.Done() && time.Since(c.Updated) > commandTimeout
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

	if cur.Expired() {
		cur.Status = cmdFailed

		if cur.Message == "" {
			cur.Message = "设备没有回应"
		}

		cur.Updated = time.Now()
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

		// 等太久了：就地收尾，别让页面一直转「正在更新」
		if cur.Expired() {
			cur.Status = cmdFailed

			if cur.Message == "" || cur.Message == "正在下载新版本" || cur.Message == "正在卸载" {
				cur.Message = "设备没有回应"
			}

			cur.Updated = time.Now()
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

// markReady 在设备带着新版本重新连上时把状态收尾。
//
// 「正在重启」不是终点：进程退出后由服务管理器拉起，再重新注册、
// 重新心跳。等到心跳里的版本对上了，才能说这件事真的成了。
func (b *commandBoard) markReady(deviceID int64, version string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	cur, ok := b.state[deviceID]
	if !ok || cur.Status != cmdSuccess {
		return
	}

	// 版本对不上说明它连回来的是旧版本，别急着宣告成功
	if cur.Version != "" && version != "" && cur.Version != version {
		return
	}

	cur.Status = cmdReady
	cur.Message = "已重新连接"
	cur.Updated = time.Now()
}