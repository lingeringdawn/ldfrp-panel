// Package diag 定义诊断结果的通用类型。
//
// 单独抽一个包是为了打破循环依赖：store 要存检查结果，
// selfcheck 要读 store，两者都得引用同一套类型。
//
// 这里的每一条都来自真实踩过的坑：数据目录不可写、端口被占、
// 域名解析到别处、安全组没放行、国内 HTTP 被备案拦截……
// 这些问题的共同点是「现象离原因很远」——用户看到的是隧道不通，
// 真正的原因可能在 DNS、在防火墙、在一个没导入的根证书。
//
// 检查项不只要能判断对错，还要给出「怎么办」。
package diag

import (
	"fmt"
	"strings"
)

// Level 是检查结果的严重程度。
type Level string

const (
	// LevelOK 表示没问题
	LevelOK Level = "ok"
	// LevelWarn 表示能用，但有隐患或体验问题
	LevelWarn Level = "warn"
	// LevelFail 表示这条不通，功能会受影响
	LevelFail Level = "fail"
)

// Check 是一条检查结果。
type Check struct {
	// ID 用于在页面上定位，也方便以后加「重新检查」的单点刷新
	ID string `json:"id"`

	// Title 一句话说清检查了什么
	Title string `json:"title"`

	Level Level `json:"level"`

	// Detail 是观察到的事实，尽量带具体数值
	Detail string `json:"detail"`

	// Cause 是推测的原因
	Cause string `json:"cause,omitempty"`

	// Fix 是怎么办，可能有多条
	Fix []string `json:"fix,omitempty"`
}

// Report 是一次自检的完整结果。
type Report struct {
	Checks []Check

	// 按级别统计，页面用来画概览
	OKCount   int
	WarnCount int
	FailCount int
}

// New 创建一个报告收集器。
func New() *Report {
	return &Report{}
}

// Add 追加一条检查。
func (r *Report) Add(c Check) *Report {
	switch c.Level {
	case LevelOK:
		r.OKCount++
	case LevelWarn:
		r.WarnCount++
	case LevelFail:
		r.FailCount++
	}

	r.Checks = append(r.Checks, c)

	return r
}

// OK 是 LevelOK 的简写。
func (r *Report) OKCheck(id, title, detail string) *Report {
	return r.Add(Check{ID: id, Title: title, Level: LevelOK, Detail: detail})
}

// Warn 是 LevelWarn 的简写。
func (r *Report) Warn(id, title, detail, cause string, fix ...string) *Report {
	return r.Add(Check{
		ID: id, Title: title, Level: LevelWarn,
		Detail: detail, Cause: cause, Fix: fix,
	})
}

// Fail 是 LevelFail 的简写。
func (r *Report) Fail(id, title, detail, cause string, fix ...string) *Report {
	return r.Add(Check{
		ID: id, Title: title, Level: LevelFail,
		Detail: detail, Cause: cause, Fix: fix,
	})
}

// HasProblem 表示有没有需要处理的项。
func (r *Report) HasProblem() bool {
	return r.WarnCount > 0 || r.FailCount > 0
}

// Summary 是一句话结论，给页面顶部用。
func (r *Report) Summary() string {
	switch {
	case r.FailCount > 0:
		return fmt.Sprintf("有 %d 项不通，功能会受影响", r.FailCount)
	case r.WarnCount > 0:
		return fmt.Sprintf("有 %d 项需要留意", r.WarnCount)
	default:
		return "全部检查通过"
	}
}

// 常见解决办法的复用片段。

// fixFirewall 返回放行端口的提示。
func FixFirewall(ports []string) []string {
	list := strings.Join(ports, "、")

	return []string{
		fmt.Sprintf("确认云服务商的安全组 / 防火墙已放行：%s", list),
		"国内服务器还要注意：未备案域名走 HTTP（明文）会被运营商拦截，改用 HTTPS 入口",
		"用 curl 从外网验证：curl -v telnet://<公网IP>:<端口>",
	}
}

// fixDNS 返回 DNS 相关的提示。
func FixDNS(domain, wantIP string) []string {
	return []string{
		fmt.Sprintf("把 %s 解析到 %s", domain, wantIP),
		"如果用了 CDN / 云代理（例如 Cloudflare 的橙云），回源地址要指向节点，而不是代理节点自己",
		"改完用 dig 或 nslookup 确认：解析结果应该是节点 IP",
	}
}

// fixCert 返回证书相关的提示。
func FixCert(caPath string) []string {
	return []string{
		"把根证书导入系统或浏览器，之后所有隧道域名都是绿锁",
		fmt.Sprintf("根证书路径：%s", caPath),
		"macOS：双击导入「钥匙串」，设为「始终信任」",
		"Windows：双击 → 安装证书 → 受信任的根证书颁发机构",
		"Linux：复制到 /usr/local/share/ca-certificates/ 后执行 update-ca-certificates",
	}
}
