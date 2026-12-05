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
HTTP_LISTEN=""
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
  --listen ADDR        控制台监听地址（默认由系统分配）
  --http-listen ADDR   明文入口，例如 :80；默认不开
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
        --http-listen=*)     HTTP_LISTEN="${1#*=}"; shift ;;
        --http-listen)       HTTP_LISTEN="$2"; shift 2 ;;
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

if [ "$(id -u)" != "0" ]; then
    echo "需要 root 权限：curl ... | sudo sh -s -- ..." >&2
    exit 1
fi

# ---- 是不是已经装过 ----
#
# 装过的话跳过下载和服务注册，但引导照走：那几个参数就是启动参数，
# 想改域名不该逼人先卸一遍。
INSTALLED=0

if [ -x "$BIN_PATH" ] && [ -f "$CONF_PATH" ]; then
    INSTALLED=1
fi

conf_value() {
    sed -n "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*'\(.*\)'[[:space:]]*$/\1/p" "$CONF_PATH" 2>/dev/null | head -1
}

# 已装过：用现有配置当默认值，一路回车就等于不改
if [ "$INSTALLED" = "1" ]; then
    [ -n "$LISTEN" ] || LISTEN=$(conf_value listen)
    [ -n "$HTTP_LISTEN" ] || HTTP_LISTEN=$(conf_value http_listen)
    [ -n "$DOMAIN" ] || DOMAIN=$(conf_value domain)
    [ -n "$EMAIL" ]  || EMAIL=$(conf_value acme_email)
fi

# ---- 引导 ----
#
# 脚本通常是 curl | sh 跑起来的，标准输入接的是管道，读不到终端。
# 直接从 /dev/tty 读；没有终端（配置管理工具推送）就用参数或现有值。
ask_tty() {
    printf '%s' "$1" > /dev/tty
    read -r "$2" < /dev/tty || :
}

if [ -r /dev/tty ]; then
    printf '\n' > /dev/tty

    if [ "$INSTALLED" = "1" ]; then
        printf '这台机器已经装过面板。下面是当前的启动参数，直接回车保持不变。\n\n' > /dev/tty
    fi

    ask_tty "面板域名（留空只用 HTTP）[$DOMAIN]: " ANSWER
    [ -n "$ANSWER" ] && DOMAIN=$ANSWER

    if [ -n "$DOMAIN" ]; then
        ask_tty "证书邮箱（可留空）[$EMAIL]: " ANSWER
        [ -n "$ANSWER" ] && EMAIL=$ANSWER
    fi

    ask_tty "监听地址（留空由系统分配，例如 :8443）[$LISTEN]: " ANSWER
    [ -n "$ANSWER" ] && LISTEN=$ANSWER

    if [ -n "$DOMAIN" ]; then
        ask_tty "明文入口（留空不开，例如 :80）[$HTTP_LISTEN]: " ANSWER
        [ -n "$ANSWER" ] && HTTP_LISTEN=$ANSWER
    fi

    DOMAIN=$(printf '%s' "$DOMAIN" | tr -d '[:space:]')
    EMAIL=$(printf '%s' "$EMAIL" | tr -d '[:space:]')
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
# 已经装过就跳过：这一步只在你第一次落地或者要换版本时才有意义。
if [ "$INSTALLED" = "1" ] && [ "$VERSION" = "latest" ]; then
    say "已安装 $BIN_PATH，跳过下载"
else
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
fi

# ---- 配置 ----
mkdir -p "$DATA_DIR" "$(dirname "$CONF_PATH")"

if [ -f "$CONF_PATH" ]; then
    # 已经有一份配置：只改引导问到的几项，其余保留原样
    #
    # 整份重写会连带冲掉手工调过的其他项（端口段、镜像地址等），
    # 那些不该因为重跑一次安装脚本就丢。
    update_conf() {
        key=$1
        value=$2

        if grep -q "^[[:space:]]*$key[[:space:]]*=" "$CONF_PATH"; then
            sed -i "s|^[[:space:]]*$key[[:space:]]*=.*|$key = '$value'|" "$CONF_PATH"
        else
            printf "\n%s = '%s'\n" "$key" "$value" >> "$CONF_PATH"
        fi
    }

    update_conf listen "$LISTEN"
    update_conf http_listen "$HTTP_LISTEN"
    update_conf domain "$DOMAIN"
    update_conf acme_email "$EMAIL"

    say "已更新 $CONF_PATH"
else
    cat > "$CONF_PATH" <<EOF
# LDFRP 配置文件
#
# 改完需要重启服务：systemctl restart ldfrpd

# 控制台监听地址。留空由系统分配一个端口并记住
listen = '$LISTEN'

# 明文入口，有域名时通常填 :80：HTTP 隧道和跳 HTTPS 都走它。
# 留空表示不开这个入口
http_listen = '$HTTP_LISTEN'

# 数据目录，数据库和隧道证书都在这里
data_dir = '$DATA_DIR'

# 面板的访问域名。有域名才能提供 HTTPS：证书在面板「设置」页申请，
# 走 DNS 验证，签发后重启生效。留空只提供 HTTP。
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
    if [ -f /etc/systemd/system/ldfrpd.service ]; then
        say "服务已注册，按新参数重启"
    else
        say "注册 systemd 服务"
    fi

    # 1024 以下的端口要特权。给能力而不是给 root：
    # 面板本身不需要写系统目录，跑成 root 只会扩大误伤的半径。
    if [ ! -f /etc/systemd/system/ldfrpd.service ]; then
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
    fi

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
    else
        echo "  打开  http://<这台机器的地址>"
    fi

    echo ""
    echo "  没配域名，面板只提供 HTTP。之后要 HTTPS 就重跑一次这条命令填上域名，"
    echo "  或者在配置文件里改 domain 后重启。"
fi