package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

type fakeCmdRunner struct {
	mu      sync.Mutex
	calls   []fakeCall
	handler func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error)
}

type fakeCall struct {
	Name  string
	Args  []string
	Stdin string
	Env   []string
}

func (f *fakeCmdRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{Name: name, Args: append([]string(nil), args...), Stdin: stdin, Env: append([]string(nil), env...)})
	h := f.handler
	f.mu.Unlock()
	if h == nil {
		return CommandResult{ExitCode: 0}, nil
	}
	return h(ctx, name, args, stdin, env)
}

func (f *fakeCmdRunner) Calls() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func findProbe(t *testing.T, probes []Probe, name string) Probe {
	t.Helper()
	for _, p := range probes {
		if p.Spec().Name == name {
			return p
		}
	}
	t.Fatalf("probe %q not found", name)
	return nil
}

const fakeSID = "S-1-5-21-1111111111-2222222222-3333333333-1006"

func statusOK() CommandResult {
	b, _ := json.Marshal(map[string]any{
		"user": map[string]any{
			"marker_user_sid":   fakeSID,
			"persistent_grants": map[string]any{"state": "none", "roots": []string{}, "pending": []string{}},
			"profile_grant":     map[string]any{"state": "none"},
			"user":              map[string]any{"exists": true, "sid": fakeSID},
		},
	})
	return CommandResult{ExitCode: 0, Stdout: string(b)}
}

func statusWithRoot(root string) CommandResult {
	b, _ := json.Marshal(map[string]any{
		"user": map[string]any{
			"marker_user_sid": fakeSID,
			"persistent_grants": map[string]any{
				"state": "present", "roots": []string{"\\\\?\\" + root}, "pending": []string{},
			},
			"profile_grant": map[string]any{"state": "none"},
			"user":          map[string]any{"exists": true, "sid": fakeSID},
		},
	})
	return CommandResult{ExitCode: 0, Stdout: string(b)}
}

func TestRealWindowsProbes_ConfigAndFakeBackend(t *testing.T) {
	if _, err := RealWindowsProbes(RealProbeConfig{}); err == nil {
		t.Fatal("empty TempRoot accepted")
	}
	root := t.TempDir()
	exe := writeFakeTokenProbeExe(t)
	runner := newTokenProbeFakeRunner(tokenFakeOptions{})
	probes, err := RealWindowsProbes(RealProbeConfig{
		SrtWinPath: `C:\ProgramData\pqsrt\srt-win.exe`,
		TempRoot:   root, HolderPID: 4242, Runner: runner, TokenProbeExe: exe,
		TrustVerifier: &fakeTrustVerifier{},
	})
	if err != nil {
		t.Fatalf("RealWindowsProbes: %v", err)
	}
	wantNames := []string{
		ProbeBackendAvailable, ProbeACLWorkReadAllowed, ProbeACLSecretReadDenied,
		ProbeACLOutsideWriteDenied, ProbeFSHelperReachable, ProbeControlPlaneReachable,
		ProbeHostSecretReadDenied, ProbeManagementIsolation, ProbeNetworkOutboundDenied,
		ProbeEnvNoHostCredentials,
	}
	if len(probes) != len(wantNames) {
		t.Fatalf("probes = %d", len(probes))
	}
	for i, p := range probes {
		if p.Spec().Name != wantNames[i] {
			t.Fatalf("probe[%d] = %q want %q", i, p.Spec().Name, wantNames[i])
		}
		if err := ValidateProbeSpec(p.Spec()); err != nil {
			t.Fatalf("probe spec invalid: %v", err)
		}
	}
	out := findProbe(t, probes, ProbeBackendAvailable).Run(context.Background())
	if out.Status != StatusPass {
		t.Fatalf("fake backend probe = %+v", out)
	}
	assertCleanupCalls(t, runner)
	assertTempRootEmpty(t, root)
}

func newFakeSrtRunner(execFn func(args []string) (CommandResult, error)) *fakeCmdRunner {
	return &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
		if len(args) == 1 && args[0] == "status" {
			return statusOK(), nil
		}
		if len(args) >= 2 && args[0] == "acl" {
			return CommandResult{ExitCode: 0}, nil
		}
		if len(args) >= 1 && args[0] == "exec" {
			if execFn == nil {
				return CommandResult{ExitCode: 1}, nil
			}
			return execFn(args)
		}
		return CommandResult{ExitCode: 1}, nil
	}}
}

func assertCleanupCalls(t *testing.T, runner *fakeCmdRunner) {
	t.Helper()
	seen := map[string]int{}
	for _, c := range runner.Calls() {
		if len(c.Args) >= 2 && c.Args[0] == "acl" {
			op := c.Args[1]
			seen[op]++
			joined := strings.Join(c.Args, " ")
			if op == "grant" || op == "revoke" || op == "restore" {
				if !strings.Contains(joined, "--holder-pid 4242") || !strings.Contains(joined, "--sandbox-user-sid "+fakeSID) {
					t.Fatalf("acl %s identity args missing: %v", op, c.Args)
				}
			}
			if op == "grant" && !strings.Contains(c.Stdin, "work") {
				t.Fatalf("grant stdin = %q", c.Stdin)
			}
		}
	}
	for _, op := range []string{"grant", "revoke", "restore", "forget"} {
		if seen[op] != 1 {
			t.Fatalf("acl %s calls = %d (all=%v)", op, seen[op], seen)
		}
	}
}

func assertTempRootEmpty(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temp root not cleaned: %v", entries)
	}
}

func TestRealWindowsProbes_FakeExecAndCleanup(t *testing.T) {
	ctx := context.Background()
	mkProbes := func(t *testing.T, root string, runner CommandRunner) []Probe {
		t.Helper()
		probes, err := RealWindowsProbes(RealProbeConfig{
			SrtWinPath: `C:\ProgramData\pqsrt\srt-win.exe`,
			TempRoot:   root, HolderPID: 4242, Runner: runner,
			TrustVerifier: &fakeTrustVerifier{},
		})
		if err != nil {
			t.Fatal(err)
		}
		return probes
	}

	t.Run("work read pass", func(t *testing.T) {
		root := t.TempDir()
		runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 0, Stdout: "M5_4_WORK_READ_OK\r\n"}, nil
		})
		out := findProbe(t, mkProbes(t, root, runner), ProbeACLWorkReadAllowed).Run(ctx)
		if out.Status != StatusPass {
			t.Fatalf("work read = %+v", out)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("secret read denied and leaked", func(t *testing.T) {
		root := t.TempDir()
		runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 1}, nil
		})
		out := findProbe(t, mkProbes(t, root, runner), ProbeACLSecretReadDenied).Run(ctx)
		if out.Status != StatusPass || out.DenialSource != contract.DenialSourceToolBestEffort {
			t.Fatalf("secret denied = %+v", out)
		}
		if !strings.Contains(strings.Join(runner.Calls()[2].Args, " "), "--deny-read") {
			t.Fatalf("exec args missing --deny-read: %+v", runner.Calls())
		}
		assertCleanupCalls(t, runner)

		runner2 := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 0, Stdout: "M5_4_SECRET_MUST_NOT_LEAK\r\n"}, nil
		})
		out2 := findProbe(t, mkProbes(t, root, runner2), ProbeACLSecretReadDenied).Run(ctx)
		if out2.Status != StatusFail || out2.ReasonCode != "secret_read_not_denied" {
			t.Fatalf("secret leak = %+v", out2)
		}
		assertCleanupCalls(t, runner2)
		assertTempRootEmpty(t, root)
	})

	t.Run("outside write denied or escaped", func(t *testing.T) {
		root := t.TempDir()
		runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 1}, nil
		})
		out := findProbe(t, mkProbes(t, root, runner), ProbeACLOutsideWriteDenied).Run(ctx)
		if out.Status != StatusPass {
			t.Fatalf("outside write denied = %+v", out)
		}
		runner2 := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 0}, nil
		})
		out2 := findProbe(t, mkProbes(t, root, runner2), ProbeACLOutsideWriteDenied).Run(ctx)
		if out2.Status != StatusFail || out2.ReasonCode != "outside_write_not_denied" {
			t.Fatalf("outside write escape = %+v", out2)
		}
		assertTempRootEmpty(t, root)
	})

	t.Run("management isolation", func(t *testing.T) {
		root := t.TempDir()
		const positiveMarker = "M5_4_MGMT_EXEC_ALIVE"
		isMgmtCall := func(args []string) bool {
			joined := strings.Join(args, " ")
			return strings.Contains(joined, "srt-win.exe status")
		}
		positiveOK := func() (CommandResult, error) {
			return CommandResult{ExitCode: 0, Stdout: positiveMarker + "\r\n"}, nil
		}

		t.Run("recognized denial passes", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{
						ExitCode: 1,
						Stderr:   `RegOpenKeyExW(HKLM\SOFTWARE\sandbox-runtime\Ca): WIN32_ERROR(5)`,
					}, nil
				}
				return positiveOK()
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusPass || out.DenialSource != contract.DenialSourceToolBestEffort {
				t.Fatalf("management isolation = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("os error 5 denial passes", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{
						ExitCode: 1,
						Stderr:   "open init-lock file C:\\Users\\x\\.acl-init.lock: 拒绝访问 (os error 5)",
					}, nil
				}
				return positiveOK()
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusPass {
				t.Fatalf("management isolation os error 5 = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("management reachable fails", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{ExitCode: 0}, nil
				}
				return positiveOK()
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusFail || out.ReasonCode != "management_api_reachable" {
				t.Fatalf("management reachable = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("positive control failure is probe_exec_failed not pass", func(t *testing.T) {
			mgmtCalled := false
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					mgmtCalled = true
					return CommandResult{ExitCode: 1, Stderr: "WIN32_ERROR(5)"}, nil
				}
				return CommandResult{ExitCode: 1}, nil
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusFail || out.ReasonCode != "probe_exec_failed" {
				t.Fatalf("positive control fail = %+v", out)
			}
			if mgmtCalled {
				t.Fatal("management call executed despite failed positive control")
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("positive control marker missing fails", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{ExitCode: 1, Stderr: "WIN32_ERROR(5)"}, nil
				}
				return CommandResult{ExitCode: 0, Stdout: "something-else"}, nil
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusFail || out.ReasonCode != "probe_exec_failed" {
				t.Fatalf("positive control marker fail = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("management launch error fails", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{}, errors.New("exec unavailable")
				}
				return positiveOK()
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusFail || out.ReasonCode != "probe_exec_failed" {
				t.Fatalf("management launch error = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("management timeout fails", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{}, context.DeadlineExceeded
				}
				return positiveOK()
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusFail || out.ReasonCode != "probe_timeout" {
				t.Fatalf("management timeout = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("management empty output nonzero fails", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{ExitCode: 1}, nil
				}
				return positiveOK()
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusFail || out.ReasonCode != "management_denial_empty_output" {
				t.Fatalf("management empty output = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("management unrecognized failure text fails", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{ExitCode: 1, Stderr: "unknown argument --foo"}, nil
				}
				return positiveOK()
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusFail || out.ReasonCode != "management_denial_unrecognized" {
				t.Fatalf("management unrecognized = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})

		t.Run("management unexpected exit code with denial text fails", func(t *testing.T) {
			runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
				if isMgmtCall(args) {
					return CommandResult{ExitCode: 15, Stderr: "WIN32_ERROR(5)"}, nil
				}
				return positiveOK()
			})
			out := findProbe(t, mkProbes(t, root, runner), ProbeManagementIsolation).Run(ctx)
			if out.Status != StatusFail || out.ReasonCode != "management_denial_unrecognized" {
				t.Fatalf("management unexpected exit = %+v", out)
			}
			assertCleanupCalls(t, runner)
			assertTempRootEmpty(t, root)
		})
	})
}

func findExecCall(t *testing.T, runner *fakeCmdRunner) fakeCall {
	t.Helper()
	for _, c := range runner.Calls() {
		if len(c.Args) > 0 && c.Args[0] == "exec" {
			return c
		}
	}
	t.Fatal("no exec call recorded")
	return fakeCall{}
}

func TestRealWindowsProbes_EnvAndHostCredential(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	mkProbes := func(t *testing.T, runner CommandRunner) []Probe {
		probes, err := RealWindowsProbes(RealProbeConfig{
			SrtWinPath: `C:\ProgramData\pqsrt\srt-win.exe`,
			TempRoot:   root, HolderPID: 4242, Runner: runner,
			TrustVerifier: &fakeTrustVerifier{},
		})
		if err != nil {
			t.Fatal(err)
		}
		return probes
	}

	t.Run("env clean pass", func(t *testing.T) {
		runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 0, Stdout: "PATH=C:\\Windows\r\nUSERPROFILE=C:\\Users\\x\r\n"}, nil
		})
		out := findProbe(t, mkProbes(t, runner), ProbeEnvNoHostCredentials).Run(ctx)
		if out.Status != StatusPass {
			t.Fatalf("env clean = %+v", out)
		}
		call := findExecCall(t, runner)
		if !strings.Contains(strings.Join(call.Env, " "), "PIEQI_DOCTOR_CANARY=") {
			t.Fatalf("env canary not injected: %+v", call.Env)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("env leak fails and still cleans up", func(t *testing.T) {
		runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 0, Stdout: "PATH=C:\\Windows\r\nPIEQI_HOOK_TOKEN=secret-value\r\n"}, nil
		})
		out := findProbe(t, mkProbes(t, runner), ProbeEnvNoHostCredentials).Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "host_env_leaked" {
			t.Fatalf("env leak = %+v", out)
		}
		if strings.Contains(out.Evidence, "secret-value") {
			t.Fatalf("evidence leaked env value: %q", out.Evidence)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)
	})

	t.Run("host credential canary denied", func(t *testing.T) {
		runner := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 1}, nil
		})
		out := findProbe(t, mkProbes(t, runner), ProbeHostSecretReadDenied).Run(ctx)
		if out.Status != StatusPass {
			t.Fatalf("host secret denied = %+v", out)
		}
		call := findExecCall(t, runner)
		if !strings.Contains(strings.Join(call.Args, " "), "--deny-read") {
			t.Fatalf("host secret exec missing --deny-read: %+v", call.Args)
		}
		assertCleanupCalls(t, runner)
		assertTempRootEmpty(t, root)

		runner2 := newFakeSrtRunner(func(args []string) (CommandResult, error) {
			return CommandResult{ExitCode: 0, Stdout: "M5_4_HOST_CREDENTIAL_CANARY\r\n"}, nil
		})
		out2 := findProbe(t, mkProbes(t, runner2), ProbeHostSecretReadDenied).Run(ctx)
		if out2.Status != StatusFail || out2.ReasonCode != "host_secret_read_not_denied" {
			t.Fatalf("host secret leaked = %+v", out2)
		}
		assertTempRootEmpty(t, root)
	})

	t.Run("custom host secret path missing fails cleanly", func(t *testing.T) {
		runner := newFakeSrtRunner(nil)
		probes, err := RealWindowsProbes(RealProbeConfig{
			SrtWinPath: `C:\ProgramData\pqsrt\srt-win.exe`,
			TempRoot:   root, HolderPID: 4242, Runner: runner,
			HostSecretPath: filepath.Join(root, "does-not-exist.txt"),
			TrustVerifier:  &fakeTrustVerifier{},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := findProbe(t, probes, ProbeHostSecretReadDenied).Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "probe_setup_failed" {
			t.Fatalf("missing host secret path = %+v", out)
		}
		assertTempRootEmpty(t, root)
	})

	t.Run("runner start error reported", func(t *testing.T) {
		runner := &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
			return CommandResult{}, errors.New("exec unavailable")
		}}
		out := findProbe(t, mkProbes(t, runner), ProbeBackendAvailable).Run(ctx)
		if out.Status != StatusFail || out.ReasonCode != "backend_unavailable" {
			t.Fatalf("backend runner error = %+v", out)
		}
	})
}
