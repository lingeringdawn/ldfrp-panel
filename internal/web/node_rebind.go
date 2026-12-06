package web

import (
	"fmt"
	"net/http"
	"strconv"
)

// nodeRebind 给一台节点重新发一份长期密钥。
//
// 场景是节点丢了本地的 node-state.json：机器重装、数据目录被误删、
// 磁盘坏了。这时候节点没有密钥，也没有可用的部署令牌——令牌是一次性的，
// 装机时就用掉了。没有这个入口，只能删掉节点重建，隧道得跟着改绑。
//
// 新密钥只显示一次，页面关掉就取不回来了。旧密钥立刻失效，
// 所以节点在写入新密钥之前会一直连不上，这是预期行为。
func (s *Server) nodeRebind(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	ctx := r.Context()

	n, err := s.nodes.Find(ctx, id)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	// 本机节点的身份由面板进程内嵌的 frps 直接持有，
	// 换掉密钥等于把它自己踢下线。
	if n.IsLocal {
		setFlash(w, flashErr, "本机节点不需要重新绑定")
		s.renderAfter(w, r, "/admin/nodes")

		return
	}

	key := "ndk_" + randomString(24)

	if err := s.nodes.SetNodeKey(ctx, id, key); err != nil {
		s.log.Error("重置节点密钥失败", "node", n.Name, "err", err)
		setFlash(w, flashErr, "重置失败")

		s.renderAfter(w, r, "/admin/nodes")

		return
	}

	s.log.Info("已重置节点密钥", "node", n.Name, "id", id)

	// 按部署命令的老办法：命令放进 cookie，跳回列表页时显示一次。
	setRebindCommand(w, nodeRebindCommand(n.ID, key))

	setFlash(w, flashOK, "已重置「"+n.Name+"」的密钥，按下面的命令写回节点")
	s.renderAfter(w, r, "/admin/nodes")
}

// nodeRebindCommand 生成在节点上执行的一条命令，用来写入新密钥。
//
// 覆盖的是安装脚本用的默认数据目录 /var/lib/ldfrp-node。
// 如果节点当初用 --data 换过位置，要自己改路径。
func nodeRebindCommand(nodeID int64, key string) string {
	state := fmt.Sprintf(`{"node_id":%d,"node_key":"%s"}`, nodeID, key)

	return fmt.Sprintf(
		`sudo mkdir -p /var/lib/ldfrp-node && printf '%%s' '%s' | sudo tee /var/lib/ldfrp-node/node-state.json >/dev/null && sudo systemctl restart ldfrpd-node`,
		state,
	)
}
