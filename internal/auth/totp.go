package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// 两步验证。算法是 RFC 6238 的默认组合：SHA-1、30 秒步长、6 位数字，
// 和 Google Authenticator、Aegis、1Password 这些主流认证器都对得上。
//
// 自己实现而不是引第三方库：这段逻辑总共不到五十行，引库反而多一份
// 需要跟进的依赖和供应链风险。

// TOTPStep 是验证码的有效期。
const TOTPStep = 30 * time.Second

// TOTPDigits 是验证码位数。
const TOTPDigits = 6

// NewTOTPSecret 生成一条新的 base32 密钥。
//
// 20 字节：HOTP 规定的最小密钥长度，160 位足够。
func NewTOTPSecret() (string, error) {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	// 去掉填充：认证器接受的格式里不带 =
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf), nil
}

// TOTPCode 算出某个时刻的验证码。
func TOTPCode(secret string, t time.Time) (string, error) {
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return "", err
	}

	counter := uint64(t.Unix()) / uint64(TOTPStep/time.Second)

	var msg [8]byte

	binary.BigEndian.PutUint64(msg[:], counter)

	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])

	sum := mac.Sum(nil)

	// 动态截断：用最后一字节的低 4 位作偏移，取 4 字节并抹掉符号位
	offset := sum[len(sum)-1] & 0x0f

	code := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])

	return fmt.Sprintf("%06d", code%1000000), nil
}

// VerifyTOTP 校验一个验证码，允许前后各一个窗口。
//
// 容一个窗口是为了容忍时钟漂移：手机和服务器差十几秒很常见，不放宽的话
// 用户会莫名其妙被拒。放宽两个窗口以上就没有意义了。
func VerifyTOTP(secret, code string, now time.Time) bool {
	code = strings.TrimSpace(code)
	if len(code) != TOTPDigits {
		return false
	}

	for _, drift := range []time.Duration{0, -TOTPStep, TOTPStep} {
		want, err := TOTPCode(secret, now.Add(drift))
		if err != nil {
			return false
		}

		// 定长比较，避免按位短路泄露信息（六位数字，风险很小，但成本为零）
		if hmac.Equal([]byte(want), []byte(code)) {
			return true
		}
	}

	return false
}

// TOTPURI 返回 otpauth:// 链接，认证器扫码用。
func TOTPURI(issuer, account, secret string) string {
	// label 里的冒号是 RFC 规定的分隔符，其余字符要转义
	label := url.PathEscape(issuer + ":" + account)

	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")

	return "otpauth://totp/" + label + "?" + q.Encode()
}

// decodeTOTPSecret 把 base32 密钥还原成字节。
//
// 大小写、空格、填充都容忍：用户手抄密钥时很容易带进这些。
func decodeTOTPSecret(secret string) ([]byte, error) {
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	clean = strings.TrimRight(clean, "=")

	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(clean)
	if err != nil {
		return nil, fmt.Errorf("两步验证密钥格式不对：%w", err)
	}

	return key, nil
}
