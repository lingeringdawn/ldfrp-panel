package web

import (
	"context"
	"fmt"
)

// nextNodeName 生成一个未被占用的默认节点名，形如「节点1」。
//
// 节点名会展示给普通用户（建隧道时的下拉里就是它），多台节点都叫「节点」
// 的话用户分不清该选哪台，所以默认值带上编号。
//
// 编号从 1 开始往上找第一个没被用过的。删掉「节点2」之后再新建，
// 会补回「节点2」这个坑，而不是继续往后排——对使用者来说
// 「现在有几台、编号到几」比「历史上建过几台」更好理解。
func (s *Server) nextNodeName(ctx context.Context) string {
	list, err := s.nodes.List(ctx)
	if err != nil {
		// 读不出来也不影响建节点，给个能用的默认值就行
		return "节点1"
	}

	used := make(map[string]bool, len(list))
	for _, n := range list {
		used[n.Name] = true
	}

	for i := 1; ; i++ {
		name := fmt.Sprintf("节点%d", i)
		if !used[name] {
			return name
		}
	}
}
