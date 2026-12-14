package view

import (
	"strings"
	"testing"
)

// 个人页的两步验证区块有三种状态，每种显示的东西不同。
// 这里只验证「该出现的出现了、不该出现的没出现」，模板语法错会直接失败。
func TestProfile2FABlock(t *testing.T) {
	r, err := New(func() string { return "Asia/Shanghai" })
	if err != nil {
		t.Fatalf("构建渲染器失败：%v", err)
	}

	base := map[string]any{
		"CSRF": "tok",
		"Profile": map[string]any{
			"Username":       "alice",
			"Status":         "active",
			"TunnelLimit":    10,
			"TrafficLimitMB": 1024,
			"TrafficUsedMB":  0,
			"CreatedAt":      "2026-01-01 00:00:00",
		},
		"Group":    "默认组",
		"SiteName": "LDFRP",
	}

	render := func(extra map[string]any) string {
		d := map[string]any{}
		for k, v := range base {
			d[k] = v
		}

		for k, v := range extra {
			d[k] = v
		}

		out, err := r.RenderString("profile", d)
		if err != nil {
			t.Fatalf("渲染失败：%v", err)
		}

		return out
	}

	// 未开启：只给「生成密钥」
	off := render(map[string]any{"TOTPEnabled": false, "TOTPSecret": ""})
	if !strings.Contains(off, "/profile/2fa/start") {
		t.Error("未开启时应显示生成密钥按钮")
	}

	if strings.Contains(off, "/profile/2fa/disable") {
		t.Error("未开启时不该显示关闭按钮")
	}

	// 已生成密钥待确认：显示密钥和链接，要求输入验证码
	pending := render(map[string]any{
		"TOTPEnabled": false,
		"TOTPSecret":  "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		"TOTPURI":     "otpauth://totp/LDFRP:alice?secret=X",
	})
	if !strings.Contains(pending, "/profile/2fa/enable") {
		t.Error("待确认时应显示确认开启按钮")
	}

	if !strings.Contains(pending, "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ") {
		t.Error("待确认时应显示密钥本身")
	}

	// 已开启：显示关闭表单，要求密码 + 动态码
	on := render(map[string]any{"TOTPEnabled": true, "TOTPSecret": "XXX"})
	if !strings.Contains(on, "/profile/2fa/disable") {
		t.Error("已开启时应显示关闭按钮")
	}

	if !strings.Contains(on, `name="password"`) {
		t.Error("关闭时应当要求当前密码")
	}

	if !strings.Contains(on, `name="code"`) {
		t.Error("关闭时应当要求动态码")
	}
}

// 登录第二步的页面要能渲染，并且带上 next 参数。
func TestLogin2FAPage(t *testing.T) {
	r, err := New(func() string { return "Asia/Shanghai" })
	if err != nil {
		t.Fatal(err)
	}

	out, err := r.RenderString("login_2fa", map[string]any{
		"CSRF":     "tok",
		"Next":     "/admin",
		"SiteName": "LDFRP",
	})
	if err != nil {
		t.Fatalf("渲染失败：%v", err)
	}

	// html/template 在 URL 上下文里会把 / 转成 %2f，这里只确认参数带上了
	if !strings.Contains(out, `action="/login/2fa?next=`) {
		t.Error("登录后的目标地址没带上")
	}

	if !strings.Contains(out, `name="code"`) {
		t.Error("缺少动态码输入框")
	}

	if !strings.Contains(out, "-reset-2fa") {
		t.Error("应当提示手机丢失时的恢复方式")
	}
}
