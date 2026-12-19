//go:build windows

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
)

type daemonClient struct {
	t  *testing.T
	st controlpipe.Stream
}

func dialDaemonPipe(t *testing.T, pipeName string) *daemonClient {
	t.Helper()
	st, err := controlpipe.Dial(pipeName, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial(%s): %v", pipeName, err)
	}
	c := &daemonClient{t: t, st: st}
	t.Cleanup(func() { _ = st.Close() })
	return c
}

func (c *daemonClient) send(kind contract.MessageKind, reqID string, payload any) {
	c.t.Helper()
	msg, err := contract.NewMessage(kind, reqID, payload)
	if err != nil {
		c.t.Fatalf("NewMessage(%s): %v", kind, err)
	}
	_ = c.st.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := contract.WriteMessage(c.st, msg); err != nil {
		c.t.Fatalf("WriteMessage(%s): %v", kind, err)
	}
}

func (c *daemonClient) read() (contract.Message, []byte) {
	c.t.Helper()
	_ = c.st.SetReadDeadline(time.Now().Add(2 * time.Second))
	msg, err := contract.ReadMessage(c.st)
	if err != nil {
		c.t.Fatalf("ReadMessage: %v", err)
	}
	return msg, msg.Payload
}

func (c *daemonClient) hello(reqID string) contract.HelloResponse {
	c.t.Helper()
	c.send(contract.KindHello, reqID, contract.HelloRequest{
		RequestID:     reqID,
		Versions:      contract.VersionRange{Min: 1, Max: 1},
		ClientVersion: "daemon-test",
	})
	msg, _ := c.read()
	if msg.Kind != contract.KindHelloResult {
		c.t.Fatalf("hello result kind = %q", msg.Kind)
	}
	if msg.Error != nil {
		c.t.Fatalf("hello top-level error = %+v", msg.Error)
	}
	var resp contract.HelloResponse
	if err := contract.DecodeStrictJSON(msg.Payload, &resp); err != nil {
		c.t.Fatalf("decode hello response: %v", err)
	}
	if !resp.OK {
		c.t.Fatalf("hello failed: %+v", resp)
	}
	return resp
}

func (c *daemonClient) info(reqID string) controlpipe.InfoResult {
	c.t.Helper()
	c.send(contract.KindInfo, reqID, controlpipe.InfoRequest{RequestID: reqID})
	msg, _ := c.read()
	if msg.Kind != contract.KindInfoResult || msg.Error != nil {
		c.t.Fatalf("info result kind=%q err=%v", msg.Kind, msg.Error)
	}
	var res controlpipe.InfoResult
	if err := contract.DecodeStrictJSON(msg.Payload, &res); err != nil {
		c.t.Fatalf("decode info: %v", err)
	}
	if !res.OK {
		c.t.Fatalf("info not ok: %+v", res)
	}
	return res
}

func (c *daemonClient) selftest(reqID string, timeoutMS int) (contract.SelfTestResponse, []byte) {
	c.t.Helper()
	c.send(contract.KindSelfTest, reqID, contract.SelfTestRequest{RequestID: reqID, TimeoutMS: timeoutMS})
	msg, raw := c.read()
	if msg.Kind != contract.KindSelfTestResult {
		c.t.Fatalf("selftest result kind = %q", msg.Kind)
	}
	if msg.Error != nil {
		c.t.Fatalf("selftest top-level error = %+v", msg.Error)
	}
	var resp contract.SelfTestResponse
	if err := contract.DecodeStrictJSON(msg.Payload, &resp); err != nil {
		c.t.Fatalf("decode selftest response: %v", err)
	}
	return resp, raw
}

func (c *daemonClient) expectClosed() {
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

func assertPipeUnavailable(t *testing.T, pipeName string) {
	t.Helper()
	st, err := controlpipe.Dial(pipeName, 150*time.Millisecond)
	if err == nil {
		_ = st.Close()
		t.Fatalf("pipe %s is still connectable", pipeName)
	}
}

func TestWindowsDaemonStartStopAndDoctorSelftest(t *testing.T) {
	dir := t.TempDir()
	seedInstalledState(t, dir)
	cfg := baseTestConfig(dir, uniquePipeName(t))
	cfg.DoctorConfig = &doctor.Config{Backend: "fake-doctor", Now: testNow}
	cfg.DoctorProbes = []doctor.Probe{passDoctorProbe("probe.ok")}

	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = d.Stop() })

	c := dialDaemonPipe(t, d.PipeName())
	c.hello("h-doctor")
	resp, raw := c.selftest("st-doctor", 1000)
	if !resp.OK {
		t.Fatalf("selftest failed: %+v raw=%s", resp, raw)
	}
	if werr := contract.ValidateSelfTestResponse(resp); werr != nil {
		t.Fatalf("selftest response invalid: %+v", werr)
	}
	if resp.ReportVersion != doctor.DoctorVersion || resp.Backend != "fake-doctor" {
		t.Fatalf("selftest metadata = %+v", resp)
	}
	if resp.Summary == nil || resp.Summary.Total != 1 || resp.Summary.Passed != 1 ||
		resp.Summary.RequiredTotal != 1 || resp.Summary.RequiredFailed != 0 {
		t.Fatalf("selftest summary = %+v", resp.Summary)
	}
	if len(resp.Items) != 1 || resp.Items[0].Name != "probe.ok" ||
		resp.Items[0].Status != contract.SelfTestPass || resp.Items[0].Evidence != "fake doctor pass" ||
		resp.Items[0].Capability != contract.FeatureLoopbackNamedPipe {
		t.Fatalf("selftest items = %+v", resp.Items)
	}
	if len(resp.Capabilities) != 1 || resp.Capabilities[0] != contract.FeatureLoopbackNamedPipe {
		t.Fatalf("selftest capabilities = %+v", resp.Capabilities)
	}
	c.info("info-after-selftest")

	if err := d.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	assertPipeUnavailable(t, d.PipeName())
	assertLockReleased(t, dir)
	store, err := lifecycle.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	st, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.State != lifecycle.StateStopped || st.PID != 0 || st.Consent == nil {
		t.Fatalf("state after stop = %+v", st)
	}
	if err := d.Stop(); err != nil {
		t.Fatalf("idempotent Stop: %v", err)
	}
}

func TestWindowsDaemonSelfTestUnavailableWithoutProvider(t *testing.T) {
	dir := t.TempDir()
	seedInstalledState(t, dir)
	cfg := baseTestConfig(dir, uniquePipeName(t))
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = d.Stop() })
	c := dialDaemonPipe(t, d.PipeName())
	c.hello("h-nil")
	resp, _ := c.selftest("st-nil", 1000)
	if resp.OK || resp.Error == nil || resp.Error.Code != controlpipe.CodeSelfTestUnavailable {
		t.Fatalf("nil provider response = %+v", resp)
	}
}

func TestWindowsDaemonSelfTestProviderFailureTimeoutAndCancel(t *testing.T) {
	t.Run("provider_failure_hides_details", func(t *testing.T) {
		dir := t.TempDir()
		seedInstalledState(t, dir)
		cfg := baseTestConfig(dir, uniquePipeName(t))
		cfg.SelfTestProvider = &fakeProvider{fn: func(context.Context, contract.SelfTestRequest) (controlpipe.SelfTestReport, error) {
			return controlpipe.SelfTestReport{}, errors.New("boom PIEQI_TOKEN=supersecret token=leakme")
		}}
		d, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := d.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { _ = d.Stop() })
		c := dialDaemonPipe(t, d.PipeName())
		c.hello("h-fail")
		resp, raw := c.selftest("st-fail", 1000)
		if resp.OK || resp.Error == nil || resp.Error.Code != contract.CodeSelfTestFailed {
			t.Fatalf("provider failure response = %+v", resp)
		}
		if resp.Error.Message != "selftest provider failed" {
			t.Fatalf("provider failure message = %q", resp.Error.Message)
		}
		if strings.Contains(string(raw), "supersecret") || strings.Contains(string(raw), "leakme") {
			t.Fatalf("provider failure leaked details: %s", raw)
		}
		c.info("info-after-fail")
	})
	t.Run("provider_timeout", func(t *testing.T) {
		dir := t.TempDir()
		seedInstalledState(t, dir)
		started := make(chan struct{})
		release := make(chan struct{})
		cfg := baseTestConfig(dir, uniquePipeName(t))
		cfg.SelfTestTimeout = 5 * time.Second
		cfg.SelfTestProvider = &fakeProvider{fn: func(context.Context, contract.SelfTestRequest) (controlpipe.SelfTestReport, error) {
			close(started)
			<-release
			return controlpipe.SelfTestReport{}, errors.New("late")
		}}
		d, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := d.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { _ = d.Stop() })
		c := dialDaemonPipe(t, d.PipeName())
		c.hello("h-to")
		start := time.Now()
		c.send(contract.KindSelfTest, "st-to", contract.SelfTestRequest{RequestID: "st-to", TimeoutMS: 60})
		<-started
		msg, _ := c.read()
		var resp contract.SelfTestResponse
		if err := contract.DecodeStrictJSON(msg.Payload, &resp); err != nil {
			t.Fatalf("decode selftest response: %v", err)
		}
		if resp.OK || resp.Error == nil || resp.Error.Code != controlpipe.CodeSelfTestTimeout {
			t.Fatalf("timeout response = %+v", resp)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("timeout took too long: %s", elapsed)
		}
		close(release)
		c.info("info-after-timeout")
	})
	t.Run("provider_returns_canceled", func(t *testing.T) {
		dir := t.TempDir()
		seedInstalledState(t, dir)
		cfg := baseTestConfig(dir, uniquePipeName(t))
		cfg.SelfTestProvider = &fakeProvider{fn: func(context.Context, contract.SelfTestRequest) (controlpipe.SelfTestReport, error) {
			return controlpipe.SelfTestReport{}, context.Canceled
		}}
		d, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := d.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { _ = d.Stop() })
		c := dialDaemonPipe(t, d.PipeName())
		c.hello("h-cancel")
		resp, _ := c.selftest("st-cancel", 1000)
		if resp.OK || resp.Error == nil || resp.Error.Code != controlpipe.CodeSelfTestCanceled {
			t.Fatalf("canceled response = %+v", resp)
		}
	})
}

func TestWindowsDaemonStopCancelsInFlightSelfTest(t *testing.T) {
	dir := t.TempDir()
	seedInstalledState(t, dir)
	started := make(chan struct{})
	observed := make(chan error, 1)
	cfg := baseTestConfig(dir, uniquePipeName(t))
	cfg.SelfTestTimeout = 5 * time.Second
	cfg.SelfTestProvider = &fakeProvider{fn: func(ctx context.Context, _ contract.SelfTestRequest) (controlpipe.SelfTestReport, error) {
		close(started)
		<-ctx.Done()
		observed <- ctx.Err()
		return controlpipe.SelfTestReport{}, ctx.Err()
	}}
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = d.Stop() })
	c := dialDaemonPipe(t, d.PipeName())
	c.hello("h-stop")
	c.send(contract.KindSelfTest, "st-stop", contract.SelfTestRequest{RequestID: "st-stop", TimeoutMS: 5000})
	<-started
	start := time.Now()
	if err := d.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("Stop hung on in-flight selftest: %s", elapsed)
	}
	select {
	case err := <-observed:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight selftest ctx err = %v want canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight selftest was not canceled")
	}
	assertPipeUnavailable(t, d.PipeName())
	assertLockReleased(t, dir)
}

func TestWindowsDaemonRunContextCancelGraceful(t *testing.T) {
	dir := t.TempDir()
	seedInstalledState(t, dir)
	started := make(chan struct{})
	cfg := baseTestConfig(dir, uniquePipeName(t))
	cfg.SelfTestTimeout = 5 * time.Second
	cfg.SelfTestProvider = &fakeProvider{fn: func(ctx context.Context, _ contract.SelfTestRequest) (controlpipe.SelfTestReport, error) {
		close(started)
		<-ctx.Done()
		return controlpipe.SelfTestReport{}, ctx.Err()
	}}
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitFor(t, 3*time.Second, func() bool {
		st, err := controlpipe.Dial(d.PipeName(), 40*time.Millisecond)
		if err == nil {
			_ = st.Close()
			return true
		}
		return false
	}, "daemon pipe start")
	c := dialDaemonPipe(t, d.PipeName())
	c.hello("h-run")
	c.send(contract.KindSelfTest, "st-run", contract.SelfTestRequest{RequestID: "st-run", TimeoutMS: 5000})
	<-started
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error on ctx cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after ctx cancel")
	}
	assertPipeUnavailable(t, d.PipeName())
	assertLockReleased(t, dir)
}

func TestWindowsDaemonSingleInstance(t *testing.T) {
	dir := t.TempDir()
	seedInstalledState(t, dir)
	cfg1 := baseTestConfig(dir, uniquePipeName(t))
	d1, err := New(cfg1)
	if err != nil {
		t.Fatalf("New d1: %v", err)
	}
	if err := d1.Start(); err != nil {
		t.Fatalf("Start d1: %v", err)
	}
	t.Cleanup(func() { _ = d1.Stop() })

	cfg2 := baseTestConfig(dir, uniquePipeName(t))
	d2, err := New(cfg2)
	if err != nil {
		t.Fatalf("New d2: %v", err)
	}
	err = d2.Start()
	if err == nil {
		t.Fatal("second instance should be rejected")
	}
	if CodeOf(err) != CodeAlreadyRunning || !errors.Is(err, lifecycle.ErrAlreadyRunning) {
		t.Fatalf("second instance err=%v code=%q", err, CodeOf(err))
	}
	assertPipeUnavailable(t, d2.PipeName())

	c := dialDaemonPipe(t, d1.PipeName())
	c.hello("h-first")
	c.info("info-first")

	if err := d1.Stop(); err != nil {
		t.Fatalf("Stop d1: %v", err)
	}
	if err := d2.Start(); err != nil {
		t.Fatalf("second instance start after release: %v", err)
	}
	t.Cleanup(func() { _ = d2.Stop() })
	c2 := dialDaemonPipe(t, d2.PipeName())
	c2.hello("h-second")
	c2.info("info-second")
}

func TestWindowsDaemonStalePIDAndLockRecovery(t *testing.T) {
	t.Run("stale_lock_recovered", func(t *testing.T) {
		dir := t.TempDir()
		seedInstalledState(t, dir)
		lockDir := filepath.Join(dir, "lifecycle.lock")
		if err := os.MkdirAll(lockDir, 0o700); err != nil {
			t.Fatalf("MkdirAll lock: %v", err)
		}
		owner := []byte(`{"pid":999,"token":"stale","created_at":"2026-12-16T00:00:00Z"}`)
		if err := os.WriteFile(filepath.Join(lockDir, "owner.json"), owner, 0o600); err != nil {
			t.Fatalf("WriteFile owner: %v", err)
		}
		cfg := baseTestConfig(dir, uniquePipeName(t))
		d, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := d.Start(); err != nil {
			t.Fatalf("Start with stale lock: %v", err)
		}
		c := dialDaemonPipe(t, d.PipeName())
		c.hello("h-stale-lock")
		if err := d.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		assertLockReleased(t, dir)
	})
	t.Run("corrupt_lock_recovered", func(t *testing.T) {
		dir := t.TempDir()
		seedInstalledState(t, dir)
		lockDir := filepath.Join(dir, "lifecycle.lock")
		if err := os.MkdirAll(lockDir, 0o700); err != nil {
			t.Fatalf("MkdirAll lock: %v", err)
		}
		if err := os.WriteFile(filepath.Join(lockDir, "owner.json"), []byte("{broken"), 0o600); err != nil {
			t.Fatalf("WriteFile owner: %v", err)
		}
		cfg := baseTestConfig(dir, uniquePipeName(t))
		d, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := d.Start(); err != nil {
			t.Fatalf("Start with corrupt lock: %v", err)
		}
		if err := d.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		assertLockReleased(t, dir)
	})
	t.Run("stale_running_pid_with_consent_recovers_to_stopped", func(t *testing.T) {
		dir := t.TempDir()
		seedLifecycleState(t, dir, lifecycle.PersistedState{
			State:   lifecycle.StateRunning,
			PID:     999,
			Consent: validConsent(),
		})
		cfg := baseTestConfig(dir, uniquePipeName(t))
		d, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := d.Start(); err != nil {
			t.Fatalf("Start after stale PID: %v", err)
		}
		store, err := lifecycle.NewStore(dir)
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		st, err := store.Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if st.State != lifecycle.StateRunning || st.PID != 100 {
			t.Fatalf("state should be running with current pid: %+v", st)
		}
		if err := d.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		st, err = store.Load()
		if err != nil {
			t.Fatalf("Load after stop: %v", err)
		}
		if st.State != lifecycle.StateStopped || st.PID != 0 {
			t.Fatalf("state after stop: %+v", st)
		}
	})
	t.Run("stale_running_pid_without_consent_requires_consent", func(t *testing.T) {
		dir := t.TempDir()
		seedLifecycleState(t, dir, lifecycle.PersistedState{
			State: lifecycle.StateRunning,
			PID:   999,
		})
		cfg := baseTestConfig(dir, uniquePipeName(t))
		d, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		err = d.Start()
		if err == nil || CodeOf(err) != CodeConsentRequired || !errors.Is(err, lifecycle.ErrConsentRequired) {
			t.Fatalf("Start err=%v code=%q", err, CodeOf(err))
		}
		assertLockReleased(t, dir)
		store, err := lifecycle.NewStore(dir)
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		st, err := store.Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if st.State != lifecycle.StateConsentRequired || st.PID != 0 || st.Consent != nil ||
			st.LastError != "stale_pid_recovered" {
			t.Fatalf("recovered state = %+v", st)
		}
	})
}

func TestWindowsDaemonPeerTokenRejection(t *testing.T) {
	dir := t.TempDir()
	seedInstalledState(t, dir)
	cfg := baseTestConfig(dir, uniquePipeName(t))
	cfg.PeerInspector = func(pid uint32) (controlpipe.PeerIdentity, error) {
		return controlpipe.PeerIdentity{
			PID:          pid,
			UserSID:      testOtherSID,
			IntegrityRID: controlpipe.DefaultMinIntegrityRID,
		}, nil
	}
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = d.Stop() })
	c := dialDaemonPipe(t, d.PipeName())
	// Peer validation rejects silently and closes the connection before hello.
	c.expectClosed()
	waitFor(t, 2*time.Second, func() bool { return d.ActiveConnections() == 0 }, "rejected peer cleanup")
}
