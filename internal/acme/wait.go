package acme

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// 等待 TXT 记录在 DNS 里生效。
//
// 部署者点「我已添加」之后不能立刻通知 Let's Encrypt，因为各家 DNS
// 的传播速度差得很远。等一等能省掉一次失败重试——验证失败后订单要重来，
// 而 Let's Encrypt 对失败次数也有限制。

// waitForTXT 轮询 DNS，直到记录名解析出期望的值。
func waitForTXT(ctx context.Context, name, want string) error {
	deadline := time.Now().Add(dnsPropagationTimeout)

	// 先查一次，命中了就不用等
	if txtHas(name, want) {
		return nil
	}

	ticker := time.NewTicker(dnsPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case <-ticker.C:
			if time.Now().After(deadline) {
				return fmt.Errorf("等待 %s 的 TXT 记录超时。可能是记录还没添加、填错了位置，或者 DNS 服务商还没刷新缓存", name)
			}

			if txtHas(name, want) {
				return nil
			}
		}
	}
}

// txtHas 查一次 TXT 记录，判断期望值在不在里面。
//
// 同一名字下可能有多条 TXT（多值申请、或者部署者保留了旧记录），
// 所以只要包含即可，不要求唯一。
func txtHas(name, want string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	records, err := net.DefaultResolver.LookupTXT(ctx, name)
	if err != nil {
		return false
	}

	for _, r := range records {
		// 有的 DNS 服务商会给值加引号
		if strings.Trim(r, `"`) == want {
			return true
		}
	}

	return false
}
