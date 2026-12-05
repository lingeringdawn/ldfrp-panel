# LDFRP Panel

自托管的 frp 面板。用 Go 写，单个二进制，自带 Web 界面、节点管理和隧道分配。

## 装面板

```sh
curl -fsSL https://github.com/lingeringdawn/ldfrp-panel/releases/latest/download/install-panel.sh \
  | sudo sh
```

安装完成后将输出访问地址、管理员初始密码，以及需要放行的端口。

## 卸载

```sh
sudo systemctl disable --now ldfrpd
sudo rm -f /etc/systemd/system/ldfrpd.service /usr/local/bin/ldfrpd
sudo rm -rf /etc/ldfrp /var/lib/ldfrp
sudo systemctl daemon-reload
```

## 许可

见 [LICENSE](LICENSE)。
