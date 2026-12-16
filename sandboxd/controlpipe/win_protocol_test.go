//go:build windows

package controlpipe

import (
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func sendUnvalidatedJSON(t *testing.T, c *testClient, msg contract.Message) {
	t.Helper()
	b, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal raw message: %v", err)
	}
	c.sendRaw(b)
}

func TestWindowsHandshakeRequiredAndStrictHello(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	c := dialTest(t, srv.PipeName())
	c.sendMsg(contract.KindInfo, "early", InfoRequest{})
	msg := c.readMessage()
	if msg.Error == nil || msg.Error.Code != CodeHandshakeRequired {
		t.Fatalf("early non-hello message = kind=%q err=%v", msg.Kind, msg.Error)
	}
	c.expectClosed()

	srv2, _ := newTestServer(t, nil)
	c2 := dialTest(t, srv2.PipeName())
	c2.sendMessage(contract.Message{
		ContractVersion: contract.ContractVersion,
		RequestID:       "h-strict",
		Kind:            contract.KindHello,
		Payload:         json.RawMessage(`{"request_id":"h-strict","versions":{"min":1,"max":1},"bogus":true}`),
	})
	hMsg := c2.readMessage()
	if hMsg.Kind != contract.KindHelloResult || hMsg.Error != nil {
		t.Fatalf("strict hello envelope = kind=%q err=%v", hMsg.Kind, hMsg.Error)
	}
	hResp := decodePayload[contract.HelloResponse](t, hMsg)
	if hResp.OK || hResp.Error == nil || hResp.Error.Code != contract.CodeProtocolError {
		t.Fatalf("strict hello unknown field = %+v", hResp)
	}
	c2.expectClosed()

	srv3, _ := newTestServer(t, nil)
	c3 := dialTest(t, srv3.PipeName())
	c3.sendMsg(contract.KindHello, "h-env", contract.HelloRequest{
		RequestID: "different-payload-id", Versions: contract.VersionRange{Min: 1, Max: 1},
	})
	h3 := decodePayload[contract.HelloResponse](t, c3.readMessage())
	if h3.OK || h3.Error == nil || h3.Error.Code != contract.CodeInvalidRequest {
		t.Fatalf("hello request_id mismatch = %+v", h3)
	}
	c3.expectClosed()
}

func TestWindowsEnvelopeErrorsAndOversize(t *testing.T) {
	cases := []struct {
		name string
		msg  contract.Message
		want string
	}{
		{
			name: "version_mismatch",
			msg:  contract.Message{ContractVersion: 2, RequestID: "h-ver", Kind: contract.KindHello},
			want: contract.CodeVersionIncompatible,
		},
		{
			name: "snapshot",
			msg:  contract.Message{ContractVersion: 1, RequestID: "snap-1", Kind: "snapshot"},
			want: contract.CodeSnapshotNotSupported,
		},
		{
			name: "unknown_kind",
			msg:  contract.Message{ContractVersion: 1, RequestID: "u-1", Kind: "bogus"},
			want: contract.CodeUnsupportedOperation,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, nil)
			c := dialTest(t, srv.PipeName())
			sendUnvalidatedJSON(t, c, tc.msg)
			msg := c.readMessage()
			if msg.Error == nil || msg.Error.Code != tc.want {
				t.Fatalf("%s: kind=%q top-level error=%v want=%s", tc.name, msg.Kind, msg.Error, tc.want)
			}
			c.expectClosed()
		})
	}
	t.Run("bad_json", func(t *testing.T) {
		srv, _ := newTestServer(t, nil)
		c := dialTest(t, srv.PipeName())
		c.sendRaw([]byte(`{"broken"`))
		msg := c.readMessage()
		if msg.Error == nil || msg.Error.Code != contract.CodeProtocolError {
			t.Fatalf("bad json top-level error=%v", msg.Error)
		}
		c.expectClosed()
	})
	t.Run("empty_frame", func(t *testing.T) {
		srv, _ := newTestServer(t, nil)
		c := dialTest(t, srv.PipeName())
		_ = c.st.SetWriteDeadline(time.Now().Add(time.Second))
		if _, err := c.st.Write([]byte{0, 0, 0, 0}); err != nil {
			t.Fatalf("write empty header: %v", err)
		}
		msg := c.readMessage()
		if msg.Error == nil || msg.Error.Code != contract.CodeProtocolError {
			t.Fatalf("empty frame top-level error=%v", msg.Error)
		}
		c.expectClosed()
	})
	t.Run("oversize_frame", func(t *testing.T) {
		srv, _ := newTestServer(t, func(cfg *Config) { cfg.MaxFrameBytes = 512 })
		c := dialTest(t, srv.PipeName())
		if r := c.hello("h-small"); !r.OK {
			t.Fatalf("hello failed: %+v", r)
		}
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], 513)
		_ = c.st.SetWriteDeadline(time.Now().Add(time.Second))
		if _, err := c.st.Write(hdr[:]); err != nil {
			t.Fatalf("write oversize header: %v", err)
		}
		msg := c.readMessage()
		if msg.Error == nil || msg.Error.Code != contract.CodeFrameTooLarge {
			t.Fatalf("oversize frame top-level error=%v", msg.Error)
		}
		c.expectClosed()
	})
}
