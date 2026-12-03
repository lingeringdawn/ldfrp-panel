package agent

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/hub"
)

// 事件流。
//
// 面板要设备做什么（换版本、换身份、立刻拉配置）时，走这条长连接推过来，
// 不再等下一次心跳。心跳仍然保留：它带状态上报，也是连接断掉时的兜底。

// eventReconnect 是重连前的等待时间。
//
// 断线很可能是因为面板重启或网络抖动，等一小会儿再连，
// 避免面板刚起来就被几十台设备同时砸。
const eventReconnect = 5 * time.Second

// Events 订阅面板的事件流，把每条事件送进返回的通道。
//
// 函数内部自己重连，只有 ctx 取消才返回。调用方关掉 ctx 即可停止。
func (c *Client) Events(ctx context.Context, token string) <-chan hub.Event {
	out := make(chan hub.Event)

	go func() {
		defer close(out)

		for ctx.Err() == nil {
			if err := c.streamEvents(ctx, token, out); err != nil && ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(eventReconnect):
				}
			}
		}
	}()

	return out
}

// streamEvents 建立一次连接并把事件读出来，直到出错或 ctx 取消。
func (c *Client) streamEvents(ctx context.Context, token string, out chan<- hub.Event) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/agent/events", nil)
	if err != nil {
		return err
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")

	// 不带超时的客户端：这条连接本来就是长期挂着的，
	// 断开由 ctx 和读失败来判定。
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("事件的订阅被拒绝：HTTP %d", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)

	var (
		kind string
		data strings.Builder
	)

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}

		line = strings.TrimRight(line, "\r\n")

		switch {
		case line == "":
			// 空行表示一帧结束
			if kind != "" {
				select {
				case out <- hub.Event{Type: kind, Data: []byte(data.String())}:
				case <-ctx.Done():
					return ctx.Err()
				}
			}

			kind = ""
			data.Reset()

		case strings.HasPrefix(line, ":"):
			// 注释行（保活 ping），忽略

		case strings.HasPrefix(line, "event: "):
			kind = strings.TrimPrefix(line, "event: ")

		case strings.HasPrefix(line, "data: "):
			if data.Len() > 0 {
				data.WriteString("\n")
			}

			data.WriteString(strings.TrimPrefix(line, "data: "))
		}
	}
}
