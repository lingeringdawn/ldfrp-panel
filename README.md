# LDFRP Panel

自托管的 frp 面板。用 Go 写，单个二进制，自带 Web 界面、节点管理和隧道分配。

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
sudo rm -rf /var/lib/ldfrp
```

`pkill -f` 前面的 `^` 不能省。它让匹配锚定在命令行开头，只命中真正的节点进程；
省掉 `^` 之后，执行这条命令的 shell 本身也含这段字符串，会被一起杀掉，后面的
删除步骤就不会执行。

### 设备客户端

Linux：

```sh
systemctl --user disable --now ldfrpd-agent 2>/dev/null
sudo systemctl disable --now ldfrpd-agent 2>/dev/null
rm -f ~/.config/systemd/user/ldfrpd-agent.service
sudo rm -f /etc/systemd/system/ldfrpd-agent.service
systemctl --user daemon-reload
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

### 清理后仍需手动处理的事项

- 面板中残留的节点与设备记录：卸载后显示为离线，需在界面中删除。
- 云服务商控制台的端口放行：不会随卸载自动收回。

## 许可

见 [LICENSE](LICENSE)。
