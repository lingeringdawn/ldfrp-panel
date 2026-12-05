#!/bin/sh
set -eu

# 面板安装脚本。
#
# 部署者这样用它：
#
#   curl -fsSL https://github.com/lingeringdawn/ldfrp-panel/releases/latest/download/install-panel.sh | sudo sh
#
# 不带参数。装完是 HTTP，域名、证书、监听地址都在面板里配。
#
# 这个文件同时被服务端的 /install-panel.sh 端点引用（go:embed），
# 所以只有一份，改这里就够。

VERSION="latest"
SOURCE="https://github.com/lingeringdawn/ldfrp-panel/releases/download/v{version}/ldfrpd-{os}-{arch}"

DATA_DIR="/var/lib/ldfrp"
BIN_PATH="/usr/local/bin/ldfrpd"
CONF_PATH="/etc/ldfrp/ldfrpd.toml"

say() { echo "==> $*"; }

# 控制台默认留在 8443，不抢 80 / 443。
#
# 那两个端口留给本机节点：隧道入口要占 443，证书校验的 HTTP-01 也要走
# 80。面板配了域名时，校验请求由节点入口代答（见 SetACMEHTTP），
# 面板自己不需要监听这两个端口。

if [ "$(id -u)" != "0" ]; then
    echo "需要 root 权限：curl ... | sudo sh -s -- ..." >&2
    exit 1
fi


OS=$(uname -s | tr 'A-Z' 'a-z')
case "$(uname -m)" in
    x86_64|amd64)  ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    armv7l|armv7)  ARCH=arm ;;
    *) echo "不支持的架构：$(uname -m)" >&2; exit 1 ;;
esac

if [ "$OS" != "linux" ]; then
    echo "这个脚本只处理 Linux。其他系统请直接下载二进制运行。" >&2
    exit 1
fi

say "系统 $OS/$ARCH，版本 $VERSION"

# ---- 下载 ----
#
# VERSION 为 latest 时走 GitHub 的 latest 通道，不用先知道版本号。
if [ "$VERSION" = "latest" ]; then
    URL=$(echo "$SOURCE" | sed "s|/download/v{version}|/latest/download|g; s|{os}|$OS|g; s|{arch}|$ARCH|g")
else
    URL=$(echo "$SOURCE" | sed "s|{version}|$VERSION|g; s|{os}|$OS|g; s|{arch}|$ARCH|g")
fi

TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT

say "下载 $URL"

if ! curl -fsSL --max-time 300 -o "$TMP" "$URL"; then
    MIRROR="https://ghfast.top/$URL"

    say "直连失败，改用镜像"
    curl -fsSL --max-time 300 -o "$TMP" "$MIRROR"
fi

chmod +x "$TMP"

# 下载到的东西必须真的能跑，否则后面全是连锁失败
if ! "$TMP" --version >/dev/null 2>&1; then
    echo "下载的文件无法执行，可能不是这个架构的版本" >&2
    exit 1
fi

install -m 0755 "$TMP" "$BIN_PATH"
say "已安装 $BIN_PATH"

# ---- 配置 ----
mkdir -p "$DATA_DIR" "$(dirname "$CONF_PATH")"

if [ -f "$CONF_PATH" ]; then
    say "配置文件已存在，保留：$CONF_PATH"
else
    cat > "$CONF_PATH" <<EOF
# LDFRP 配置文件
#
# 改完需要重启服务：systemctl restart ldfrpd

# 控制台监听地址。留空表示：有域名走 443，没有则由系统分配一个并记住
listen = ''

# 数据目录，数据库和隧道证书都在这里
data_dir = '$DATA_DIR'

# 面板的访问域名。留空表示只用 HTTP，登录后可以在「设置」页填。
# 填了之后重启会走 443；证书同样在「设置」页申请。
domain = ''

# 证书到期提醒的接收邮箱，可以留空
acme_email = ''

# 用 Let's Encrypt 的测试环境。调试证书流程时打开，避免占用正式配额
acme_staging = false

# 强制面板只提供 HTTP。仅本机调试用，公网不要打开
insecure = false

# 隧道域名后缀的默认值。实际按节点配置，这里留空即可
tunnel_domain = ''

# 节点和设备下载二进制的地址模板，留空用默认的 GitHub Releases。
# 自建镜像时改这里，可用 {version} {os} {arch} 占位
node_source_url = ''

# 运行角色：panel / node / agent，一般不用改
mode = 'panel'

# 节点的控制台地址，只有 mode = 'node' 时才用得上
panel_url = ''

# 节点的接入令牌，只有 mode = 'node' 时才用得上
node_token = ''
EOF
    chmod 600 "$CONF_PATH"
    say "已写入 $CONF_PATH"
fi

# ---- 服务 ----
if [ -d /run/systemd/system ]; then
    say "注册 systemd 服务"

    # 1024 以下的端口要特权。给能力而不是给 root：
    # 面板本身不需要写系统目录，跑成 root 只会扩大误伤的半径。
    cat > /etc/systemd/system/ldfrpd.service <<EOF
[Unit]
Description=LDFRP Panel
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$BIN_PATH --config $CONF_PATH
Restart=always
RestartSec=5s
LimitNOFILE=65535
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
EOF

    systemctl daemon-reload
    systemctl enable ldfrpd >/dev/null 2>&1 || true
    systemctl restart ldfrpd

    sleep 3

    if ! systemctl is-active ldfrpd >/dev/null 2>&1; then
        echo "服务没起来，看这几行日志：" >&2
        journalctl -u ldfrpd --no-pager -n 20 >&2 || true
        exit 1
    fi

    say "服务已启动"
else
    echo "这台机器没有 systemd，请手动运行："
    echo "  $BIN_PATH --config $CONF_PATH"
fi

echo ""
echo "  配置文件  $CONF_PATH"
echo "  数据目录  $DATA_DIR"
echo "  日志      journalctl -u ldfrpd -f"
echo ""

# 首次启动会把随机密码打在日志里，这里带出来，省一次翻日志。
#
# 只看本次服务启动之后的日志：这台机器上可能装过、重装过，
# 按行数取会抓到上一次的密码，照着登是登不进去的。
if [ -d /run/systemd/system ]; then
    SINCE=$(systemctl show -p ExecMainStartTimestamp --value ldfrpd 2>/dev/null || true)

    if [ -n "$SINCE" ]; then
        LOGS=$(journalctl -u ldfrpd --no-pager --since "$SINCE" 2>/dev/null || true)
    else
        LOGS=$(journalctl -u ldfrpd --no-pager -n 40 2>/dev/null || true)
    fi

    PASS=$(printf '%s\n' "$LOGS" | sed -n 's/.*密码：\(.*\)/\1/p' | head -1 || true)

    if [ -n "$PASS" ]; then
        echo "  管理员账号  admin"
        echo "  初始密码    $PASS"
        echo ""
        echo "  首次登录后请立即修改密码。"
        echo ""
    fi

    # 从启动日志里取面板实际监听的地址。
    #
    # 端口由系统分配时日志里写的是占位地址，这里换成真正的出口地址；
    # 取不到就保留原来的提示，不让用户对着一个空值发愣。
    RAW=$(printf '%s\n' "$LOGS" | sed -n 's/.*打开=\(http[^ ]*\).*/\1/p' | tail -1 || true)
    # 端口从实际地址里取：配置里写的是 :0，拿它显示没有意义
    PORT=$(printf '%s' "$RAW" | sed -n 's|.*:\([0-9][0-9]*\)$|\1|p' | tail -1 || true)
fi

# 判断一个地址是不是内网地址。
#
# 云主机上 `ip route get` 取到的是网卡地址（10.x、172.x），对外是另一
# 个地址。把它当访问地址给出去，用户照着敲是打不开的。
is_private_ip() {
    case "$1" in
        10.*|127.*|169.254.*) return 0 ;;
        192.168.*) return 0 ;;
        172.1[6-9].*|172.2[0-9].*|172.3[0-1].*) return 0 ;;
        *) return 1 ;;
    esac
}

public_ip() {
    for src in https://api.ipify.org https://ifconfig.me/ip https://ipinfo.io/ip; do
        got=$(curl -s --max-time 4 "$src" 2>/dev/null | tr -d '[:space:]' || true)
        case "$got" in
            *[!0-9.]*|"") continue ;;
        esac
        is_private_ip "$got" && continue
        printf '%s' "$got"
        return 0
    done
    return 1
}

if [ -n "${RAW:-}" ]; then
    IP=$(public_ip || true)

    if [ -z "$IP" ]; then
        IP=$(ip -4 route get 1.1.1.1 2>/dev/null \
            | awk '{for(i=1;i<=NF;i++) if($i=="src") {print $(i+1); exit}}' || true)
        is_private_ip "$IP" && IP=""
    fi

    if [ -n "$IP" ]; then
        WORD=$(printf '%s' "$RAW" | sed "s|<这台机器的地址>|$IP|")
        echo "  访问地址  $WORD"
    else
        echo "  访问地址  请用本机公网地址访问："
        echo "            $(printf '%s' "$RAW" | sed 's|<这台机器的地址>|<本机公网地址>|')"
    fi
else
    echo "  访问地址  端口由系统分配，请从日志中获取："
    echo "            journalctl -u ldfrpd | grep 打开"
fi
echo ""

echo "  面板域名与证书请在登录后于「设置」页配置。"
echo "  配置域名之前，需将该域名的 A 记录指向本机公网地址。"
echo ""

# 端口放行清单：面板无法代为操作，但必须让人知道要开哪些。
echo "  以下端口需在云服务商控制台放行："
echo "    80 / 443      面板与隧道入口（配置域名后启用）"
echo "    7000          客户端接入端口"
echo "    30000-39999   TCP / UDP 隧道端口段"
if [ -n "${PORT:-}" ] && [ "$PORT" != "0" ]; then
    echo "    $PORT          面板当前监听端口（未配置域名时使用）"
fi