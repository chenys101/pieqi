package pipe

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeSnapshot map[uint32]ProcessNode

func (f fakeSnapshot) Process(pid uint32) (ProcessNode, bool) {
	n, ok := f[pid]
	return n, ok
}

func TestVerifyClient_DescendantAccepted(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snap := fakeSnapshot{
		100: {PID: 100, PPID: 1, CreationTime: t0, Name: "pieqi.exe"},
		200: {PID: 200, PPID: 100, CreationTime: t0.Add(100 * time.Millisecond), Name: "srt-win.exe"},
		300: {PID: 300, PPID: 200, CreationTime: t0.Add(200 * time.Millisecond), Name: "cmd.exe"},
		400: {PID: 400, PPID: 300, CreationTime: t0.Add(300 * time.Millisecond), Name: "node.exe"},
	}
	policy := IdentityPolicy{
		RootPIDs:    []uint32{200},
		BrokerStart: t0.Add(100 * time.Millisecond),
	}
	if err := VerifyClient(snap, policy, 400); err != nil {
		t.Fatalf("descendant rejected: %v", err)
	}
	if err := VerifyClient(snap, policy, 200); err != nil {
		t.Fatalf("root itself rejected: %v", err)
	}
}

func TestVerifyClient_NonDescendantRejected(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snap := fakeSnapshot{
		1:   {PID: 1, PPID: 0, CreationTime: t0, Name: "System"},
		200: {PID: 200, PPID: 1, CreationTime: t0, Name: "srt-win.exe"},
		500: {PID: 500, PPID: 600, CreationTime: t0.Add(time.Second), Name: "evil.exe"},
		600: {PID: 600, PPID: 1, CreationTime: t0.Add(time.Second), Name: "explorer.exe"},
	}
	policy := IdentityPolicy{RootPIDs: []uint32{200}, BrokerStart: t0}
	err := VerifyClient(snap, policy, 500)
	if err == nil {
		t.Fatal("non-descendant client accepted")
	}
	if !strings.Contains(err.Error(), "not a descendant") {
		t.Fatalf("err=%v want not a descendant", err)
	}
}

func TestVerifyClient_PIDReuseRootCreationMismatchRejected(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	// Root PID 200 now belongs to a process created much later than the
	// broker we recorded: classic PID reuse.
	snap := fakeSnapshot{
		200: {PID: 200, PPID: 1, CreationTime: t0.Add(30 * time.Second), Name: "reused.exe"},
		300: {PID: 300, PPID: 200, CreationTime: t0.Add(31 * time.Second), Name: "cmd.exe"},
	}
	policy := IdentityPolicy{
		RootPIDs:          []uint32{200},
		RootCreationTimes: map[uint32]time.Time{200: t0},
		BrokerStart:       t0,
	}
	err := VerifyClient(snap, policy, 300)
	if err == nil {
		t.Fatal("reused root PID accepted")
	}
	if !strings.Contains(err.Error(), "creation mismatch") {
		t.Fatalf("err=%v want creation mismatch", err)
	}
}

func TestVerifyClient_PreBrokerCreationRejected(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snap := fakeSnapshot{
		200: {PID: 200, PPID: 1, CreationTime: t0.Add(-10 * time.Second), Name: "old-srt.exe"},
		300: {PID: 300, PPID: 200, CreationTime: t0.Add(time.Second), Name: "cmd.exe"},
	}
	policy := IdentityPolicy{RootPIDs: []uint32{200}, BrokerStart: t0}
	err := VerifyClient(snap, policy, 300)
	if err == nil {
		t.Fatal("process created before broker start accepted")
	}
	if !strings.Contains(err.Error(), "before broker start") {
		t.Fatalf("err=%v want before broker start", err)
	}
}

func TestVerifyClient_MissingCreationTimeRejected(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snap := fakeSnapshot{
		200: {PID: 200, PPID: 1, CreationTime: t0},
		300: {PID: 300, PPID: 200}, // zero creation time
	}
	policy := IdentityPolicy{RootPIDs: []uint32{200}, BrokerStart: t0}
	if err := VerifyClient(snap, policy, 300); err == nil {
		t.Fatal("client without creation time accepted")
	}
}

func TestVerifyClient_CycleAndDepthRejected(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snap := fakeSnapshot{
		10: {PID: 10, PPID: 11, CreationTime: t0},
		11: {PID: 11, PPID: 10, CreationTime: t0},
	}
	policy := IdentityPolicy{RootPIDs: []uint32{99}, BrokerStart: t0}
	if err := VerifyClient(snap, policy, 10); err == nil {
		t.Fatal("cycle accepted")
	}

	chain := fakeSnapshot{1: {PID: 1, PPID: 0, CreationTime: t0}}
	for i := uint32(2); i <= 6; i++ {
		chain[i] = ProcessNode{PID: i, PPID: i - 1, CreationTime: t0}
	}
	chain[1] = ProcessNode{PID: 1, PPID: 0, CreationTime: t0}
	policy2 := IdentityPolicy{RootPIDs: []uint32{1}, BrokerStart: t0, MaxDepth: 3}
	if err := VerifyClient(chain, policy2, 6); err == nil {
		t.Fatal("chain deeper than MaxDepth accepted")
	}
}

func TestVerifyClient_InvalidInputsRejected(t *testing.T) {
	t0 := time.Now()
	snap := fakeSnapshot{1: {PID: 1, PPID: 0, CreationTime: t0}}
	if err := VerifyClient(snap, IdentityPolicy{RootPIDs: []uint32{1}}, 0); err == nil {
		t.Fatal("zero pid accepted")
	}
	if err := VerifyClient(snap, IdentityPolicy{}, 1); err == nil {
		t.Fatal("empty roots accepted")
	}
	if err := VerifyClient(nil, IdentityPolicy{RootPIDs: []uint32{1}}, 1); err == nil {
		t.Fatal("nil snapshot accepted")
	}
}

func TestIdentityVerifier_TakesFreshSnapshotAndPropagatesErrors(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	calls := 0
	snapErr := errors.New("snapshot boom")
	v := &IdentityVerifier{
		Policy: IdentityPolicy{RootPIDs: []uint32{200}, BrokerStart: t0},
		Snapshot: func() (ProcessSnapshot, error) {
			calls++
			if calls == 1 {
				return fakeSnapshot{200: {PID: 200, PPID: 1, CreationTime: t0}, 300: {PID: 300, PPID: 200, CreationTime: t0.Add(time.Second)}}, nil
			}
			return nil, snapErr
		},
	}
	if err := v.Verify(ClientInfo{PID: 300}); err != nil {
		t.Fatalf("Verify #1: %v", err)
	}
	if err := v.Verify(ClientInfo{PID: 300}); !errors.Is(err, snapErr) {
		t.Fatalf("Verify #2 err=%v want snapshot boom", err)
	}
	if calls != 2 {
		t.Fatalf("snapshot calls=%d want 2", calls)
	}
}

func TestServer_IdentityRejectDisconnectsAndAcceptsNext(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snap := fakeSnapshot{
		200: {PID: 200, PPID: 1, CreationTime: t0},
		300: {PID: 300, PPID: 200, CreationTime: t0.Add(time.Second)},
	}
	v := &IdentityVerifier{
		Policy:   IdentityPolicy{RootPIDs: []uint32{200}, BrokerStart: t0},
		Snapshot: func() (ProcessSnapshot, error) { return snap, nil },
	}
	fb := &fakeBackend{pids: []uint32{999, 300}}
	srv := newServerWithBackend(`\.\pipe\test`, Config{}, fb)
	info, err := srv.WaitForClient(context.Background(), v.Verify)
	if err != nil {
		t.Fatalf("WaitForClient: %v", err)
	}
	if info.PID != 300 {
		t.Fatalf("accepted pid=%d want 300", info.PID)
	}
	if fb.disconnectN != 1 || fb.connectN != 2 {
		t.Fatalf("disconnectN=%d connectN=%d want 1/2", fb.disconnectN, fb.connectN)
	}
}

func TestVerifyClient_RootCreationTimeMissingFailsClosed(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snap := fakeSnapshot{
		200: {PID: 200, PPID: 1}, // zero creation time
		300: {PID: 300, PPID: 200, CreationTime: t0.Add(time.Second)},
	}
	// No BrokerStart configured, but RootCreationTimes is set: missing node
	// creation time must fail closed rather than skipping PID-reuse check.
	policy := IdentityPolicy{
		RootPIDs:          []uint32{200},
		RootCreationTimes: map[uint32]time.Time{200: t0},
	}
	if err := VerifyClient(snap, policy, 300); err == nil {
		t.Fatal("missing root creation time accepted with RootCreationTimes configured")
	}
}
