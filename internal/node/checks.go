package node

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
)

// 节点侧自检。
//
// 这一组检查解决的是「问题出在节点上，但用户只能看到控制台」的情况：
// 端口被占、frps 起不来、入口绑不上、证书没落盘。
// 结果通过心跳上报，控制台把它和自身的检查合在一起展示。
//
// 关键取舍：端口相关的检查记录的是「启动时绑定成功还是失败」，
// 而不是心跳时现测。现测无法区分「我们自己绑着」和「别人占着」——
// 两种情况 net.Listen 都会报错。启动时那一次是确定的。

// prober 收集节点侧检查结果，并发安全。
type prober struct {
	dataDir string

	mu     sync.Mutex
	checks []diag.Check
}

// newProber 创建收集器。
func newProber(dataDir string) *prober {
	p := &prober{dataDir: dataDir}

	p.checkDataDir()

	return p
}

// checkDataDir 检查数据目录可写。
func (p *prober) checkDataDir() {
	if p.dataDir == "" {
		p.add(diag.Check{
			ID: "node-data-dir", Title: "节点数据目录", Level: diag.LevelFail,
			Detail: "没有确定的数据目录",
			Cause:  "systemd 系统服务没有 $HOME，程序无法推断默认路径",
			Fix:    []string{"启动时加 --data /var/lib/ldfrp", "安装脚本已默认传入，若是手写单元文件请补上"},
		})

		return
	}

	probe := p.dataDir + "/.nodecheck"

	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		p.add(diag.Check{
			ID: "node-data-dir", Title: "节点数据目录", Level: diag.LevelFail,
			Detail: fmt.Sprintf("%s 不可写：%v", p.dataDir, err),
			Cause:  "目录不存在、权限不足，或磁盘只读",
			Fix: []string{
				"创建并授权：mkdir -p " + p.dataDir + " && chown -R $(id -u):$(id -g) " + p.dataDir,
				"检查磁盘：df -h " + p.dataDir,
			},
		})

		return
	}

	_ = os.Remove(probe)

	p.add(diag.Check{
		ID: "node-data-dir", Title: "节点数据目录", Level: diag.LevelOK,
		Detail: p.dataDir + " 可写",
	})
}

// PortResult 是一次端口绑定的结果。
type PortResult struct {
	Port int
	Err  error
}

// recordPorts 记录端口绑定结果。
//
// 被占的端口是最常见的启动失败原因：80 被 nginx 占、7000 被别的
// frp 占、vhost 端口和入口端口撞在一起。
func (p *prober) recordPorts(results []PortResult) {
	var fails []string

	for _, r := range results {
		if r.Port <= 0 {
			continue
		}

		if r.Err != nil {
			fails = append(fails, fmt.Sprintf("%d（%v）", r.Port, r.Err))
		}
	}

	if len(fails) == 0 {
		ports := make([]string, 0, len(results))

		for _, r := range results {
			if r.Port > 0 {
				ports = append(ports, fmt.Sprintf("%d", r.Port))
			}
		}

		p.add(diag.Check{
			ID: "node-ports", Title: "节点端口绑定", Level: diag.LevelOK,
			Detail: "已绑定 " + strings.Join(ports, "、"),
		})

		return
	}

	// 找出冲突的端口号
	var nums []string

	for _, r := range results {
		if r.Err != nil && r.Port > 0 {
			nums = append(nums, fmt.Sprintf("%d", r.Port))
		}
	}

	p.add(diag.Check{
		ID: "node-ports", Title: "节点端口绑定", Level: diag.LevelFail,
		Detail: "以下端口绑定失败：" + strings.Join(fails, "；"),
		Cause:  "端口被其他进程占用，或没有权限绑定低位端口",
		Fix: []string{
			"查看谁占着：ss -tlnp | grep -E '" + strings.Join(nums, "|") + "'",
			"换端口重新部署：安装脚本加 --bind-port / --vhost-http-port / --entry-http-port 等参数",
			"绑 1024 以下的端口需要 root 或 capabilities",
		},
	})
}

// recordFrps 记录内嵌 frps 的状态。
func (p *prober) recordFrps(running bool, appliedVersion int, err error) {
	if err != nil {
		p.add(diag.Check{
			ID: "node-frps", Title: "内嵌 frps", Level: diag.LevelFail,
			Detail: "启动失败：" + err.Error(),
			Cause:  "配置不合法，或端口被占用",
			Fix: []string{
				"查看节点日志：journalctl -u ldfrpd-node -n 100",
				"确认 allow_ports 与 bind_port 未被其他服务占用",
			},
		})

		return
	}

	if !running {
		p.add(diag.Check{
			ID: "node-frps", Title: "内嵌 frps", Level: diag.LevelWarn,
			Detail: "当前未运行（可能还没收到控制台配置）",
			Cause:  "控制台尚未下发绑定配置，或节点刚启动",
			Fix:    []string{"等 30 秒让心跳完成一次；仍未启动就看节点日志"},
		})

		return
	}

	p.add(diag.Check{
		ID: "node-frps", Title: "内嵌 frps", Level: diag.LevelOK,
		Detail: fmt.Sprintf("运行中（配置版本 %d）", appliedVersion),
	})
}

// recordEntry 记录入口反向代理的状态。
func (p *prober) recordEntry(httpErr, httpsErr error, httpPort, httpsPort int) {
	if httpErr == nil && httpsErr == nil {
		p.add(diag.Check{
			ID: "node-entry", Title: "入口监听", Level: diag.LevelOK,
			Detail: fmt.Sprintf("HTTP %d / HTTPS %d 已就绪", httpPort, httpsPort),
		})

		return
	}

	var detail strings.Builder

	if httpErr != nil {
		fmt.Fprintf(&detail, "HTTP %d 失败：%v；", httpPort, httpErr)
	}

	if httpsErr != nil {
		fmt.Fprintf(&detail, "HTTPS %d 失败：%v；", httpsPort, httpsErr)
	}

	p.add(diag.Check{
		ID: "node-entry", Title: "入口监听", Level: diag.LevelFail,
		Detail: strings.TrimSuffix(detail.String(), "；"),
		Cause:  "端口被占用（常见：nginx 占着 80/443），或没有绑定权限",
		Fix: []string{
			"看谁占着：ss -tlnp | grep ':80 \\|:443 '",
			"换端口：重新部署时加 --entry-http-port / --entry-https-port",
			"绑低位端口需要 root",
		},
	})
}

// recordCert 记录证书状态。
func (p *prober) recordCert(version int, domains int, err error) {
	if err != nil {
		p.add(diag.Check{
			ID: "node-cert", Title: "节点证书", Level: diag.LevelWarn,
			Detail: "还没拿到证书：" + err.Error(),
			Cause:  "控制台尚未签发，或节点未完成注册",
			Fix:    []string{"稍等一次心跳；长期失败请检查控制台的证书配置"},
		})

		return
	}

	p.add(diag.Check{
		ID: "node-cert", Title: "节点证书", Level: diag.LevelOK,
		Detail: fmt.Sprintf("版本 %d，覆盖 %d 个域名", version, domains),
	})
}

// add 追加一条结果。
func (p *prober) add(c diag.Check) {
	p.mu.Lock()
	defer p.mu.Unlock()

	// 同 ID 的覆盖而不是追加，避免每次心跳都堆一条
	for i := range p.checks {
		if p.checks[i].ID == c.ID {
			p.checks[i] = c

			return
		}
	}

	p.checks = append(p.checks, c)
}

// snapshot 返回当前所有检查结果的副本。
func (p *prober) snapshot() []diag.Check {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]diag.Check, len(p.checks))
	copy(out, p.checks)

	return out
}

// checkPortFree 判断端口当前是否可绑。
//
// 只用于启动前的预检，不能用于「运行中」的判断。
func checkPortFree(ctx context.Context, addr string, port int) error {
	if port <= 0 {
		return nil
	}

	d := net.Dialer{Timeout: 800 * time.Millisecond}

	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(addr, fmt.Sprintf("%d", port)))
	if err != nil {
		// 连不上 = 没人监听 = 可用
		return nil
	}

	_ = conn.Close()

	return fmt.Errorf("端口 %d 已被占用", port)
}
