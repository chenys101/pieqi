package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/version"
)

const (
	cliTestSandboxSID = "S-1-5-21-1111111111-2222222222-3333333333-9999"
	cliTestUserSID    = "S-1-5-21-1111111111-2222222222-3333333333-1001"
)

func runTestCLI(args ...string) (int, string, string) {
	var out, errBuf bytes.Buffer
	code := runCLI(context.Background(), args, &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestQueryCommands(t *testing.T) {
	code, out, errOut := runTestCLI("-version")
	if code != 0 {
		t.Fatalf("-version exit=%d stderr=%s", code, errOut)
	}
	want := fmt.Sprintf("sandboxd %s (contract %d)\n", version.Version, version.ContractVersion())
	if out != want {
		t.Fatalf("-version output=%q want=%q", out, want)
	}

	code, out, errOut = runTestCLI("-capabilities")
	if code != 0 {
		t.Fatalf("-capabilities exit=%d stderr=%s", code, errOut)
	}
	var info capabilityInfo
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("parse capabilities: %v out=%s", err, out)
	}
	if info.Version != version.Version || info.Module != version.ModulePath ||
		info.Contract != version.ContractVersion() || info.Daemon {
		t.Fatalf("capabilities = %+v", info)
	}
	if info.Profile.Backend != "unimplemented" || info.Profile.Versions.Min != 1 || info.Profile.Versions.Max != 1 {
		t.Fatalf("capabilities profile = %+v", info.Profile)
	}

	if code, _, _ := runTestCLI(); code != 2 {
		t.Fatalf("no args exit=%d want 2", code)
	}
	if code, _, _ := runTestCLI("unexpected"); code != 2 {
		t.Fatalf("unexpected args exit=%d want 2", code)
	}
	if code, _, _ := runTestCLI("--unknown-flag"); code != 2 {
		t.Fatalf("unknown flag exit=%d want 2", code)
	}
}

func TestRunCommandArgumentsAndErrors(t *testing.T) {
	dir := t.TempDir()
	pipe := controlpipe.PipePrefix + "pieqi-sandboxd-cli-test-0123456789abcdef"

	t.Run("missing_state_dir", func(t *testing.T) {
		code, _, errOut := runTestCLI("run", "--sandbox-sid", cliTestSandboxSID, "--pipe-name", pipe)
		if code != 2 || !strings.Contains(errOut, "--state-dir is required") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
	})
	t.Run("missing_sandbox_principal", func(t *testing.T) {
		code, _, errOut := runTestCLI("run", "--state-dir", dir, "--pipe-name", pipe)
		if code != 2 || !strings.Contains(errOut, "sandbox-sid") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
	})
	t.Run("unexpected_positional_argument", func(t *testing.T) {
		code, _, errOut := runTestCLI("run", "--state-dir", dir,
			"--sandbox-sid", cliTestSandboxSID, "--pipe-name", pipe, "extra")
		if code != 2 || !strings.Contains(errOut, "unexpected arguments") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
	})
	t.Run("unknown_flag", func(t *testing.T) {
		code, _, _ := runTestCLI("run", "--nope")
		if code != 2 {
			t.Fatalf("exit=%d want 2", code)
		}
	})
	t.Run("invalid_config_sanitized", func(t *testing.T) {
		code, _, errOut := runTestCLI("run", "--state-dir", dir,
			"--sandbox-sid", cliTestSandboxSID, "--user-sid", cliTestUserSID, "--pipe-name", "bad-pipe")
		if code != 2 || !strings.Contains(errOut, "invalid_config") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if strings.Contains(errOut, dir) {
			t.Fatalf("stderr leaked state dir: %q", errOut)
		}
	})
	t.Run("not_installed_refused", func(t *testing.T) {
		stateDir := t.TempDir()
		code, _, errOut := runTestCLI("run", "--state-dir", stateDir,
			"--sandbox-sid", cliTestSandboxSID, "--user-sid", cliTestUserSID, "--pipe-name", pipe)
		if code != 1 || !strings.Contains(errOut, "not_installed") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if strings.Contains(errOut, stateDir) {
			t.Fatalf("stderr leaked state dir: %q", errOut)
		}
		if _, err := os.Stat(filepath.Join(stateDir, "lifecycle.lock")); !os.IsNotExist(err) {
			t.Fatalf("lock not released after refused start: %v", err)
		}
	})
	t.Run("negative_self_test_timeout", func(t *testing.T) {
		code, _, errOut := runTestCLI("run", "--state-dir", dir,
			"--sandbox-sid", cliTestSandboxSID, "--pipe-name", pipe, "--self-test-timeout", "-1s")
		if code != 2 || !strings.Contains(errOut, "self-test-timeout") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
	})
}

func writeCLIConfigFile(t *testing.T, v map[string]any) string {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	p := filepath.Join(t.TempDir(), "sandboxd.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

func cliValidConfigMap(t *testing.T, stateDir, pipe string) map[string]any {
	t.Helper()
	return map[string]any{
		"schema_version": 1,
		"state_dir":      stateDir,
		"pipe_name":      pipe,
		"sandbox_sids":   []string{cliTestSandboxSID},
		"doctor": map[string]any{
			"enabled":           true,
			"probe_timeout":     "5s",
			"cache_enabled":     true,
			"cache_ttl":         "30s",
			"allow_real_probes": false,
		},
	}
}

func TestConfigValidateCLI(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state-never-created")
	pipe := controlpipe.PipePrefix + "pieqi-sandboxd-cli-config-0123456789abcdef"
	cfgPath := writeCLIConfigFile(t, cliValidConfigMap(t, stateDir, pipe))

	code, out, errOut := runTestCLI("config", "validate", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("validate exit=%d stderr=%q", code, errOut)
	}
	var summary map[string]any
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("parse summary: %v out=%s", err, out)
	}
	if summary["ok"] != true || summary["schema_version"] != float64(1) ||
		summary["state_dir_configured"] != true || summary["pipe_name_configured"] != true ||
		summary["sandbox_sid_count"] != float64(1) {
		t.Fatalf("summary = %#v", summary)
	}
	doc, _ := summary["doctor"].(map[string]any)
	if doc == nil || doc["enabled"] != true || doc["allow_real_probes"] != false ||
		doc["cache_enabled"] != true || doc["cache_ttl"] != "30s" {
		t.Fatalf("doctor summary = %#v", summary["doctor"])
	}
	// Redacted summary: no state dir, pipe name or SIDs.
	for _, secret := range []string{stateDir, pipe, cliTestSandboxSID} {
		if strings.Contains(out, secret) {
			t.Fatalf("validate summary leaked %q: %s", secret, out)
		}
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("validate created state dir or stat unexpected: %v", err)
	}

	t.Run("missing_config_flag", func(t *testing.T) {
		code, _, errOut := runTestCLI("config", "validate")
		if code != 2 || !strings.Contains(errOut, "--config is required") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
	})
	t.Run("bad_subcommand", func(t *testing.T) {
		if code, _, _ := runTestCLI("config", "show"); code != 2 {
			t.Fatalf("exit=%d want 2", code)
		}
		if code, _, _ := runTestCLI("config"); code != 2 {
			t.Fatalf("exit=%d want 2", code)
		}
	})
	t.Run("unexpected_positional", func(t *testing.T) {
		code, _, errOut := runTestCLI("config", "validate", "--config", cfgPath, "extra")
		if code != 2 || !strings.Contains(errOut, "unexpected arguments") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
	})
	t.Run("invalid_config_exit_2_sanitized", func(t *testing.T) {
		bad := cliValidConfigMap(t, stateDir, pipe)
		bad["token"] = "SECRET-LEAK"
		badPath := writeCLIConfigFile(t, bad)
		code, _, errOut := runTestCLI("config", "validate", "--config", badPath)
		if code != 2 || !strings.Contains(errOut, "config_parse_error") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if strings.Contains(errOut, "SECRET-LEAK") || strings.Contains(errOut, stateDir) {
			t.Fatalf("stderr leaked sensitive value/path: %q", errOut)
		}
	})
	t.Run("relative_state_dir_exit_2", func(t *testing.T) {
		bad := cliValidConfigMap(t, "relative/state-LEAK", pipe)
		badPath := writeCLIConfigFile(t, bad)
		code, _, errOut := runTestCLI("config", "validate", "--config", badPath)
		if code != 2 || !strings.Contains(errOut, "state_dir must be an absolute path") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if strings.Contains(errOut, "state-LEAK") || strings.Contains(errOut, pipe) {
			t.Fatalf("stderr leaked values: %q", errOut)
		}
	})
	t.Run("read_only_does_not_create_dirs", func(t *testing.T) {
		code, _, errOut := runTestCLI("config", "validate", "--config", cfgPath)
		if code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
			t.Fatalf("repeated validate created state dir: %v", err)
		}
	})
}

func TestRunCommandConfigOverridesAndErrors(t *testing.T) {
	pipe := controlpipe.PipePrefix + "pieqi-sandboxd-cli-run-config-0123456789abcdef"
	pipe2 := controlpipe.PipePrefix + "pieqi-sandboxd-cli-run-config-fedcba9876543210"

	t.Run("config_valid_reaches_lifecycle_gate", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state-never-created")
		cfgPath := writeCLIConfigFile(t, cliValidConfigMap(t, stateDir, pipe))
		code, _, errOut := runTestCLI("run", "--config", cfgPath)
		if code != 1 || !strings.Contains(errOut, "not_installed") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		for _, secret := range []string{stateDir, pipe} {
			if strings.Contains(errOut, secret) {
				t.Fatalf("stderr leaked %q: %q", secret, errOut)
			}
		}
	})

	t.Run("cli_overrides_invalid_config_state_dir", func(t *testing.T) {
		bad := cliValidConfigMap(t, "relative/config-state-LEAK", pipe)
		cfgPath := writeCLIConfigFile(t, bad)
		overrideDir := filepath.Join(t.TempDir(), "override-state")
		code, _, errOut := runTestCLI("run", "--config", cfgPath, "--state-dir", overrideDir)
		if code != 1 || !strings.Contains(errOut, "not_installed") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if strings.Contains(errOut, "config-state-LEAK") || strings.Contains(errOut, overrideDir) {
			t.Fatalf("stderr leaked path: %q", errOut)
		}
	})

	t.Run("pipe_alias_overrides_invalid_config_pipe", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		bad := cliValidConfigMap(t, stateDir, "bad-pipe-LEAK")
		cfgPath := writeCLIConfigFile(t, bad)
		code, _, errOut := runTestCLI("run", "--config", cfgPath, "--pipe", pipe2)
		if code != 1 || !strings.Contains(errOut, "not_installed") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if strings.Contains(errOut, "bad-pipe-LEAK") || strings.Contains(errOut, pipe2) {
			t.Fatalf("stderr leaked pipe values: %q", errOut)
		}
	})

	t.Run("cli_invalid_pipe_overrides_valid_config", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		cfgPath := writeCLIConfigFile(t, cliValidConfigMap(t, stateDir, pipe))
		code, _, errOut := runTestCLI("run", "--config", cfgPath, "--pipe-name", "bad-pipe-LEAK")
		if code != 2 || !strings.Contains(errOut, "invalid_config") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if strings.Contains(errOut, stateDir) || strings.Contains(errOut, "bad-pipe-LEAK") {
			t.Fatalf("stderr leaked values: %q", errOut)
		}
	})

	t.Run("unknown_field_config_rejected", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		bad := cliValidConfigMap(t, stateDir, pipe)
		bad["credentials"] = map[string]any{"password": "PLAINTEXT-LEAK"}
		cfgPath := writeCLIConfigFile(t, bad)
		code, _, errOut := runTestCLI("run", "--config", cfgPath)
		if code != 2 || !strings.Contains(errOut, "config_parse_error") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if strings.Contains(errOut, "PLAINTEXT-LEAK") || strings.Contains(errOut, stateDir) {
			t.Fatalf("stderr leaked secret/path: %q", errOut)
		}
	})

	t.Run("doctor_config_gate_fail_closed", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		cfgPath := writeCLIConfigFile(t, cliValidConfigMap(t, stateDir, pipe))
		doctorCfg := map[string]any{
			"enabled":           true,
			"allow_real_probes": false,
			"real_probes": map[string]any{
				"fs_helper_exe":           filepath.Join(t.TempDir(), "helper.exe"),
				"control_plane_pipe_name": pipe,
				"sandbox_sid":             cliTestSandboxSID,
				"temp_root":               filepath.Join(t.TempDir(), "tmp"),
			},
		}
		doctorPath := writeCLIConfigFile(t, doctorCfg)
		code, _, errOut := runTestCLI("run", "--config", cfgPath, "--doctor-config", doctorPath)
		if code != 2 || !strings.Contains(errOut, "invalid_config") ||
			!strings.Contains(errOut, "allow_real_probes") {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
			t.Fatalf("failed config created state dir: %v", err)
		}
	})

	t.Run("config_validate_with_doctor_override", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		cfgPath := writeCLIConfigFile(t, cliValidConfigMap(t, stateDir, pipe))
		doctorPath := writeCLIConfigFile(t, map[string]any{
			"enabled":           true,
			"cache_enabled":     false,
			"cache_ttl":         "1m",
			"allow_real_probes": false,
		})
		code, out, errOut := runTestCLI("config", "validate", "--config", cfgPath, "--doctor-config", doctorPath)
		if code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut)
		}
		if !strings.Contains(out, `"cache_enabled": false`) {
			t.Fatalf("doctor override not reflected: %s", out)
		}
	})
}
