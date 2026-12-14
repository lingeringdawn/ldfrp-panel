package agent

import "testing"

// 节点令牌变了，指纹必须跟着变，否则客户端不会重建 frpc，
// 会一直拿旧令牌连，隧道永远起不来。
func TestConfigKeyCoversFrpToken(t *testing.T) {
	base := &Spec{
		Version: 1,
		Node: &Node{
			Addr:     "1.2.3.4",
			BindPort: 7000,
			FrpToken: "old-token",
		},
	}

	changed := &Spec{
		Version: 1,
		Node: &Node{
			Addr:     "1.2.3.4",
			BindPort: 7000,
			FrpToken: "new-token",
		},
	}

	a := configKey(base, "d_abc")
	b := configKey(changed, "d_abc")

	if a == b {
		t.Fatal("令牌不同却算出相同指纹：换令牌后不会重建 frpc")
	}

	// 同样的配置必须稳定，不能每次都重建
	if configKey(base, "d_abc") != a {
		t.Error("相同配置算出了不同指纹")
	}
}
