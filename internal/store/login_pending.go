package store

import (
	"context"
	"errors"
	"time"
)

// PendingLogins 存放「密码已过、还差一步动态码」的登录。
//
// 生命周期很短：默认五分钟内不去输验证码就作废，用户重新登录即可。
type PendingLogins struct {
	db *DB
}

// PendingLoginTTL 是两步登录的等待时间。
const PendingLoginTTL = 5 * time.Minute

// NewPendingLogins 创建仓储。
func NewPendingLogins(db *DB) *PendingLogins { return &PendingLogins{db: db} }

// Create 为某个用户生成一枚待验证令牌。
func (r *PendingLogins) Create(ctx context.Context, userID int64, token string) error {
	now := time.Now().UTC()

	_, err := r.db.ExecContext(ctx, `
		INSERT INTO login_pending (token, user_id, expires_at, created_at)
		VALUES (?, ?, ?, ?)
	`, token, userID,
		now.Add(PendingLoginTTL).Format("2006-01-02 15:04:05"),
		now.Format("2006-01-02 15:04:05"))

	return err
}

// Peek 查令牌对应的用户，但不作废。
//
// 页面刷新一次不该让待验证令牌失效；真正作废发生在验证通过（Consume）
// 或过期清理时。
func (r *PendingLogins) Peek(ctx context.Context, token string) int64 {
	var (
		userID  int64
		expires string
	)

	err := r.db.QueryRowContext(ctx, `
		SELECT user_id, expires_at FROM login_pending WHERE token = ?
	`, token).Scan(&userID, &expires)
	if err != nil {
		return 0
	}

	t, err := ParseTime(expires)
	if err != nil || time.Now().UTC().After(t) {
		return 0
	}

	return userID
}

// Consume 取出令牌对应的用户并立即作废。
//
// 一次性：验证码通过后这枚令牌就没有用了，留着只是多一个能猜的目标。
func (r *PendingLogins) Consume(ctx context.Context, token string) (int64, error) {
	var (
		userID  int64
		expires string
	)

	err := r.db.QueryRowContext(ctx, `
		SELECT user_id, expires_at FROM login_pending WHERE token = ?
	`, token).Scan(&userID, &expires)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return 0, nil
		}

		return 0, err
	}

	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM login_pending WHERE token = ?`, token); err != nil {
		return 0, err
	}

	t, err := ParseTime(expires)
	if err != nil || time.Now().UTC().After(t) {
		return 0, nil
	}

	return userID, nil
}

// Cleanup 删除已过期或已被消费的令牌。
func (r *PendingLogins) Cleanup(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM login_pending WHERE expires_at < ?`, Now())
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}
