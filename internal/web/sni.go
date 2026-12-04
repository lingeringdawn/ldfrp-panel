package web

import (
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// 443 上的分流。
//
// 三种流量共用这一个端口：
//
//	面板域名         终止 TLS，进控制台
//	HTTP 隧道域名    终止 TLS，反代给节点的 vhost_http
//	HTTPS 隧道域名   原样透传给节点的 vhost_https
//
// 最后一种是端到端加密：客户端和后端自己协商 TLS，中间任何一环
// 解密都等于把那层保护拆了。所以不能「先终止再转发」，必须在 TCP
// 层就按 SNI 决定这条连接归谁。

// sniDispatch 按 ClientHello 里的 SNI 决定连接的去向。
type sniDispatch struct {
	net.Listener

	tlsCfg *tls.Config

	// passthrough 判断某个域名要不要透传，返回目标和 true 表示透传。
	passthrough func(sni string) (backend string, ok bool)

	log interface {
		Warn(msg string, args ...any)
		Info(msg string, args ...any)
	}
}

// Accept 读一条连接，先看它的 SNI，再决定是交给 http.Server
// 还是直接转发出去。
//
// 透传的连接不进 http.Server，所以这里自己处理完再继续 Accept——
// 对调用方来说，这个 listener 只返回需要终止 TLS 的连接。
func (l *sniDispatch) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}

		// 读 ClientHello 可能被人吊着不发数据，设个上限
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))

		sni, prefix, err := peekSNI(conn)
		if err != nil {
			// 不是 TLS、或者连 ClientHello 都不完整：直接丢掉，
			// 不记日志——扫描器天天有
			_ = conn.Close()

			continue
		}

		_ = conn.SetReadDeadline(time.Time{})

		if l.passthrough != nil {
			if backend, ok := l.passthrough(sni); ok {
				go l.forward(conn, prefix, sni, backend)

				continue
			}
		}

		return tls.Server(&prefixConn{Conn: conn, prefix: prefix}, l.tlsCfg), nil
	}
}

// forward 把整条连接原样转给后端。
func (l *sniDispatch) forward(conn net.Conn, prefix []byte, sni, backend string) {
	defer conn.Close()

	upstream, err := net.DialTimeout("tcp", backend, 10*time.Second)
	if err != nil {
		l.log.Warn("透传连接建立失败", "sni", sni, "backend", backend, "err", err)

		return
	}

	defer upstream.Close()

	// 先补上已经读掉的那几个字节
	if len(prefix) > 0 {
		if _, err := upstream.Write(prefix); err != nil {
			return
		}
	}

	var wg sync.WaitGroup

	wg.Add(2)

	go func() {
		defer wg.Done()

		_, _ = io.Copy(upstream, conn)

		if c, ok := upstream.(*net.TCPConn); ok {
			_ = c.CloseWrite()
		}
	}()

	go func() {
		defer wg.Done()

		_, _ = io.Copy(conn, upstream)

		if c, ok := conn.(*net.TCPConn); ok {
			_ = c.CloseWrite()
		}
	}()

	wg.Wait()
}

// prefixConn 把已经读掉的前缀补回读流前面。
type prefixConn struct {
	net.Conn
	prefix []byte
}

func (c *prefixConn) Read(p []byte) (int, error) {
	if len(c.prefix) > 0 {
		n := copy(p, c.prefix)
		c.prefix = c.prefix[n:]

		return n, nil
	}

	return c.Conn.Read(p)
}

// peekSNI 读一条连接开头的 ClientHello，取出 SNI。
//
// 返回已经读掉的字节，调用方要把它们补回去——后面的 TLS 握手还得
// 从头解析一次。
func peekSNI(conn net.Conn) (string, []byte, error) {
	// TLS 记录头 5 字节：类型(1) 版本(2) 长度(2)
	header := make([]byte, 5)
	if _, err := io.ReadFull(conn, header); err != nil {
		return "", nil, err
	}

	if header[0] != 0x16 { // handshake
		return "", nil, errNotTLS
	}

	body := make([]byte, int(binary.BigEndian.Uint16(header[3:5])))
	if _, err := io.ReadFull(conn, body); err != nil {
		return "", nil, err
	}

	prefix := append(append([]byte{}, header...), body...)

	sni, err := parseClientHelloSNI(body)
	if err != nil {
		return "", prefix, err
	}

	return sni, prefix, nil
}

type sniError string

func (e sniError) Error() string { return string(e) }

const errNotTLS = sniError("不是 TLS 连接")

// parseClientHelloSNI 从 ClientHello 的扩展里找 server_name。
func parseClientHelloSNI(b []byte) (string, error) {
	// handshake: 类型(1) 长度(3) 版本(2) random(32)
	if len(b) < 38 || b[0] != 0x01 {
		return "", sniError("不是 ClientHello")
	}

	p := 4 + 2 + 32

	// session_id
	if p >= len(b) {
		return "", sniError("ClientHello 不完整")
	}

	sidLen := int(b[p])
	p += 1 + sidLen

	// cipher_suites
	if p+2 > len(b) {
		return "", sniError("ClientHello 不完整")
	}

	csLen := int(binary.BigEndian.Uint16(b[p : p+2]))
	p += 2 + csLen

	// compression_methods
	if p >= len(b) {
		return "", sniError("ClientHello 不完整")
	}

	cmLen := int(b[p])
	p += 1 + cmLen

	// extensions
	if p+2 > len(b) {
		return "", sniError("没有扩展")
	}

	extLen := int(binary.BigEndian.Uint16(b[p : p+2]))
	p += 2

	end := p + extLen
	if end > len(b) {
		end = len(b)
	}

	for p+4 <= end {
		typ := binary.BigEndian.Uint16(b[p : p+2])
		size := int(binary.BigEndian.Uint16(b[p+2 : p+4]))
		p += 4

		if p+size > end {
			break
		}

		if typ == 0x0000 { // server_name
			return parseServerName(b[p : p+size])
		}

		p += size
	}

	return "", sniError("ClientHello 里没有 SNI")
}

// parseServerName 解析 server_name 扩展。
func parseServerName(b []byte) (string, error) {
	// 列表长度(2) 类型(1) 名字长度(2) 名字
	if len(b) < 5 {
		return "", sniError("SNI 扩展不完整")
	}

	p := 2

	typ := b[p]
	nameLen := int(binary.BigEndian.Uint16(b[p+1 : p+3]))
	p += 3

	if typ != 0 || p+nameLen > len(b) {
		return "", sniError("SNI 不是主机名")
	}

	return strings.ToLower(string(b[p : p+nameLen])), nil
}
