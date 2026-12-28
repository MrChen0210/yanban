package main

// Go 重写 crates/yanban-core/src/pairing/wss.rs（B 类：WSS 传输层）。
// 语义对齐 Rust 版：只承载二进制数据帧的字节流、客户端帧强制掩码、
// 服务端帧不掩码、ping 自动回 pong、close/未知 opcode 关闭、
// 单帧上限 16 MiB、HTTP Upgrade 握手逐字一致。

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
)

const pairingWSSMaxFrame = 16 * 1024 * 1024
const pairingWSGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

func pairingValidHost(host string) bool {
	if len(host) > 253 || host == "" {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// pairingWSSURL 对齐 WssUrl。
type pairingWSSURL struct {
	Host string
	Port uint16
	Path string
}

func parsePairingWSSURL(value string) (pairingWSSURL, error) {
	value = strings.TrimSpace(value)
	rest, ok := strings.CutPrefix(value, "wss://")
	if !ok {
		return pairingWSSURL{}, errors.New("WSS 地址必须以 wss:// 开头")
	}
	if rest == "" {
		return pairingWSSURL{}, errors.New("WSS 地址缺少主机名")
	}
	authority, path := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		authority, path = rest[:i], rest[i:]
	}
	if authority == "" {
		return pairingWSSURL{}, errors.New("WSS 地址缺少主机名")
	}
	host, port := authority, uint16(443)
	if i := strings.LastIndexByte(authority, ':'); i >= 0 {
		h, p := authority[:i], authority[i+1:]
		if p == "" {
			return pairingWSSURL{}, errors.New("WSS 端口无效")
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return pairingWSSURL{}, errors.New("WSS 端口无效")
			}
		}
		parsed, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return pairingWSSURL{}, errors.New("WSS 端口无效")
		}
		host, port = h, uint16(parsed)
	}
	if host == "" || !pairingValidHost(host) {
		return pairingWSSURL{}, errors.New("WSS 主机名无效")
	}
	if port == 0 {
		return pairingWSSURL{}, errors.New("WSS 端口无效")
	}
	if path == "" {
		path = "/"
	}
	if len(path) > 1024 || strings.ContainsAny(path, " \x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f") {
		return pairingWSSURL{}, errors.New("WSS 路径无效")
	}
	return pairingWSSURL{Host: host, Port: port, Path: path}, nil
}

func (u pairingWSSURL) Authority() string {
	if u.Port == 443 {
		return u.Host
	}
	return fmt.Sprintf("%s:%d", u.Host, u.Port)
}

func (u pairingWSSURL) Canonical() string {
	return "wss://" + u.Authority() + u.Path
}

// pairingWSSStream 是 RFC6455 帧编解码字节流。
type pairingWSSStream struct {
	conn   net.Conn
	reader *bufio.Reader
	client bool
	rbuf   []byte
	closed bool
	mu     sync.Mutex // 保护写出（pong 与数据帧不交错）
}

func newPairingWSSStream(conn net.Conn, reader *bufio.Reader, client bool) *pairingWSSStream {
	if reader == nil {
		reader = bufio.NewReader(conn)
	}
	return &pairingWSSStream{conn: conn, reader: reader, client: client}
}

func pairingWSEncodeFrame(opcode byte, payload []byte, mask bool) ([]byte, error) {
	out := []byte{0x80 | (opcode & 0x0f)}
	maskBit := byte(0)
	if mask {
		maskBit = 0x80
	}
	switch n := len(payload); {
	case n < 126:
		out = append(out, maskBit|byte(n))
	case n <= 0xffff:
		out = append(out, maskBit|126, byte(n>>8), byte(n))
	default:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		out = append(out, maskBit|127)
		out = append(out, b[:]...)
	}
	if mask {
		var key [4]byte
		if _, err := rand.Read(key[:]); err != nil {
			return nil, err
		}
		out = append(out, key[:]...)
		start := len(out)
		out = append(out, payload...)
		for i := start; i < len(out); i++ {
			out[i] ^= key[(i-start)&3]
		}
		return out, nil
	}
	return append(out, payload...), nil
}

func (s *pairingWSSStream) writeFrame(opcode byte, payload []byte) error {
	frame, err := pairingWSEncodeFrame(opcode, payload, s.client)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.conn.Write(frame)
	return err
}

// Write 把字节封装为一个二进制帧（对齐 Rust poll_write）。
func (s *pairingWSSStream) Write(p []byte) (int, error) {
	if err := s.writeFrame(0x2, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *pairingWSSStream) Read(p []byte) (int, error) {
	for len(s.rbuf) == 0 {
		if s.closed {
			return 0, io.EOF
		}
		opcode, payload, err := s.readFrame()
		if err != nil {
			s.closed = true
			return 0, err
		}
		switch opcode {
		case 0x0, 0x1, 0x2:
			s.rbuf = append(s.rbuf, payload...)
		case 0x8:
			s.closed = true
			return 0, io.EOF
		case 0x9:
			_ = s.writeFrame(0xA, payload)
		case 0xA:
		default:
			s.closed = true
			return 0, io.EOF
		}
	}
	n := copy(p, s.rbuf)
	s.rbuf = s.rbuf[n:]
	return n, nil
}

func (s *pairingWSSStream) readFrame() (byte, []byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(s.reader, head[:]); err != nil {
		return 0, nil, err
	}
	opcode := head[0] & 0x0f
	masked := head[1]&0x80 != 0
	var plen uint64
	switch head[1] & 0x7f {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(s.reader, b[:]); err != nil {
			return 0, nil, err
		}
		plen = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(s.reader, b[:]); err != nil {
			return 0, nil, err
		}
		plen = binary.BigEndian.Uint64(b[:])
	default:
		plen = uint64(head[1] & 0x7f)
	}
	if plen > pairingWSSMaxFrame {
		return 0, nil, errors.New("WSS 帧超过大小上限")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(s.reader, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, plen)
	if _, err := io.ReadFull(s.reader, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return opcode, payload, nil
}

// Close 发 close 帧后关底层（对齐 poll_shutdown）。
func (s *pairingWSSStream) Close() error {
	_ = s.writeFrame(0x8, nil)
	return s.conn.Close()
}

func pairingWSAcceptKey(key string) string {
	sum := sha1.Sum([]byte(key + pairingWSGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// readPairingWSHeaders 读到 \r\n\r\n 为止（上限 16 KiB），返回头文本与
// 已缓冲的后续字节（帧数据不丢失）。
func readPairingWSHeaders(reader *bufio.Reader) (string, error) {
	var buf bytes.Buffer
	for buf.Len() <= 16*1024 {
		line, err := reader.ReadString('\n')
		buf.WriteString(line)
		if strings.HasSuffix(buf.String(), "\r\n\r\n") {
			return buf.String(), nil
		}
		if err != nil {
			break
		}
	}
	if strings.Contains(buf.String(), "\r\n\r\n") {
		return buf.String(), nil
	}
	return buf.String(), errors.New("WSS 握手读取失败")
}

func pairingWSHeaderValue(headers, name string) string {
	for _, line := range strings.Split(headers, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), name) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// pairingWSSClientHandshake 在已建 TLS 连接上做 HTTP Upgrade（客户端）。
func pairingWSSClientHandshake(conn net.Conn, url pairingWSSURL) (*pairingWSSStream, error) {
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	request := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		url.Path, url.Authority(), key)
	if _, err := conn.Write([]byte(request)); err != nil {
		return nil, errors.New("WSS 握手发送失败")
	}
	reader := bufio.NewReader(conn)
	response, err := readPairingWSHeaders(reader)
	if err != nil {
		return nil, err
	}
	firstLine, _, _ := strings.Cut(response, "\n")
	if !strings.Contains(firstLine, "101") {
		return nil, errors.New("WSS 服务端未接受 Upgrade（非 101）")
	}
	if pairingWSHeaderValue(response, "Sec-WebSocket-Accept") != pairingWSAcceptKey(key) {
		return nil, errors.New("WSS Sec-WebSocket-Accept 校验失败")
	}
	return newPairingWSSStream(conn, reader, true), nil
}

// pairingWSSServerHandshake 在已建 TLS 连接上完成 Upgrade（服务端）。
func pairingWSSServerHandshake(conn net.Conn) (*pairingWSSStream, error) {
	reader := bufio.NewReader(conn)
	request, err := readPairingWSHeaders(reader)
	if err != nil {
		return nil, err
	}
	key := pairingWSHeaderValue(request, "Sec-WebSocket-Key")
	if key == "" {
		return nil, errors.New("WSS 请求缺少 Sec-WebSocket-Key")
	}
	response := fmt.Sprintf(
		"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		pairingWSAcceptKey(key))
	if _, err := conn.Write([]byte(response)); err != nil {
		return nil, errors.New("WSS 握手响应发送失败")
	}
	return newPairingWSSStream(conn, reader, false), nil
}

// connectPairingWSS 连接公网 WSS（系统根证书校验）。
func connectPairingWSS(value string) (*pairingWSSStream, error) {
	return connectPairingWSSWithRoots(value, nil)
}

// connectPairingWSSPinned 连接并信任指定自签证书 DER（测试/内网）。
func connectPairingWSSPinned(value string, certDER []byte) (*pairingWSSStream, error) {
	pool := x509.NewCertPool()
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, errors.New("添加信任证书失败")
	}
	pool.AddCert(cert)
	return connectPairingWSSWithRoots(value, pool)
}

func connectPairingWSSWithRoots(value string, roots *x509.CertPool) (*pairingWSSStream, error) {
	url, err := parsePairingWSSURL(value)
	if err != nil {
		return nil, err
	}
	tcp, err := net.Dial("tcp", net.JoinHostPort(url.Host, strconv.Itoa(int(url.Port))))
	if err != nil {
		return nil, errors.New("无法连接 WSS 服务器")
	}
	if c, ok := tcp.(*net.TCPConn); ok {
		_ = c.SetNoDelay(true)
	}
	tlsConn := tls.Client(tcp, &tls.Config{ServerName: url.Host, RootCAs: roots, MinVersion: tls.VersionTLS12})
	if err := tlsConn.Handshake(); err != nil {
		tcp.Close()
		return nil, errors.New("WSS TLS 握手失败")
	}
	stream, err := pairingWSSClientHandshake(tlsConn, url)
	if err != nil {
		tlsConn.Close()
		return nil, err
	}
	return stream, nil
}

// pairingWSSServerTLSConfig 对齐 server_acceptor：给定证书 DER 与
// PKCS#8 私钥 DER 构造服务端 TLS 配置。
func pairingWSSServerTLSConfig(certDER, keyPKCS8DER []byte) (*tls.Config, error) {
	cert, err := tls.X509KeyPair(
		[]byte("-----BEGIN CERTIFICATE-----\n"+base64.StdEncoding.EncodeToString(certDER)+"\n-----END CERTIFICATE-----\n"),
		[]byte("-----BEGIN PRIVATE KEY-----\n"+base64.StdEncoding.EncodeToString(keyPKCS8DER)+"\n-----END PRIVATE KEY-----\n"),
	)
	if err != nil {
		return nil, errors.New("加载 TLS 证书/私钥失败")
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
}
