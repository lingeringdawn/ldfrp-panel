package store

import (
	"context"
	"database/sql"
	"strconv"
	"sync"
)

// Settings 是 key-value 配置表。
//
// 网页上改的设置全在这里，改完即时生效，不需要重启进程。
// 内存里带一份缓存，避免每个请求都查库；Set 时同步失效。
type Settings struct {
	db *DB

	mu    sync.RWMutex
	cache map[string]string
}

// NewSettings 创建仓储并加载缓存。
func NewSettings(db *DB) *Settings {
	return &Settings{db: db, cache: map[string]string{}}
}

// Load 把全部设置读进缓存，启动时调用一次。
func (s *Settings) Load(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return err
	}
	defer rows.Close()

	next := map[string]string{}

	for rows.Next() {
		var k, v string

		if err := rows.Scan(&k, &v); err != nil {
			return err
		}

		next[k] = v
	}

	if err := rows.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	s.cache = next
	s.mu.Unlock()

	return nil
}

// Get 读一个设置，不存在时返回空串。
func (s *Settings) Get(key string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.cache[key]
}

// GetDefault 读设置，空值时返回默认值。
func (s *Settings) GetDefault(key, fallback string) string {
	if v := s.Get(key); v != "" {
		return v
	}

	return fallback
}

// Bool 把设置当布尔读。
func (s *Settings) Bool(key string, fallback bool) bool {
	v := s.Get(key)

	if v == "" {
		return fallback
	}

	return v == "1" || v == "true"
}

// Int 把设置当整数读。
func (s *Settings) Int(key string, fallback int) int {
	v := s.Get(key)

	if v == "" {
		return fallback
	}

	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}

	return n
}

// Set 写入一个设置并刷新缓存。
func (s *Settings) Set(ctx context.Context, key, value string) error {
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, value, Now()); err != nil {
		return err
	}

	s.mu.Lock()
	s.cache[key] = value
	s.mu.Unlock()

	return nil
}

// SetMany 批量写入，用于设置表单一次性保存。
func (s *Settings) SetMany(ctx context.Context, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	now := Now()

	for k, v := range values {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
		`, k, v, now); err != nil {
			tx.Rollback()

			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}

	s.mu.Lock()

	for k, v := range values {
		s.cache[k] = v
	}

	s.mu.Unlock()

	return nil
}

// All 返回缓存副本，渲染设置页时用。
func (s *Settings) All() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make(map[string]string, len(s.cache))

	for k, v := range s.cache {
		out[k] = v
	}

	return out
}

// 内置设置的默认值。首次启动时写库，之后以库里为准。
var defaultSettings = map[string]string{
	// 品牌
	"site.name":     "LDFRP",
	"site.tagline":  "内网穿透控制台",

	// 显示时区。
	//
	// 数据库里一律存 UTC，这里只决定「显示成几点」。
	// 服务器可能在任何时区，跟着服务器走会让界面上的时间对不上管理员的表。
	"site.timezone": "Asia/Shanghai",

	// 注册
	"registration.enabled":       "1",
	"registration.default_group": "default",
	"registration.default_status": "pending",
	// 首个注册用户直接成为管理员并立即启用
	"registration.first_is_admin": "1",

	// 隧道
	"tunnel.domain_suffix":   "",
	"tunnel.subdomain_length": "6",
	"tunnel.allowed_types":    "tcp,udp,http,https",
	"tunnel.port_min":         "30000",
	"tunnel.port_max":         "39999",

	// 本机节点：激活面板自身的节点功能
	//
	// 一份二进制里有面板、节点、客户端三套模块，这里决定「这台机器
	// 要不要同时当节点」。开启后不需要另装、不需要令牌、不走进册和心跳。
	"node.local.enabled":          "0",
	"node.local.bind_port":        "7000",
	"node.local.vhost_http_port":  "8080",
	"node.local.entry_http_port":  "80",
	"node.local.entry_https_port": "443",
	"node.local.allow_ports":      "30000-39999",

	// 流量
	"traffic.sample_seconds": "5",
}

// EnsureDefaults 写入缺失的默认设置，已有值不覆盖。
func (s *Settings) EnsureDefaults(ctx context.Context) error {
	now := Now()

	for k, v := range defaultSettings {
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (key) DO NOTHING
		`, k, v, now); err != nil {
			return err
		}
	}

	return s.Load(ctx)
}

// Count 返回设置条数，供健康检查用。
func (s *Settings) Count(ctx context.Context) (int, error) {
	var n int

	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM settings`).Scan(&n)

	return n, err
}

var _ = sql.ErrNoRows
