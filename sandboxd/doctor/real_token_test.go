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
)

func defaultSandboxTokenFacts() tokenProbeOutput {
	return tokenProbeOutput{
		UserSID:        fakeSID,
		Restricted:     true,
		RestrictedSIDs: []string{"S-1-0-1234567890-1", fakeSID, everyoneSID, restrictedSID},
		IntegrityRID:   mediumIntegrityRID,
		Elevated:       false,
		ElevationType:  1,
		InJob:          true,
		WriteOK:        true,
		WritePath:      `C:\probe\work\sandbox-token-probe-write.txt`,
	}
}

func defaultHostTokenFacts() tokenProbeOutput {
	return tokenProbeOutput{
		UserSID:       "S-1-5-21-1111111111-2222222222-3333333333-1001",
		Restricted:    false,
		IntegrityRID:  mediumIntegrityRID,
		Elevated:      false,
		ElevationType: 3,
		InJob:         true,
		WriteOK:       true,
		WritePath:     `C:\probe\host\sandbox-token-probe-write.txt`,
	}
}

func fakeTokenProbeJSON(facts tokenProbeOutput) string {
	b, _ := json.Marshal(facts)
	return string(b)
}

type tokenFakeOptions struct {
	hostFacts              *tokenProbeOutput
	hostStdout             string
	hostExit               int
	hostError              bool
	sandboxFacts           *tokenProbeOutput
	sandboxStdout          string
	sandboxExit            int
	sandboxError           bool
	skipMarker             bool
	wrongMarker            bool
	grantNotRecorded       bool
	statusRootStillPresent bool
	cleanupForgetExit      int
}

func newTokenProbeFakeRunner(opts tokenFakeOptions) *fakeCmdRunner {
	const srtWin = `C:\ProgramData\pqsrt\srt-win.exe`
	var mu sync.Mutex
	grantedRoot := ""
	return &fakeCmdRunner{handler: func(ctx context.Context, name string, args []string, stdin string, env []string) (CommandResult, error) {
		if name != srtWin {
			if opts.hostError {
				return CommandResult{}, errors.New("host probe unavailable")
			}
			if opts.hostExit != 0 {
				return CommandResult{ExitCode: opts.hostExit}, nil
			}
			out := opts.hostStdout
			if out == "" {
				facts := defaultHostTokenFacts()
				if opts.hostFacts != nil {
					facts = *opts.hostFacts
				}
				out = fakeTokenProbeJSON(facts)
			}
			return CommandResult{ExitCode: 0, Stdout: out}, nil
		}
		if len(args) == 1 && args[0] == "status" {
			mu.Lock()
			root := grantedRoot
			mu.Unlock()
			if root != "" && !opts.grantNotRecorded {
				return statusWithRoot(root), nil
			}
			return statusOK(), nil
		}
		if len(args) >= 2 && args[0] == "acl" {
			switch args[1] {
			case "grant":
				var payload struct {
					Read  []string `json:"read"`
					Write []string `json:"write"`
				}
				if err := json.Unmarshal([]byte(stdin), &payload); err == nil && len(payload.Write) > 0 {
					mu.Lock()
					grantedRoot = payload.Write[0]
					mu.Unlock()
				}
				return CommandResult{ExitCode: 0}, nil
			case "forget":
				if opts.cleanupForgetExit != 0 {
					return CommandResult{ExitCode: opts.cleanupForgetExit}, nil
				}
				if !opts.statusRootStillPresent {
					mu.Lock()
					grantedRoot = ""
					mu.Unlock()
				}
				return CommandResult{ExitCode: 0}, nil
			default:
				return CommandResult{ExitCode: 0}, nil
			}
		}
		if len(args) >= 1 && args[0] == "exec" {
			if opts.sandboxError {
				return CommandResult{}, errors.New("exec unavailable")
			}
			if opts.sandboxExit != 0 {
				return CommandResult{ExitCode: opts.sandboxExit}, nil
			}
			work := flagValue(args, "--write-root")
			if !opts.skipMarker && work != "" {
				content := tokenProbeMarkerContent
				if opts.wrongMarker {
					content = "WRONG_MARKER"
				}
				_ = os.WriteFile(filepath.Join(work, tokenProbeMarkerFile), []byte(content), 0o600)
			}
			out := opts.sandboxStdout
			if out == "" {
				facts := defaultSandboxTokenFacts()
				if opts.sandboxFacts != nil {
					facts = *opts.sandboxFacts
				}
				out = fakeTokenProbeJSON(facts)
			}
			return CommandResult{ExitCode: 0, Stdout: out}, nil
		}
		return CommandResult{ExitCode: 1}, nil
	}}
}

func writeFakeTokenProbeExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "pieqi-token-probe.exe")
	if err := os.WriteFile(exe, []byte("fake-token-probe"), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestDoctorBackend_TokenAssertionsPass(t *testing.T) {
	requireWindowsTest(t)
	root := t.TempDir()
	exe := writeFakeTokenProbeExe(t)
	runner := newTokenProbeFakeRunner(tokenFakeOptions{})
	probes := mkRealProbes(t, RealProbeConfig{
		TempRoot: root, HolderPID: 4242, Runner: runner, TokenProbeExe: exe,
	})
	out := findProbe(t, probes, ProbeBackendAvailable).Run(context.Background())
	if out.Status != StatusPass {
		t.Fatalf("backend outcome = %+v", out)
	}
	assertCleanupCalls(t, runner)
	assertTempRootEmpty(t, root)

	calls := runner.Calls()
	var sawStatus, sawHostProbe, sawGrant, sawStatusAfterGrant, sawExec, sawForget, sawPostStatus bool
	statusCount := 0
	for _, c := range calls {
		joined := strings.Join(c.Args, " ")
		if c.Name == `C:\ProgramData\pqsrt\srt-win.exe` && len(c.Args) == 1 && c.Args[0] == "status" {
			statusCount++
			sawStatus = true
			if statusCount == 2 {
				sawStatusAfterGrant = true
			}
			if statusCount >= 3 {
				sawPostStatus = true
			}
		}
		if c.Name == exe && len(c.Args) > 0 && c.Args[0] == tokenProbeArg {
			sawHostProbe = true
		}
		if c.Name == `C:\ProgramData\pqsrt\srt-win.exe` && len(c.Args) >= 2 && c.Args[0] == "acl" {
			if c.Args[1] == "grant" {
				sawGrant = true
				if !strings.Contains(joined, "--holder-pid 4242") || !strings.Contains(joined, "--sandbox-user-sid "+fakeSID) {
					t.Fatalf("grant args = %v", c.Args)
				}
				var payload struct {
					Read  []string `json:"read"`
					Write []string `json:"write"`
				}
				if err := json.Unmarshal([]byte(c.Stdin), &payload); err != nil {
					t.Fatalf("grant stdin json: %v (%q)", err, c.Stdin)
				}
				if len(payload.Read) != 1 || len(payload.Write) != 1 || payload.Read[0] != payload.Write[0] {
					t.Fatalf("grant payload = %+v", payload)
				}
				if !strings.HasSuffix(strings.ToLower(payload.Write[0]), string(os.PathSeparator)+"work") {
					t.Fatalf("grant write root = %q want dirs.work", payload.Write[0])
				}
				if strings.Contains(strings.ToLower(c.Stdin), "stage") {
					t.Fatalf("grant stdin must not include stage dir: %s", c.Stdin)
				}
			}
			if c.Args[1] == "forget" {
				sawForget = true
				if strings.Contains(strings.ToLower(joined), "stage") {
					t.Fatalf("forget must only target work root: %v", c.Args)
				}
			}
		}
		if c.Name == `C:\ProgramData\pqsrt\srt-win.exe` && len(c.Args) >= 1 && c.Args[0] == "exec" {
			if strings.Contains(joined, tokenProbeArg) && strings.Contains(joined, "--held-by 4242") && strings.Contains(joined, "--write-root ") {
				sawExec = true
				work := flagValue(c.Args, "--write-root")
				staged := ""
				for i, a := range c.Args {
					if a == "--" && i+1 < len(c.Args) {
						staged = c.Args[i+1]
						break
					}
				}
				if staged == "" {
					t.Fatalf("exec args missing staged token probe: %v", c.Args)
				}
				if strings.HasPrefix(strings.ToLower(staged), strings.ToLower(work)+string(os.PathSeparator)) {
					t.Fatalf("staged token probe %q must not live under writable work root %q", staged, work)
				}
				if !strings.Contains(strings.ToLower(staged), string(os.PathSeparator)+"stage"+string(os.PathSeparator)) {
					t.Fatalf("staged token probe %q is not under host-only stage dir", staged)
				}
			}
		}
	}
	if !sawStatus || !sawHostProbe || !sawGrant || !sawStatusAfterGrant || !sawExec || !sawForget || !sawPostStatus {
		t.Fatalf("missing expected calls: status=%v host=%v grant=%v statusAfterGrant=%v exec=%v forget=%v postStatus=%v calls=%+v",
			sawStatus, sawHostProbe, sawGrant, sawStatusAfterGrant, sawExec, sawForget, sawPostStatus, calls)
	}
}

func TestDoctorBackend_TamperedStagedProbeRejectedBeforeExec(t *testing.T) {
	requireWindowsTest(t)
	root := t.TempDir()
	exe := writeFakeTokenProbeExe(t)
	runner := newTokenProbeFakeRunner(tokenFakeOptions{})
	tampered := false
	probes := mkRealProbes(t, RealProbeConfig{
		TempRoot: root, HolderPID: 4242, Runner: runner, TokenProbeExe: exe,
		afterStageCopy: func(staged string) {
			tampered = true
			_ = os.WriteFile(staged, []byte("tampered-token-probe"), 0o700)
		},
	})
	out := findProbe(t, probes, ProbeBackendAvailable).Run(context.Background())
	if !tampered {
		t.Fatal("afterStageCopy hook was not invoked")
	}
	if out.Status != StatusFail || out.ReasonCode != "token_probe_stage_hash_mismatch" {
		t.Fatalf("tampered staged probe outcome = %+v", out)
	}
	for _, c := range runner.Calls() {
		if c.Name == `C:\ProgramData\pqsrt\srt-win.exe` && len(c.Args) > 0 && c.Args[0] == "exec" {
			t.Fatalf("exec must not run after staged hash mismatch: %v", c.Args)
		}
	}
	assertCleanupCalls(t, runner)
	assertTempRootEmpty(t, root)
}

func TestDoctorBackend_TokenAssertionFailures(t *testing.T) {
	requireWindowsTest(t)
	mutate := func(fn func(*tokenProbeOutput)) *tokenProbeOutput {
		f := defaultSandboxTokenFacts()
		fn(&f)
		return &f
	}
	cases := []struct {
		name      string
		cfgSID    string
		tokenExe  string
		opts      tokenFakeOptions
		wantCode  string
		wantClean bool
	}{
		{
			name:     "token user sid mismatch",
			opts:     tokenFakeOptions{sandboxFacts: mutate(func(f *tokenProbeOutput) { f.UserSID = "S-1-5-21-1-2-3-9999" })},
			wantCode: "token_user_sid_mismatch", wantClean: true,
		},
		{
			name:     "not restricted",
			opts:     tokenFakeOptions{sandboxFacts: mutate(func(f *tokenProbeOutput) { f.Restricted = false })},
			wantCode: "token_not_restricted", wantClean: true,
		},
		{
			name:     "integrity not medium",
			opts:     tokenFakeOptions{sandboxFacts: mutate(func(f *tokenProbeOutput) { f.IntegrityRID = 0x1000 })},
			wantCode: "token_integrity_not_medium", wantClean: true,
		},
		{
			name:     "elevated",
			opts:     tokenFakeOptions{sandboxFacts: mutate(func(f *tokenProbeOutput) { f.Elevated = true })},
			wantCode: "token_elevated", wantClean: true,
		},
		{
			name:     "not in job",
			opts:     tokenFakeOptions{sandboxFacts: mutate(func(f *tokenProbeOutput) { f.InJob = false })},
			wantCode: "token_not_in_job", wantClean: true,
		},
		{
			name:     "write root capability false",
			opts:     tokenFakeOptions{sandboxFacts: mutate(func(f *tokenProbeOutput) { f.WriteOK = false })},
			wantCode: "write_root_capability_failed", wantClean: true,
		},
		{
			name: "write root capability sid missing",
			opts: tokenFakeOptions{sandboxFacts: mutate(func(f *tokenProbeOutput) {
				f.RestrictedSIDs = []string{fakeSID, everyoneSID, restrictedSID}
			})},
			wantCode: "write_root_capability_missing", wantClean: true,
		},
		{
			name:     "write root marker missing",
			opts:     tokenFakeOptions{skipMarker: true},
			wantCode: "write_root_marker_mismatch", wantClean: true,
		},
		{
			name:     "write root marker mismatch",
			opts:     tokenFakeOptions{wrongMarker: true},
			wantCode: "write_root_marker_mismatch", wantClean: true,
		},
		{
			name:     "sandbox token output invalid json",
			opts:     tokenFakeOptions{sandboxStdout: "not-json"},
			wantCode: "token_facts_invalid", wantClean: true,
		},
		{
			name:     "sandbox probe exit nonzero",
			opts:     tokenFakeOptions{sandboxExit: 3},
			wantCode: "token_probe_failed", wantClean: true,
		},
		{
			name:     "sandbox exec error",
			opts:     tokenFakeOptions{sandboxError: true},
			wantCode: "probe_exec_failed", wantClean: true,
		},
		{
			name:     "token probe exe missing config",
			tokenExe: "__empty__",
			wantCode: "token_probe_unavailable", wantClean: true,
		},
		{
			name:     "token probe exe stage failure",
			tokenExe: filepath.Join(t.TempDir(), "does-not-exist.exe"),
			wantCode: "token_probe_stage_failed", wantClean: true,
		},
		{
			name:     "status sid mismatch",
			cfgSID:   "S-1-5-21-1-2-3-9999",
			wantCode: "status_sid_mismatch", wantClean: true,
		},
		{
			name:     "holder grant not recorded",
			opts:     tokenFakeOptions{grantNotRecorded: true},
			wantCode: "holder_grant_not_recorded", wantClean: true,
		},
		{
			name: "token user sid mismatch host control",
			opts: tokenFakeOptions{hostFacts: func() *tokenProbeOutput {
				f := defaultHostTokenFacts()
				f.UserSID = fakeSID
				return &f
			}()},
			wantCode: "host_negative_control_failed", wantClean: true,
		},
		{
			name: "host restricted control",
			opts: tokenFakeOptions{hostFacts: func() *tokenProbeOutput {
				f := defaultHostTokenFacts()
				f.Restricted = true
				return &f
			}()},
			wantCode: "host_negative_control_failed", wantClean: true,
		},
		{
			name:     "host probe error",
			opts:     tokenFakeOptions{hostError: true},
			wantCode: "host_negative_control_failed", wantClean: true,
		},
		{
			name:     "host probe invalid json",
			opts:     tokenFakeOptions{hostStdout: "not-json"},
			wantCode: "host_negative_control_failed", wantClean: true,
		},
		{
			name:     "cleanup forget failure",
			opts:     tokenFakeOptions{cleanupForgetExit: 1},
			wantCode: "probe_cleanup_failed", wantClean: true,
		},
		{
			name:     "cleanup status root still present",
			opts:     tokenFakeOptions{statusRootStillPresent: true},
			wantCode: "probe_cleanup_failed", wantClean: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			exe := tc.tokenExe
			if exe == "" {
				exe = writeFakeTokenProbeExe(t)
			} else if exe == "__empty__" {
				exe = ""
			}
			runner := newTokenProbeFakeRunner(tc.opts)
			var probes []Probe
			var err error
			if tc.tokenExe == "__empty__" {
				probes, err = RealWindowsProbes(RealProbeConfig{
					TempRoot: root, HolderPID: 4242, Runner: runner, SandboxSID: tc.cfgSID,
					TrustVerifier: &fakeTrustVerifier{},
				})
				if err != nil {
					t.Fatalf("RealWindowsProbes: %v", err)
				}
			} else {
				probes = mkRealProbes(t, RealProbeConfig{
					TempRoot: root, HolderPID: 4242, Runner: runner, TokenProbeExe: exe, SandboxSID: tc.cfgSID,
				})
			}
			out := findProbe(t, probes, ProbeBackendAvailable).Run(context.Background())
			if out.Status != StatusFail || out.ReasonCode != tc.wantCode {
				t.Fatalf("outcome = %+v, want fail %s", out, tc.wantCode)
			}
			if tc.wantClean {
				assertTempRootEmpty(t, root)
			}
			for _, c := range runner.Calls() {
				if strings.Contains(out.Evidence, c.Stdin) && strings.TrimSpace(c.Stdin) != "" {
					t.Fatalf("evidence leaked stdin/secrets: %q", out.Evidence)
				}
			}
		})
	}
}
