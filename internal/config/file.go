package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
)

// File 是配置文件的结构。
//
// 和命令行参数一一对应：命令行优先级更高，方便临时覆盖。
// 用 TOML 而不是 YAML/JSON：手写友好，注释能保留，
// 而且 frp 本来就用 TOML，运维不用记两套格式。
type File struct {
	// 基础
	Listen     string `toml:"listen"`
	HTTPListen string `toml:"http_listen"`
	DataDir    string `toml:"data_dir"`

	// 域名与证书
	Domain        string `toml:"domain"`
	ACMEEmail     string `toml:"acme_email"`
	ACMEStaging   bool   `toml:"acme_staging"`
	Insecure      bool   `toml:"insecure"`

	// 隧道域名后缀。多节点时以各节点自己的设置为准，这里只是默认值。
	TunnelDomain string `toml:"tunnel_domain"`

	// 节点
	NodeSourceURL string `toml:"node_source_url"`

	// 运行角色
	Mode string `toml:"mode"`

	// 节点模式专用
	PanelURL  string `toml:"panel_url"`
	NodeToken string `toml:"node_token"`
}

// LoadFile 读取配置文件。文件不存在时返回空配置，不算错误。
func LoadFile(path string) (*File, error) {
	raw, err := os.ReadFile(path)

	if os.IsNotExist(err) {
		return &File{}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败：%w", err)
	}

	var f File

	if err := toml.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("配置文件格式错误（%s）：%w", path, err)
	}

	return &f, nil
}

// WriteFile 写出配置文件。
//
// 带上注释：管理员之后手改的时候知道每一项是什么意思。
func WriteFile(path string, f *File) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("创建目录失败：%w", err)
	}

	raw, err := toml.Marshal(f)
	if err != nil {
		return fmt.Errorf("序列化配置失败：%w", err)
	}

	header := `# LDFRP 配置文件
#
# 由 ldfrpd init 生成。命令行参数优先级高于这里的值，
# 所以临时调试时不必改这个文件。
#
# 改完需要重启服务：
#   systemctl restart ldfrpd

`

	content := header + string(raw)

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("写入配置文件失败：%w", err)
	}

	return nil
}

// applyFile 用配置文件里的值填充尚未由命令行指定的项。
//
// 只填命令行没设的：显式传参应该永远能覆盖配置文件。
func applyFile(cfg *Config, f *File, flags map[string]bool) {
	if !flags["listen"] && f.Listen != "" {
		cfg.Listen = f.Listen
	}

	if !flags["http-listen"] && f.HTTPListen != "" {
		cfg.HTTPListen = f.HTTPListen
	}

	if !flags["data"] && f.DataDir != "" {
		cfg.DataDir = f.DataDir
	}

	// 域名、邮箱、隧道后缀、下载源只从配置文件来，命令行没有对应的参数
	if f.Domain != "" {
		cfg.Domain = f.Domain
	}

	if f.ACMEEmail != "" {
		cfg.ACMEEmail = f.ACMEEmail
	}

	if f.ACMEStaging {
		cfg.ACMEStaging = true
	}

	if f.TunnelDomain != "" {
		cfg.TunnelDomain = f.TunnelDomain
	}

	if !flags["insecure"] && f.Insecure {
		cfg.Insecure = true
	}



	if !flags["mode"] && f.Mode != "" {
		cfg.Mode = f.Mode
	}

	if !flags["panel-url"] && f.PanelURL != "" {
		cfg.PanelURL = f.PanelURL
	}

	if !flags["token"] && f.NodeToken != "" {
		cfg.NodeToken = f.NodeToken
	}
}
