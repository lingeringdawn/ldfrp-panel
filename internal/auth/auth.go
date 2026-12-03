// Package auth 负责密码、会话与 CSRF。
//
// 会话存数据库而不是塞进签名 cookie：账号被停用时需要能立刻让所有会话失效，
// 无状态 token 做不到这一点。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// SessionTTL 是会话有效期。面板是低频操作，给 7 天比较省心。
const SessionTTL = 7 * 24 * time.Hour

// ErrInvalidCredentials 表示账号或密码不对。
//
// 不区分「用户不存在」和「密码错误」，避免被用来枚举账号。
var ErrInvalidCredentials = errors.New("账号或密码不正确")

// ErrAccountInactive 表示账号存在但不可登录。
var ErrAccountInactive = errors.New("账号尚未启用或已被停用")

// HashPassword 生成 bcrypt 哈希。
func HashPassword(plain string) (string, error) {
	raw, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("生成密码哈希失败：%w", err)
	}

	return string(raw), nil
}

// VerifyPassword 校验密码。
func VerifyPassword(hash, plain string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// Session 是一条已登录会话。
type Session struct {
	ID        string
	UserID    int64
	CSRFToken string
	ExpiresAt time.Time
}

// Manager 负责会话的建立、查询与销毁。
type Manager struct {
	db *store.DB
}

// NewManager 创建会话管理器。
func NewManager(db *store.DB) *Manager {
	return &Manager{db: db}
}

// Create 为指定用户新建会话。
func (m *Manager) Create(ctx context.Context, userID int64, ip, userAgent string) (*Session, error) {
	id, err := randomToken(32)
	if err != nil {
		return nil, err
	}

	csrf, err := randomToken(32)
	if err != nil {
		return nil, err
	}

	expires := time.Now().UTC().Add(SessionTTL)

	if _, err := m.db.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, csrf_token, ip, user_agent, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, id, userID, csrf, ip, truncate(userAgent, 200), formatTime(expires), store.Now()); err != nil {
		return nil, fmt.Errorf("写入会话失败：%w", err)
	}

	return &Session{
		ID:        id,
		UserID:    userID,
		CSRFToken: csrf,
		ExpiresAt: expires,
	}, nil
}

// Lookup 按会话 ID 查会话，过期的当作不存在并顺手清理。
func (m *Manager) Lookup(ctx context.Context, id string) (*Session, error) {
	if id == "" {
		return nil, sql.ErrNoRows
	}

	var (
		s         Session
		expiresAt string
	)

	err := m.db.QueryRowContext(ctx, `
		SELECT s.id, s.user_id, s.csrf_token, s.expires_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.id = ? AND u.status <> 'disabled'
	`, id).Scan(&s.ID, &s.UserID, &s.CSRFToken, &expiresAt)

	if err != nil {
		return nil, err
	}

	exp, err := time.Parse("2006-01-02 15:04:05", expiresAt)
	if err != nil {
		return nil, fmt.Errorf("解析会话过期时间失败：%w", err)
	}

	if time.Now().UTC().After(exp) {
		_, _ = m.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)

		return nil, sql.ErrNoRows
	}

	s.ExpiresAt = exp

	return &s, nil
}

// Destroy 删除单个会话。
func (m *Manager) Destroy(ctx context.Context, id string) error {
	_, err := m.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)

	return err
}

// DestroyForUser 删除某个用户的全部会话，用于停用账号、改密码。
func (m *Manager) DestroyForUser(ctx context.Context, userID int64) error {
	_, err := m.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)

	return err
}

// Cleanup 清掉过期会话，启动时和定时调用。
func (m *Manager) Cleanup(ctx context.Context) (int64, error) {
	res, err := m.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, store.Now())
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

// VerifyCSRF 比较提交的 token 与会话里的值。
//
// 用常数时间比较，避免通过响应时间猜测 token。
func VerifyCSRF(session *Session, submitted string) bool {
	if session == nil || submitted == "" {
		return false
	}

	return subtle.ConstantTimeCompare([]byte(session.CSRFToken), []byte(submitted)) == 1
}

// randomToken 生成 URL 安全的随机字符串。
func randomToken(n int) (string, error) {
	buf := make([]byte, n)

	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成随机数失败：%w", err)
	}

	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// truncate 按字符截断，避免多字节字符被切坏。
func truncate(s string, max int) string {
	r := []rune(strings.TrimSpace(s))

	if len(r) <= max {
		return string(r)
	}

	return string(r[:max])
}

func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05")
}
