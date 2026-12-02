package frpc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	frpconfig "github.com/fatedier/frp/pkg/config"
	v1 "github.com/fatedier/frp/pkg/config/v1"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// 这些测试锁住两条容易踩的规则：
//   1. https 不能带 locations / hostHeaderRewrite
//   2. 生成的 TOML 必须能被 frpc 自己解析（字段名、层级一个都不能错）

func ptr[T any](v T) *T { return &v }

func testNode() *store.Node {
	return &store.Node{
		ID:             1,
		Name:           "测试节点",
		IP:             "10.0.0.1",
		BindPort:       7000,
		VhostHTTPPort:  8080,
		VhostHTTPSPort: 8443,
		FrpToken:       "secret-token",
	}
}

// parseWithFRP 用 frp 自己的加载器解析我们生成的 TOML。
//
// 这是最有力的验证：格式只要有一点不对，这里就会失败，
// 而不是等到用户机器上的 frpc 起不来。
func parseWithFRP(t *testing.T, toml string) (*v1.ClientCommonConfig, []v1.ProxyConfigurer) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "frpc.toml")

	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatalf("写临时配置失败：%v", err)
	}

	common, proxies, _, _, err := frpconfig.LoadClientConfig(path, true)
	if err != nil {
		t.Fatalf("frp 无法解析生成的配置：%v\n---\n%s", err, toml)
	}

	return common, proxies
}

func TestRenderParsableByFRP(t *testing.T) {
	tunnels := []*store.Tunnel{
		{Name: "mc", Type: store.TypeTCP, LocalIP: "127.0.0.1", LocalPort: 25565, RemotePort: ptr(30000)},
		{Name: "dns", Type: store.TypeUDP, LocalIP: "127.0.0.1", LocalPort: 53, RemotePort: ptr(30001)},
		{Name: "web", Type: store.TypeHTTP, LocalIP: "127.0.0.1", LocalPort: 8080,
			Domain: ptr("web.example.com"), Locations: ptr("/api"), HostHeader: ptr("backend.internal")},
		{Name: "secure", Type: store.TypeHTTPS, LocalIP: "127.0.0.1", LocalPort: 443,
			Domain: ptr("secure.example.com")},
	}

	out := Render(testNode(), "u_test", tunnels)
	common, proxies := parseWithFRP(t, out)

	if common.ServerAddr != "10.0.0.1" || common.ServerPort != 7000 {
		t.Errorf("服务器地址解析错误：%s:%d", common.ServerAddr, common.ServerPort)
	}

	if common.Auth.Token != "secret-token" {
		t.Errorf("token 未正确解析：%q", common.Auth.Token)
	}

	if common.User != "u_test" {
		t.Errorf("user 未正确解析：%q", common.User)
	}

	if len(proxies) != 4 {
		t.Fatalf("应解析出 4 条代理，实际 %d\n---\n%s", len(proxies), out)
	}

	wantTypes := []string{"tcp", "udp", "http", "https"}

	for i, want := range wantTypes {
		got := proxies[i].GetBaseConfig().Type

		if got != want {
			t.Errorf("第 %d 条类型应为 %s，实际 %s", i, want, got)
		}
	}
}

func TestHTTPSNeverCarriesHTTPOnlyFields(t *testing.T) {
	tunnels := []*store.Tunnel{{
		Name:      "secure",
		Type:      store.TypeHTTPS,
		LocalIP:   "127.0.0.1",
		LocalPort: 443,
		Domain:    ptr("secure.example.com"),
		// 数据库里残留了这两个字段也不能下发
		Locations:  ptr("/api"),
		HostHeader: ptr("backend.internal"),
	}}

	out := Render(testNode(), "u_test", tunnels)

	for _, banned := range []string{"locations", "hostHeaderRewrite"} {
		if strings.Contains(out, banned) {
			t.Errorf("https 隧道不应包含 %s：\n%s", banned, out)
		}
	}

	// 关键：frp 必须能解析
	parseWithFRP(t, out)
}

func TestHTTPKeepsHTTPOnlyFields(t *testing.T) {
	tunnels := []*store.Tunnel{{
		Name:       "web",
		Type:       store.TypeHTTP,
		LocalIP:    "127.0.0.1",
		LocalPort:  8080,
		Domain:     ptr("web.example.com"),
		Locations:  ptr("/api"),
		HostHeader: ptr("backend.internal"),
	}}

	out := Render(testNode(), "u_test", tunnels)

	for _, want := range []string{"locations", "hostHeaderRewrite"} {
		if !strings.Contains(out, want) {
			t.Errorf("http 隧道应包含 %s：\n%s", want, out)
		}
	}

	parseWithFRP(t, out)
}

func TestRenderWithoutToken(t *testing.T) {
	node := testNode()
	node.FrpToken = ""

	out := Render(node, "u_test", nil)

	if strings.Contains(out, "auth.token") {
		t.Errorf("无 token 时不应输出 auth.token：\n%s", out)
	}

	parseWithFRP(t, out)
}
