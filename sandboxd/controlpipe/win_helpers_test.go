//go:build windows

package controlpipe

import (
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func newTestServer(t *testing.T, tweak func(*Config)) (*Server, PeerIdentity) {
	t.Helper()
	id, err := platformServerIdentity()
	if err != nil {
		t.Fatalf("platformServerIdentity: %v", err)
	}
	name, err := GeneratePipeName(id.UserSID, 1)
	if err != nil {
		t.Fatalf("GeneratePipeName: %v", err)
	}
	minIntegrity := id.IntegrityRID
	if minIntegrity == 0 {
		minIntegrity = DefaultMinIntegrityRID
	}
	cfg := Config{
		PipeName: name,
		Security: SecurityConfig{UserSID: id.UserSID, SandboxSIDs: []string{testSandboxSID}},
		ServerProfile: contract.ServerProfile{
			Versions: contract.VersionRange{Min: 1, Max: 2},
			Features: []contract.FeatureFlag{contract.FeatureLoopbackNamedPipe},
			Backend:  "controlpipe-test",
		},
		ForbiddenPaths:   []string{"D:/forbidden"},
		MaxConnections:   4,
		MaxFrameBytes:    64 * 1024,
		HandshakeTimeout: 2 * time.Second,
		ReadTimeout:      2 * time.Second,
		WriteTimeout:     time.Second,
		MaxRequestIDs:    64,
		PeerPolicy: PeerPolicy{
			ExpectedUserSID: id.UserSID,
			SandboxSIDs:     []string{testSandboxSID},
			MinIntegrityRID: minIntegrity,
		},
	}
	if tweak != nil {
		tweak(&cfg)
	}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop() })
	return srv, id
}

type testClient struct {
	t  *testing.T
	st Stream
}

func dialTest(t *testing.T, pipeName string) *testClient {
	t.Helper()
	st, err := Dial(pipeName, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial(%s): %v", pipeName, err)
	}
	c := &testClient{t: t, st: st}
	t.Cleanup(func() { _ = c.st.Close() })
	return c
}

func (c *testClient) sendRaw(payload []byte) {
	c.t.Helper()
	_ = c.st.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := contract.WriteFrame(c.st, payload); err != nil {
		c.t.Fatalf("WriteFrame: %v", err)
	}
}

func (c *testClient) sendMsg(kind contract.MessageKind, reqID string, payload any) {
	c.t.Helper()
	msg, err := contract.NewMessage(kind, reqID, payload)
	if err != nil {
		c.t.Fatalf("NewMessage(%s): %v", kind, err)
	}
	c.sendMessage(msg)
}

func (c *testClient) sendMessage(msg contract.Message) {
	c.t.Helper()
	_ = c.st.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := contract.WriteMessage(c.st, msg); err != nil {
		c.t.Fatalf("WriteMessage: %v", err)
	}
}

func (c *testClient) readMessage() contract.Message {
	c.t.Helper()
	_ = c.st.SetReadDeadline(time.Now().Add(2 * time.Second))
	msg, err := contract.ReadMessage(c.st)
	if err != nil {
		c.t.Fatalf("ReadMessage: %v", err)
	}
	return msg
}

func (c *testClient) hello(reqID string, extra ...contract.FeatureFlag) contract.HelloResponse {
	c.t.Helper()
	req := contract.HelloRequest{
		RequestID:        reqID,
		Versions:         contract.VersionRange{Min: 1, Max: 1},
		RequiredFeatures: append([]contract.FeatureFlag(nil), extra...),
		ClientVersion:    "test",
	}
	c.sendMsg(contract.KindHello, reqID, req)
	msg := c.readMessage()
	if msg.Kind != contract.KindHelloResult {
		c.t.Fatalf("hello result kind = %q", msg.Kind)
	}
	if msg.Error != nil {
		c.t.Fatalf("hello top-level error = %+v", msg.Error)
	}
	var resp contract.HelloResponse
	if err := contract.DecodeStrictJSON(msg.Payload, &resp); err != nil {
		c.t.Fatalf("decode hello response: %v payload=%s", err, msg.Payload)
	}
	return resp
}

func (c *testClient) expectClosed() {
	c.t.Helper()
	_ = c.st.SetReadDeadline(time.Now().Add(2 * time.Second))
	var buf [1]byte
	if _, err := c.st.Read(buf[:]); err == nil {
		c.t.Fatal("expected connection closed, read succeeded")
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", msg)
}

func decodePayload[T any](t *testing.T, msg contract.Message) T {
	t.Helper()
	var out T
	if err := contract.DecodeStrictJSON(msg.Payload, &out); err != nil {
		t.Fatalf("decode payload %s: %v", msg.Payload, err)
	}
	return out
}

func testPlan(rev uint64) contract.LeasePlan {
	return contract.LeasePlan{
		Revision: rev,
		Grants: []contract.LeaseGrant{{
			LeaseID: "lease-1", LogicalTaskID: "logical-1", TaskID: "task-1", Attempt: 1,
			Principal: "attempt:task-1:1",
			Resource:  contract.Resource{Kind: "path", Value: "D:/work"},
			Operation: contract.OperationWrite, TTLSeconds: 60, MaxUses: 10, PolicyVersion: "v5",
		}},
	}
}
