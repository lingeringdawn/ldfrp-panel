package agent

import (
	"encoding/json"

	"context"
	"errors"
	"fmt"
	"github.com/lingeringdawn/ldfrp-panel/internal/hub"
	"log/slog"
	"os"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/config"
)

// HeartbeatInterval 是心跳间隔。
//
// 比节点短一些：用户改了端口或增删隧道时，希望尽快生效。
const HeartbeatInterval = 20 * time.Second

// Run 以客户端模式运行。
//
// 生命周期：
//  1. 没有身份时用令牌换取设备令牌
//  2. 用上次的配置先把 frpc 拉起来（控制台不在线也能工作）
//  3. 每 20 秒心跳，配置变化时重建 frpc
func Run(ctx context.Context, cfg *config.Config, version string, log *slog.Logger) error {
	if cfg.PanelURL == "" {
		return errors.New("客户端模式需要 --panel-url 指定控制台地址")
	}

	stateStore := NewStateStore(cfg.AgentStateFile())

	state, err := stateStore.Load()
	if err != nil {
		log.Warn("读取客户端状态失败，将重新绑定", "err", err)

		state = &State{}
	}

	// 强制重新绑定：丢掉旧身份，用新令牌换一套。
	// 旧设备记录留在面板上不动，由用户决定要不要删。
	if cfg.ForcePair && state.Paired() {
		log.Info("按 --force-pair 丢弃本地身份", "old_device_id", state.DeviceID)

		machineID := state.MachineID
		state = &State{MachineID: machineID}
	}

	if state.MachineID == "" {
		state.MachineID = MachineID(cfg.DataDir)
	}

	var rt runner

	defer rt.stop()

	// 先用上次的配置拉起来，不必等控制台
	if state.Spec != nil {
		if err := rt.apply(ctx, state.Spec, state.FrpUser, log); err != nil {
			log.Warn("用上次的配置启动 frpc 失败", "err", err)
		} else {
			log.Info("已按上次的配置恢复", "proxies", len(state.Spec.Tunnels))
		}
	}

	client := NewClient(cfg.PanelURL, version)

	// 首次运行：用令牌换身份
	if !state.Paired() {
		if cfg.DeviceToken == "" {
			return errors.New("尚未绑定：用 --token 指定面板生成的设备令牌")
		}

		host, _ := os.Hostname()

		resp, err := client.Pair(ctx, cfg.DeviceToken, state.MachineID, Platform(), host)
		if err != nil {
			return fmt.Errorf("绑定失败：%w", err)
		}

		state.DeviceID = resp.DeviceID
		state.Token = resp.Token
		state.FrpUser = resp.FrpUser

		if err := stateStore.Save(state); err != nil {
			return fmt.Errorf("保存绑定信息失败：%w", err)
		}

		log.Info("绑定成功", "device_id", resp.DeviceID, "frp_user", resp.FrpUser)
	}

	// 安装脚本用这个开关先验证令牌，验证通过才去装服务
	if cfg.OncePair {
		log.Info("绑定完成，按 --once-pair 退出")

		return nil
	}

	// 立刻心跳一次，把初始配置拿下来
	if err := beat(ctx, client, stateStore, state, &rt, log); err != nil {
		log.Warn("首次心跳失败", "err", err)
	}

	log.Info("客户端已就绪，开始心跳",
		"panel", cfg.PanelURL,
		"interval", HeartbeatInterval.String(),
	)

	return loop(ctx, client, stateStore, state, &rt, log)
}

// handleEvent 处理面板推过来的一条事件。
//
// 这里只做「马上能做」的事：刷新配置、换身份。
// 换版本需要替换正在运行的程序，交给上层重新执行自己，见 handleUpdate。
func handleEvent(ctx context.Context, client *Client, stateStore *StateStore,
	state *State, rt *runner, ev hub.Event, log *slog.Logger) bool {
	switch ev.Type {
	case hub.TypeRefresh:
		log.Info("收到配置变更通知，立即拉取")
		_ = beat(ctx, client, stateStore, state, rt, log)

	case hub.TypeCommand:
		var cmd struct {
			Action      string `json:"action"`
			Version     string `json:"version"`
			DownloadURL string `json:"download_url"`
			// DownloadSHA256 是更新包的期望内容哈希，空表示面板没给
			DownloadSHA256 string `json:"download_sha256"`
			Token          string `json:"token"`
		}

		if err := json.Unmarshal(ev.Data, &cmd); err != nil {
			log.Warn("指令格式错误", "err", err)

			return false
		}

		switch cmd.Action {
		case "update":
			log.Info("收到更新指令", "version", cmd.Version)
			return handleUpdate(ctx, client, state.Token, cmd.Version, cmd.DownloadURL, cmd.DownloadSHA256, log)

		case "rebind":
			log.Info("收到重新绑定指令")
			return handleRebind(ctx, client, stateStore, state, state.Token, cmd.Token, log)

		case "restart":
			log.Info("收到重启指令")
			rt.stop()
			_ = beat(ctx, client, stateStore, state, rt, log)

		case "uninstall":
			return handleUninstall(ctx, client, state.Token, log)

		default:
			log.Warn("未知指令", "action", cmd.Action)
		}
	}

	return false
}

// loop 是客户端的主要运行循环。
func loop(
	ctx context.Context,
	client *Client,
	stateStore *StateStore,
	state *State,
	rt *runner,
	log *slog.Logger,
) error {
	ticker := time.NewTicker(HeartbeatInterval)
	defer ticker.Stop()

	// 事件流：面板要下发指令时走这条，不用等下一次心跳
	events := client.Events(ctx, state.Token)

	failures := 0

	for {
		select {
		case <-ctx.Done():
			return nil

		case ev, ok := <-events:
			if !ok {
				continue
			}

			// 返回 true 表示「本进程该退出了」：更新是换了程序，
			// 卸载是连服务和数据一起删掉了。两者都退出，但日志不一样——
			// 卸载之后不会再有「重新拉起」这一步。
			if handleEvent(ctx, client, stateStore, state, rt, ev, log) {
				return nil
			}

		case <-ticker.C:
			err := beat(ctx, client, stateStore, state, rt, log)

			if err != nil {
				// 身份不被认了（设备被撤销、被删除）：重试没有意义，
				// 继续跑只会让隧道一直挂着。界面上说撤销后立刻断开，
				// 不能只是把控制台那边的记录标掉。
				if errors.Is(err, ErrUnauthorized) {
					log.Error("控制台不再认这台设备的身份，停止隧道并清除本地配置",
						"原因", "设备可能已被撤销或删除，需要重新添加并绑定")

					rt.stop()

					// 缓存要一起清掉。留着它，服务管理器把进程拉起来之后
					// 又会照着那份配置把隧道重建一遍——撤销就没意义了。
					state.Spec = nil

					if err := stateStore.Save(state); err != nil {
						log.Warn("清除本地配置失败", "err", err)
					}

					return nil
				}

				failures++

				// 前三次每次都记，之后每 10 次记一次：
				// 控制台长时间不可达时不该把日志刷爆
				if failures <= 3 || failures%10 == 0 {
					log.Warn("心跳失败", "err", err, "continuous_failures", failures)
				}

				continue
			}

			if failures > 0 {
				log.Info("与控制台的连接已恢复", "failures", failures)
				failures = 0
			}
		}
	}
}

// beat 发一次心跳并应用拿到的配置。
func beat(
	ctx context.Context,
	client *Client,
	stateStore *StateStore,
	state *State,
	rt *runner,
	log *slog.Logger,
) error {
	current := 0
	if state.Spec != nil {
		current = state.Spec.Version
	}

	resp, err := client.Heartbeat(ctx, state.Token, HeartbeatRequest{
		Platform:      Platform(),
		ConfigVersion: current,
	})
	if err != nil {
		return err
	}

	// 被控制台停用（流量超额、账号异常）：停掉全部隧道
	if resp.Disabled {
		if state.Spec != nil && len(state.Spec.Tunnels) > 0 {
			log.Warn("隧道已被停用，正在断开", "reason", resp.Reason)
		}

		rt.stop()

		// 本地配置也清空，避免重启后又按旧配置连上去
		if state.Spec != nil {
			state.Spec = &Spec{Version: resp.ConfigVersion}

			if err := stateStore.Save(state); err != nil {
				log.Warn("保存停用状态失败", "err", err)
			}
		}

		return nil
	}

	// 版本没变就什么都不用做，省掉无谓的配置重建
	if resp.ConfigVersion == current && state.Spec != nil {
		return nil
	}

	spec := &Spec{
		Version: resp.ConfigVersion,
		Node:    resp.Node,
		Tunnels: resp.Tunnels,
	}

	if spec.Node == nil {
		// 控制台还没配节点：先停掉 frpc，等下次心跳
		rt.stop()

		return nil
	}

	if err := rt.apply(ctx, spec, state.FrpUser, log); err != nil {
		return fmt.Errorf("应用配置失败：%w", err)
	}

	state.Spec = spec

	if err := stateStore.Save(state); err != nil {
		log.Warn("保存配置失败", "err", err)
	}

	log.Info("配置已更新", "version", spec.Version, "proxies", len(spec.Tunnels))

	return nil
}
