package web

import (
	"net/http"
	"strings"
)

// 客户端安装脚本。
//
// 与节点不同，客户端跑在用户自己的电脑上，所以：
//   - 不要求 root
//   - 装到 ~/.local/bin
//   - 用用户级服务（systemd --user / launchd），开机自动运行
//
// 二进制同样从发布源下载，控制台只负责把版本号和源填进脚本。

// installAgent 输出客户端安装脚本。
func (s *Server) installAgent(w http.ResponseWriter, r *http.Request) {
	writeScript(w, s.agentScriptBody())
}

// agentScriptBody 渲染客户端脚本，卸载入口也用它。
func (s *Server) agentScriptBody() string {
	source := strings.TrimSpace(s.cfg.NodeSourceURL)
	if source == "" {
		source = defaultSourceURL
	}

	body := strings.ReplaceAll(agentInstallScript, "__VERSION__", s.version)
	body = strings.ReplaceAll(body, "__SOURCE__", source)

	return body
}

const agentInstallScript = `#!/bin/sh
# LDFRP 客户端安装脚本
#
# 用法：
#   curl -fsSL https://<控制台>/install-agent.sh | sh -s -- --panel=<控制台> --token=<令牌>
#
# 不需要 root，装到 ~/.local/bin，注册用户级服务开机自启。

set -eu

PANEL=""
TOKEN=""
BIN_DIR="$HOME/.local/bin"
UPGRADE=0
REBIND=0
UNINSTALL=0
SOURCE_OVERRIDE=""

VERSION="__VERSION__"
SOURCE="__SOURCE__"

usage() {
    cat <<"EOF"
用法:
  # 首次安装 / 绑定新设备
  install-agent.sh --panel=<控制台> --token=<令牌>

  # 只更新程序（保留身份，适合装了旧版本）
  install-agent.sh --panel=<控制台> --upgrade

  # 只换绑定（程序不动，换一套身份）
  install-agent.sh --panel=<控制台> --token=<令牌> --rebind

选项:
  --bin-dir=<目录>   安装目录，默认 ~/.local/bin
  --uninstall        卸载：停服务、删服务定义、删程序和数据

令牌在面板的「设备」页点「添加设备」生成，10 分钟内有效。
EOF
    exit 1
}

for arg in "$@"; do
    case "$arg" in
        --panel=*)     PANEL="${arg#*=}" ;;
        --token=*)      TOKEN="${arg#*=}" ;;
        --bin-dir=*)   BIN_DIR="${arg#*=}" ;;
        --source=*)    SOURCE_OVERRIDE="${arg#*=}" ;;
        --upgrade)     UPGRADE=1 ;;
        --rebind)      REBIND=1 ;;
        --uninstall)    UNINSTALL=1 ;;
        -h|--help)     usage ;;
        *)             echo "未知参数: $arg"; usage ;;
    esac
done

# 卸载：把本机装过的客户端拆干净。
#
# 不要求面板地址和令牌——清理不该依赖网络，也不该因为账号被删就做不到。
# 输出函数在这里再定义一次：卸载分支位于 say 的正式定义之前，
# 直接调用会得到 "say: not found"。
say()  { printf '\033[32m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33m注意:\033[0m %s\n' "$*"; }
die()  { printf '\033[31m错误:\033[0m %s\n' "$*"; exit 1; }

if [ "$UNINSTALL" = "1" ]; then
    say "正在卸载设备客户端"

    # 三种托管方式都试一遍：root 的系统服务、普通用户的用户服务、以及 nohup
    if command -v systemctl >/dev/null 2>&1; then
        timeout 10 systemctl stop ldfrpd-agent >/dev/null 2>&1 || true
        timeout 10 systemctl disable ldfrpd-agent >/dev/null 2>&1 || true
        timeout 10 systemctl --user stop ldfrpd-agent >/dev/null 2>&1 || true
        timeout 10 systemctl --user disable ldfrpd-agent >/dev/null 2>&1 || true
    fi

    for unit in /etc/systemd/system/ldfrpd-agent.service "$HOME/.config/systemd/user/ldfrpd-agent.service"; do
        if [ -f "$unit" ]; then
            rm -f "$unit"
            say "已删除服务定义 $unit"
        fi
    done

    if command -v systemctl >/dev/null 2>&1; then
        systemctl daemon-reload >/dev/null 2>&1 || true
        systemctl --user daemon-reload >/dev/null 2>&1 || true
    fi

    if command -v launchctl >/dev/null 2>&1; then
        launchctl unload "$HOME/Library/LaunchAgents/com.ldfrp.agent.plist" >/dev/null 2>&1 || true
        rm -f "$HOME/Library/LaunchAgents/com.ldfrp.agent.plist"
    fi

    pkill -f "$BIN_DIR/ldfrpd --mode agent" >/dev/null 2>&1 || true
    pkill -f "$BIN_DIR/ldfrpd --agent" >/dev/null 2>&1 || true

    if [ -f "$BIN_DIR/ldfrpd" ]; then
        rm -f "$BIN_DIR/ldfrpd"
        say "已删除 $BIN_DIR/ldfrpd"
    fi

    if [ -d "$HOME/.ldfrp" ]; then
        rm -rf "$HOME/.ldfrp"
        say "已删除数据目录 $HOME/.ldfrp"
    fi

    echo
    say "设备客户端已卸载。"
    echo
    echo "  面板上这台设备还会显示为离线，可以到「设备」页把它删掉。"
    echo "  如果之前加过开机自启项，已经一并移除。"
    echo
    exit 0
fi

[ -n "$PANEL" ] || usage

# 参数组合校验：升级模式不需要令牌，绑定模式必须有
if [ "$UPGRADE" = "0" ] && [ -z "$TOKEN" ]; then
    usage
fi

if [ "$UPGRADE" = "1" ] && [ "$REBIND" = "1" ]; then
    die "--upgrade 和 --rebind 不能一起用：一个是保留身份换程序，一个是保留程序换身份"
fi

PANEL="${PANEL%/}"

say()  { printf '\033[32m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33m警告:\033[0m %s\n' "$*"; }
die()  { printf '\033[31m错误:\033[0m %s\n' "$*" >&2; exit 1; }

# ---- 环境 ----

case "$(uname -s)" in
    Linux)  OS="linux" ;;
    Darwin) OS="darwin" ;;
    *) die "目前支持 Linux 与 macOS；Windows 请用 install-agent.ps1" ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
    x86_64|amd64)  ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
    *) die "不支持的架构: $ARCH" ;;
esac

say "系统 $OS/$ARCH，版本 $VERSION"

# ---- 先停掉旧实例 ----
#
# 升级和重绑都是「替换现有安装」，不先停会出现两个进程抢同一份状态文件，
# 表现为「更新完了但还在跑旧版本」。

stop_existing() {
    if [ "$OS" = "linux" ]; then
        timeout 10 systemctl stop ldfrpd-agent >/dev/null 2>&1 || true
        timeout 10 systemctl --user stop ldfrpd-agent >/dev/null 2>&1 || true
    fi

    # 兜底：手动跑起来的进程
    if command -v pkill >/dev/null 2>&1; then
        pkill -f "ldfrpd --mode agent" >/dev/null 2>&1 || true
    fi

    sleep 1
}

if [ -f "$BIN_DIR/ldfrpd" ] || [ -f "$HOME/.ldfrp/agent-state.json" ]; then
    say "停止现有实例…"
    stop_existing
fi

# ---- 下载 ----

# 默认从面板拿程序：面板缓存后，多台机器只回源一次。
# 装的时候用 --source 指定别的地址可以覆盖。
if [ -z "$SOURCE_OVERRIDE" ] && [ -n "$PANEL" ]; then
    SOURCE="$PANEL/dl/{os}/{arch}"
fi

URL="$(printf '%s' "$SOURCE" | sed -e "s/{os}/$OS/g" -e "s/{arch}/$ARCH/g" -e "s/{version}/$VERSION/g")"
say "下载 $URL"

TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT

# 国内直连 GitHub 常常慢到不可用，依次试几个公开镜像。
#
# 只对 GitHub 地址这么做：镜像是给 GitHub 用的，套在面板自己的 /dl/
# 地址上只会得到 403/404，还会把真正的原因盖掉。
download() {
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

download || die "下载失败：官方源与镜像都不通，请检查网络"

[ -s "$TMP" ] || die "下载到的文件是空的"
chmod 0755 "$TMP"

# 架构不匹配在这里就暴露，而不是等服务起不来
"$TMP" --version >/dev/null 2>&1 || die "下载的程序无法在本机运行（架构 $ARCH 可能不对）"

mkdir -p "$BIN_DIR"
mv "$TMP" "$BIN_DIR/ldfrpd"
trap - EXIT

say "已安装 $BIN_DIR/ldfrpd"

case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *) warn "$BIN_DIR 不在 PATH 中，如需直接调用可加入 ~/.profile 或 ~/.zshrc" ;;
esac

# ---- 绑定 ----
#
# 两种模式，对身份的处理正好相反：
#   --upgrade  保留本地身份，只换程序（装了旧版本时用）
#   --rebind   丢掉本地身份，用新令牌重来（换了账号、或者面板上删过设备）

DATA_DIR="$HOME/.ldfrp"

if [ "$UPGRADE" = "1" ]; then
    if [ ! -f "$DATA_DIR/agent-state.json" ]; then
        die "本机还没有绑定过设备，--upgrade 需要已有身份。首次安装请用 --token"
    fi

    say "保留现有身份，只更新程序"
else
    if [ "$REBIND" = "1" ]; then
        say "正在重新绑定（会丢弃本地已有身份）…"
        FORCE="--force-pair"
    else
        if [ -f "$DATA_DIR/agent-state.json" ]; then
            warn "本机已经绑定过。要换绑定请加 --rebind，只更新程序请用 --upgrade"
            die "已存在绑定，未做任何改动"
        fi

        say "正在绑定…"
        FORCE=""
    fi

    if timeout 60 "$BIN_DIR/ldfrpd" --mode agent --panel-url "$PANEL" --token "$TOKEN" \
            --data "$DATA_DIR" --once-pair $FORCE 2>&1 | tail -3; then
        say "绑定成功"
    else
        die "绑定失败，请确认令牌是否过期、控制台地址是否可达"
    fi
fi

# ---- 注册成服务 ----
#
# 三种情况分开处理，不能一律调 systemctl --user：
#   root              用系统级服务（root 本来就没有 user session）
#   普通用户 + 有会话  用 systemd --user（注销后靠 linger 继续跑）
#   其他              nohup 后台跑，并给出开机自启的提示
#
# 关键在于「判断」本身也要带超时：没有 user session 时
# systemctl --user 会一直等 dbus，把整个脚本卡死。

has_user_session() {
    [ -d /run/systemd/system ] || return 1
    [ -n "${XDG_RUNTIME_DIR:-}" ] || return 1
    timeout 3 systemctl --user show-environment >/dev/null 2>&1
}

install_system_service() {
    say "注册系统服务（当前是 root）…"

    cat > /etc/systemd/system/ldfrpd-agent.service <<EOF
[Unit]
Description=LDFRP Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$BIN_DIR/ldfrpd --mode agent --panel-url=$PANEL --data=$HOME/.ldfrp
Restart=always
RestartSec=10s

[Install]
WantedBy=multi-user.target
EOF

    systemctl daemon-reload
    systemctl enable ldfrpd-agent >/dev/null 2>&1 || true
    systemctl restart ldfrpd-agent

    sleep 2

    if systemctl is-active --quiet ldfrpd-agent; then
        say "服务已启动"
        echo
        echo "  查看状态  systemctl status ldfrpd-agent"
        echo "  查看日志  journalctl -u ldfrpd-agent -f"
    else
        warn "服务启动失败："
        journalctl -u ldfrpd-agent -n 15 --no-pager 2>/dev/null || true
        return 1
    fi
}

install_user_service() {
    say "注册 systemd 用户服务…"

    mkdir -p "$HOME/.config/systemd/user"

    cat > "$HOME/.config/systemd/user/ldfrpd-agent.service" <<EOF
[Unit]
Description=LDFRP Agent
After=network-online.target

[Service]
Type=simple
ExecStart=$BIN_DIR/ldfrpd --mode agent --panel-url=$PANEL --data=%h/.ldfrp
Restart=always
RestartSec=10s

[Install]
WantedBy=default.target
EOF

    timeout 10 systemctl --user daemon-reload
    timeout 10 systemctl --user enable ldfrpd-agent >/dev/null 2>&1 || true
    timeout 10 systemctl --user restart ldfrpd-agent

    # 没登录时也让服务跑起来
    timeout 10 loginctl enable-linger "$(id -un)" 2>/dev/null || \
        warn "没能启用 linger，注销后服务会停止。可执行 sudo loginctl enable-linger $(id -un) 修正"

    sleep 2

    if timeout 5 systemctl --user is-active --quiet ldfrpd-agent; then
        say "服务已启动"
        echo
        echo "  查看状态  systemctl --user status ldfrpd-agent"
        echo "  查看日志  journalctl --user -u ldfrpd-agent -f"
    else
        warn "服务启动失败："
        timeout 5 journalctl --user -u ldfrpd-agent -n 15 --no-pager 2>/dev/null || true
        return 1
    fi
}

install_nohup() {
    warn "没有可用的服务管理器，改为后台运行"

    mkdir -p "$HOME/.ldfrp"

    nohup "$BIN_DIR/ldfrpd" --mode agent --panel-url "$PANEL" --data "$HOME/.ldfrp" \
        >> "$HOME/.ldfrp/agent.log" 2>&1 &

    sleep 2

    if pgrep -f "ldfrpd --mode agent" >/dev/null 2>&1; then
        say "已在后台启动"
        echo
        echo "  日志      tail -f $HOME/.ldfrp/agent.log"
        echo "  开机自启  把下面一行加进 crontab -e（@reboot）："
        echo "            $BIN_DIR/ldfrpd --mode agent --panel-url=$PANEL --data $HOME/.ldfrp"
    else
        warn "启动失败，见 $HOME/.ldfrp/agent.log"
        return 1
    fi
}

if [ "$OS" = "darwin" ]; then
    say "注册 launchd 服务…"

    PLIST="$HOME/Library/LaunchAgents/com.ldfrp.agent.plist"
    mkdir -p "$(dirname "$PLIST")"

    cat > "$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key><string>com.ldfrp.agent</string>
    <key>ProgramArguments</key>
    <array>
        <string>$BIN_DIR/ldfrpd</string>
        <string>--mode</string><string>agent</string>
        <string>--panel-url</string><string>$PANEL</string>
        <string>--data</string><string>$HOME/.ldfrp</string>
    </array>
    <key>RunAtLoad</key><true/>
    <key>KeepAlive</key><true/>
    <key>StandardOutPath</key><string>$HOME/.ldfrp/agent.log</string>
    <key>StandardErrorPath</key><string>$HOME/.ldfrp/agent.err</string>
</dict>
</plist>
EOF

    launchctl unload "$PLIST" 2>/dev/null || true
    launchctl load "$PLIST"

    say "服务已加载"
    echo
    echo "  查看状态  launchctl list | grep ldfrp"
    echo "  查看日志  tail -f $HOME/.ldfrp/agent.log"

elif [ "$(id -u)" = "0" ]; then
    # root 没有 user session，直接装系统服务
    install_system_service || install_nohup

elif has_user_session; then
    install_user_service || install_nohup

else
    install_nohup
fi

echo
say "完成。回到面板的「设备」页应该能看到这台机器在线。"
`
