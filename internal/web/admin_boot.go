package web

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 初始管理员账号。
//
// 面板分成管理侧和用户侧两个入口：
//
//	/admin  只有管理员能进，管节点、账号、配额、设置
//	/       管理员和普通用户都能进，建隧道、管设备
//
// 管理员不再通过「谁先注册谁是管理员」产生——公网暴露的面板，
// 装好到有人打开之间的空窗期，任何扫到的人都能注册成管理员。
// 改成部署时由启动参数提供，首次启动写入数据库。

// defaultAdminUser 是没指定账号名时用的名字。
const defaultAdminUser = "admin"

// EnsureAdmin 确保存在一个管理员账号，并返回它的明文密码（仅首次生成时有值）。
//
// 返回的密码只在日志里打印一次：管理员拿它登录之后应该立刻改掉。
func (s *Server) EnsureAdmin(ctx context.Context, log *slog.Logger) (created bool, password string, err error) {
	name := strings.TrimSpace(s.cfg.AdminUser)
	if name == "" {
		name = defaultAdminUser
	}

	existing, err := s.users.FindByUsername(ctx, name)
	if err == nil && existing != nil {
		// 已经有了：把它的组确保是管理员组，剩下的尊重数据库里的设置
		if !s.groups.IsAdmin(ctx, existing.GroupName) {
			if err := s.users.SetStatus(ctx, existing.ID, "active"); err != nil {
				log.Warn("启用管理员账号失败", "err", err)
			}

			log.Warn("名为 "+name+" 的账号不是管理员组，已保留原状；如需提权请到「用户」页调整",
				"group", existing.GroupName)
		}

		return false, "", nil
	}

	password = s.cfg.AdminPassword
	if password == "" {
		password = randomPassword(16)
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		return false, "", err
	}

	// 管理员不设额度限制：它的职责是管理，不是被配额约束的一方
	u := &store.User{
		Username:       name,
		GroupName:      "admin",
		Status:         "active",
		PasswordHash:   hash,
		TunnelLimit:    -1,
		TrafficLimitMB: 0,
	}

	if _, err := s.users.Create(ctx, u); err != nil {
		return false, "", fmt.Errorf("创建管理员失败：%w", err)
	}

	return true, password, nil
}

// randomPassword 生成随机密码，包含大小写字母和数字。
//
// 不用纯 base64：那样会混进 +/ 之类在命令行里要转义的字符。
func randomPassword(n int) string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

	b := make([]byte, n)
	raw := randomString(n)

	for i := range b {
		b[i] = alphabet[int(raw[i])%len(alphabet)]
	}

	return string(b)
}
