package web

import (
	"strings"
	"testing"
)

// 重新绑定的命令要能原样粘进 shell：密钥进得去、节点 id 对得上，
// 而且整条命令是单行的（多行会被终端拆成几次执行）。
func TestNodeRebindCommand(t *testing.T) {
	cmd := nodeRebindCommand(7, "ndk_abc123")

	if strings.Contains(cmd, "\n") {
		t.Error("命令里不该有换行")
	}

	if !strings.Contains(cmd, `"node_id":7`) {
		t.Errorf("节点 id 不对：%s", cmd)
	}

	if !strings.Contains(cmd, `"node_key":"ndk_abc123"`) {
		t.Errorf("密钥没写进去：%s", cmd)
	}

	// 要落到默认数据目录，并重启服务
	for _, want := range []string{"/var/lib/ldfrp-node/node-state.json", "systemctl restart ldfrpd-node"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("命令里缺少 %q：%s", want, cmd)
		}
	}
}

// JSON 里带双引号，必须被单引号包住，否则 shell 会把它们当引号解析掉。
func TestNodeRebindCommandQuoting(t *testing.T) {
	cmd := nodeRebindCommand(1, "ndk_x")

	if !strings.Contains(cmd, `'{"node_id":1`) {
		t.Errorf("JSON 没有被单引号包住：%s", cmd)
	}
}
