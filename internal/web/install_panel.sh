#!/bin/sh
set -eu

# 面板安装脚本。
#
# 部署者这样用它：
#
#   curl -fsSL https://github.com/lingeringdawn/ldfrp-panel/releases/latest/download/install-panel.sh | sudo sh -s -- --domain=panel.example.com
#
# 默认装最新版；要指定版本用 --version=x.y.z。
#
# 这个文件同时被服务端的 /install-panel.sh 端点引用（go:embed），
# 所以只有一份，改这里就够。

VERSION="latest"
SOURCE="https://github.com/lingeringdawn/ldfrp-panel/releases/download/v{version}/ldfrpd-{os}-{arch}"

LISTEN=""
DOMAIN=""
EMAIL=""
DATA_DIR="/var/lib/ldfrp"
BIN_PATH="/usr/local/bin/ldfrpd"
CONF_PATH="/etc/ldfrp/ldfrpd.toml"
ADMIN_USER="admin"
ADMIN_PASSWORD=""

usage() {
    cat <<'EOF'
用法：install-panel.sh [选项]

  --version VER        要安装的版本（默认 latest）
  --listen ADDR        控制台监听地址（默认：有域名 443，没域名由系统分配）
  --domain DOMAIN      面板域名；公网访问要配，不配只提供 HTTP
  --email EMAIL        ACME 邮箱，可留空
  --data DIR           数据目录（默认 /var/lib/ldfrp）
  --admin-user NAME    管理员账号名（默认 admin）
  --admin-password PWD 管理员初始密码，不填则首次启动随机生成
  -h, --help           显示这段说明

参数写成 --name=value 或 --name value 都可以。
EOF
}

# 两种写法都认：节点安装脚本用的是等号形式，同一个项目里不该有两种。
while [ $# -gt 0 ]; do
    case "$1" in
        --version=*)         VERSION="${1#*=}"; shift ;;
        --version)           VERSION="$2"; shift 2 ;;
        --listen=*)          LISTEN="${1#*=}"; shift ;;
        --listen)            LISTEN="$2"; shift 2 ;;
        --domain=*)          DOMAIN="${1#*=}"; shift ;;
        --domain)            DOMAIN="$2"; shift 2 ;;
        --email=*)           EMAIL="${1#*=}"; shift ;;
        --email)             EMAIL="$2"; shift 2 ;;
        --data=*)            DATA_DIR="${1#*=}"; shift ;;
        --data)              DATA_DIR="$2"; shift 2 ;;
        --admin-user=*)      ADMIN_USER="${1#*=}"; shift ;;
        --admin-user)        ADMIN_USER="$2"; shift 2 ;;
        --admin-password=*)  ADMIN_PASSWORD="${1#*=}"; shift ;;
        --admin-password)    ADMIN_PASSWORD="$2"; shift 2 ;;
        -h|--help)           usage; exit 0 ;;
        *)                   echo "未知参数：$1" >&2; usage; exit 1 ;;
    esac
done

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

# 管理员账号只在首次启动时用得上，拼进 ExecStart 即可；
# 之后改密码走面板，改账号名要直接改配置。
ADMIN_ARGS=""

if [ "$ADMIN_USER" != "admin" ]; then
    ADMIN_ARGS="--admin-user=$ADMIN_USER"
fi

if [ -n "$ADMIN_PASSWORD" ]; then
    ADMIN_ARGS="$ADMIN_ARGS --admin-password=$ADMIN_PASSWORD"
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

# 控制台监听地址
# 留空表示：配了域名走 443，没配域名由系统分配一个并记住
listen = '$LISTEN'

# 数据目录，数据库和隧道证书都在这里
data_dir = '$DATA_DIR'

# 面板的访问域名。填了会自动申请证书并改用 HTTPS；
# 留空只提供 HTTP。填之前先把域名的 A 记录指向这台机器，并放行 80 端口
# —— 申请证书时 Let's Encrypt 要从外部访问这个域名。
domain = '$DOMAIN'

# 证书到期提醒的接收邮箱，可以留空
acme_email = '$EMAIL'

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
ExecStart=$BIN_PATH --config $CONF_PATH $ADMIN_ARGS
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
    echo "  $BIN_PATH --config $CONF_PATH $ADMIN_ARGS"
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
if [ -z "$ADMIN_PASSWORD" ] && [ -d /run/systemd/system ]; then
    SINCE=$(systemctl show -p ExecMainStartTimestamp --value ldfrpd 2>/dev/null || true)

    if [ -n "$SINCE" ]; then
        PASS=$(journalctl -u ldfrpd --no-pager --since "$SINCE" 2>/dev/null | sed -n 's/.*密码：\(.*\)/\1/p' | head -1 || true)
    else
        PASS=$(journalctl -u ldfrpd --no-pager -n 40 2>/dev/null | sed -n 's/.*密码：\(.*\)/\1/p' | head -1 || true)
    fi
    if [ -n "$PASS" ]; then
        echo "  管理员账号  $ADMIN_USER"
        echo "  初始密码    $PASS"
        echo ""
        echo "  请登录后立即修改密码。"
        echo ""
    fi
fi

if [ -n "$DOMAIN" ]; then
    # 有域名时默认监听 443；换了别的端口就把端口写进地址里
    case "$LISTEN" in
        :443|"") PORT="" ;;
        :*)     PORT=":${LISTEN#:}" ;;
        *:443)  PORT="" ;;
        *:*)    PORT=":${LISTEN##*:}" ;;
        *)      PORT="" ;;
    esac

    echo "  打开  https://$DOMAIN$PORT"
    echo ""
    echo "  首次打开会是 HTTP——证书要登录后到「设置」页申请，签发完重启才走 HTTPS。"
    echo "  申请前先确认 $DOMAIN 的 A 记录已经指向这台机器。"
else
    case "$LISTEN" in
        :*) PORT=${LISTEN#:} ;;
        *:*) PORT=${LISTEN##*:} ;;
        *) PORT="" ;;
    esac

    if [ -n "$PORT" ]; then
        echo "  打开  http://<这台机器的地址>:$PORT"
        echo ""
        echo "  没配域名，面板只提供 HTTP。公网开放前把域名填进配置文件并重启，"
        echo "或者在前面加一层反向代理由它负责 TLS。"
    else
        echo "  端口由系统分配，启动后从日志里取："
        echo "    journalctl -u ldfrpd | grep 打开"
    fi
fi