//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sandboxconfig "github.com/chenys101/pieqi/sandboxd/config"
	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/daemon"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

func uniqueConfigPipe(t *testing.T) string {
	t.Helper()
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return controlpipe.PipePrefix + "pieqi-sandboxd-cfg-it-" + hex.EncodeToString(b[:])
}

func seedRealInstalledState(t *testing.T, dir string, withConsent bool) {
	t.Helper()
	user, err := (lifecycle.OSProbe{}).CurrentUser()
	if err != nil {
		t.Fatalf("CurrentUser: %v", err)
	}
	store, err := lifecycle.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Now()
	st := lifecycle.PersistedState{
		State:            lifecycle.StateInstalled,
		InstalledVersion: version.Version,
		ContractVersion:  version.ContractVersion(),
		UpdatedAt:        now,
	}
	if withConsent {
		st.Consent = &lifecycle.ConsentRecord{
			Version:   lifecycle.ConsentVersion,
			User:      user,
			GrantedAt: now,
		}
	}
	if err := store.Save(st); err != nil {
		t.Fatalf("Store.Save: %v", err)
	}
}

func configMapJSON(t *testing.T, stateDir, pipe string, doctorCfg map[string]any) string {
	t.Helper()
	m := map[string]any{
		"schema_version":    1,
		"state_dir":         stateDir,
		"pipe_name":         pipe,
		"sandbox_sids":      []string{cliTestSandboxSID},
		"self_test_timeout": "5s",
		"lifecycle": map[string]any{
			"expect_schema_version":  lifecycle.SchemaVersion,
			"expect_consent_version": lifecycle.ConsentVersion,
			"require_consent":        true,
		},
	}
	if doctorCfg != nil {
		m["doctor"] = doctorCfg
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	p := filepath.Join(t.TempDir(), "sandboxd.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

func loadAndResolveConfig(t *testing.T, path string) *sandboxconfig.Resolved {
	t.Helper()
	f, err := sandboxconfig.LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	r, err := sandboxconfig.Resolve(sandboxconfig.ResolveOptions{File: f})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if r.Doctor != nil && r.Doctor.RealProbeConfig != nil {
		t.Fatal("real probes must remain disabled in integration config")
	}
	return r
}

func cfgFakeDoctorProbe() doctor.Probe {
	return doctor.NewFuncProbe(doctor.ProbeSpec{
		Name:       "probe.config.ok",
		Category:   doctor.CategoryEnv,
		Kind:       doctor.KindPositive,
		Required:   true,
		Capability: contract.FeatureLoopbackNamedPipe,
	}, func(context.Context) doctor.Outcome {
		return doctor.Outcome{
			Status:   doctor.StatusPass,
			Evidence: "fake config doctor pass",
			Samples: []doctor.SampleSummary{{
				Name: "probe.config.ok", Expected: "ok", Observed: "ok", Count: 1, OK: true,
			}},
		}
	})
}

type cfgClient struct {
	t  *testing.T
	st controlpipe.Stream
}

func dialConfigPipe(t *testing.T, pipe string) *cfgClient {
	t.Helper()
	st, err := controlpipe.Dial(pipe, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	c := &cfgClient{t: t, st: st}
	t.Cleanup(func() { _ = st.Close() })
	return c
}

func (c *cfgClient) roundTrip(kind contract.MessageKind, reqID string, payload any) (contract.Message, []byte) {
	c.t.Helper()
	msg, err := contract.NewMessage(kind, reqID, payload)
	if err != nil {
		c.t.Fatalf("NewMessage(%s): %v", kind, err)
	}
	_ = c.st.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := contract.WriteMessage(c.st, msg); err != nil {
		c.t.Fatalf("WriteMessage(%s): %v", kind, err)
	}
	_ = c.st.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp, err := contract.ReadMessage(c.st)
	if err != nil {
		c.t.Fatalf("ReadMessage: %v", err)
	}
	return resp, resp.Payload
}

func (c *cfgClient) hello(reqID string) contract.HelloResponse {
	c.t.Helper()
	msg, _ := c.roundTrip(contract.KindHello, reqID, contract.HelloRequest{
		RequestID:     reqID,
		Versions:      contract.VersionRange{Min: 1, Max: 1},
		ClientVersion: "config-it",
	})
	if msg.Kind != contract.KindHelloResult || msg.Error != nil {
		c.t.Fatalf("hello result kind=%q err=%v", msg.Kind, msg.Error)
	}
	var resp contract.HelloResponse
	if err := contract.DecodeStrictJSON(msg.Payload, &resp); err != nil {
		c.t.Fatalf("decode hello: %v", err)
	}
	if !resp.OK {
		c.t.Fatalf("hello failed: %+v", resp)
	}
	return resp
}

func (c *cfgClient) selftest(reqID string, timeoutMS int) contract.SelfTestResponse {
	c.t.Helper()
	msg, _ := c.roundTrip(contract.KindSelfTest, reqID, contract.SelfTestRequest{RequestID: reqID, TimeoutMS: timeoutMS})
	if msg.Kind != contract.KindSelfTestResult || msg.Error != nil {
		c.t.Fatalf("selftest result kind=%q err=%v", msg.Kind, msg.Error)
	}
	var resp contract.SelfTestResponse
	if err := contract.DecodeStrictJSON(msg.Payload, &resp); err != nil {
		c.t.Fatalf("decode selftest: %v", err)
	}
	return resp
}

func waitConfigPipeDialable(t *testing.T, pipe string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		st, err := controlpipe.Dial(pipe, 80*time.Millisecond)
		if err == nil {
			_ = st.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pipe never became dialable: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertConfigPipeUnavailable(t *testing.T, pipe string) {
	t.Helper()
	st, err := controlpipe.Dial(pipe, 150*time.Millisecond)
	if err == nil {
		_ = st.Close()
		t.Fatalf("pipe %s is still connectable", pipe)
	}
}

func assertConfigLockReleased(t *testing.T, dir string) {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, "lifecycle.lock"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lifecycle lock not released: %v", err)
	}
}

func runControlPlaneReachableProbe(t *testing.T, pipe string) doctor.Outcome {
	t.Helper()
	probes, err := doctor.RealWindowsProbes(doctor.RealProbeConfig{
		TempRoot:             t.TempDir(),
		ControlPlanePipeName: pipe,
		ControlPlaneTimeout:  2 * time.Second,
		SandboxSID:           cliTestSandboxSID,
	})
	if err != nil {
		t.Fatalf("RealWindowsProbes: %v", err)
	}
	for _, p := range probes {
		if p.Spec().Name == doctor.ProbeControlPlaneReachable {
			return p.Run(context.Background())
		}
	}
	t.Fatal("controlplane.reachable probe not found")
	return doctor.Outcome{}
}

func TestWindowsConfiguredDaemonDoctorSelftestAndCleanup(t *testing.T) {
	t.Run("start_selftest_stop", func(t *testing.T) {
		dir := t.TempDir()
		pipe := uniqueConfigPipe(t)
		seedRealInstalledState(t, dir, true)
		cfgPath := configMapJSON(t, dir, pipe, map[string]any{
			"enabled":           true,
			"probe_timeout":     "2s",
			"cache_enabled":     true,
			"cache_ttl":         "30s",
			"allow_real_probes": false,
		})
		res := loadAndResolveConfig(t, cfgPath)
		if res.PipeName != pipe || res.StateDir != dir {
			t.Fatalf("resolved config mismatch: %+v", res)
		}
		if res.Doctor == nil || res.Doctor.DoctorConfig == nil || res.Doctor.RealProbeConfig != nil {
			t.Fatalf("resolved doctor = %+v", res.Doctor)
		}
		dcfg := res.DaemonConfig()
		dcfg.DoctorProbes = []doctor.Probe{cfgFakeDoctorProbe()}
		d, err := daemon.New(dcfg)
		if err != nil {
			t.Fatalf("daemon.New: %v", err)
		}
		if d.PipeName() != pipe {
			t.Fatalf("daemon pipe=%q want %q", d.PipeName(), pipe)
		}
		if err := d.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		stopped := false
		stop := func() {
			if stopped {
				return
			}
			stopped = true
			if err := d.Stop(); err != nil {
				t.Errorf("Stop: %v", err)
			}
		}
		t.Cleanup(stop)

		c := dialConfigPipe(t, pipe)
		c.hello("h-config")
		resp := c.selftest("st-config", 1000)
		if !resp.OK {
			t.Fatalf("selftest failed: %+v", resp)
		}
		if werr := contract.ValidateSelfTestResponse(resp); werr != nil {
			t.Fatalf("selftest response invalid: %+v", werr)
		}
		if resp.ReportVersion != doctor.DoctorVersion {
			t.Fatalf("report version=%q want %q", resp.ReportVersion, doctor.DoctorVersion)
		}
		if resp.Summary == nil || resp.Summary.Total != 1 || resp.Summary.Passed != 1 ||
			resp.Summary.RequiredTotal != 1 || resp.Summary.RequiredFailed != 0 {
			t.Fatalf("summary=%+v", resp.Summary)
		}
		if len(resp.Items) != 1 || resp.Items[0].Name != "probe.config.ok" ||
			resp.Items[0].Status != contract.SelfTestPass || resp.Items[0].Evidence != "fake config doctor pass" {
			t.Fatalf("items=%+v", resp.Items)
		}

		// controlplane.reachable probe dials the same configured pipe
		// (simulates the pieqi-side doctor probe using the shared pipe name).
		if out := runControlPlaneReachableProbe(t, pipe); out.Status != doctor.StatusPass {
			t.Fatalf("controlplane.reachable = %+v", out)
		}

		stop()
		assertConfigPipeUnavailable(t, pipe)
		assertConfigLockReleased(t, dir)
		store, err := lifecycle.NewStore(dir)
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		st, err := store.Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if st.State != lifecycle.StateStopped || st.PID != 0 || st.Consent == nil {
			t.Fatalf("state after stop=%+v", st)
		}
		if err := d.Stop(); err != nil {
			t.Fatalf("idempotent Stop: %v", err)
		}
	})

	t.Run("run_context_cancel_graceful", func(t *testing.T) {
		dir := t.TempDir()
		pipe := uniqueConfigPipe(t)
		seedRealInstalledState(t, dir, true)
		cfgPath := configMapJSON(t, dir, pipe, map[string]any{"enabled": true, "allow_real_probes": false})
		res := loadAndResolveConfig(t, cfgPath)
		dcfg := res.DaemonConfig()
		dcfg.DoctorProbes = []doctor.Probe{cfgFakeDoctorProbe()}
		d, err := daemon.New(dcfg)
		if err != nil {
			t.Fatalf("daemon.New: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- d.Run(ctx) }()
		waitConfigPipeDialable(t, pipe, 3*time.Second)
		c := dialConfigPipe(t, pipe)
		c.hello("h-run-config")
		resp := c.selftest("st-run-config", 1000)
		if !resp.OK {
			t.Fatalf("selftest failed: %+v", resp)
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Run returned error on ctx cancel: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Run did not return after ctx cancel")
		}
		assertConfigPipeUnavailable(t, pipe)
		assertConfigLockReleased(t, dir)
	})

	t.Run("consent_required_refused", func(t *testing.T) {
		dir := t.TempDir()
		pipe := uniqueConfigPipe(t)
		seedRealInstalledState(t, dir, false)
		cfgPath := configMapJSON(t, dir, pipe, map[string]any{"enabled": true, "allow_real_probes": false})
		res := loadAndResolveConfig(t, cfgPath)
		d, err := daemon.New(res.DaemonConfig())
		if err != nil {
			t.Fatalf("daemon.New: %v", err)
		}
		err = d.Start()
		if err == nil || daemon.CodeOf(err) != daemon.CodeConsentRequired || !errors.Is(err, lifecycle.ErrConsentRequired) {
			t.Fatalf("Start err=%v code=%q", err, daemon.CodeOf(err))
		}
		assertConfigPipeUnavailable(t, pipe)
		assertConfigLockReleased(t, dir)
	})

	t.Run("single_instance_reused", func(t *testing.T) {
		dir := t.TempDir()
		pipe := uniqueConfigPipe(t)
		seedRealInstalledState(t, dir, true)
		cfgPath := configMapJSON(t, dir, pipe, map[string]any{"enabled": true, "allow_real_probes": false})
		res := loadAndResolveConfig(t, cfgPath)
		dcfg1 := res.DaemonConfig()
		dcfg1.DoctorProbes = []doctor.Probe{cfgFakeDoctorProbe()}
		d1, err := daemon.New(dcfg1)
		if err != nil {
			t.Fatalf("daemon.New d1: %v", err)
		}
		if err := d1.Start(); err != nil {
			t.Fatalf("Start d1: %v", err)
		}
		t.Cleanup(func() { _ = d1.Stop() })

		dcfg2 := res.DaemonConfig()
		dcfg2.DoctorProbes = []doctor.Probe{cfgFakeDoctorProbe()}
		d2, err := daemon.New(dcfg2)
		if err != nil {
			t.Fatalf("daemon.New d2: %v", err)
		}
		err = d2.Start()
		if err == nil || daemon.CodeOf(err) != daemon.CodeAlreadyRunning {
			t.Fatalf("second Start err=%v code=%q", err, daemon.CodeOf(err))
		}
		c := dialConfigPipe(t, pipe)
		c.hello("h-first-config")
		if err := d1.Stop(); err != nil {
			t.Fatalf("Stop d1: %v", err)
		}
		assertConfigPipeUnavailable(t, pipe)
		if err := d2.Start(); err != nil {
			t.Fatalf("d2 Start after release: %v", err)
		}
		t.Cleanup(func() { _ = d2.Stop() })
		c2 := dialConfigPipe(t, pipe)
		c2.hello("h-second-config")
	})
}

func TestWindowsCLIRunWithConfigAndControlPlaneProbe(t *testing.T) {
	dir := t.TempDir()
	pipe := uniqueConfigPipe(t)
	seedRealInstalledState(t, dir, true)
	cfgPath := configMapJSON(t, dir, pipe, map[string]any{
		"enabled":           false,
		"allow_real_probes": false,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- runCLI(ctx, []string{"run", "--config", cfgPath}, &stdout, &stderr)
	}()

	deadline := time.Now().Add(4 * time.Second)
	for {
		select {
		case code := <-done:
			t.Fatalf("run exited early code=%d stderr=%q", code, stderr.String())
		default:
		}
		st, err := controlpipe.Dial(pipe, 80*time.Millisecond)
		if err == nil {
			_ = st.Close()
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatalf("configured CLI daemon pipe never became dialable: %v stderr=%q", err, stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	c := dialConfigPipe(t, pipe)
	c.hello("h-cli-config")
	// doctor disabled => selftest fails closed with selftest_unavailable.
	selftestResp := c.selftest("st-cli-config", 1000)
	if selftestResp.OK || selftestResp.Error == nil ||
		selftestResp.Error.Code != controlpipe.CodeSelfTestUnavailable {
		t.Fatalf("selftest with doctor disabled = %+v", selftestResp)
	}
	// pieqi-side controlplane.reachable probe can dial the same config pipe.
	if out := runControlPlaneReachableProbe(t, pipe); out.Status != doctor.StatusPass {
		t.Fatalf("controlplane.reachable against CLI daemon = %+v", out)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit=%d stderr=%q", code, stderr.String())
		}
		if strings.Contains(stderr.String(), dir) || strings.Contains(stderr.String(), pipe) {
			t.Fatalf("run stderr leaked state dir/pipe: %q", stderr.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("runCLI did not return after ctx cancel")
	}
	assertConfigPipeUnavailable(t, pipe)
	assertConfigLockReleased(t, dir)
	store, err := lifecycle.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	st, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.State != lifecycle.StateStopped || st.PID != 0 || st.Consent == nil {
		t.Fatalf("state after CLI run stop = %+v", st)
	}
}
