package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"github.com/chenys101/pieqi/sandboxd/version"
)

const (
	testSandboxSID = "S-1-5-21-1111111111-2222222222-3333333333-9999"
	testUserSID    = "S-1-5-21-1111111111-2222222222-3333333333-1001"
	testOtherSID   = "S-1-5-21-1111111111-2222222222-3333333333-2002"
)

var testNowTime = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func testNow() time.Time { return testNowTime }

func newFakeProbe() *lifecycle.FakeProbe {
	return &lifecycle.FakeProbe{
		User:  "tester",
		PID:   100,
		Alive: map[int]bool{100: true},
	}
}

func validConsent() *lifecycle.ConsentRecord {
	return &lifecycle.ConsentRecord{
		Version:   lifecycle.ConsentVersion,
		User:      "tester",
		GrantedAt: testNowTime,
	}
}

func seedLifecycleState(t *testing.T, dir string, st lifecycle.PersistedState) {
	t.Helper()
	store, err := lifecycle.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = lifecycle.SchemaVersion
	}
	if st.InstalledVersion == "" && st.State != lifecycle.StateNotInstalled {
		st.InstalledVersion = version.Version
		st.ContractVersion = version.ContractVersion()
	}
	if st.UpdatedAt.IsZero() {
		st.UpdatedAt = testNowTime
	}
	if err := store.Save(st); err != nil {
		t.Fatalf("Store.Save: %v", err)
	}
}

func seedInstalledState(t *testing.T, dir string) {
	t.Helper()
	seedLifecycleState(t, dir, lifecycle.PersistedState{
		State:   lifecycle.StateInstalled,
		Consent: validConsent(),
	})
}

func uniquePipeName(t *testing.T) string {
	t.Helper()
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return controlpipe.PipePrefix + "pieqi-sandboxd-test-" + hex.EncodeToString(b[:])
}

func baseTestConfig(dir, pipeName string) Config {
	return Config{
		StateDir:         dir,
		PipeName:         pipeName,
		Security:         controlpipe.SecurityConfig{SandboxSIDs: []string{testSandboxSID}},
		HandshakeTimeout: 2 * time.Second,
		ReadTimeout:      2 * time.Second,
		WriteTimeout:     time.Second,
		SelfTestTimeout:  2 * time.Second,
		Probe:            newFakeProbe(),
		Now:              testNow,
		ExecutablePath:   filepath.Join(dir, "sandboxd"),
	}
}

func assertLockReleased(t *testing.T, dir string) {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, "lifecycle.lock"))
	if err == nil {
		t.Fatalf("lifecycle lock still exists under state dir")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat lifecycle lock: %v", err)
	}
}

type fakeProvider struct {
	fn func(ctx context.Context, req contract.SelfTestRequest) (controlpipe.SelfTestReport, error)
}

func (p *fakeProvider) RunSelfTest(ctx context.Context, req contract.SelfTestRequest) (controlpipe.SelfTestReport, error) {
	return p.fn(ctx, req)
}

type fakeDoctorRunner struct {
	fn func(ctx context.Context) (doctor.Report, error)
}

func (r *fakeDoctorRunner) Run(ctx context.Context) (doctor.Report, error) {
	if r.fn != nil {
		return r.fn(ctx)
	}
	return doctor.Report{DoctorVersion: doctor.DoctorVersion}, nil
}

func passDoctorProbe(name string) doctor.Probe {
	return doctor.NewFuncProbe(doctor.ProbeSpec{
		Name:       name,
		Category:   doctor.CategoryEnv,
		Kind:       doctor.KindPositive,
		Required:   true,
		Capability: contract.FeatureLoopbackNamedPipe,
	}, func(context.Context) doctor.Outcome {
		return doctor.Outcome{
			Status:   doctor.StatusPass,
			Evidence: "fake doctor pass",
			Samples: []doctor.SampleSummary{{
				Name: name, Expected: "ok", Observed: "ok", Count: 1, OK: true,
			}},
		}
	})
}

func TestDaemonConfigValidation(t *testing.T) {
	dir := t.TempDir()
	pipe := uniquePipeName(t)
	valid := baseTestConfig(dir, pipe)
	if _, err := New(valid); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	cases := []struct {
		name string
		mod  func(*Config)
	}{
		{"empty_state_dir", func(c *Config) { c.StateDir = "" }},
		{"no_sandbox_principal", func(c *Config) {
			c.Security.SandboxSIDs = nil
			c.Security.SandboxAccounts = nil
		}},
		{"invalid_sandbox_sid", func(c *Config) { c.Security.SandboxSIDs = []string{"not-a-sid"} }},
		{"broad_sandbox_sid", func(c *Config) { c.Security.SandboxSIDs = []string{controlpipe.SIDSystem} }},
		{"invalid_user_sid", func(c *Config) { c.Security.UserSID = "not-a-sid" }},
		{"sandbox_equals_user", func(c *Config) {
			c.Security.UserSID = testUserSID
			c.Security.SandboxSIDs = []string{testUserSID}
		}},
		{"invalid_pipe_name", func(c *Config) { c.PipeName = "not-a-pipe" }},
		{"empty_pipe_without_user_sid", func(c *Config) { c.PipeName = "" }},
		{"negative_self_test_timeout", func(c *Config) { c.SelfTestTimeout = -time.Second }},
		{"negative_handshake_timeout", func(c *Config) { c.HandshakeTimeout = -time.Second }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseTestConfig(dir, pipe)
			tc.mod(&cfg)
			_, err := New(cfg)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if got := CodeOf(err); got != CodeInvalidConfig {
				t.Fatalf("code = %q want %q (err=%v)", got, CodeInvalidConfig, err)
			}
			if strings.Contains(err.Error(), dir) {
				t.Fatalf("error leaked state dir path: %v", err)
			}
		})
	}
}

func TestSelfTestProviderResolution(t *testing.T) {
	t.Run("nil_provider_when_nothing_injected", func(t *testing.T) {
		p, err := buildSelfTestProvider(Config{})
		if err != nil || p != nil {
			t.Fatalf("provider=%v err=%v", p, err)
		}
	})
	t.Run("explicit_provider_takes_precedence", func(t *testing.T) {
		explicit := &fakeProvider{fn: func(context.Context, contract.SelfTestRequest) (controlpipe.SelfTestReport, error) {
			return controlpipe.SelfTestReport{}, nil
		}}
		p, err := buildSelfTestProvider(Config{SelfTestProvider: explicit})
		if err != nil || p != explicit {
			t.Fatalf("provider=%v err=%v", p, err)
		}
	})
	t.Run("doctor_runner_wraps_adapter", func(t *testing.T) {
		p, err := buildSelfTestProvider(Config{DoctorRunner: &fakeDoctorRunner{}})
		if err != nil || p == nil {
			t.Fatalf("provider=%v err=%v", p, err)
		}
	})
	t.Run("doctor_config_with_probe_builds_provider", func(t *testing.T) {
		p, err := buildSelfTestProvider(Config{
			DoctorConfig: &doctor.Config{Backend: "fake-doctor", Now: testNow},
			DoctorProbes: []doctor.Probe{passDoctorProbe("probe.ok")},
		})
		if err != nil || p == nil {
			t.Fatalf("provider=%v err=%v", p, err)
		}
	})
	t.Run("nil_probe_rejected", func(t *testing.T) {
		_, err := buildSelfTestProvider(Config{DoctorProbes: []doctor.Probe{nil}})
		if err == nil || CodeOf(err) != CodeDoctorConfigInvalid {
			t.Fatalf("err = %v code=%q", err, CodeOf(err))
		}
	})
	t.Run("invalid_real_probe_config_rejected_without_running_probes", func(t *testing.T) {
		_, err := buildSelfTestProvider(Config{RealProbeConfig: &doctor.RealProbeConfig{}})
		if err == nil || CodeOf(err) != CodeDoctorConfigInvalid {
			t.Fatalf("err = %v code=%q", err, CodeOf(err))
		}
	})
}

func TestDaemonConsentGateCrossPlatform(t *testing.T) {
	t.Run("not_installed_rejected", func(t *testing.T) {
		dir := t.TempDir()
		d, err := New(baseTestConfig(dir, uniquePipeName(t)))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		err = d.Start()
		if err == nil {
			t.Fatal("Start should require installation/consent")
		}
		if CodeOf(err) != CodeNotInstalled || !errors.Is(err, lifecycle.ErrNotInstalled) {
			t.Fatalf("err=%v code=%q", err, CodeOf(err))
		}
		if strings.Contains(err.Error(), dir) {
			t.Fatalf("error leaked state dir: %v", err)
		}
		assertLockReleased(t, dir)
	})
	t.Run("consent_required_rejected", func(t *testing.T) {
		dir := t.TempDir()
		seedLifecycleState(t, dir, lifecycle.PersistedState{State: lifecycle.StateConsentRequired})
		d, err := New(baseTestConfig(dir, uniquePipeName(t)))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		err = d.Start()
		if err == nil {
			t.Fatal("Start should require explicit consent")
		}
		if CodeOf(err) != CodeConsentRequired || !errors.Is(err, lifecycle.ErrConsentRequired) {
			t.Fatalf("err=%v code=%q", err, CodeOf(err))
		}
		assertLockReleased(t, dir)
	})
	cases := []struct {
		name    string
		consent *lifecycle.ConsentRecord
	}{
		{"installed_without_consent", nil},
		{"consent_wrong_version", &lifecycle.ConsentRecord{Version: 2, User: "tester", GrantedAt: testNowTime}},
		{"consent_wrong_user", &lifecycle.ConsentRecord{Version: lifecycle.ConsentVersion, User: "other", GrantedAt: testNowTime}},
		{"consent_future", &lifecycle.ConsentRecord{Version: lifecycle.ConsentVersion, User: "tester", GrantedAt: testNowTime.Add(time.Hour)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			seedLifecycleState(t, dir, lifecycle.PersistedState{
				State:   lifecycle.StateInstalled,
				Consent: tc.consent,
			})
			d, err := New(baseTestConfig(dir, uniquePipeName(t)))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			err = d.Start()
			if err == nil || CodeOf(err) != CodeConsentRequired || !errors.Is(err, lifecycle.ErrConsentRequired) {
				t.Fatalf("err=%v code=%q", err, CodeOf(err))
			}
			assertLockReleased(t, dir)
		})
	}
}

func TestDaemonStateDirFailureSanitized(t *testing.T) {
	root := t.TempDir()
	stateFile := filepath.Join(root, "state-not-a-dir")
	if err := os.WriteFile(stateFile, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg := baseTestConfig(stateFile, uniquePipeName(t))
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	err = d.Start()
	if err == nil {
		t.Fatal("Start should fail when state dir is a file")
	}
	if CodeOf(err) != CodeStateUnavailable {
		t.Fatalf("code = %q err=%v", CodeOf(err), err)
	}
	if strings.Contains(err.Error(), stateFile) || strings.Contains(err.Error(), root) {
		t.Fatalf("error leaked state path: %v", err)
	}
}

func TestDaemonInvalidIdentitySanitized(t *testing.T) {
	dir := t.TempDir()
	seedInstalledState(t, dir)
	cfg := baseTestConfig(dir, uniquePipeName(t))
	cfg.Identity = &lifecycle.IdentityConfig{User: "someone-else"}
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	err = d.Start()
	if err == nil || CodeOf(err) != CodeInvalidIdentity {
		t.Fatalf("err=%v code=%q", err, CodeOf(err))
	}
	if strings.Contains(err.Error(), dir) {
		t.Fatalf("error leaked state dir: %v", err)
	}
	assertLockReleased(t, dir)
}

func TestDaemonDoctorConfigFailureReleasesLockAndState(t *testing.T) {
	dir := t.TempDir()
	seedInstalledState(t, dir)
	cfg := baseTestConfig(dir, uniquePipeName(t))
	cfg.DoctorConfig = &doctor.Config{Backend: "fake"}
	cfg.DoctorProbes = []doctor.Probe{nil}
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	err = d.Start()
	if err == nil || CodeOf(err) != CodeDoctorConfigInvalid {
		t.Fatalf("err=%v code=%q", err, CodeOf(err))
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
	if st.State != lifecycle.StateInstalled || st.Consent == nil || st.PID != 0 {
		t.Fatalf("state mutated on failed start: %+v", st)
	}
}

func TestDaemonSourceAuditNoSystemMutation(t *testing.T) {
	forbidden := []string{
		"os/exec",
		"schtasks",
		"reg.exe",
		"reg add",
		"hkey_local_machine",
		"hkey_current_user",
		"createservice",
		"taskscheduler",
		"advapi32",
		"start-process",
		"sc.exe",
		"windowsautostartprovider",
		"enableautostart",
		"disableautostart",
		"golang.org/x/sys",
		"movefileex",
		"syscall.",
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no daemon source files found")
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", f, err)
		}
		lower := strings.ToLower(string(data))
		for _, token := range forbidden {
			if strings.Contains(lower, token) {
				t.Fatalf("daemon source %s contains forbidden system-mutation token %q", f, token)
			}
		}
	}
}
