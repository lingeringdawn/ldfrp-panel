package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// 设备绑定令牌。
//
// 和节点部署令牌完全同构：面板生成一个长随机令牌，用户把它连同
// 下载命令一起复制到目标机器执行，客户端拿令牌换长期凭证。
//
// 这里原本设计成「8 位易读的配对码」（AB3D-7FK2），出发点是让用户
// 能把它手抄到客户端界面里输入。但客户端是命令行工具、令牌已经写在
// 命令里，那层易读化没有任何价值，反而多一个概念、多一处 UI、
// 多一条「页面之间传码」的链路。现在统一成令牌。

// DeviceTokenTTL 是设备令牌的有效期。
//
// 比节点令牌短：设备通常就在手边，生成完立刻粘贴执行，
// 不需要留太久的窗口。
const DeviceTokenTTL = 10 * time.Minute

// DeviceToken 是一条待使用的设备绑定令牌。
type DeviceToken struct {
	ID        int64
	Name      string
	ExpiresAt time.Time
}

// DeviceTokens 是设备令牌仓储。
//
// 明文只在生成时返回一次，库里只存哈希。
type DeviceTokens struct {
	db *DB
}

// NewDeviceTokens 创建仓储。
func NewDeviceTokens(db *DB) *DeviceTokens {
	return &DeviceTokens{db: db}
}

// Create 生成一条设备令牌。
func (r *DeviceTokens) Create(ctx context.Context, userID int64, name string) (string, *DeviceToken, error) {
	if name == "" {
		name = "设备"
	}

	token, err := randomToken("dvt_")
	if err != nil {
		return "", nil, err
	}

	expires := time.Now().Add(DeviceTokenTTL)

	res, err := r.db.ExecContext(ctx, `
		INSERT INTO device_tokens (user_id, token_hash, name, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, userID, HashToken(token), name, expires.UTC().Format("2006-01-02 15:04:05"), Now())
	if err != nil {
		return "", nil, err
	}

	id, _ := res.LastInsertId()

	return token, &DeviceToken{ID: id, Name: name, ExpiresAt: expires}, nil
}

// Consume 校验并作废一条令牌，返回所属用户与设备名。
func (r *DeviceTokens) Consume(ctx context.Context, token string) (userID int64, name string, err error) {
	var (
		id      int64
		expires string
		usedAt  sql.NullString
	)

	err = r.db.QueryRowContext(ctx, `
		SELECT id, user_id, name, expires_at, used_at
		FROM device_tokens WHERE token_hash = ?
	`, HashToken(token)).Scan(&id, &userID, &name, &expires, &usedAt)

	if err != nil {
		if IsNotFound(err) {
			return 0, "", fmt.Errorf("设备令牌无效")
		}

		return 0, "", err
	}

	if usedAt.Valid {
		return 0, "", fmt.Errorf("设备令牌已被使用")
	}

	if t, err := ParseTime(expires); err == nil && time.Now().After(t) {
		return 0, "", fmt.Errorf("设备令牌已过期，请在面板重新生成")
	}

	// 标记为已用，防止并发复用
	res, err := r.db.ExecContext(ctx,
		`UPDATE device_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL`, Now(), id)
	if err != nil {
		return 0, "", err
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return 0, "", fmt.Errorf("设备令牌已被使用")
	}

	return userID, name, nil
}

// Cleanup 清理过期令牌。
func (r *DeviceTokens) Cleanup(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM device_tokens WHERE expires_at < ?`, Now())

	return err
}
