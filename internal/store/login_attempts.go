package store

import (
	"context"
	"time"
)

// 登录限流参数。
const (
	// MaxLoginAttempts 是允许的连续失败次数。
	MaxLoginAttempts = 5
	// LoginLockDuration 是触发锁定后的等待时间。
	LoginLockDuration = 15 * time.Minute
	// AttemptWindow 是失败计数的滑动窗口，超过就自动清零。
	AttemptWindow = 15 * time.Minute
)

// LoginAttempts 记录账号 + IP 维度的登录失败次数。
type LoginAttempts struct {
	db *DB
}

// NewLoginAttempts 创建仓储。
func NewLoginAttempts(db *DB) *LoginAttempts {
	return &LoginAttempts{db: db}
}

// Blocked 返回是否处于锁定状态，以及还要等多久。
func (r *LoginAttempts) Blocked(ctx context.Context, identifier, ip string) (time.Duration, bool) {
	var blockedUntil *string

	err := r.db.QueryRowContext(ctx,
		`SELECT blocked_until FROM login_attempts WHERE identifier = ? AND ip = ?`,
		identifier, ip).Scan(&blockedUntil)

	if err != nil || blockedUntil == nil || *blockedUntil == "" {
		return 0, false
	}

	until, err := time.Parse("2006-01-02 15:04:05", *blockedUntil)
	if err != nil {
		return 0, false
	}

	now := time.Now().UTC()

	if now.Before(until) {
		return until.Sub(now), true
	}

	// 锁已过期，顺手清掉记录
	_, _ = r.db.ExecContext(ctx,
		`DELETE FROM login_attempts WHERE identifier = ? AND ip = ?`, identifier, ip)

	return 0, false
}

// Fail 记一次失败。连续失败达到上限时设置锁定时间。
//
// 返回当前是否已被锁定。
func (r *LoginAttempts) Fail(ctx context.Context, identifier, ip string) bool {
	now := time.Now().UTC()

	var (
		attempts     int
		updatedAtStr string
	)

	err := r.db.QueryRowContext(ctx,
		`SELECT attempts, updated_at FROM login_attempts WHERE identifier = ? AND ip = ?`,
		identifier, ip).Scan(&attempts, &updatedAtStr)

	if err != nil {
		// 没有记录或读失败：当作第一次失败
		attempts = 0
	} else if updatedAtStr != "" {
		// 超过滑动窗口就重新计数，避免几天前的一次失败一直累加
		if t, perr := time.Parse("2006-01-02 15:04:05", updatedAtStr); perr == nil {
			if now.Sub(t) > AttemptWindow {
				attempts = 0
			}
		}
	}

	attempts++

	var blockedUntil any

	locked := attempts >= MaxLoginAttempts

	if locked {
		blockedUntil = now.Add(LoginLockDuration).Format("2006-01-02 15:04:05")
	}

	if _, err := r.db.ExecContext(ctx, `
		INSERT INTO login_attempts (identifier, ip, attempts, blocked_until, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (identifier, ip) DO UPDATE SET
			attempts = excluded.attempts,
			blocked_until = excluded.blocked_until,
			updated_at = excluded.updated_at
	`, identifier, ip, attempts, blockedUntil, now.Format("2006-01-02 15:04:05")); err != nil {
		return locked
	}

	return locked
}

// Reset 登录成功后清掉失败记录。
func (r *LoginAttempts) Reset(ctx context.Context, identifier, ip string) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM login_attempts WHERE identifier = ? AND ip = ?`, identifier, ip)

	return err
}

// Cleanup 清掉过期的锁定记录，定时调用。
func (r *LoginAttempts) Cleanup(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		DELETE FROM login_attempts
		WHERE (blocked_until IS NULL OR blocked_until < ?) AND updated_at < ?
	`, Now(), time.Now().UTC().Add(-AttemptWindow).Format("2006-01-02 15:04:05"))
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}
