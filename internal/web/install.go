package web

import (
	"net/http"
	"strings"
)

// 节点安装脚本。
//
// 节点是有公网的机器（不然没法提供穿透服务），所以二进制直接从发布源下，
// 不由控制台转一道：省带宽、省控制台在线依赖，也不存在「控制台是什么架构
// 就只能给什么架构装」的限制。
//
// 控制台在这里只做一件事：把版本号和发布源地址填进脚本。

// installScriptData 是喂给脚本模板的变量。
type installScriptData struct {
	Version string
	Source  string
}

// installScript 输出节点安装脚本。
//
// 脚本不含机密：令牌由调用方通过参数传入，所以这个端点可以公开。
func (s *Server) installScript(w http.ResponseWriter, r *http.Request) {
	writeScript(w, s.nodeScriptBody())
}

// nodeScriptBody 渲染节点脚本，卸载入口也用它。
func (s *Server) nodeScriptBody() string {
	source := strings.TrimSpace(s.cfg.NodeSourceURL)
	if source == "" {
		source = defaultSourceURL
	}

	return renderInstallScript(installScriptData{
		Version: s.version,
		Source:  source,
	})
}

// defaultSourceURL 是默认发布源模板。
//
// 用 GitHub Releases：最通用，不依赖任何特定基础设施；
// 自建镜像只要改配置文件里的 node_source_url 一处。
const defaultSourceURL = "https://github.com/lingeringdawn/ldfrp-panel/releases/download/v{version}/ldfrpd-{os}-{arch}"

// renderInstallScript 把版本与发布源填进脚本。
func renderInstallScript(d installScriptData) string {
	out := nodeInstallScript
	out = strings.ReplaceAll(out, "__VERSION__", d.Version)
	out = strings.ReplaceAll(out, "__SOURCE__", d.Source)

	return out
}

// nodeInstallScript 是 /install-node.sh 的内容。
//
// 目标是「一条命令把机器变成节点」：下载、装成服务、启动。
// 不依赖包管理器，也不假设有 systemd。
const nodeInstallScript = `#!/bin/sh
# LDFRP 节点安装脚本
#
# 用法：
#   curl -fsSL https://<控制台>/install-node.sh | sh -s -- --panel=<控制台> --token=<令牌>
#
# 做四件事：识别架构、下载二进制、写服务定义、启动。

set -eu

PANEL=""
TOKEN=""
# 节点名只在首次注册时用；留空由控制台按编号命名
NODE_NAME=""
ARCH_OVERRIDE=""
SOURCE_OVERRIDE=""
BIN_DIR="/usr/local/bin"
PORTS=""
BIND_PORT="7000"
ENTRY_HTTP="80"
ENTRY_HTTPS="443"
UNINSTALL=""

# 由控制台在生成脚本时填入
VERSION="__VERSION__"
SOURCE="__SOURCE__"

usage() {
    cat <<"EOF"
用法: install-node.sh --panel=<控制台> --token=<令牌> [选项]

选项:
  --name=<名称>              节点名，只在首次注册时生效；留空按编号命名
  --arch=<架构>              不写则自动检测（amd64 / arm64 / arm）
  --source=<地址>            部署源，支持 {os} {arch} {version} 占位符
  --bind-port=<端口>         frps 服务端口，默认 7000
  --vhost-http-port=<端口>   frps HTTP vhost 端口，默认 8080
  --vhost-https-port=<端口>  frps HTTPS vhost 端口，默认 0（不启用）
  --entry-http-port=<端口>   节点 HTTP 入口，默认 80
  --entry-https-port=<端口>  节点 HTTPS 入口，默认 443
  --allow-ports=<范围>       TCP / UDP 隧道可用的端口段，默认 30000-39999
  --bin-dir=<目录>           安装目录，默认 /usr/local/bin
  --uninstall                卸载：停服务、删服务定义、删程序和数据

80/443 已经被别的服务占用时，用后两项改到别的端口。
EOF
    exit 1
}

for arg in "$@"; do
    case "$arg" in
        --panel=*)   PANEL="${arg#*=}" ;;
        --token=*)   TOKEN="${arg#*=}" ;;
        --name=*)    NODE_NAME="${arg#*=}" ;;
        --bin-dir=*) BIN_DIR="${arg#*=}" ;;
        --arch=*)    ARCH_OVERRIDE="${arg#*=}" ;;
        --source=*)  SOURCE_OVERRIDE="${arg#*=}" ;;
        --bind-port=*)        BIND_PORT="${arg#*=}"; PORTS="$PORTS --bind-port=${arg#*=}" ;;
        --vhost-http-port=*)  PORTS="$PORTS --vhost-http-port=${arg#*=}" ;;
        --vhost-https-port=*) PORTS="$PORTS --vhost-https-port=${arg#*=}" ;;
        --entry-http-port=*)  ENTRY_HTTP="${arg#*=}"; PORTS="$PORTS --entry-http-port=${arg#*=}" ;;
        --entry-https-port=*) ENTRY_HTTPS="${arg#*=}"; PORTS="$PORTS --entry-https-port=${arg#*=}" ;;
        --allow-ports=*)      PORTS="$PORTS --allow-ports=${arg#*=}" ;;
        --uninstall) UNINSTALL="1" ;;
        -h|--help)   usage ;;
        *)           echo "未知参数: $arg"; usage ;;
    esac
done
# 这些值会原样拼进 systemd 的 unit 文件。
#
# 一个换行就能往 unit 里加一条新指令，而 unit 是以 root 跑的，
# 等于给自己开了个后门。执行这个脚本本身就需要 root，但名字以后
# 可能由控制台自动填进来，不能留这条路。
for pair in "panel:$PANEL" "token:$TOKEN" "name:$NODE_NAME" "bin-dir:$BIN_DIR" "ports:$PORTS"; do
    key="${pair%%:*}"
    val="${pair#*:}"

    if [ "$(printf "%s" "$val" | tr -d '\n\r')" != "$val" ]; then
        echo "错误：--${key} 不能包含换行"
        exit 1
    fi
done


# 卸载不需要面板地址和令牌：它只是把本机装过的东西拆掉。
# 这条路径要尽量独立，面板连不上、令牌过期都不该妨碍清理。
# 输出函数在这里再定义一次：卸载分支位于 say 的正式定义之前，
# 直接调用会得到 "say: not found"。
say()  { printf '\033[32m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33m注意:\033[0m %s\n' "$*"; }

if [ "$UNINSTALL" = "1" ]; then
    say "正在卸载节点"

    if command -v systemctl >/dev/null 2>&1; then
        timeout 15 systemctl stop ldfrpd-node >/dev/null 2>&1 || true
        timeout 15 systemctl disable ldfrpd-node >/dev/null 2>&1 || true
    fi

    if [ -f /etc/systemd/system/ldfrpd-node.service ]; then
        rm -f /etc/systemd/system/ldfrpd-node.service
        command -v systemctl >/dev/null 2>&1 && systemctl daemon-reload >/dev/null 2>&1 || true
        say "已删除服务定义"
    fi

    # 不是 systemd 托管的情况，把可能还在跑的进程也停掉
    pkill -f "$BIN_DIR/ldfrpd --node" >/dev/null 2>&1 || true

    if [ -f "$BIN_DIR/ldfrpd" ]; then
        rm -f "$BIN_DIR/ldfrpd"
        say "已删除 $BIN_DIR/ldfrpd"
    fi

      if [ -d /var/lib/ldfrp-node ]; then
          rm -rf /var/lib/ldfrp-node
          say "已删除数据目录 /var/lib/ldfrp-node"
      fi

      # 老版本装的节点把数据放在 /var/lib/ldfrp，和面板共用同一个目录。
      # 那里可能还有面板的数据库和证书，只清属于节点的那个文件。
      if [ -f /var/lib/ldfrp/node-state.json ]; then
          rm -f /var/lib/ldfrp/node-state.json
          say "已删除旧数据文件 /var/lib/ldfrp/node-state.json"
      fi
    fi

    echo
    say "节点已卸载。"
    echo
    echo "  面板上这台机器还会显示为离线，可以到「节点」页把它删掉。"
    echo "  云防火墙放行的端口不会自动关闭，需要时到云控制台关掉。"
    echo
    exit 0
fi

[ -n "$PANEL" ] || usage
[ -n "$TOKEN" ] || usage

PANEL="${PANEL%/}"

say()  { printf '\033[32m==>\033[0m %s\n' "$*"; }

# 需要用户去云控制台放行的端口。
#
# 这是整个部署里唯一「项目替你做不到」的事：云防火墙只有账号主人能改。
# 所以必须在动手前就说清楚，而不是装完了让人猜为什么连不上。
required_ports() {
    ports=""

    [ "$BIND_PORT" -gt 0 ] 2>/dev/null && ports="$ports $BIND_PORT"
    [ "$ENTRY_HTTP" -gt 0 ] 2>/dev/null && ports="$ports $ENTRY_HTTP"
    [ "$ENTRY_HTTPS" -gt 0 ] 2>/dev/null && ports="$ports $ENTRY_HTTPS"

    echo "$ports" | sed "s/^ *//;s/  */、/g"
}

# 端口清单，只在真需要时展示（负数或 0 表示不启用）
show_ports() {
    echo
    echo "  本节点会用到的端口："
    echo "    $BIND_PORT        frpc 接入（必须公网可达）"

    [ "$ENTRY_HTTP" -gt 0 ] 2>/dev/null && \
        echo "    $ENTRY_HTTP        HTTP 入口（用户访问隧道）"

    [ "$ENTRY_HTTPS" -gt 0 ] 2>/dev/null && \
        echo "    $ENTRY_HTTPS       HTTPS 入口"

    echo "    30000-39999  隧道端口池（TCP / UDP 隧道用）"
    echo "    内部 vhost 端口只监听 127.0.0.1，不用放行"
    echo
}
warn() { printf '\033[33m警告:\033[0m %s\n' "$*"; }
die()  { printf '\033[31m错误:\033[0m %s\n' "$*" >&2; exit 1; }

# ---- 环境检查 ----

[ "$(id -u)" = "0" ] || die "需要 root 权限，请用 sudo 执行"

case "$(uname -s)" in
    Linux) OS="linux" ;;
    *) die "目前只支持 Linux" ;;
esac

if [ -n "$ARCH_OVERRIDE" ]; then
    # 控制台里显式选了架构：用它，不再自动检测
    ARCH="$ARCH_OVERRIDE"
    say "使用指定的架构 $ARCH"
else
    ARCH="$(uname -m)"
    case "$ARCH" in
        x86_64|amd64)  ARCH="amd64" ;;
        aarch64|arm64) ARCH="arm64" ;;
        armv7l|armv7)  ARCH="arm" ;;
        armv6l)        ARCH="armv6" ;;
        *) die "不支持的架构: $ARCH" ;;
    esac
fi

say "系统 $OS/$ARCH，版本 $VERSION"

# 先说清楚需要用户做什么：放行端口只有账号主人能改，
# 项目替不了。放在动手前，装完才发现连不上最浪费时间。
show_ports
echo "  ⚠ 需要先在云控制台 / 防火墙放行：$(required_ports)、30000-39999"
echo "    没放行的后果：节点能上线、面板显示正常，但客户端连不上、隧道访问不了。"
echo

# ---- 下载 ----

# 控制台指定了源就用它覆盖脚本里的默认值
if [ -n "$SOURCE_OVERRIDE" ]; then
    SOURCE="$SOURCE_OVERRIDE"
fi

# 默认从面板拿程序。
#
# 面板第一次收到请求时回源下载并缓存，之后所有机器都从面板取：
# 几十台机器只走一次外网，内网隔离的环境也能装。
# 面板自己拿不到时，SOURCE 里配的公开地址作为兜底。
if [ -z "$SOURCE_OVERRIDE" ] && [ -n "$PANEL" ]; then
    SOURCE="$PANEL/dl/{os}/{arch}"
fi

# 没写占位符的源当作直链，原样使用
case "$SOURCE" in
    *"{arch}"*|*"{os}"*|*"{version}"*)
        URL="$(printf '%s' "$SOURCE" | sed -e "s/{os}/$OS/g" -e "s/{arch}/$ARCH/g" -e "s/{version}/$VERSION/g")"
        ;;
    *) URL="$SOURCE" ;;
esac

say "下载 $URL"

TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT

# 官方源在国内常常慢到不可用（实测 25MB 要几分钟以上），
# 所以同一个文件依次试几个公开加速镜像。这不是「回退到别的来源」，
# 拿到的永远是同一个 Release 产物，只是换条路走。
download() {
    # 只对 GitHub 地址试镜像：面板自己的 /dl/ 地址套上去只会拿到 403/404，
# 还会把真实原因盖掉。
CANDIDATES="$URL"

case "$URL" in
    *github.com*|*githubusercontent.com*)
        CANDIDATES="$URL https://ghfast.top/$URL https://gh-proxy.com/$URL"
        ;;
esac

for u in $CANDIDATES; do
        printf '    尝试 %s\n' "$u"

        if command -v curl >/dev/null 2>&1; then
            curl -fL --retry 2 --connect-timeout 15 --max-time 180 -sS "$u" -o "$TMP" && return 0
        elif command -v wget >/dev/null 2>&1; then
            wget -q -T 15 -O "$TMP" "$u" && return 0
        else
            die "系统里没有 curl 也没有 wget"
        fi
    done

    return 1
}

download || die "下载失败：官方源与镜像都不通，请检查网络，或用 --source 指定可用地址"

[ -s "$TMP" ] || die "下载到的文件是空的"
chmod 0755 "$TMP"

# 先试跑一次：架构不匹配在这里就能发现，而不是等服务起不来
if ! "$TMP" --version >/dev/null 2>&1; then
    die "下载的程序无法在本机运行（架构 $ARCH 可能不对）"
fi

mkdir -p "$BIN_DIR"
mv "$TMP" "$BIN_DIR/ldfrpd"
trap - EXIT

say "已安装 $BIN_DIR/ldfrpd"

# 节点数据以前和面板放在同一个 /var/lib/ldfrp 下，从这台机器上卸节点会连
# 面板的数据库一起删掉。改到单独目录。
#
# 首次按新方式安装时，把旧位置的状态迁过来——里面是节点自己的身份，
# 丢了就得重新注册。
if [ -f /var/lib/ldfrp/node-state.json ] && [ ! -f /var/lib/ldfrp-node/node-state.json ]; then
    mkdir -p /var/lib/ldfrp-node
    cp /var/lib/ldfrp/node-state.json /var/lib/ldfrp-node/node-state.json
    say "已把节点状态迁移到 /var/lib/ldfrp-node"
fi

# ---- 服务 ----

if [ -d /run/systemd/system ]; then
    say "注册 systemd 服务…"

    cat > /etc/systemd/system/ldfrpd-node.service <<EOF
[Unit]
Description=LDFRP Node
Documentation=$PANEL
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# 显式指定数据目录：systemd 系统服务没有 $HOME，
# 让程序自己推会失败
ExecStart=$BIN_DIR/ldfrpd --node --panel-url=$PANEL --token=$TOKEN --data /var/lib/ldfrp-node --name=$NODE_NAME$PORTS
Restart=always
RestartSec=5s
NoNewPrivileges=true
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
EOF

    systemctl daemon-reload
    systemctl enable ldfrpd-node >/dev/null 2>&1 || true
    systemctl restart ldfrpd-node

    sleep 2

    if systemctl is-active --quiet ldfrpd-node; then
        say "服务已启动"
        echo
        echo "  查看状态  systemctl status ldfrpd-node"
        echo "  查看日志  journalctl -u ldfrpd-node -f"
    else
        warn "服务启动失败，最近的日志："
        journalctl -u ldfrpd-node -n 20 --no-pager || true
        exit 1
    fi
else
    warn "没有 systemd，请自行托管这条命令："
    echo
    echo "  $BIN_DIR/ldfrpd --node --panel-url=$PANEL --token=$TOKEN --data /var/lib/ldfrp-node --name=$NODE_NAME$PORTS"
    echo
fi

echo
say "完成。回到控制台的「节点」页，30 秒内应该能看到它上线。"
echo

# 结尾再强调一次：这是唯一需要用户去云控制台做的事
echo "  还需要你确认一件事（项目无法代做）："
echo "    在云控制台 / 防火墙放行入站：$(required_ports)、30000-39999"
echo
echo "  验证办法（在另一台机器上）："
echo "    curl -v telnet://<本机公网IP>:$BIND_PORT"
echo "    能连上说明放行成功；一直卡住说明被防火墙挡了。"
echo
`
