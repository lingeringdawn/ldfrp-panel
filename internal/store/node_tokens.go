package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"
)

// 节点在线判定窗口。
//
// 心跳间隔 30 秒，给三倍余量：网络抖动或短暂重启不应该立刻显示离线。
const NodeOnlineWindow = 90

// DeviceOnlineWindow 是设备的「在线」判定窗口（秒）。
//
// 客户端每 20 秒心跳一次，60 秒等于三个周期：偶尔丢一两次心跳
// 还不至于把设备算成离线，也就不会被自动停用。
const DeviceOnlineWindow = 60

// NodeTokenTTL 是部署令牌的有效期。
//
// 够管理员把命令复制到目标机器执行，短到万一泄露也很快失效。
const NodeTokenTTL = 30 * time.Minute

// DeployToken 是「添加节点」时生成的一次性令牌。
type DeployToken struct {
	ID        int64
	Name      string
	ExpiresAt time.Time
	CreatedAt string
}

// DeployTokens 是部署令牌仓储。
type DeployTokens struct {
	db *DB
}

// NewDeployTokens 创建仓储。
func NewDeployTokens(db *DB) *DeployTokens {
	return &DeployTokens{db: db}
}

// Create 生成一个部署令牌，返回明文与记录。
//
// 明文只在这里返回一次，库里存哈希。
func (r *DeployTokens) Create(ctx context.Context, name string, createdBy int64) (string, *DeployToken, error) {
	plain, err := randomToken("ndt_")
	if err != nil {
		return "", nil, err
	}

	expires := time.Now().Add(NodeTokenTTL)
	expiresStr := expires.UTC().Format("2006-01-02 15:04:05")

	res, err := r.db.ExecContext(ctx, `
		INSERT INTO node_tokens (token_hash, name, expires_at, created_by, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, HashToken(plain), name, expiresStr, createdBy, Now())
	if err != nil {
		return "", nil, err
	}

	id, _ := res.LastInsertId()

	return plain, &DeployToken{ID: id, Name: name, ExpiresAt: expires, CreatedAt: Now()}, nil
}

// Consume 校验并作废一个部署令牌。
//
// 返回预设的节点名；令牌不存在、已用过或已过期都返回错误。
func (r *DeployTokens) Consume(ctx context.Context, plain string) (string, error) {
	hash := HashToken(plain)

	var (
		id      int64
		name    string
		expires string
		usedAt  sql.NullString
	)

	err := r.db.QueryRowContext(ctx, `
		SELECT id, name, expires_at, used_at FROM node_tokens WHERE token_hash = ?
	`, hash).Scan(&id, &name, &expires, &usedAt)

	if err != nil {
		if IsNotFound(err) {
			return "", fmt.Errorf("部署令牌无效")
		}

		return "", err
	}

	if usedAt.Valid {
		return "", fmt.Errorf("部署令牌已被使用")
	}

	if t, err := ParseTime(expires); err == nil && time.Now().After(t) {
		return "", fmt.Errorf("部署令牌已过期，请重新生成")
	}

	// 作废：立即标记，防止并发复用
	res, err := r.db.ExecContext(ctx,
		`UPDATE node_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL`, Now(), id)
	if err != nil {
		return "", err
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return "", fmt.Errorf("部署令牌已被使用")
	}

	return name, nil
}

// Cleanup 清理过期令牌。
func (r *DeployTokens) Cleanup(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM node_tokens WHERE expires_at < ?`, Now())

	return err
}

// ---- 节点注册与心跳 ----

// RegisterNode 节点完成注册：写入密钥哈希与身份信息。
func (r *Nodes) RegisterNode(ctx context.Context, id int64, nodeKey, hostname, publicIP, version string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE nodes SET
			node_key_hash = ?, hostname = ?, public_ip = ?,
			node_ver = ?, heartbeat_at = ?, enabled = 1
		WHERE id = ?
	`, HashToken(nodeKey), hostname, publicIP, version, Now(), id)

	return err
}

// NodeByKey 按节点密钥查节点，用于每次心跳的身份识别。
func (r *Nodes) NodeByKey(ctx context.Context, nodeKey string) (*Node, error) {
	return scanNode(r.db.QueryRowContext(ctx,
		`SELECT `+nodeColumns+` FROM nodes WHERE node_key_hash = ? LIMIT 1`,
		HashToken(nodeKey)))
}

// TouchHeartbeat 记录一次心跳，同时更新节点的运行状态。
func (r *Nodes) TouchHeartbeat(ctx context.Context, id int64, frpsRunning bool, version string, appliedVersion int) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE nodes SET
			heartbeat_at = ?, frps_running = ?, applied_version = ?,
			node_ver = COALESCE(NULLIF(?, ''), node_ver)
		WHERE id = ?
	`, Now(), boolInt(frpsRunning), appliedVersion, version, id)

	return err
}

// BumpConfigVersion 把节点的配置版本加一，让节点下次心跳时知道要拉新配置。
func (r *Nodes) BumpConfigVersion(ctx context.Context, id int64) (int, error) {
	_, err := r.db.ExecContext(ctx,
		`UPDATE nodes SET config_version = config_version + 1 WHERE id = ?`, id)
	if err != nil {
		return 0, err
	}

	var v int

	if err := r.db.QueryRowContext(ctx,
		`SELECT config_version FROM nodes WHERE id = ?`, id).Scan(&v); err != nil {
		return 0, err
	}

	return v, nil
}

// SetNodeKey 重置节点的长期密钥，返回需要交给节点的那份明文。
//
// 用途是「节点丢了本地 state」：机器重装、数据目录被误删、盘坏了。
// 这种情况下节点既没有密钥、也没有可用的部署令牌（令牌是一次性的，
// 早就用掉了），只能由控制台重新发一个。
//
// 明文只在这里出现一次，库里存的是哈希。
func (r *Nodes) SetNodeKey(ctx context.Context, id int64, nodeKey string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE nodes SET node_key_hash = ? WHERE id = ?`, HashToken(nodeKey), id)

	return err
}

// SetNodeSecret 更新节点的 frp token（用于节点与 frpc 之间的认证）。
func (r *Nodes) SetNodeSecret(ctx context.Context, id int64, token string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE nodes SET frp_token = ? WHERE id = ?`, token, id)

	return err
}

// randomToken 生成带前缀的随机令牌。
func randomToken(prefix string) (string, error) {
	buf := make([]byte, 18)

	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return prefix + hex.EncodeToString(buf), nil
}
