# LDFRP Panel

自托管的 frp 面板。用 Go 写，单个二进制，自带 Web 界面、节点管理和隧道分配。

面板本身不转发流量，只负责分配与记账。真正的连接由节点上的 frps 和设备上的 frpc 完成。

## 组成

| 程序 | 作用 | 部署位置 |
| --- | --- | --- |
| 面板 `ldfrpd` | Web 界面、用户与配额、隧道分配、证书签发 | 一台公网机器 |
| 节点 `ldfrpd --node` | 运行 frps，提供入口和端口 | 每台提供入口的机器 |
| 设备客户端 `ldfrpd --mode agent` | 运行 frpc，心跳拉取配置 | 每个要暴露服务的设备 |

三者可执行文件同名，靠子命令区分角色。

## 功能

- **多用户与用户组**：隧道数量、流量额度按组配置，用户继承组的限制
- **多节点**：隧道按节点分配；每台节点可以有各自的域名后缀和可用类型
- **隧道**：TCP / UDP / HTTP / HTTPS，绑定设备后自动下发到客户端
- **设备**：一条命令部署，心跳上报版本与在线状态，可在面板里更新或卸载
- **流量**：按用户、按隧道统计，跨自然月自动清零
- **限速**：按用户组设置带宽上限，读写合计；随配置下发给客户端，由 frp 执行
- **证书**：为节点域名申请 ACME 证书。普通域名走 HTTP-01 / TLS-ALPN-01，泛域名只能用 DNS-01
- **自检**：检查节点侧端口占用、服务状态与配置差异
- **两步验证**：账号可选开启 TOTP（RFC 6238）。密码正确后还要输入认证器里的动态码；手机丢失由部署者在服务器上执行 `ldfrpd -reset-2fa <账号>` 清除

管理面板与用户面板分开：管理面板管所有用户、节点、隧道与全局设置，用户面板只呈现当前用户自己的东西。

自助注册默认关闭。需要开放时到「设置」页打开，并可同时要求管理员审核后放行。

## 命令行

面板进程自带几个不进 Web 界面也能用的操作：

```sh
sudo ldfrpd --version                # 打印版本
sudo ldfrpd -reset-2fa <账号>          # 清除该账号的两步验证
```

`-reset-2fa` 是两步验证唯一的后路：手机丢失、认证器被删时，账号本人进不来，
只能由部署者在服务器上清掉，之后重新用密码登录。

## 装面板

```sh
curl -fsSL https://github.com/lingeringdawn/ldfrp-panel/releases/latest/download/install-panel.sh \
  | sudo sh
```

安装完成后将输出访问地址、管理员初始密码，以及需要放行的端口。

## 卸载

面板、节点、设备客户端是三个独立的程序，各自清理。

面板可访问时，节点与客户端可在对应页面直接卸载。以下命令用于面板已经
无法访问，或需要在不依赖面板的情况下清理。

卸载顺序：先节点与客户端，最后面板。面板删除后，其余两者的卸载入口也
不再可达。

### 面板

```sh
sudo systemctl disable --now ldfrpd
sudo rm -f /etc/systemd/system/ldfrpd.service /usr/local/bin/ldfrpd
sudo rm -rf /etc/ldfrp /var/lib/ldfrp
sudo systemctl daemon-reload
```

### 节点（Linux）

```sh
sudo systemctl disable --now ldfrpd-node
sudo rm -f /etc/systemd/system/ldfrpd-node.service
sudo systemctl daemon-reload
sudo pkill -f '^/usr/local/bin/ldfrpd --node' 2>/dev/null
sudo rm -f /usr/local/bin/ldfrpd
sudo rm -rf /var/lib/ldfrp-node
```

`pkill -f` 前面的 `^` 不能省。它让匹配锚定在命令行开头，只命中真正的节点进程；
省掉 `^` 之后，执行这条命令的 shell 本身也含这段字符串，会被一起杀掉，后面的
删除步骤就不会执行。

节点数据在 `/var/lib/ldfrp-node`，与面板的 `/var/lib/ldfrp` 分开。早先的版本
两者共用一个目录，那条 `rm -rf /var/lib/ldfrp` 会把同机面板的数据库和证书
一起删掉。如果是从旧版本升上来的，旧位置的 `node-state.json` 可以单独删除：

```sh
sudo rm -f /var/lib/ldfrp/node-state.json
```

### 设备客户端

Linux：

```sh
systemctl --user disable --now ldfrpd-agent 2>/dev/null
sudo systemctl disable --now ldfrpd-agent 2>/dev/null
rm -f ~/.config/systemd/user/ldfrpd-agent.service
sudo rm -f /etc/systemd/system/ldfrpd-agent.service
systemctl --user daemon-reload
sudo systemctl daemon-reload
pkill -f "^$HOME/.local/bin/ldfrpd --mode agent" 2>/dev/null
rm -f ~/.local/bin/ldfrpd
rm -rf ~/.ldfrp
```

macOS：

```sh
launchctl unload ~/Library/LaunchAgents/com.ldfrp.agent.plist 2>/dev/null
rm -f ~/Library/LaunchAgents/com.ldfrp.agent.plist
pkill -f "^$HOME/.local/bin/ldfrpd --mode agent" 2>/dev/null
rm -f ~/.local/bin/ldfrpd
rm -rf ~/.ldfrp
```

Windows：

安装时已在注册表登记卸载入口，正常情况下在「设置 → 应用 → 已安装的应用」
中找到「LDFRP 设备客户端」直接卸载即可。

需要手工清理时（PowerShell）：

```powershell
Get-Process -Name ldfrpd -ErrorAction SilentlyContinue | Stop-Process -Force
Remove-Item (Join-Path ([Environment]::GetFolderPath("Startup")) "LDFRP Agent.lnk") -Force -ErrorAction SilentlyContinue
Remove-Item (Join-Path $env:LOCALAPPDATA "ldfrp") -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item (Join-Path $env:USERPROFILE ".ldfrp") -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item (Join-Path (Join-Path $env:LOCALAPPDATA "ldfrp-uninstall")) -Recurse -Force -ErrorAction SilentlyContinue
Remove-Item "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\LDFRP-Agent" -Recurse -Force -ErrorAction SilentlyContinue
```

三个组件可执行文件同名（`ldfrpd`），所以结束进程时都按路径锚定，避免误停同机的
其他角色。

开机自启走安装时生成的 `start.vbs`，由它用隐藏窗口拉起客户端，不会弹控制台。
手工清理时删除 `%LOCALAPPDATA%\ldfrp` 整个目录即可一并清掉。

### 清理后仍需手动处理的事项

- 面板中残留的节点与设备记录：卸载后显示为离线，需在界面中删除。
- 云服务商控制台的端口放行：不会随卸载自动收回。

## 许可

见 [LICENSE](LICENSE)。
