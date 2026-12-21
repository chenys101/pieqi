package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
)

const (
	testUserSID     = "S-1-5-21-1111111111-2222222222-3333333333-1001"
	testUserSID2    = "S-1-5-21-1111111111-2222222222-3333333333-1002"
	testSandboxSID  = "S-1-5-21-1111111111-2222222222-3333333333-9999"
	testSandboxSID2 = "S-1-5-21-1111111111-2222222222-3333333333-9998"
	testPipe        = `\\.\pipe\pieqi-sandboxd-config-test-0123456789abcdef`
	testPipe2       = `\\.\pipe\pieqi-sandboxd-config-test-fedcba9876543210`
)

func boolPtr(v bool) *bool { return &v }

func baseConfigMap(t *testing.T) map[string]any {
	t.Helper()
	dir := t.TempDir()
	return map[string]any{
		"schema_version": 1,
		"state_dir":      filepath.Join(dir, "state-never-created"),
		"pipe_name":      testPipe,
		"sandbox_sids":   []string{testSandboxSID},
	}
}

func writeConfigMap(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

func resolveMap(t *testing.T, m map[string]any) (*Resolved, error) {
	t.Helper()
	p := writeConfigMap(t, m)
	f, err := LoadFile(p)
	if err != nil {
		return nil, err
	}
	return Resolve(ResolveOptions{File: f})
}

func mustResolveMap(t *testing.T, m map[string]any) *Resolved {
	t.Helper()
	r, err := resolveMap(t, m)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return r
}

func assertConfigError(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := CodeOf(err); got != code {
		t.Fatalf("code=%q want %q (err=%v)", got, code, err)
	}
}

func TestLoadFileStrictJSON(t *testing.T) {
	valid := writeConfigMap(t, baseConfigMap(t))
	f, err := LoadFile(valid)
	if err != nil {
		t.Fatalf("LoadFile valid: %v", err)
	}
	if f.SchemaVersion != 1 || f.PipeName != testPipe {
		t.Fatalf("loaded file = %+v", f)
	}
	if _, err := Resolve(ResolveOptions{File: f}); err != nil {
		t.Fatalf("Resolve valid: %v", err)
	}

	rawCases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"malformed", "{"},
		{"type_schema_version", `{"schema_version":"1","state_dir":"C:/x"}`},
		{"type_state_dir", `{"schema_version":1,"state_dir":123}`},
		{"type_doctor_enabled", `{"schema_version":1,"doctor":{"enabled":"yes"}}`},
		{"type_real_holder_pid", `{"schema_version":1,"doctor":{"real_probes":{"holder_pid":"42"}}}`},
		{"type_sandbox_sids", `{"schema_version":1,"sandbox_sids":"S-1-5-21-1-2-3-4"}`},
		{"unknown_top", `{"schema_version":1,"state_dir":"C:/x","token":"secret-value"}`},
		{"unknown_nested_doctor", `{"schema_version":1,"state_dir":"C:/x","doctor":{"probe_switch":"x"}}`},
		{"unknown_nested_real", `{"schema_version":1,"state_dir":"C:/x","doctor":{"real_probes":{"unknown":"x"}}}`},
		{"unknown_nested_lifecycle", `{"schema_version":1,"state_dir":"C:/x","lifecycle":{"auto_consent":true}}`},
		{"trailing_object", `{"schema_version":1} {"schema_version":1}`},
		{"trailing_garbage", `{"schema_version":1} garbage`},
		{"top_level_array", `[]`},
		{"top_level_null", `null`},
	}
	for _, tc := range rawCases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "bad.json")
			if err := os.WriteFile(p, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadFile(p)
			assertConfigError(t, err, CodeConfigParseError)
			if strings.Contains(err.Error(), "secret-value") {
				t.Fatalf("error leaked unknown field value: %v", err)
			}
		})
	}

	// Missing file error is sanitized (no path in message).
	missing := filepath.Join(t.TempDir(), "missing-config-LEAK.json")
	_, err = LoadFile(missing)
	assertConfigError(t, err, CodeConfigUnavailable)
	if strings.Contains(err.Error(), "missing-config-LEAK") {
		t.Fatalf("error leaked file path: %v", err)
	}

	// Standalone doctor config uses the same strict decoder.
	dp := filepath.Join(t.TempDir(), "doctor.json")
	if err := os.WriteFile(dp, []byte(`{"enabled":true,"allow_real_probes":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	df, err := LoadDoctorFile(dp)
	if err != nil || df.Enabled == nil || !*df.Enabled {
		t.Fatalf("LoadDoctorFile = %+v err=%v", df, err)
	}
	if err := os.WriteFile(dp, []byte(`{"bogus":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = LoadDoctorFile(dp)
	assertConfigError(t, err, CodeConfigParseError)
}

func TestResolveValidationFailClosed(t *testing.T) {
	root := t.TempDir()
	helperExe := filepath.Join(root, "fs-helper.exe")
	tempRoot := filepath.Join(root, "doctor-tmp")
	srtWin := filepath.Join(root, "srt-win.exe")
	hostSecret := filepath.Join(root, "secret.txt")
	realPipe := `\\.\pipe\pieqi-sandboxd-real-test-0123456789abcdef`

	validReal := func() map[string]any {
		return map[string]any{
			"fs_helper_exe":              helperExe,
			"fs_helper_args":             []string{"fs-helper"},
			"control_plane_pipe_name":    realPipe,
			"srt_win_path":               srtWin,
			"sandbox_sid":                testSandboxSID,
			"holder_pid":                 4242,
			"temp_root":                  tempRoot,
			"host_secret_path":           hostSecret,
			"timeout":                    "15s",
			"control_plane_timeout":      "1500ms",
			"network_connect_timeout_ms": 4000,
			"network_curl_max_time_sec":  4,
		}
	}

	cases := []struct {
		name   string
		mutate func(m map[string]any)
	}{
		{"missing_schema", func(m map[string]any) { delete(m, "schema_version") }},
		{"wrong_schema", func(m map[string]any) { m["schema_version"] = 2 }},
		{"missing_state_dir", func(m map[string]any) { delete(m, "state_dir") }},
		{"empty_state_dir", func(m map[string]any) { m["state_dir"] = "  " }},
		{"relative_state_dir", func(m map[string]any) { m["state_dir"] = "relative/state-LEAK" }},
		{"missing_principals", func(m map[string]any) { delete(m, "sandbox_sids") }},
		{"invalid_sandbox_sid", func(m map[string]any) { m["sandbox_sids"] = []string{"not-a-sid-LEAK"} }},
		{"broad_sandbox_sid", func(m map[string]any) { m["sandbox_sids"] = []string{controlpipe.SIDSystem} }},
		{"invalid_user_sid", func(m map[string]any) { m["user_sid"] = "not-a-sid-LEAK" }},
		{"user_alias_conflict", func(m map[string]any) {
			m["user_sid"] = testUserSID
			m["user"] = testUserSID2
		}},
		{"user_without_sandbox_sid", func(m map[string]any) {
			m["user_sid"] = testUserSID
			delete(m, "sandbox_sids")
			m["sandbox_accounts"] = []string{"sandbox-acct"}
		}},
		{"sandbox_equals_user", func(m map[string]any) {
			m["user_sid"] = testUserSID
			m["sandbox_sids"] = []string{testUserSID}
		}},
		{"invalid_pipe", func(m map[string]any) { m["pipe_name"] = "bad-pipe-LEAK" }},
		{"empty_pipe_without_user", func(m map[string]any) { delete(m, "pipe_name") }},
		{"negative_self_test_timeout", func(m map[string]any) { m["self_test_timeout"] = "-1s" }},
		{"invalid_self_test_timeout", func(m map[string]any) { m["self_test_timeout"] = "soon" }},
		{"lifecycle_wrong_schema", func(m map[string]any) { m["lifecycle"] = map[string]any{"expect_schema_version": 2} }},
		{"lifecycle_wrong_consent", func(m map[string]any) { m["lifecycle"] = map[string]any{"expect_consent_version": 9} }},
		{"lifecycle_require_consent_false", func(m map[string]any) { m["lifecycle"] = map[string]any{"require_consent": false} }},
		{"doctor_bad_cache_ttl", func(m map[string]any) { m["doctor"] = map[string]any{"cache_ttl": "2h"} }},
		{"doctor_negative_cache_ttl", func(m map[string]any) { m["doctor"] = map[string]any{"cache_ttl": "-1s"} }},
		{"doctor_bad_probe_timeout", func(m map[string]any) { m["doctor"] = map[string]any{"probe_timeout": "nope"} }},
		{"real_probes_without_gate", func(m map[string]any) {
			m["doctor"] = map[string]any{"allow_real_probes": false, "real_probes": validReal()}
		}},
		{"real_probes_gate_without_block", func(m map[string]any) {
			m["doctor"] = map[string]any{"allow_real_probes": true}
		}},
		{"real_missing_exe", func(m map[string]any) {
			rp := validReal()
			delete(rp, "fs_helper_exe")
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_missing_pipe", func(m map[string]any) {
			rp := validReal()
			delete(rp, "control_plane_pipe_name")
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_missing_sid", func(m map[string]any) {
			rp := validReal()
			delete(rp, "sandbox_sid")
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_missing_temp_root", func(m map[string]any) {
			rp := validReal()
			delete(rp, "temp_root")
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_relative_exe", func(m map[string]any) {
			rp := validReal()
			rp["fs_helper_exe"] = "relative/fs-helper.exe-LEAK"
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_relative_temp_root", func(m map[string]any) {
			rp := validReal()
			rp["temp_root"] = "relative/tmp-LEAK"
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_relative_srt_win", func(m map[string]any) {
			rp := validReal()
			rp["srt_win_path"] = "relative/srt-win.exe-LEAK"
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_relative_host_secret", func(m map[string]any) {
			rp := validReal()
			rp["host_secret_path"] = "relative/secret-LEAK"
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_drive_root_temp", func(m map[string]any) {
			rp := validReal()
			rp["temp_root"] = platformRootPath()
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_invalid_pipe", func(m map[string]any) {
			rp := validReal()
			rp["control_plane_pipe_name"] = "not-a-pipe-LEAK"
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_invalid_sid", func(m map[string]any) {
			rp := validReal()
			rp["sandbox_sid"] = "not-a-sid-LEAK"
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_broad_sid", func(m map[string]any) {
			rp := validReal()
			rp["sandbox_sid"] = controlpipe.SIDAdministrators
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_sid_equals_user", func(m map[string]any) {
			m["user_sid"] = testUserSID
			rp := validReal()
			rp["sandbox_sid"] = testUserSID
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_negative_holder", func(m map[string]any) {
			rp := validReal()
			rp["holder_pid"] = -1
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_negative_timeout", func(m map[string]any) {
			rp := validReal()
			rp["timeout"] = "-1s"
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_negative_cp_timeout", func(m map[string]any) {
			rp := validReal()
			rp["control_plane_timeout"] = "-1s"
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_negative_net_ms", func(m map[string]any) {
			rp := validReal()
			rp["network_connect_timeout_ms"] = -1
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
		{"real_negative_curl", func(m map[string]any) {
			rp := validReal()
			rp["network_curl_max_time_sec"] = -1
			m["doctor"] = map[string]any{"allow_real_probes": true, "real_probes": rp}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := baseConfigMap(t)
			tc.mutate(m)
			stateDir, _ := m["state_dir"].(string)
			res, err := resolveMap(t, m)
			if res != nil {
				t.Fatalf("expected nil resolved, got %+v", res)
			}
			assertConfigError(t, err, CodeInvalidConfig)
			for _, leak := range []string{stateDir, testPipe, "LEAK"} {
				if leak != "" && strings.Contains(err.Error(), leak) {
					t.Fatalf("error leaked %q: %v", leak, err)
				}
			}
			if stateDir != "" && filepath.IsAbs(stateDir) {
				if _, statErr := os.Stat(stateDir); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("validation created state dir or stat unexpected: %v", statErr)
				}
			}
		})
	}

	// Auto pipe when user_sid is set is accepted (resolution does not create a
	// pipe; daemon.New resolves the actual per-user/session name later).
	t.Run("auto_pipe_with_user_sid", func(t *testing.T) {
		m := baseConfigMap(t)
		delete(m, "pipe_name")
		m["user_sid"] = testUserSID
		r := mustResolveMap(t, m)
		if r.PipeName != "" || r.PipeNameSource != "auto" {
			t.Fatalf("pipe=%q source=%q", r.PipeName, r.PipeNameSource)
		}
	})

	// Read-compatible alias "user" maps to user_sid.
	t.Run("user_alias", func(t *testing.T) {
		m := baseConfigMap(t)
		delete(m, "pipe_name")
		m["user"] = testUserSID
		r := mustResolveMap(t, m)
		if r.UserSID != testUserSID || r.UserSIDSource != "config" || r.PipeNameSource != "auto" {
			t.Fatalf("resolved = %+v", r)
		}
	})

	// Empty resolved config via CLI flags (no file) still requires state_dir.
	t.Run("no_file_missing_state_dir", func(t *testing.T) {
		pipe := testPipe
		sids := []string{testSandboxSID}
		_, err := Resolve(ResolveOptions{Overrides: Overrides{PipeName: &pipe, SandboxSIDs: sids}})
		assertConfigError(t, err, CodeInvalidConfig)
		if !strings.Contains(err.Error(), "--state-dir is required") {
			t.Fatalf("message = %q", err.Error())
		}
	})
}

func platformRootPath() string {
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(os.TempDir())
		if vol == "" {
			vol = `C:`
		}
		return vol + `\`
	}
	return "/"
}

func TestResolvePrecedenceAndDefaults(t *testing.T) {
	m := baseConfigMap(t)
	m["pipe_name"] = testPipe
	m["user_sid"] = testUserSID
	m["sandbox_sids"] = []string{testSandboxSID}
	m["sandbox_accounts"] = []string{"acct-config"}
	m["self_test_timeout"] = "3s"
	m["doctor"] = map[string]any{"enabled": true, "cache_enabled": false, "allow_real_probes": false}
	p := writeConfigMap(t, m)
	file, err := LoadFile(p)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}

	cliDir := filepath.Join(t.TempDir(), "cli-state")
	cliPipe := testPipe2
	cliUser := testUserSID2
	cliSIDs := []string{testSandboxSID2}
	cliTimeout := 7 * time.Second
	res, err := Resolve(ResolveOptions{
		File: file,
		Overrides: Overrides{
			StateDir:        &cliDir,
			PipeName:        &cliPipe,
			UserSID:         &cliUser,
			SandboxSIDs:     cliSIDs,
			SelfTestTimeout: &cliTimeout,
			Doctor:          &DoctorFile{Enabled: boolPtr(false)},
		},
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if res.StateDir != cliDir || res.StateDirSource != "cli" {
		t.Fatalf("state dir precedence wrong: %q source=%q", res.StateDir, res.StateDirSource)
	}
	if res.PipeName != cliPipe || res.PipeNameSource != "cli" {
		t.Fatalf("pipe precedence wrong: %q source=%q", res.PipeName, res.PipeNameSource)
	}
	if res.UserSID != cliUser || res.UserSIDSource != "cli" {
		t.Fatalf("user sid precedence wrong: %q source=%q", res.UserSID, res.UserSIDSource)
	}
	if len(res.SandboxSIDs) != 1 || res.SandboxSIDs[0] != testSandboxSID2 {
		t.Fatalf("sandbox sids precedence wrong: %v", res.SandboxSIDs)
	}
	if len(res.SandboxAccounts) != 1 || res.SandboxAccounts[0] != "acct-config" {
		t.Fatalf("sandbox accounts should fall back to config: %v", res.SandboxAccounts)
	}
	if res.SelfTestTimeout != cliTimeout {
		t.Fatalf("timeout precedence wrong: %s", res.SelfTestTimeout)
	}
	if res.Doctor == nil || res.Doctor.Enabled {
		t.Fatalf("doctor CLI override not applied: %+v", res.Doctor)
	}
	dcfg := res.DaemonConfig()
	if dcfg.DoctorConfig != nil || dcfg.RealProbeConfig != nil {
		t.Fatalf("disabled doctor should not map doctor config: %+v", dcfg)
	}
	if dcfg.StateDir != cliDir || dcfg.PipeName != cliPipe || dcfg.SelfTestTimeout != cliTimeout {
		t.Fatalf("DaemonConfig mismatch: %+v", dcfg)
	}
	if dcfg.Security.UserSID != cliUser || len(dcfg.Security.SandboxSIDs) != 1 || len(dcfg.Security.SandboxAccounts) != 1 {
		t.Fatalf("DaemonConfig security mismatch: %+v", dcfg.Security)
	}

	// CLI can override an otherwise invalid (relative) config state_dir and an
	// invalid config pipe; effective resolution is what is validated.
	bad := baseConfigMap(t)
	bad["state_dir"] = "relative/config-state-LEAK"
	bad["pipe_name"] = "bad-pipe-LEAK"
	bp := writeConfigMap(t, bad)
	bf, err := LoadFile(bp)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	goodDir := filepath.Join(t.TempDir(), "good-state")
	goodPipe := testPipe
	sids := []string{testSandboxSID}
	r2, err := Resolve(ResolveOptions{
		File:      bf,
		Overrides: Overrides{StateDir: &goodDir, PipeName: &goodPipe, SandboxSIDs: sids},
	})
	if err != nil {
		t.Fatalf("CLI override should make config valid: %v", err)
	}
	if r2.StateDir != goodDir || r2.PipeName != goodPipe {
		t.Fatalf("override ineffective: %+v", r2)
	}

	// Defaults with no config file.
	dir := filepath.Join(t.TempDir(), "default-state")
	pipe := testPipe
	sids = []string{testSandboxSID}
	r3, err := Resolve(ResolveOptions{Overrides: Overrides{StateDir: &dir, PipeName: &pipe, SandboxSIDs: sids}})
	if err != nil {
		t.Fatalf("Resolve defaults: %v", err)
	}
	if r3.SchemaVersion != 0 || r3.SelfTestTimeout != 0 || r3.Doctor != nil {
		t.Fatalf("defaults wrong: %+v", r3)
	}
	if !r3.Lifecycle.RequireConsent || r3.Lifecycle.Configured {
		t.Fatalf("lifecycle defaults wrong: %+v", r3.Lifecycle)
	}
	d3 := r3.DaemonConfig()
	if d3.DoctorConfig != nil || d3.RealProbeConfig != nil {
		t.Fatalf("default daemon config should not enable doctor: %+v", d3)
	}
}

func TestDoctorMappingAndNoExecution(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state-never-created")
	tempRoot := filepath.Join(root, "doctor-tmp-never-created")
	helperExe := filepath.Join(root, "fs-helper.exe")
	srtWin := filepath.Join(root, "srt-win.exe")
	hostSecret := filepath.Join(root, "host-secret.txt")
	realPipe := `\\.\pipe\pieqi-sandboxd-real-map-0123456789abcdef`

	m := map[string]any{
		"schema_version": 1,
		"state_dir":      stateDir,
		"pipe_name":      testPipe,
		"user_sid":       testUserSID,
		"sandbox_sids":   []string{testSandboxSID},
		"doctor": map[string]any{
			"enabled":           true,
			"probe_timeout":     "7s",
			"cache_enabled":     true,
			"cache_ttl":         "2m",
			"allow_real_probes": true,
			"real_probes": map[string]any{
				"fs_helper_exe":              helperExe,
				"fs_helper_args":             []string{"fs-helper", "--nested"},
				"control_plane_pipe_name":    realPipe,
				"srt_win_path":               srtWin,
				"sandbox_sid":                testSandboxSID,
				"holder_pid":                 4242,
				"temp_root":                  tempRoot,
				"host_secret_path":           hostSecret,
				"timeout":                    "15s",
				"control_plane_timeout":      "1500ms",
				"network_connect_timeout_ms": 4000,
				"network_curl_max_time_sec":  4,
			},
		},
		"lifecycle": map[string]any{
			"expect_schema_version":  lifecycle.SchemaVersion,
			"expect_consent_version": lifecycle.ConsentVersion,
			"require_consent":        true,
		},
	}
	res := mustResolveMap(t, m)
	if res.Doctor == nil || !res.Doctor.Enabled || !res.Doctor.AllowRealProbes || !res.Doctor.RealProbesConfigured {
		t.Fatalf("resolved doctor = %+v", res.Doctor)
	}
	dc := res.Doctor.DoctorConfig
	if dc == nil || dc.DefaultProbeTimeout != 7*time.Second || dc.CacheTTL != 2*time.Minute || dc.Cache == nil {
		t.Fatalf("doctor.Config mapping wrong: %+v", dc)
	}
	rp := res.Doctor.RealProbeConfig
	if rp == nil {
		t.Fatal("RealProbeConfig is nil")
	}
	if rp.FSHelperExe != helperExe ||
		len(rp.FSHelperArgs) != 2 || rp.FSHelperArgs[0] != "fs-helper" || rp.FSHelperArgs[1] != "--nested" ||
		rp.ControlPlanePipeName != realPipe || rp.SrtWinPath != srtWin || rp.SandboxSID != testSandboxSID ||
		rp.HolderPID != 4242 || rp.TempRoot != tempRoot || rp.HostSecretPath != hostSecret ||
		rp.Timeout != 15*time.Second || rp.ControlPlaneTimeout != 1500*time.Millisecond ||
		rp.NetworkConnectTimeoutMS != 4000 || rp.NetworkCurlMaxTimeSec != 4 {
		t.Fatalf("RealProbeConfig mapping wrong: %+v", rp)
	}
	if rp.Runner != nil || rp.FSHelperReachability != nil || rp.ControlPlaneDial != nil {
		t.Fatalf("unexpected callback injected into RealProbeConfig: %+v", rp)
	}
	if !res.Lifecycle.Configured || res.Lifecycle.ExpectSchemaVersion != 1 || res.Lifecycle.ExpectConsentVersion != 1 || !res.Lifecycle.RequireConsent {
		t.Fatalf("lifecycle mapping wrong: %+v", res.Lifecycle)
	}

	// No filesystem side effects from parsing/resolving/mapping.
	for _, p := range []string{stateDir, tempRoot} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("config resolution created %s or stat unexpected: %v", p, err)
		}
	}

	// The mapped real probe config is structurally accepted by doctor without
	// executing any probe (RealWindowsProbes performs no I/O).
	probes, err := doctor.RealWindowsProbes(*rp)
	if err != nil {
		t.Fatalf("RealWindowsProbes mapped config rejected: %v", err)
	}
	if len(probes) != 10 {
		t.Fatalf("mapped probes = %d want 10", len(probes))
	}
	if _, err := os.Stat(tempRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("RealWindowsProbes construction created temp root: %v", err)
	}

	// Mapping onto daemon.Config carries copies.
	dcfg := res.DaemonConfig()
	if dcfg.DoctorConfig == nil || dcfg.RealProbeConfig == nil {
		t.Fatalf("DaemonConfig missing doctor mapping: %+v", dcfg)
	}
	if dcfg.RealProbeConfig.FSHelperExe != helperExe || dcfg.RealProbeConfig.ControlPlanePipeName != realPipe {
		t.Fatalf("DaemonConfig real probes wrong: %+v", dcfg.RealProbeConfig)
	}

	// Default gate off: doctor section present without allow_real_probes never
	// maps a RealProbeConfig.
	t.Run("gate_off_mapping", func(t *testing.T) {
		mm := baseConfigMap(t)
		mm["doctor"] = map[string]any{"enabled": true, "cache_enabled": false}
		r := mustResolveMap(t, mm)
		if r.Doctor == nil || r.Doctor.DoctorConfig == nil || r.Doctor.RealProbeConfig != nil || r.Doctor.AllowRealProbes {
			t.Fatalf("gate-off doctor = %+v", r.Doctor)
		}
		if r.Doctor.DoctorConfig.Cache != nil {
			t.Fatal("cache_enabled=false must not install a cache")
		}
		dcfg := r.DaemonConfig()
		if dcfg.DoctorConfig == nil || dcfg.RealProbeConfig != nil {
			t.Fatalf("gate-off daemon config = %+v", dcfg)
		}
	})

	// Absent doctor section: no provider config at all (selftest unavailable).
	t.Run("no_doctor_section", func(t *testing.T) {
		mm := baseConfigMap(t)
		r := mustResolveMap(t, mm)
		if r.Doctor != nil {
			t.Fatalf("doctor should be nil: %+v", r.Doctor)
		}
		dcfg := r.DaemonConfig()
		if dcfg.DoctorConfig != nil || dcfg.RealProbeConfig != nil {
			t.Fatalf("daemon config should not enable doctor: %+v", dcfg)
		}
	})
}

func TestSummaryRedacted(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state-secretish")
	pipe := `\\.\pipe\pieqi-sandboxd-summary-0123456789abcdef`
	acct := "sandbox-acct-secretish"
	helperExe := filepath.Join(root, "helper-secretish.exe")
	tempRoot := filepath.Join(root, "tmp-secretish")
	m := map[string]any{
		"schema_version":    1,
		"state_dir":         stateDir,
		"pipe_name":         pipe,
		"user_sid":          testUserSID,
		"sandbox_sids":      []string{testSandboxSID},
		"sandbox_accounts":  []string{acct},
		"self_test_timeout": "5s",
		"doctor": map[string]any{
			"enabled":           true,
			"probe_timeout":     "6s",
			"cache_enabled":     true,
			"cache_ttl":         "1m",
			"allow_real_probes": true,
			"real_probes": map[string]any{
				"fs_helper_exe":           helperExe,
				"control_plane_pipe_name": testPipe,
				"sandbox_sid":             testSandboxSID,
				"temp_root":               tempRoot,
			},
		},
	}
	res := mustResolveMap(t, m)
	s := res.Summary()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	txt := string(b)
	for _, secret := range []string{stateDir, pipe, testUserSID, testSandboxSID, acct, helperExe, tempRoot, testPipe} {
		if strings.Contains(txt, secret) {
			t.Fatalf("summary leaked %q: %s", secret, txt)
		}
	}
	if !s.OK || s.SchemaVersion != 1 || !s.StateDirConfigured || s.StateDirSource != "config" ||
		!s.PipeNameConfigured || s.PipeNameSource != "config" || !s.UserSIDConfigured ||
		s.SandboxSIDCount != 1 || s.SandboxAccountCount != 1 || s.SelfTestTimeout != "5s" {
		t.Fatalf("summary fields wrong: %+v", s)
	}
	if s.Doctor == nil || !s.Doctor.AllowRealProbes || !s.Doctor.CacheEnabled ||
		s.Doctor.CacheTTL != "1m0s" || s.Doctor.ProbeTimeout != "6s" ||
		!s.Doctor.RealProbesConfigured || s.Doctor.RealProbeFields == nil ||
		!s.Doctor.RealProbeFields.FSHelperExe || !s.Doctor.RealProbeFields.ControlPlanePipeName ||
		!s.Doctor.RealProbeFields.SandboxSID || !s.Doctor.RealProbeFields.TempRoot {
		t.Fatalf("doctor summary wrong: %+v", s.Doctor)
	}
	if s.Lifecycle == nil || !s.Lifecycle.RequireConsent {
		t.Fatalf("lifecycle summary wrong: %+v", s.Lifecycle)
	}
}

func TestConfigExampleValid(t *testing.T) {
	exPath := filepath.Join("..", "config.example.json")
	f, err := LoadFile(exPath)
	if err != nil {
		t.Fatalf("LoadFile example: %v", err)
	}
	if runtime.GOOS != "windows" {
		t.Skip("example uses a Windows absolute state_dir")
	}
	r, err := Resolve(ResolveOptions{File: f})
	if err != nil {
		t.Fatalf("Resolve example: %v", err)
	}
	if r.Doctor == nil || r.Doctor.AllowRealProbes || r.Doctor.RealProbeConfig != nil {
		t.Fatalf("example real probe gate must default off: %+v", r.Doctor)
	}
}

func TestConfigSourceAuditNoSystemMutation(t *testing.T) {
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
		t.Fatal("no config source files found")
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
				t.Fatalf("config source %s contains forbidden system-mutation token %q", f, token)
			}
		}
	}
}

func TestResolveRealProbesUnifiedDeploymentConsistency(t *testing.T) {
	root := t.TempDir()
	helperExe := filepath.Join(root, "fs-helper.exe")
	tempRoot := filepath.Join(root, "doctor-tmp")
	srtWin := filepath.Join(root, "srt-win.exe")
	otherSrtWin := filepath.Join(root, "other-srt-win.exe")
	realPipe := testPipe

	realBlock := func(srtPath, sid string) map[string]any {
		rp := map[string]any{
			"fs_helper_exe":           helperExe,
			"control_plane_pipe_name": realPipe,
			"temp_root":               tempRoot,
		}
		if srtPath != "" {
			rp["srt_win_path"] = srtPath
		}
		if sid != "" {
			rp["sandbox_sid"] = sid
		}
		return map[string]any{"allow_real_probes": true, "real_probes": rp}
	}
	resolveWith := func(m map[string]any, dep *Deployment) (*Resolved, error) {
		p := writeConfigMap(t, m)
		f, err := LoadFile(p)
		if err != nil {
			return nil, err
		}
		return Resolve(ResolveOptions{File: f, Deployment: dep})
	}

	// Matching explicit fields + unified deployment accepted.
	m := baseConfigMap(t)
	m["doctor"] = realBlock(srtWin, testSandboxSID)
	res, err := resolveWith(m, &Deployment{SrtWinPath: srtWin, SandboxSID: testSandboxSID})
	if err != nil {
		t.Fatalf("matching deployment rejected: %v", err)
	}
	if res.Doctor == nil || res.Doctor.RealProbeConfig == nil ||
		res.Doctor.RealProbeConfig.SrtWinPath != srtWin ||
		res.Doctor.RealProbeConfig.SandboxSID != testSandboxSID {
		t.Fatalf("resolved real probes = %+v", res.Doctor)
	}

	// Path conflict fails closed without leaking paths.
	m = baseConfigMap(t)
	m["doctor"] = realBlock(srtWin, testSandboxSID)
	if _, err := resolveWith(m, &Deployment{SrtWinPath: otherSrtWin, SandboxSID: testSandboxSID}); err == nil {
		t.Fatal("conflicting srt_win_path accepted")
	} else {
		assertConfigError(t, err, CodeInvalidConfig)
		for _, leak := range []string{srtWin, otherSrtWin} {
			if strings.Contains(err.Error(), leak) {
				t.Fatalf("conflict error leaked path: %v", err)
			}
		}
	}

	// SID conflict fails closed without leaking SIDs.
	m = baseConfigMap(t)
	m["doctor"] = realBlock(srtWin, testSandboxSID)
	if _, err := resolveWith(m, &Deployment{SrtWinPath: srtWin, SandboxSID: testSandboxSID2}); err == nil {
		t.Fatal("conflicting sandbox_sid accepted")
	} else {
		assertConfigError(t, err, CodeInvalidConfig)
		for _, leak := range []string{testSandboxSID, testSandboxSID2} {
			if strings.Contains(err.Error(), leak) {
				t.Fatalf("conflict error leaked SID: %v", err)
			}
		}
	}

	// Omitted fields are filled from the unified deployment result.
	m = baseConfigMap(t)
	m["doctor"] = realBlock("", "")
	res, err = resolveWith(m, &Deployment{SrtWinPath: srtWin, SandboxSID: testSandboxSID})
	if err != nil {
		t.Fatalf("deployment fill rejected: %v", err)
	}
	if res.Doctor == nil || res.Doctor.RealProbeConfig == nil ||
		res.Doctor.RealProbeConfig.SrtWinPath != srtWin ||
		res.Doctor.RealProbeConfig.SandboxSID != testSandboxSID {
		t.Fatalf("deployment did not fill real probes: %+v", res.Doctor)
	}

	// Shared broad/system SID rejection (Guest/Authenticated Users/SYSTEM).
	for _, sid := range []string{"S-1-5-32-546", "S-1-5-11", "S-1-5-18"} {
		m = baseConfigMap(t)
		m["doctor"] = realBlock(srtWin, sid)
		if _, err := resolveWith(m, nil); err == nil {
			t.Fatalf("broad real_probes sandbox_sid %q accepted", sid)
		} else {
			assertConfigError(t, err, CodeInvalidConfig)
		}
		m = baseConfigMap(t)
		m["sandbox_sids"] = []string{sid}
		if _, err := resolveWith(m, nil); err == nil {
			t.Fatalf("broad sandbox_sids %q accepted", sid)
		} else {
			assertConfigError(t, err, CodeInvalidConfig)
		}
		m = baseConfigMap(t)
		m["user_sid"] = sid
		if _, err := resolveWith(m, nil); err == nil {
			t.Fatalf("broad user_sid %q accepted", sid)
		} else {
			assertConfigError(t, err, CodeInvalidConfig)
		}
	}
}
