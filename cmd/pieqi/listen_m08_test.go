package main

import (
	"net"
	"testing"

	"pieqi/internal/config"
)

func TestInternalBaseURL_UsesLoopbackIPv4(t *testing.T) {
	if got := internalBaseURL(3000); got != "http://127.0.0.1:3000" {
		t.Fatalf("internalBaseURL = %q, want http://127.0.0.1:3000", got)
	}
	if got := internalBaseURL(4567); got != "http://127.0.0.1:4567" {
		t.Fatalf("internalBaseURL(4567) = %q", got)
	}
}

func TestListenAddr_DefaultIsAllInterfacesAndLoopbackReachable(t *testing.T) {
	// 临时端口（:0），不占用真实 3000；验证默认 :port 全接口绑定后 127.0.0.1 可达。
	ln, err := net.Listen("tcp", config.ServerListenAddr("", 0))
	if err != nil {
		t.Fatalf("listen default all interfaces: %v", err)
	}
	defer ln.Close()
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener addr type = %T", ln.Addr())
	}
	if tcpAddr.IP.IsLoopback() {
		t.Fatalf("default listen_addr should not bind loopback only, got %s", tcpAddr)
	}
	conn, err := net.Dial("tcp", tcpAddr.String())
	if err == nil {
		conn.Close()
	}
	// 用 127.0.0.1 连接同一端口（对通配监听必须可达）。
	conn2, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(tcpAddr.Port)))
	if err != nil {
		t.Fatalf("127.0.0.1 should reach wildcard listener: %v", err)
	}
	conn2.Close()
}

func TestListenAddr_ExplicitLoopbackOnly(t *testing.T) {
	ln, err := net.Listen("tcp", config.ServerListenAddr("127.0.0.1", 0))
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	defer ln.Close()
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener addr type = %T", ln.Addr())
	}
	if !tcpAddr.IP.IsLoopback() {
		t.Fatalf("explicit 127.0.0.1 must bind loopback only, got %s", tcpAddr)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
