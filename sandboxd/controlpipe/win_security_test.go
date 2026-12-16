//go:build windows

package controlpipe

import (
	"errors"
	"testing"
	"time"
)

func TestWindowsPeerTokenRejectionInjected(t *testing.T) {
	baseID, err := platformServerIdentity()
	if err != nil {
		t.Fatalf("platformServerIdentity: %v", err)
	}
	baseCopy := func() PeerIdentity {
		c := baseID
		c.GroupSIDs = append([]string(nil), baseID.GroupSIDs...)
		c.RestrictedSIDs = append([]string(nil), baseID.RestrictedSIDs...)
		return c
	}
	cases := []struct {
		name   string
		mutate func(*PeerIdentity)
		fail   bool
	}{
		{name: "wrong_user", mutate: func(p *PeerIdentity) { p.UserSID = "S-1-5-21-1111111111-2222222222-3333333333-2002" }},
		{name: "sandbox_user", mutate: func(p *PeerIdentity) { p.UserSID = testSandboxSID }},
		{name: "sandbox_group", mutate: func(p *PeerIdentity) { p.GroupSIDs = append(p.GroupSIDs, testSandboxSID) }},
		{name: "sandbox_restricted", mutate: func(p *PeerIdentity) { p.RestrictedSIDs = append(p.RestrictedSIDs, testSandboxSID) }},
		{name: "low_integrity", mutate: func(p *PeerIdentity) { p.IntegrityRID = 0x1000 }},
		{name: "empty_user", mutate: func(p *PeerIdentity) { p.UserSID = "" }},
		{name: "inspector_error", fail: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, func(cfg *Config) {
				cfg.PeerInspector = func(pid uint32) (PeerIdentity, error) {
					if tc.fail {
						return PeerIdentity{}, errors.New("injected inspector failure")
					}
					id := baseCopy()
					tc.mutate(&id)
					return id, nil
				}
			})
			c := dialTest(t, srv.PipeName())
			// Peer validation failure rejects silently and disconnects.
			c.expectClosed()
			waitFor(t, 2*time.Second, func() bool { return srv.ActiveConnections() == 0 }, "rejected peer cleanup")
		})
	}
	t.Run("injected_valid_identity_allowed", func(t *testing.T) {
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.PeerInspector = func(pid uint32) (PeerIdentity, error) {
				id := baseCopy()
				id.PID = pid
				return id, nil
			}
		})
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-injected"); !r.OK {
			t.Fatalf("valid injected identity hello failed: %+v", r)
		}
	})
}

func TestWindowsTimeoutsProtectAgainstSlowClients(t *testing.T) {
	t.Run("handshake_timeout", func(t *testing.T) {
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.HandshakeTimeout = 200 * time.Millisecond
			cfg.ReadTimeout = 2 * time.Second
		})
		c := dialTest(t, srv.PipeName())
		msg := c.readMessage()
		if msg.Error == nil || msg.Error.Code != CodeTimeout {
			t.Fatalf("handshake timeout response error=%v", msg.Error)
		}
		c.expectClosed()
	})
	t.Run("idle_read_timeout", func(t *testing.T) {
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.HandshakeTimeout = 2 * time.Second
			cfg.ReadTimeout = 200 * time.Millisecond
		})
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-idle"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		msg := c.readMessage()
		if msg.Error == nil || msg.Error.Code != CodeTimeout {
			t.Fatalf("idle timeout response error=%v", msg.Error)
		}
		c.expectClosed()
	})
	t.Run("partial_frame_timeout", func(t *testing.T) {
		srv, _ := newTestServer(t, func(cfg *Config) {
			cfg.HandshakeTimeout = 2 * time.Second
			cfg.ReadTimeout = 200 * time.Millisecond
		})
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-partial"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		_ = c.st.SetWriteDeadline(time.Now().Add(time.Second))
		if _, err := c.st.Write([]byte{0, 0, 0, 10, 'a', 'b'}); err != nil {
			t.Fatalf("write partial frame: %v", err)
		}
		msg := c.readMessage()
		if msg.Error == nil || msg.Error.Code != CodeTimeout {
			t.Fatalf("partial frame timeout error=%v", msg.Error)
		}
		c.expectClosed()
	})
}

func TestWindowsConcurrencyLimitAndDisconnectCleanup(t *testing.T) {
	srv, _ := newTestServer(t, func(cfg *Config) {
		cfg.MaxConnections = 2
		cfg.HandshakeTimeout = 2 * time.Second
		cfg.ReadTimeout = 2 * time.Second
		cfg.WriteTimeout = time.Second
	})
	c1 := dialTest(t, srv.PipeName())
	c2 := dialTest(t, srv.PipeName())
	if r := c1.hello("h-c1"); !r.OK {
		t.Fatalf("c1 hello failed: %+v", r)
	}
	if r := c2.hello("h-c2"); !r.OK {
		t.Fatalf("c2 hello failed: %+v", r)
	}
	waitFor(t, 2*time.Second, func() bool { return srv.ActiveConnections() == 2 }, "two active connections")

	c3 := dialTest(t, srv.PipeName())
	msg := c3.readMessage()
	if msg.Error == nil || msg.Error.Code != CodeTooManyConnections {
		t.Fatalf("over-limit response error=%v", msg.Error)
	}
	c3.expectClosed()

	// Close c1 -> active count drops, new connection allowed.
	_ = c1.st.Close()
	waitFor(t, 2*time.Second, func() bool { return srv.ActiveConnections() == 1 }, "c1 disconnect cleanup")
	c4 := dialTest(t, srv.PipeName())
	if r := c4.hello("h-c4"); !r.OK {
		t.Fatalf("c4 hello after slot freed failed: %+v", r)
	}
	waitFor(t, 2*time.Second, func() bool { return srv.ActiveConnections() == 2 }, "replacement active connection")

	// Stop closes idle handshaked connections promptly and cleans all state.
	done := make(chan error, 1)
	go func() { done <- srv.Stop() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop hung with idle connections")
	}
	if srv.ActiveConnections() != 0 {
		t.Fatalf("active connections after Stop = %d", srv.ActiveConnections())
	}
	c2.expectClosed()
	c4.expectClosed()
}
