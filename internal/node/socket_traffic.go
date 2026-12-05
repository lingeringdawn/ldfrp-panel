package node

import (
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// portBytes 是一个本地端口上所有活跃连接的累计字节数。
//
// 方向以服务端（节点）为准：
//
//	In   服务端收到的，由用户发出
//	Out  服务端发出的，由用户接收
type portBytes struct {
	In  int64
	Out int64
}

// sampleActiveBytes 读本机 TCP 连接的实时字节数，按本地端口汇总。
//
// 背景：frp 的 todayTraffic 只在连接关闭时累加（见 server/proxy/proxy.go
// 里 joinUserConnection 返回之后才调 AddTrafficIn/Out）。长连接一直不断，
// 那部分流量就一直不进统计。这里把「还活着的连接已经传了多少」读出来，
// 与 frp 的累计相加，才是一条隧道的完整用量。
//
// 两个计数不重叠：连接活着时只在 ss 里，关闭那一刻转移到 frp 的累计里。
//
// 拿不到就返回 nil，调用方退化成只用 frp 的值——数据滞后总好过报错。
func sampleActiveBytes() map[int]portBytes {
	// ss 是 iproute2 的一部分，只有 Linux 有。节点脚本也只提供 Linux。
	if runtime.GOOS != "linux" {
		return nil
	}

	out, err := exec.Command("ss", "-tin", "state", "established").Output()
	if err != nil {
		return nil
	}

	return parseSSOutput(string(out))
}

// parseSSOutput 解析 ss -tin 的输出。
//
// 每条连接两行：
//
//	Recv-Q Send-Q Local Address:Port Peer Address:Port
//	\t cubic ... bytes_sent:123 ... bytes_received:456 ...
//
// 第二行带 \t 前缀，是这条连接的 TCP_INFO。
// 注意 bytes_sent / bytes_received 只在真的收发过数据时才出现，
// 刚建立的空闲连接没有这两个字段，取不到按 0 计。
func parseSSOutput(out string) map[int]portBytes {
	result := map[int]portBytes{}
	curPort := 0

	for _, line := range strings.Split(out, "\n") {
		if line == "" || strings.HasPrefix(line, "Recv-Q") {
			continue
		}

		// 地址行不以空白开头，统计行以 \t 开头
		if !strings.HasPrefix(line, "\t") {
			curPort = localPortOf(line)

			continue
		}

		if curPort <= 0 {
			continue
		}

		b := result[curPort]
		b.Out += intField(line, "bytes_sent:")
		b.In += intField(line, "bytes_received:")
		result[curPort] = b
	}

	return result
}

// localPortOf 从 ss 的地址行里取本地端口。
//
// 形如 "0 0 127.0.0.1:36666 220.197.236.29:6432"，
// 本地地址是第三列；IPv6 写成 "[::ffff:172.19.21.187]:36666"，
// 统一取最后一个冒号之后的部分。
func localPortOf(line string) int {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return 0
	}

	addr := fields[2]

	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return 0
	}

	port, err := strconv.Atoi(addr[i+1:])
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}

	return port
}

// intField 取出 "key:123" 形式的数值，取不到返回 0。
func intField(line, key string) int64 {
	i := strings.Index(line, key)
	if i < 0 {
		return 0
	}

	rest := line[i+len(key):]

	end := strings.IndexByte(rest, ' ')
	if end < 0 {
		end = len(rest)
	}

	v, err := strconv.ParseInt(rest[:end], 10, 64)
	if err != nil {
		return 0
	}

	return v
}
