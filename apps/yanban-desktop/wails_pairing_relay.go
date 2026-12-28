package main

// Go 重写 crates/yanban-core/src/pairing/relay.rs（B 类：TCP 中继路由）
// 与 bin/yanban-relay.rs。协议逐字节对齐：
//   头 21 字节 "YBP1" + hosting(0/1) + 16 字节路由标签；
//   host 注册成功回 READY(1)，配对成功双方各收 MATCHED(2)；
//   等待者上限 512、连接槽 1024、头部解析超时 4s、host 等待 24s、
//   双向转发上限 340s。

import (
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const (
	pairingRelayReady   = 1
	pairingRelayMatched = 2
)

func pairingRelayHeader(w io.Writer, hosting bool, tag [16]byte) error {
	var b [21]byte
	copy(b[:4], "YBP1")
	if hosting {
		b[4] = 1
	}
	copy(b[5:], tag[:])
	if _, err := w.Write(b[:]); err != nil {
		return errors.New("连接中断")
	}
	return nil
}

func pairingRelayParse(r io.Reader) (bool, [16]byte, error) {
	var b [21]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return false, [16]byte{}, errors.New("连接中断")
	}
	if string(b[:4]) != "YBP1" || b[4] > 1 {
		return false, [16]byte{}, errors.New("协议无效")
	}
	var tag [16]byte
	copy(tag[:], b[5:])
	return b[4] == 1, tag, nil
}

// pairingRelayJoin 对齐 relay::join：连中继、发头、等 READY/MATCHED。
func pairingRelayJoin(address string, tag [16]byte, hosting bool) (net.Conn, error) {
	socket, err := net.Dial("tcp", address)
	if err != nil {
		return nil, errors.New("中继不可达：无法建立连接")
	}
	if tcp, ok := socket.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
	}
	if err := pairingRelayHeader(socket, hosting, tag); err != nil {
		socket.Close()
		return nil, err
	}
	expected := byte(pairingRelayMatched)
	if hosting {
		expected = pairingRelayReady
	}
	var one [1]byte
	if _, err := io.ReadFull(socket, one[:]); err != nil || one[0] != expected {
		socket.Close()
		if hosting {
			return nil, errors.New("中继注册失败或已有同名会话")
		}
		return nil, errors.New("中继已连接，但对端不在线")
	}
	return socket, nil
}

// pairingRelayMatchedWait 对齐 relay::matched：host 等配对字节。
func pairingRelayMatchedWait(r io.Reader) error {
	var one [1]byte
	if _, err := io.ReadFull(r, one[:]); err != nil || one[0] != pairingRelayMatched {
		return errors.New("中继连接已过期")
	}
	return nil
}

type pairingRelayServer struct {
	mu      sync.Mutex
	waiters map[[16]byte]chan net.Conn
	slots   chan struct{}
}

// servePairingRelay 对齐 relay::serve（yanban-relay 入口）。
func servePairingRelay(listener net.Listener) error {
	server := &pairingRelayServer{
		waiters: map[[16]byte]chan net.Conn{},
		slots:   make(chan struct{}, 1024),
	}
	for {
		socket, err := listener.Accept()
		if err != nil {
			return errors.New("中继监听中断")
		}
		select {
		case server.slots <- struct{}{}:
		default:
			socket.Close()
			continue
		}
		go func() {
			defer func() { <-server.slots }()
			server.rendezvous(socket)
		}()
	}
}

func (s *pairingRelayServer) rendezvous(socket net.Conn) {
	if tcp, ok := socket.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
	}
	_ = socket.SetReadDeadline(time.Now().Add(4 * time.Second))
	host, tag, err := pairingRelayParse(socket)
	_ = socket.SetReadDeadline(time.Time{})
	if err != nil {
		socket.Close()
		return
	}
	if !host {
		s.mu.Lock()
		ch, ok := s.waiters[tag]
		if ok {
			delete(s.waiters, tag)
		}
		s.mu.Unlock()
		if !ok {
			socket.Close()
			return
		}
		ch <- socket
		return
	}
	ch := make(chan net.Conn, 1)
	s.mu.Lock()
	if _, exists := s.waiters[tag]; exists || len(s.waiters) >= 512 {
		s.mu.Unlock()
		socket.Close()
		return
	}
	s.waiters[tag] = ch
	s.mu.Unlock()
	cleanup := func() {
		s.mu.Lock()
		if s.waiters[tag] == ch {
			delete(s.waiters, tag)
		}
		s.mu.Unlock()
	}
	if _, err := socket.Write([]byte{pairingRelayReady}); err != nil {
		cleanup()
		socket.Close()
		return
	}
	// 等对端、host 断开或 24s 超时（对齐 Rust select 三分支）。
	peerCh := make(chan net.Conn, 1)
	go func() { peerCh <- <-ch }()
	disconnect := make(chan struct{})
	go func() {
		var one [1]byte
		_, _ = socket.Read(one[:])
		close(disconnect)
	}()
	stopWatch := func() {
		// 中断断开监视读，避免它偷走配对后的 Noise 字节。
		_ = socket.SetReadDeadline(time.Now())
		<-disconnect
		_ = socket.SetReadDeadline(time.Time{})
	}
	var peer net.Conn
	select {
	case peer = <-peerCh:
		stopWatch()
	case <-disconnect:
		cleanup()
		socket.Close()
		return
	case <-time.After(24 * time.Second):
		stopWatch()
		cleanup()
		socket.Close()
		return
	}
	cleanup()
	if _, err := socket.Write([]byte{pairingRelayMatched}); err != nil {
		socket.Close()
		peer.Close()
		return
	}
	if _, err := peer.Write([]byte{pairingRelayMatched}); err != nil {
		socket.Close()
		peer.Close()
		return
	}
	// 双向转发，上限 340s（对齐 copy_bidirectional + timeout）。
	deadline := time.Now().Add(340 * time.Second)
	_ = socket.SetDeadline(deadline)
	_ = peer.SetDeadline(deadline)
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(socket, peer); done <- struct{}{} }()
	go func() { _, _ = io.Copy(peer, socket); done <- struct{}{} }()
	<-done
	socket.Close()
	peer.Close()
	<-done
}
