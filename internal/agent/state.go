// Package agent 是跑在用户机器上的客户端。
//
// 它做三件事：用令牌换取身份、定期心跳领取隧道配置、把配置应用成
// 一个内嵌的 frpc。和控制台、节点一样，通信方向永远是它主动连出去，
// 所以用户机器不需要任何入站端口，也不需要公网 IP。
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Spec 是控制台下发的隧道配置。
type Spec struct {
	// Version 变化时客户端才重建 frpc
	Version int      `json:"version"`
	Node    *Node    `json:"node"`
	Tunnels []Tunnel `json:"tunnels"`
}

// Node 是客户端要连的节点。
type Node struct {
	Addr     string `json:"addr"`
	BindPort int    `json:"bind_port"`
	FrpToken string `json:"frp_token"`
}

// Tunnel 是一条隧道。
type Tunnel struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	LocalIP     string `json:"local_ip"`
	LocalPort   int    `json:"local_port"`
	RemotePort  int    `json:"remote_port"`
	Domain      string `json:"domain"`
	Locations   string `json:"locations"`
	HostHeader  string `json:"host_header"`
	Encryption  bool   `json:"use_encryption"`
	Compression bool   `json:"use_compression"`

	// BandwidthLimit 是双向合计限速，形如 "256KB"，空表示不限。
	//
	// 两个方向共用同一个令牌桶：上行和下行加起来不超过这个值，
	// 不是每个方向各占一份。
	BandwidthLimit string `json:"bandwidth_limit,omitempty"`
}

// State 是客户端需要跨重启保留的信息。
type State struct {
	// DeviceID / Token 是控制台在绑定时下发的身份
	DeviceID int64  `json:"device_id"`
	Token    string `json:"token"`

	// FrpUser 是设备在 frps 上的身份
	FrpUser string `json:"frp_user"`

	// Spec 是最后一次生效的配置，重启后先用它把 frpc 拉起来，
	// 不必等控制台重新下发
	Spec *Spec `json:"spec,omitempty"`

	// MachineID 用于控制台识别「同一台机器重新绑定」
	MachineID string `json:"machine_id"`
}

// Paired 判断是否已经完成绑定。
func (s *State) Paired() bool {
	return s.DeviceID > 0 && s.Token != ""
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
		return nil, fmt.Errorf("读取客户端状态失败：%w", err)
	}

	var st State

	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("客户端状态文件损坏：%w", err)
	}

	return &st, nil
}

// Save 写回状态。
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
