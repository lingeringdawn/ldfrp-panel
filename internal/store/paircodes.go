package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"math/big"
	"time"
)

// PairCodeTTL 是配对码的有效期。
//
// 够用户从面板把码抄到客户端，短到泄露了也很快失效。
const PairCodeTTL = 10 * time.Minute

// PairCode 是一条待使用的配对码。
type PairCode struct {
	ID        int64
	Name      string
	ExpiresAt time.Time
}

// PairCodes 是配对码仓储。
//
// 明文码只在生成时返回一次，库里只存哈希——和部署令牌同一个思路。
type PairCodes struct {
	db *DB
}

// NewPairCodes 创建仓储。
func NewPairCodes(db *DB) *PairCodes {
	return &PairCodes{db: db}
}

// Create 生成一条配对码。
func (r *PairCodes) Create(ctx context.Context, userID int64, name string) (string, *PairCode, error) {
	if name == "" {
		name = "agent"
	}

	code, err := randomPairCode()
	if err != nil {
		return "", nil, err
	}

	expires := time.Now().Add(PairCodeTTL)

	res, err := r.db.ExecContext(ctx, `
		INSERT INTO pair_codes (user_id, code_hash, name, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, userID, HashToken(code), name, expires.UTC().Format("2006-01-02 15:04:05"), Now())
	if err != nil {
		return "", nil, err
	}

	id, _ := res.LastInsertId()

	return code, &PairCode{ID: id, Name: name, ExpiresAt: expires}, nil
}

// Consume 校验并作废一条配对码，返回所属用户与设备名。
func (r *PairCodes) Consume(ctx context.Context, code string) (userID int64, name string, err error) {
	var (
		id      int64
		expires string
		usedAt  sql.NullString
	)

	err = r.db.QueryRowContext(ctx, `
		SELECT id, user_id, name, expires_at, used_at
		FROM pair_codes WHERE code_hash = ?
	`, HashToken(code)).Scan(&id, &userID, &name, &expires, &usedAt)

	if err != nil {
		if IsNotFound(err) {
			return 0, "", fmt.Errorf("配对码无效")
		}

		return 0, "", err
	}

	if usedAt.Valid {
		return 0, "", fmt.Errorf("配对码已被使用")
	}

	if t, err := ParseTime(expires); err == nil && time.Now().After(t) {
		return 0, "", fmt.Errorf("配对码已过期，请重新生成")
	}

	// 标记为已用，防止并发复用
	res, err := r.db.ExecContext(ctx,
		`UPDATE pair_codes SET used_at = ? WHERE id = ? AND used_at IS NULL`, Now(), id)
	if err != nil {
		return 0, "", err
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return 0, "", fmt.Errorf("配对码已被使用")
	}

	return userID, name, nil
}

// Cleanup 清理过期配对码。
func (r *PairCodes) Cleanup(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM pair_codes WHERE expires_at < ?`, Now())

	return err
}

// randomPairCode 生成形如 AB3D-7FK2 的配对码。
//
// 去掉容易混淆的字符（0/O、1/I/L），用户要手抄到客户端。
func randomPairCode() (string, error) {
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

	buf := make([]byte, 8)

	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}

		buf[i] = alphabet[n.Int64()]
	}

	return string(buf[:4]) + "-" + string(buf[4:]), nil
}
