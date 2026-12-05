package frps

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// 流量采集：读 frps 内置 dashboard 的只读 API。
//
// frps 已经按代理统计了当日流量，直接取比自己算准确得多——
// 它知道每条连接实际转发了多少字节。

// ProxyStats 是一条代理的运行时统计。
type ProxyStats struct {
	Name            string `json:"name"`
	User            string `json:"user"`
	TodayTrafficIn  int64  `json:"todayTrafficIn"`
	TodayTrafficOut int64  `json:"todayTrafficOut"`
	CurConns        int64  `json:"curConns"`

	// Conf 是这条代理的配置。TCP/UDP 代理带 remotePort，HTTP/HTTPS 不带
	// （它们靠域名区分），所以 remotePort > 0 就足以判断该不该去本机
	// socket 上找这条隧道的活跃连接。
	Conf struct {
		RemotePort int `json:"remotePort"`
	} `json:"conf"`
}

// proxyListResponse 是 /api/proxy/{type} 的应答。
type proxyListResponse struct {
	Proxies []ProxyStats `json:"proxies"`
}

// proxyTypes 是 frps 会统计的四类代理。
var proxyTypes = []string{"tcp", "udp", "http", "https"}

// CollectTraffic 拉取全部代理的流量统计。
//
// 任何一类失败都不影响其他类：某一类没有代理时 frps 会返回空列表，
// 而不是错误，所以这里只在整体连不上时才报错。
func (m *Manager) CollectTraffic(ctx context.Context) ([]ProxyStats, error) {
	addr, user, pass := m.DashboardURL()

	if addr == "" {
		return nil, fmt.Errorf("frps 未运行")
	}

	client := &http.Client{Timeout: 5 * time.Second}

	var out []ProxyStats

	var firstErr error

	for _, typ := range proxyTypes {
		stats, err := fetchProxyType(ctx, client, addr, user, pass, typ)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}

			continue
		}

		out = append(out, stats...)
	}

	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}

	return out, nil
}

// fetchProxyType 取某一类代理的统计。
func fetchProxyType(
	ctx context.Context,
	client *http.Client,
	addr, user, pass, typ string,
) ([]ProxyStats, error) {
	url := "http://" + addr + "/api/proxy/" + typ

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	req.SetBasicAuth(user, pass)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("dashboard 返回 HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	var parsed proxyListResponse

	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 %s 代理统计失败：%w", typ, err)
	}

	return parsed.Proxies, nil
}
