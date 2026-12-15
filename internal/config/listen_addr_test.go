package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServerListenAddrSemantics(t *testing.T) {
	cases := []struct {
		listen string
		want   string
		loop   bool
	}{
		{"", ":3000", false},
		{"0.0.0.0", "0.0.0.0:3000", false},
		{"127.0.0.1", "127.0.0.1:3000", true},
		{"::1", "[::1]:3000", true},
		{"[::1]", "[::1]:3000", true},
		{"::", "[::]:3000", false},
		{"localhost", "localhost:3000", true},
	}
	for _, tc := range cases {
		if got := ServerListenAddr(tc.listen, 3000); got != tc.want {
			t.Errorf("ServerListenAddr(%q) = %q, want %q", tc.listen, got, tc.want)
		}
		if got := IsLoopbackListenAddr(tc.listen); got != tc.loop {
			t.Errorf("IsLoopbackListenAddr(%q) = %v, want %v", tc.listen, got, tc.loop)
		}
	}
	c := ServerConfig{Port: 3456, ListenAddr: "127.0.0.1"}
	if got := c.ListenAddress(); got != "127.0.0.1:3456" {
		t.Fatalf("ListenAddress() = %q", got)
	}
}

func TestConfig_ServerListenAddrLoaded(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("server:\n  port: 3100\n  listen_addr: 127.0.0.1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Server.ListenAddr != "127.0.0.1" || cfg.Server.ListenAddress() != "127.0.0.1:3100" {
		t.Fatalf("server = %+v listen=%q", cfg.Server, cfg.Server.ListenAddress())
	}
	// 默认（模板/空）仍为全接口。
	p2 := filepath.Join(t.TempDir(), "config-default.yaml")
	if err := os.WriteFile(p2, []byte("server:\n  port: 3000\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(p2)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.Server.ListenAddr != "" || cfg2.Server.ListenAddress() != ":3000" {
		t.Fatalf("default listen = %q addr=%q, want all interfaces", cfg2.Server.ListenAddr, cfg2.Server.ListenAddress())
	}
}
