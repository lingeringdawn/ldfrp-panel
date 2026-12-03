package config

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// InitOptions 是交互式初始化收集到的结果。
type InitOptions struct {
	File *File
	Path string
}

// RunInit 是 `ldfrpd init` 的实现。
//
// 目标：第一次部署的人不用查文档也能配出一个能用的实例。
// 所有问题都有默认值，一路回车即可。
func RunInit(in io.Reader, out io.Writer) (*InitOptions, error) {
	r := bufio.NewReader(in)

	fmt.Fprintln(out, "LDFRP 初始化")
	fmt.Fprintln(out, "直接回车使用方括号里的默认值。")
	fmt.Fprintln(out)

	// ---- 角色 ----
	//
	// 只有两种角色。控制台永远不带 frps，穿透能力由节点提供，
	// 节点从控制台「节点」页生成命令后部署到别的机器。
	fmt.Fprintln(out, "这台机器要做什么？")
	fmt.Fprintln(out, "  1) 控制台（默认）：管理用户和隧道，在这里添加节点")
	fmt.Fprintln(out, "  2) 节点：接入已有的控制台，提供穿透出口")
	fmt.Fprintln(out)

	role := ask(r, out, "选择", "1")

	var f File

	switch role {
	case "2":
		f.Mode = ModeNode
	default:
		f.Mode = ModePanel
	}

	// ---- 仅节点 ----
	if f.Mode == ModeNode {
		return initNode(r, out, &f)
	}

	// ---- 监听地址 ----
	fmt.Fprintln(out)
	fmt.Fprintln(out, "控制台监听地址。默认 8443 端口，不需要 root 权限。")
	f.Listen = ask(r, out, "监听地址", ":8443")

	// ---- 面板域名与证书 ----
	//
	// 面板是要在公网上给人打开的，那就必须有公信证书：浏览器不认的
	// 地址没人会继续用，而「让每个访问者装一张根证书」根本不可能。
	//
	// 公信证书只有带域名才申请得到，所以域名是基础配置，不是可选项。
	fmt.Fprintln(out)
	fmt.Fprintln(out, "面板的访问域名。公网访问必须配，浏览器要有公信证书才不会报警。")
	fmt.Fprintln(out, "留空表示先只在本机/内网用，之后可以回来改这个文件，或者在面板里补。")

	ip := detectPublicIP()
	if ip != "" {
		fmt.Fprintf(out, "这台机器的公网地址看起来是 %s。\n", ip)
		fmt.Fprintf(out, "申请证书前，先把域名的 A 记录指向它：%s → %s\n", "你的域名", ip)
	} else {
		fmt.Fprintln(out, "申请证书前，先把域名的 A 记录指向这台机器的公网地址。")
	}

	fmt.Fprintln(out, "这一步不能省：Let's Encrypt 要从外面访问这个域名的 80 端口来确认")
	fmt.Fprintln(out, "域名归你所有。解析没生效的话，证书申请会直接失败。")

	f.Domain = normalizeDomain(ask(r, out, "域名（如 panel.example.com）", ""))

	if f.Domain != "" {
		if ip != "" {
			fmt.Fprintf(out, "\n  确认 %s 已经指向 %s，并且 80 端口对公网开放。\n", f.Domain, ip)
		} else {
			fmt.Fprintf(out, "\n  确认 %s 已经指向这台机器，并且 80 端口对公网开放。\n", f.Domain)
		}

		fmt.Fprintln(out)
		fmt.Fprintln(out, "邮箱可以留空。填了，CA 在续期失败或政策变更时会发邮件；")
		fmt.Fprintln(out, "不填也不影响签发，到期由面板自己在自检里提醒。")
		f.ACMEEmail = ask(r, out, "邮箱（可留空）", "")
	} else {
		fmt.Fprintln(out, "  没有域名就申请不到公信证书，面板只能提供 HTTP。")
		fmt.Fprintln(out, "  内网自用可以，公网开放不行。")
	}

	// ---- 数据目录 ----
	//
	// 这里为止就是「能跑起来」所需的全部。
	//
	// 隧道域名后缀、隧道证书、二进制下载源都不问：它们属于部署成型
	// 之后再定的事，全在面板里配，配完立刻生效，不用回来改文件重启。
	home, _ := os.UserHomeDir()
	defData := filepath.Join(home, ".ldfrp")

	fmt.Fprintln(out)
	f.DataDir = ask(r, out, "数据目录", defData)

	return finish(r, out, &f)
}

// initNode 收集节点模式的配置。
func initNode(r *bufio.Reader, out io.Writer, f *File) (*InitOptions, error) {
	fmt.Fprintln(out)
	f.PanelURL = normalizePanelURL(ask(r, out, "控制台地址（如 https://panel.example.com）", ""))

	if f.PanelURL == "" {
		return nil, fmt.Errorf("节点模式必须填写控制台地址")
	}

	fmt.Fprintln(out)
	fmt.Fprintln(out, "部署令牌在控制台的「节点」页点「添加节点」生成，30 分钟内有效。")
	f.NodeToken = ask(r, out, "部署令牌", "")

	if f.NodeToken == "" {
		return nil, fmt.Errorf("节点模式必须填写部署令牌")
	}

	home, _ := os.UserHomeDir()
	f.DataDir = ask(r, out, "数据目录", filepath.Join(home, ".ldfrp"))

	return finish(r, out, f)
}

// finish 决定配置写到哪里。
//
// 复用同一个 reader：换成新的会把前面已经缓冲的输入丢掉，
// 表现就是「明明填了却全用了默认值」。
func finish(r *bufio.Reader, out io.Writer, f *File) (*InitOptions, error) {
	defPath := "/etc/ldfrp/ldfrpd.toml"

	if os.Geteuid() != 0 {
		// 普通用户写不了 /etc，放到自己的目录下
		home, _ := os.UserHomeDir()
		defPath = filepath.Join(home, ".ldfrp", "ldfrpd.toml")
	}

	fmt.Fprintln(out)
	path := ask(r, out, "配置文件路径", defPath)

	path = expandHome(path)

	if err := WriteFile(path, f); err != nil {
		return nil, err
	}

	fmt.Fprintf(out, "\n已写入 %s\n\n", path)

	printNextSteps(out, f, path)

	return &InitOptions{File: f, Path: path}, nil
}

// printNextSteps 打印启动方式。
func printNextSteps(out io.Writer, f *File, path string) {
	fmt.Fprintln(out, "接下来：")

	exe, err := os.Executable()
	if err != nil {
		exe = "ldfrpd"
	}

	if f.Mode == ModeNode {
		fmt.Fprintf(out, "  直接运行  %s --config %s\n", exe, path)
	} else {
		fmt.Fprintf(out, "  直接运行  %s --config %s\n", exe, path)

		if f.Domain != "" {
			fmt.Fprintln(out, "            首次访问会自动申请证书：80 端口要能被 Let's Encrypt 访问到")
		} else {
			fmt.Fprintln(out, "            没有域名就没有公信证书，面板只能提供 HTTP")
			fmt.Fprintln(out, "            公网开放前把 domain 和 acme_email 填上，或者重跑 init")
		}

		fmt.Fprintln(out)
		fmt.Fprintln(out, "  第一次打开面板用启动日志里打印的密码登录，或者在启动时加 --admin-password 指定。")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "  剩下的都在面板里配：隧道域名后缀在「节点」页按节点填，")
		fmt.Fprintln(out, "  隧道证书在「设置 → 隧道证书」里申请，配完立刻生效。")
	}

	if os.Geteuid() == 0 && dirExists("/run/systemd/system") {
		fmt.Fprintln(out)
		fmt.Fprintln(out, "  装成服务：")
		fmt.Fprintln(out, "    sudo cp "+path+" /etc/ldfrp/ldfrpd.toml")
		fmt.Fprintln(out, "    sudo systemctl enable --now ldfrpd")
	}

	fmt.Fprintln(out)
}

// ask 提一个问题并读取一行，空输入时返回默认值。
func ask(r *bufio.Reader, out io.Writer, prompt, def string) string {
	if def != "" {
		fmt.Fprintf(out, "  %s [%s]: ", prompt, def)
	} else {
		fmt.Fprintf(out, "  %s: ", prompt)
	}

	line, err := r.ReadString('\n')
	if err != nil && line == "" {
		return def
	}

	line = strings.TrimSpace(line)

	if line == "" {
		return def
	}

	return line
}

// expandHome 展开开头的一~。
func expandHome(path string) string {
	path = strings.TrimSpace(path)

	if !strings.HasPrefix(path, "~") {
		return path
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}

	return filepath.Join(home, strings.TrimPrefix(path, "~"))
}

// dirExists 判断目录是否存在。
func dirExists(p string) bool {
	info, err := os.Stat(p)

	return err == nil && info.IsDir()
}

// normalizeDomain 去掉协议与路径，只留主机名。
func normalizeDomain(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	v = strings.TrimPrefix(v, "https://")
	v = strings.TrimPrefix(v, "http://")

	if i := strings.IndexByte(v, '/'); i > 0 {
		v = v[:i]
	}

	return strings.TrimSuffix(v, ".")
}

// normalizePanelURL 规范化控制台地址。
func normalizePanelURL(v string) string {
	v = strings.TrimSpace(v)

	if v == "" {
		return ""
	}

	if !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
		v = "https://" + v
	}

	return strings.TrimRight(v, "/")
}

var _ = strconv.Itoa
