package auth

import (
	"strings"
	"testing"
	"time"
)

// 自实现的 TOTP 必须和 RFC 6238 的测试向量对得上，否则和认证器算出来的
// 是两套数，用户怎么输都不对。
//
// RFC 6238 附录 B 给的种子是 ASCII "12345678901234567890"，
// 这里转成 base32 后当作密钥使用。
func TestTOTPCodeMatchesRFC6238(t *testing.T) {
	// "12345678901234567890" 的 base32（无填充）
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	}

	for _, c := range cases {
		got, err := TOTPCode(secret, time.Unix(c.unix, 0))
		if err != nil {
			t.Fatalf("t=%d 计算失败：%v", c.unix, err)
		}

		if got != c.want {
			t.Errorf("t=%d：期望 %s，得到 %s", c.unix, c.want, got)
		}
	}
}

// 允许前后各一个窗口的漂移，但不能更宽。
func TestVerifyTOTPDrift(t *testing.T) {
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1700000000, 0)

	code, err := TOTPCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}

	if !VerifyTOTP(secret, code, now) {
		t.Error("当前窗口的码应该通过")
	}

	if !VerifyTOTP(secret, code, now.Add(TOTPStep)) {
		t.Error("上一个窗口的码应该通过（时钟慢一点）")
	}

	if !VerifyTOTP(secret, code, now.Add(-TOTPStep)) {
		t.Error("下一个窗口的码应该通过（时钟快一点）")
	}

	// 两个窗口以外必须拒绝
	if VerifyTOTP(secret, code, now.Add(3*TOTPStep)) {
		t.Error("超出容差范围仍然通过了")
	}

	// 格式不对的直接拒绝，不要去算
	if VerifyTOTP(secret, "abcdef", now) {
		t.Error("非数字不该通过")
	}

	if VerifyTOTP(secret, "12345", now) {
		t.Error("位数不对不该通过")
	}
}

// 密钥要大写、去空格、去填充都能认出来——用户手抄时很容易带进这些。
func TestTOTPSecretTolerance(t *testing.T) {
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1700000000, 0)

	want, err := TOTPCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}

	messy := " " + strings.ToLower(secret[:4]) + " " + strings.ToLower(secret[4:]) + "= "
	if got, err := TOTPCode(messy, now); err != nil || got != want {
		t.Errorf("容忍写法算出的码不一致：%v / %s vs %s", err, got, want)
	}
}

// 每次生成的密钥都不同，长度够用。
func TestNewTOTPSecret(t *testing.T) {
	a, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}

	b, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}

	if a == b {
		t.Fatal("两次生成的密钥相同")
	}

	// 20 字节 → 32 个 base32 字符
	if len(a) != 32 {
		t.Errorf("密钥长度不对：%d", len(a))
	}
}

// otpauth 链接要能被认证器解析：scheme、类型、参数齐全。
func TestTOTPURI(t *testing.T) {
	uri := TOTPURI("LDFRP", "admin", "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ")

	for _, want := range []string{
		"otpauth://totp/",
		"secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		"issuer=LDFRP",
		"algorithm=SHA1",
		"digits=6",
		"period=30",
	} {
		if !strings.Contains(uri, want) {
			t.Errorf("链接里缺少 %q：%s", want, uri)
		}
	}
}
