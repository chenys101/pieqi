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
