# LDFRP Panel

自托管的 frp 面板。用 Go 写，单个二进制，自带 Web 界面、节点管理和隧道分配。

## 装面板

```sh
curl -fsSL https://github.com/lingeringdawn/ldfrp-panel/releases/latest/download/install-panel.sh \
  | sudo sh -s -- --domain=panel.example.com
```

装完会打印访问地址和管理员初始密码。

## 卸载

```sh
sudo systemctl disable --now ldfrpd
sudo rm -f /etc/systemd/system/ldfrpd.service /usr/local/bin/ldfrpd
sudo rm -rf /etc/ldfrp /var/lib/ldfrp
sudo systemctl daemon-reload
```

## 许可

见 [LICENSE](LICENSE)。
