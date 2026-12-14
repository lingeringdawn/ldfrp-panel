package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// User 是面板账号。
type User struct {
	ID             int64
	Username       string
	Email          *string
	PasswordHash   string
	GroupName      string
	Status         string // active | pending | disabled
	TrafficLimitMB int64
	// TrafficUsedBytes 是本月已用流量的精确值，配额判断以它为准。
	// TrafficUsedMB 只是展示用的换算值，由它派生。
	TrafficUsedBytes int64
	TrafficUsedMB    int64
	TunnelLimit      int
	BandwidthKbps    int
	FrpUser          string

	// TOTPSecret 为空表示没有开启两步验证；TOTPEnabled 单独存一列，
	// 用来区分「已生成密钥但还没确认」和「已启用」。
	TOTPSecret  string
	TOTPEnabled int

	SSOSub      *string
	SSOLogin    *string
	LastLoginAt *string
	CreatedAt   string
	UpdatedAt   string
}

// 账号状态取值。
const (
	StatusActive   = "active"
	StatusPending  = "pending"
	StatusDisabled = "disabled"
)

// Active 表示账号可以正常使用。
func (u *User) Active() bool { return u.Status == StatusActive }

// CanCreateTunnel 判断是否还有隧道额度。-1 表示不限。
func (u *User) CanCreateTunnel(current int) bool {
	return u.TunnelLimit < 0 || current < u.TunnelLimit
}

// RemainingMB 返回剩余流量额度（按 MB 计）。0 表示不限。
func (u *User) RemainingMB() int64 {
	if u.TrafficLimitMB <= 0 {
		return 0
	}

	left := u.TrafficLimitMB - u.TrafficUsedMB
	if left < 0 {
		return 0
	}

	return left
}

// OverTraffic 判断是否已超出流量额度。
func (u *User) OverTraffic() bool {
	if u.TrafficLimitMB <= 0 {
		return false
	}

	return u.TrafficUsedBytes >= u.TrafficLimitMB*1024*1024
}

// Users 是 users 表的仓储。
type Users struct {
	db *DB
}

// NewUsers 创建仓储。
func NewUsers(db *DB) *Users { return &Users{db: db} }

const userColumns = `id, username, email, password_hash, group_name, status,
	traffic_limit_mb, traffic_used_mb, traffic_used_bytes, tunnel_limit, bandwidth_kbps,
	frp_user, totp_secret, totp_enabled, sso_sub, sso_login, last_login_at, created_at, updated_at`

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var u User

	err := row.Scan(
		&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.GroupName, &u.Status,
		&u.TrafficLimitMB, &u.TrafficUsedMB, &u.TrafficUsedBytes, &u.TunnelLimit, &u.BandwidthKbps,
		&u.FrpUser, &u.TOTPSecret, &u.TOTPEnabled, &u.SSOSub, &u.SSOLogin, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	return &u, nil
}

// FindByID 按主键查用户。
func (r *Users) FindByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(r.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE id = ?`, id))
}

// FindByUsername 按登录名查用户。大小写不敏感，避免用户记错大小写。
func (r *Users) FindByUsername(ctx context.Context, username string) (*User, error) {
	return scanUser(r.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE username = ? COLLATE NOCASE`,
		strings.TrimSpace(username)))
}

// FindByEmail 按邮箱查用户。
func (r *Users) FindByEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(r.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE email = ? COLLATE NOCASE`,
		strings.TrimSpace(email)))
}

// FindByFrpUser 按 frp 鉴权名查用户，frpc 登录时用。
func (r *Users) FindByFrpUser(ctx context.Context, frpUser string) (*User, error) {
	return scanUser(r.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE frp_user = ?`, frpUser))
}

// FindBySSOSub 按外部身份标识查用户。
func (r *Users) FindBySSOSub(ctx context.Context, sub string) (*User, error) {
	return scanUser(r.db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE sso_sub = ?`, sub))
}

// ResetMonthlyTraffic 把所有用户的当月已用清零。
//
// 返回被重置的人数，便于日志核对。配额为不限的用户也会被清零——
// 数字留着不归零没有意义，反而会让页面显示一个只涨不跌的值。
func (r *Users) ResetMonthlyTraffic(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE users SET traffic_used_mb = 0, traffic_used_bytes = 0, updated_at = ?
		 WHERE traffic_used_mb > 0 OR traffic_used_bytes > 0`, Now())
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

// List 返回全部用户，按 ID 倒序（新注册的在前）。
//
// 用户量可控，先全量返回；真需要分页时再加 limit/offset。
func (r *Users) List(ctx context.Context) ([]*User, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+userColumns+` FROM users ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*User

	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, u)
	}

	return out, rows.Err()
}

// Create 新建用户，返回主键。
func (r *Users) Create(ctx context.Context, u *User) (int64, error) {
	now := Now()

	res, err := r.db.ExecContext(ctx, `
		INSERT INTO users (
			username, email, password_hash, group_name, status,
			traffic_limit_mb, traffic_used_mb, traffic_used_bytes, tunnel_limit, bandwidth_kbps,
			frp_user, sso_sub, sso_login, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		u.Username, u.Email, u.PasswordHash, u.GroupName, u.Status,
		u.TrafficLimitMB, u.TrafficUsedMB, u.TrafficUsedBytes, u.TunnelLimit, u.BandwidthKbps,
		u.FrpUser, u.SSOSub, u.SSOLogin, now, now,
	)
	if err != nil {
		return 0, fmt.Errorf("创建用户失败：%w", err)
	}

	return res.LastInsertId()
}

// UpdatePassword 改密码。
// SetEmail 更新账号邮箱，传 nil 表示清空。
//
// 邮箱只是资料，不参与登录（登录用用户名），也没有找回密码的入口，
// 所以用户自己改不需要额外验证。但 users.email 上有唯一约束，
// 冲突要由调用方先查再改。
// TOTPOn 判断这个账号是否已经启用两步验证。
func (u *User) TOTPOn() bool {
	return u.TOTPEnabled == 1 && u.TOTPSecret != ""
}

// ResetTOTPByName 按账号名清除两步验证。命令行工具用。
//
// 返回受影响的行数，调用方据此判断账号是否存在。
func (r *Users) ResetTOTPByName(ctx context.Context, username string) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE users SET totp_secret = '', totp_enabled = 0, updated_at = ?
		WHERE username = ? COLLATE NOCASE
	`, Now(), username)
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

// SetTOTP 写入两步验证的密钥与启用状态。
//
// 传空密钥表示清除（关闭两步验证，或管理员在命令行重置）。
func (r *Users) SetTOTP(ctx context.Context, id int64, secret string, enabled bool) error {
	flag := 0
	if enabled {
		flag = 1
	}

	_, err := r.db.ExecContext(ctx,
		`UPDATE users SET totp_secret = ?, totp_enabled = ?, updated_at = ? WHERE id = ?`,
		secret, flag, Now(), id)

	return err
}

func (r *Users) SetEmail(ctx context.Context, id int64, email *string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE users SET email = ?, updated_at = ? WHERE id = ?`,
		email, Now(), id)

	return err
}

func (r *Users) UpdatePassword(ctx context.Context, id int64, hash string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		hash, Now(), id)

	return err
}

// SetStatus 改账号状态。
func (r *Users) SetStatus(ctx context.Context, id int64, status string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE users SET status = ?, updated_at = ? WHERE id = ?`,
		status, Now(), id)

	return err
}

// TouchLogin 记录一次成功登录。
func (r *Users) TouchLogin(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE users SET last_login_at = ? WHERE id = ?`, Now(), id)

	return err
}

// Count 返回用户总数。
// Delete 删除一个用户。
//
// 设备、隧道、会话都是 ON DELETE CASCADE，会跟着一起清掉；
// 外键在连接串里已经打开，不依赖调用方手动收尾。
func (r *Users) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)

	return err
}

func (r *Users) Count(ctx context.Context) (int, error) {
	var n int

	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)

	return n, err
}

// CountByGroup 返回各组的用户数。
func (r *Users) CountByGroup(ctx context.Context) (map[string]int, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT group_name, COUNT(*) FROM users GROUP BY group_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]int{}

	for rows.Next() {
		var (
			name string
			n    int
		)

		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}

		out[name] = n
	}

	return out, rows.Err()
}

// AddTraffic 累加已用流量（MB）。
func (r *Users) AddTraffic(ctx context.Context, id int64, mb int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE users SET traffic_used_mb = traffic_used_mb + ? WHERE id = ?`, mb, id)

	return err
}

// ResetTraffic 把已用流量清零，放行或换周期时用。
func (r *Users) ResetTraffic(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE users SET traffic_used_mb = 0, traffic_used_bytes = 0, updated_at = ? WHERE id = ?`, Now(), id)

	return err
}

// ApplyGroupQuota 换组时把额度重置为新组的初始值。
//
// 只改额度，不动已用流量——换组不应该白送当月已消耗的额度。
func (r *Users) ApplyGroupQuota(ctx context.Context, id int64, groupName string, quota GroupQuota) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE users
		SET group_name = ?, tunnel_limit = ?, traffic_limit_mb = ?,
		    bandwidth_kbps = ?, updated_at = ?
		WHERE id = ?
	`, groupName, quota.TunnelLimit, quota.TrafficLimitMB,
		quota.BandwidthKbps, Now(), id)

	return err
}

// ExistsUsername 判断登录名是否被占用。
func (r *Users) ExistsUsername(ctx context.Context, username string) (bool, error) {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE username = ? COLLATE NOCASE`, username).Scan(&n)

	return n > 0, err
}

// ExistsEmail 判断邮箱是否被占用。
func (r *Users) ExistsEmail(ctx context.Context, email string) (bool, error) {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE email = ? COLLATE NOCASE`, email).Scan(&n)

	return n > 0, err
}

// IsNotFound 判断错误是否为「记录不存在」。
func IsNotFound(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
