# LDFRP Panel

自托管的 frp 面板。用 Go 写，单个二进制，自带 Web 界面、节点管理和隧道分配。

面向的场景：手上有几台云服务器，想把内网或本地的服务开放到公网，
又不想给每台机器手工拼 frpc 配置、手工管证书。

## 它做什么

```
浏览器 → 节点（80/443）→ 隧道 → 你的设备 → 本地服务
```

- **面板**：管用户、设备、隧道。可以和安全边界的机器分开部署。
- **节点**：真正对外的那台机器，跑 frps。由面板下发配置，不用登录它操作。
- **设备**：跑你要暴露服务的机器，装一个客户端连到面板。

多台节点时，每台可以用自己的域名后缀（`node1.example.com`、
`node2.example.com`），各自的泛解析指向各自的机器。

## 装面板

一条命令：

```sh
curl -fsSL https://github.com/lingeringdawn/ldfrp-panel/releases/latest/download/install-panel.sh \
  | sudo sh -s -- --domain=panel.example.com
```

装完会打印访问地址和管理员初始密码。参数：

```
--version VER        要安装的版本（默认 latest）
--listen ADDR        控制台监听地址（默认 :8443）
--domain DOMAIN      面板域名；公网访问要配，不配只提供 HTTP
--email EMAIL        ACME 邮箱，可留空
--data DIR           数据目录（默认 /var/lib/ldfrp）
--admin-user NAME    管理员账号名（默认 admin）
--admin-password PWD 管理员初始密码，不填则随机生成
```

`--name=value` 和 `--name value` 两种写法都认。

### 域名要提前指向这台机器

配了域名就会自动申请证书。申请时要 Let's Encrypt 从外部访问这个域名的
80 端口来确认归属，所以：

1. 先把域名的 A 记录指向这台机器的公网地址
2. 放行 80 端口

解析没生效时证书申请会失败，面板退回只提供 HTTP。

没配域名也能用，只是浏览器会把连接标记为不安全。内网自用可以，
公网开放前建议配上，或者在前面加一层反向代理由它负责 TLS。

## 装完做什么

1. 打开面板，用打印的账号密码登录
2. 「节点」页：启用本机节点（面板这台机器直接当节点），或者添加远程节点
3. **放行端口**：客户端的接入端口（默认 7000）、HTTP/HTTPS 入口、
   TCP/UDP 隧道端口段（默认 30000-39999）
4. 「设备」页：生成安装命令，拿到你要暴露服务的那台机器上执行
5. 「隧道」页：把设备的本地端口映射出去

端口放行在云服务商的控制台做，面板无法代为操作。没放行时节点显示在线，
但客户端连不上、隧道访问不通。「自检」页能从面板发起一次实际连接来确认。

## 隧道证书

HTTP / HTTPS 隧道要给访问者一张浏览器信任的证书，否则每个访问者都要
先装一张根证书——把地址发给别人时这件事做不了。

每台节点在「配置」里填域名后缀后，可以：

- **用面板申请**：面板算出 Let's Encrypt 要的 DNS 记录，你去 DNS 服务商
  加一条 TXT，回来点验证。签发的是 `*.<后缀>`，这台节点上的隧道共用。
  泛域名只能用 DNS 验证，所以每 90 天要重新验证一次。
- **上传已有证书**：自己用 acme.sh 之类签好，粘进去。续期自己负责。

两种都不需要面板持有 DNS API 凭据。

## 从源码构建

```sh
go build -trimpath -ldflags "-s -w -X main.version=0.0.0" -o ldfrpd .
```

纯 Go 依赖（SQLite 用 modernc），关掉 cgo 就能交叉编译：

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o ldfrpd .
```

## 配置文件

装在 `/etc/ldfrp/ldfrpd.toml`，改完 `systemctl restart ldfrpd` 生效。

命令行参数优先级高于配置文件，临时调试点用参数即可。

也可以跑 `ldfrpd init` 交互式生成一份。

## 卸载

```sh
sudo systemctl disable --now ldfrpd
sudo rm -f /etc/systemd/system/ldfrpd.service /usr/local/bin/ldfrpd
sudo rm -rf /etc/ldfrp /var/lib/ldfrp
sudo systemctl daemon-reload
```

节点和设备各自有卸载脚本，见面板对应页面的「卸载」入口。

## 许可

见 [LICENSE](LICENSE)。
