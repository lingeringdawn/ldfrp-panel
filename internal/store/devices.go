package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Device 是用户的一台机器。
type Device struct {
	ID        int64
	UserID    int64
	Name      string
	MachineID *string
	Prefix    string
	// FrpUser 是这台设备在 frps 上的身份，和面板账号无关。
	// 每台设备各自一个，撤销一台就作废它自己那一个。
	FrpUser      string
	Platform     string
	AgentVersion string
	LastSeenAt   *string
	RevokedAt    *string
	// DisabledAt 非空表示这台设备被临时停用：frpc 停掉，配置保留
	DisabledAt *string
	CreatedAt  string
}

// Online 判断设备在最近一次心跳窗口内是否活跃。
func (d *Device) Online(withinSeconds int) bool {
	if d.LastSeenAt == nil {
		return false
	}

	return freshWithin(*d.LastSeenAt, withinSeconds)
}

// Devices 是 devices 表的仓储。
type Devices struct {
	db *DB
}

// NewDevices 创建仓储。
func NewDevices(db *DB) *Devices { return &Devices{db: db} }

const deviceColumns = `id, user_id, name, machine_id, prefix, platform,
	agent_version, last_seen_at, revoked_at, created_at, frp_user, disabled_at`

func scanDevice(row interface{ Scan(...any) error }) (*Device, error) {
	var d Device

	err := row.Scan(
		&d.ID, &d.UserID, &d.Name, &d.MachineID, &d.Prefix, &d.Platform,
		&d.AgentVersion, &d.LastSeenAt, &d.RevokedAt, &d.CreatedAt, &d.FrpUser, &d.DisabledAt,
	)
	if err != nil {
		return nil, err
	}

	return &d, nil
}

// HashToken 计算令牌的 SHA-256，明文只在绑定时出现一次。
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))

	return hex.EncodeToString(sum[:])
}

// ListByUser 返回某个用户未撤销的设备。
func (r *Devices) ListByUser(ctx context.Context, userID int64) ([]*Device, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+deviceColumns+` FROM devices
		 WHERE user_id = ? AND revoked_at IS NULL
		 ORDER BY id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Device

	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, d)
	}

	return out, rows.Err()
}

// ListAll 返回所有未撤销的设备，管理侧用。
func (r *Devices) ListAll(ctx context.Context) ([]*Device, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+deviceColumns+` FROM devices
		 WHERE revoked_at IS NULL
		 ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Device

	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, d)
	}

	return out, rows.Err()
}

// Find 按主键查设备。
func (r *Devices) Find(ctx context.Context, id int64) (*Device, error) {
	return scanDevice(r.db.QueryRowContext(ctx,
		`SELECT `+deviceColumns+` FROM devices WHERE id = ?`, id))
}

// FindByToken 按令牌哈希查设备，agent 每次请求都要走这一步。
func (r *Devices) FindByToken(ctx context.Context, token string) (*Device, error) {
	return scanDevice(r.db.QueryRowContext(ctx,
		`SELECT `+deviceColumns+` FROM devices
		 WHERE token_hash = ? AND revoked_at IS NULL`, HashToken(token)))
}

// FindByMachine 按用户 + 硬件指纹查设备，重装后认回同一台。
func (r *Devices) FindByMachine(ctx context.Context, userID int64, machineID string) (*Device, error) {
	if machineID == "" {
		return nil, sql.ErrNoRows
	}

	return scanDevice(r.db.QueryRowContext(ctx,
		`SELECT `+deviceColumns+` FROM devices
		 WHERE user_id = ? AND machine_id = ? AND revoked_at IS NULL`,
		userID, machineID))
}

// Create 新建设备，返回主键与令牌明文。
func (r *Devices) Create(ctx context.Context, userID int64, name, machineID, platform string) (*Device, string, error) {
	raw := "ldf_" + randomHex(24)

	var machine any
	if machineID != "" {
		machine = machineID
	}

	// 每台设备一个独立的 frp 身份，和面板账号分开：
	// 撤销这台只作废它自己，不影响同账号下的其他设备。
	frpUser := "d_" + randomHex(6)

	res, err := r.db.ExecContext(ctx, `
		INSERT INTO devices (user_id, name, machine_id, token_hash, prefix, platform, created_at, frp_user)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, userID, name, machine, HashToken(raw), raw[:12], platform, Now(), frpUser)
	if err != nil {
		return nil, "", fmt.Errorf("创建设备失败：%w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return nil, "", err
	}

	dev, err := r.Find(ctx, id)
	if err != nil {
		return nil, "", err
	}

	return dev, raw, nil
}

// Touch 更新心跳时间与版本。
func (r *Devices) Touch(ctx context.Context, id int64, version, platform string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE devices
		SET last_seen_at = ?, agent_version = COALESCE(NULLIF(?, ''), agent_version),
		    platform = COALESCE(NULLIF(?, ''), platform)
		WHERE id = ?
	`, Now(), version, platform, id)

	return err
}

// Revoke 作废设备令牌，保留记录便于审计。
func (r *Devices) Revoke(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE devices SET revoked_at = ? WHERE id = ?`, Now(), id)

	return err
}

// RevokeAllForUser 作废某个用户的全部设备，停用账号时用。
func (r *Devices) RevokeAllForUser(ctx context.Context, userID int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE devices SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`,
		Now(), userID)

	return err
}

// Delete 彻底删除设备记录。
func (r *Devices) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id)

	return err
}

// IssueToken 给已有设备重新签发一个令牌。
//
// 用在「同一台机器重新绑定」的场景：保留原记录、换新令牌，
// 旧令牌随之失效，避免设备表里堆一堆重复条目。
func (r *Devices) IssueToken(ctx context.Context, id int64) (string, error) {
	token := "ldf_" + randomHex(24)

	_, err := r.db.ExecContext(ctx, `
		UPDATE devices SET token_hash = ?, revoked_at = NULL, last_seen_at = ?
		WHERE id = ?
	`, HashToken(token), Now(), id)
	if err != nil {
		return "", err
	}

	return token, nil
}

// CountByUser 返回该用户当前有效设备数。
func (r *Devices) CountByUser(ctx context.Context, userID int64) (int, error) {
	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM devices WHERE user_id = ? AND revoked_at IS NULL`,
		userID).Scan(&n)

	return n, err
}

func randomHex(n int) string {
	buf := make([]byte, n)

	for i := range buf {
		buf[i] = byte(randomInt(256))
	}

	return hex.EncodeToString(buf)
}

// FrpUserActive 判断某个 frp 用户当前是否有资格登录 frps。
//
// 撤销之后返回 false：那台设备即使手里还留着旧的 frp 令牌，重连也会
// 被 frps 的登录回调拒掉。
func (r *Devices) FrpUserActive(ctx context.Context, frpUser string) (bool, error) {
	if frpUser == "" {
		return false, nil
	}

	var n int

	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM devices WHERE frp_user = ? AND revoked_at IS NULL`,
		frpUser).Scan(&n)
	if err != nil {
		return false, err
	}

	return n > 0, nil
}

// ByFrpUser 按 frp 身份找设备，用于流量归属。
func (r *Devices) ByFrpUser(ctx context.Context, frpUser string) (*Device, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+deviceColumns+` FROM devices WHERE frp_user = ?`, frpUser)

	d, err := scanDevice(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}

		return nil, err
	}

	return d, nil
}

// Disabled 表示这台设备被临时停用。
func (d *Device) Disabled() bool { return d.DisabledAt != nil }

// DisableStale 把心跳超时的设备标记为停用，返回改了几台。
//
// 设备离线本身不影响什么——它本来就不在。标记停用的意义在于下次上线：
// 停用状态下客户端不会启动隧道，需要用户显式点一次「启动」。这能避免
// 一台放了很久的机器一开机就把隧道挂上去，而使用者并不知道。
//
// 用一条 UPDATE 而不是先查再逐条改：设备页每次渲染都会调它。
func (r *Devices) DisableStale(ctx context.Context, withinSeconds int) (int64, error) {
	cutoff := time.Now().UTC().
		Add(-time.Duration(withinSeconds) * time.Second).
		Format("2006-01-02 15:04:05")

	res, err := r.db.ExecContext(ctx, `
		UPDATE devices SET disabled_at = ?
		WHERE disabled_at IS NULL
		  AND revoked_at IS NULL
		  AND (last_seen_at IS NULL OR last_seen_at < ?)
	`, Now(), cutoff)
	if err != nil {
		return 0, err
	}

	n, _ := res.RowsAffected()

	return n, nil
}

// SetDisabled 停用或恢复一台设备。
func (r *Devices) SetDisabled(ctx context.Context, id int64, disabled bool) error {
	var v any

	if disabled {
		v = Now()
	}

	_, err := r.db.ExecContext(ctx,
		`UPDATE devices SET disabled_at = ? WHERE id = ?`, v, id)

	return err
}
