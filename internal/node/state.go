package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Spec 是控制台下发给节点的 frps 配置。
//
// 节点不认识控制台的数据库结构，只认这份最小契约。
type Spec struct {
	// Version 每次控制台改动配置就递增，节点用它判断要不要重启 frps
	Version int `json:"version"`

	BindAddr string `json:"bind_addr"`
	BindPort int    `json:"bind_port"`

	// VhostBindAddr 是 vhost 端口的监听地址。
	// 节点有自己的 80/443 入口，vhost 只需要监听 127.0.0.1，
	// 由入口反代过来，不必暴露在公网。
	VhostBindAddr string `json:"vhost_bind_addr"`

	VhostHTTPPort  int    `json:"vhost_http_port"`
	VhostHTTPSPort int    `json:"vhost_https_port"`
	AllowPorts     string `json:"allow_ports"`
	FrpToken       string `json:"frp_token"`

	// 节点自己的 80/443 入口端口，0 表示不启用该入口。
	// 机器上已有服务占用标准端口时，部署阶段就要能改成别的。
	EntryHTTPPort  int `json:"entry_http_port"`
	EntryHTTPSPort int `json:"entry_https_port"`
}

// State 是节点需要跨重启保留的信息。
//
// 只有两样：控制台发的身份凭证，和最后一次生效的配置。
// 没有数据库，没有业务数据——节点是纯资源。
type State struct {
	// NodeID / NodeKey 由控制台在注册时下发
	NodeID  int64  `json:"node_id"`
	NodeKey string `json:"node_key"`

	// Spec 是最后一次成功应用的配置，重启后先用它把 frps 拉起来，
	// 不必等控制台重新下发
	Spec *Spec `json:"spec,omitempty"`

	// TLS 是控制台签发的隧道域名证书，用于节点自己的 80/443 入口
	TLS *Certificate `json:"tls,omitempty"`
}

// Registered 判断节点是否已经完成过注册。
func (s *State) Registered() bool {
	return s.NodeID > 0 && s.NodeKey != ""
}

// StateStore 负责 State 的读写。
type StateStore struct {
	path string

	mu sync.Mutex
}

// NewStateStore 创建状态存储。
func NewStateStore(path string) *StateStore {
	return &StateStore{path: path}
}

// Load 读取状态，文件不存在时返回空状态。
func (s *StateStore) Load() (*State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.path)

	if errors.Is(err, os.ErrNotExist) {
		return &State{}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("读取节点状态失败：%w", err)
	}

	var st State

	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("节点状态文件损坏：%w", err)
	}

	return &st, nil
}

// Save 写回状态，用临时文件 + rename 避免掉电留下半截文件。
func (s *StateStore) Save(st *State) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if st == nil {
		return errors.New("状态为空")
	}

	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("创建目录失败：%w", err)
	}

	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化状态失败：%w", err)
	}

	tmp := s.path + ".tmp"

	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("写入状态失败：%w", err)
	}

	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)

		return fmt.Errorf("替换状态失败：%w", err)
	}

	return nil
}
