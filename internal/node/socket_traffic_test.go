package node

import "testing"

// ss -tin 的真实输出：每条连接两行，地址行 + TCP_INFO 行。
func TestParseSSOutput(t *testing.T) {
	const out = `Recv-Q Send-Q          Local Address:Port             Peer Address:PortProcess
0      0      [::ffff:172.19.21.187]:36666 [::ffff:220.197.236.29]:6432
	 cubic wscale:8,7 rto:248 rtt:47.6/6.128 bytes_sent:112090619 bytes_retrans:51288 bytes_received:1288692 segs_out:182526
0      0      172.19.21.187:36666           220.197.236.30:5041
	 cubic wscale:7,7 rto:200 bytes_sent:5000 bytes_received:700
`

	got := parseSSOutput(out)

	if len(got) != 1 {
		t.Fatalf("应只汇总到一个端口，得到 %d 个", len(got))
	}

	b, ok := got[36666]
	if !ok {
		t.Fatal("没有解析出 36666")
	}

	// 同端口的连接要相加
	if want := int64(112090619 + 5000); b.Out != want {
		t.Errorf("Out = %d，期望 %d", b.Out, want)
	}

	if want := int64(1288692 + 700); b.In != want {
		t.Errorf("In = %d，期望 %d", b.In, want)
	}
}

// 刚建立的连接没有 bytes_sent / bytes_received 字段，不能因此报错，
// 也不能让整次采样失败——否则一条空闲连接就能拖垮所有统计。
func TestParseSSOutputIdleConn(t *testing.T) {
	const out = `Recv-Q Send-Q Local Address:Port Peer Address:Port
0      0      127.0.0.1:19997    127.0.0.1:34246
	 cubic wscale:7,7 rto:200 segs_in:2 send 238312727273bps
`

	got := parseSSOutput(out)

	b, ok := got[19997]
	if !ok {
		t.Fatal("空闲连接也应出现在结果里")
	}

	if b.In != 0 || b.Out != 0 {
		t.Errorf("空闲连接的字节数应为 0，得到 in=%d out=%d", b.In, b.Out)
	}
}

// 表头和空行不能干扰解析。
func TestParseSSOutputEmpty(t *testing.T) {
	if got := parseSSOutput(""); len(got) != 0 {
		t.Errorf("空输入应返回空 map，得到 %v", got)
	}

	header := "Recv-Q Send-Q Local Address:Port Peer Address:Port\n"
	if got := parseSSOutput(header); len(got) != 0 {
		t.Errorf("只有表头时应返回空 map，得到 %v", got)
	}
}

func TestLocalPortOf(t *testing.T) {
	cases := []struct {
		line string
		want int
	}{
		{"0      0      172.19.21.187:36666           220.197.236.29:6432", 36666},
		{"0      0      [::ffff:172.19.21.187]:36666 [::ffff:220.197.236.29]:6432", 36666},
		{"0 0 127.0.0.1:30000 127.0.0.1:1234", 30000},
		{"bad", 0},
	}

	for _, c := range cases {
		if got := localPortOf(c.line); got != c.want {
			t.Errorf("localPortOf(%q) = %d，期望 %d", c.line, got, c.want)
		}
	}
}

func TestIntField(t *testing.T) {
	line := "\t cubic bytes_sent:112090619 bytes_retrans:51288 bytes_received:1288692"

	if got := intField(line, "bytes_sent:"); got != 112090619 {
		t.Errorf("bytes_sent = %d", got)
	}

	if got := intField(line, "bytes_received:"); got != 1288692 {
		t.Errorf("bytes_received = %d", got)
	}

	// 字段不存在时返回 0，而不是从别处误取
	if got := intField(line, "bytes_acked:"); got != 0 {
		t.Errorf("不存在的字段应为 0，得到 %d", got)
	}
}
