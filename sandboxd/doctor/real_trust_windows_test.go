//go:build windows

package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

func TestRealWindowsProbes_UntrustedSrtWinFailsBeforeExec(t *testing.T) {
	root := t.TempDir()
	// A real file that will fail production trust verification (wrong hash and
	// user-owned temp ACL); if somehow trusted, the fake runner still returns
	// exit 1, but the assertion below requires zero runner calls.
	exe := filepath.Join(root, "srt-win.exe")
	if err := os.WriteFile(exe, []byte("untrusted-srt-win"), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &fakeCmdRunner{handler: func(context.Context, string, []string, string, []string) (CommandResult, error) {
		return CommandResult{ExitCode: 0, Stdout: "{}"}, nil
	}}
	probes, err := RealWindowsProbes(RealProbeConfig{
		SrtWinPath: exe,
		TempRoot:   root,
		HolderPID:  4242,
		Runner:     runner,
		// TrustVerifier nil => production default verification.
	})
	if err != nil {
		t.Fatalf("RealWindowsProbes: %v", err)
	}
	out := findProbe(t, probes, ProbeBackendAvailable).Run(context.Background())
	if out.Status != StatusFail {
		t.Fatalf("untrusted srt-win probe passed: %+v", out)
	}
	if len(runner.Calls()) != 0 {
		t.Fatalf("untrusted srt-win was executed: calls=%+v", runner.Calls())
	}
	if strings.Contains(out.Evidence, exe) || strings.Contains(out.Evidence, root) {
		t.Fatalf("probe evidence leaked path: %q", out.Evidence)
	}
}

func TestRealWindowsProbes_InjectedTrustFailureSkipsExec(t *testing.T) {
	root := t.TempDir()
	verifier := &fakeTrustVerifier{err: &trust.TrustError{Code: trust.CodeHashMismatch, Reason: "injected"}}
	runner := &fakeCmdRunner{handler: func(context.Context, string, []string, string, []string) (CommandResult, error) {
		return CommandResult{ExitCode: 0, Stdout: "{}"}, nil
	}}
	probes := mkRealProbes(t, RealProbeConfig{
		TempRoot:      root,
		Runner:        runner,
		TrustVerifier: verifier,
	})
	out := findProbe(t, probes, ProbeBackendAvailable).Run(context.Background())
	if out.Status != StatusFail {
		t.Fatalf("trust failure must fail probe: %+v", out)
	}
	if len(runner.Calls()) != 0 {
		t.Fatalf("srt-win executed despite trust failure: calls=%+v", runner.Calls())
	}
	if verifier.Calls() == 0 {
		t.Fatal("trust verifier was not called")
	}
	if !strings.Contains(out.Evidence, trust.CodeHashMismatch) {
		t.Fatalf("evidence missing trust code: %q", out.Evidence)
	}
}

func TestRealWindowsProbes_TrustFailureOnCleanupAlsoFailsClosed(t *testing.T) {
	// Directly exercise realState.run: verifier failure returns an error with
	// no path plaintext and never calls the runner.
	root := t.TempDir()
	verifier := &fakeTrustVerifier{err: errors.New("boom C:\\Users\\secret\\srt-win.exe")}
	runner := &fakeCmdRunner{}
	st := &realState{
		cfg:    RealProbeConfig{SrtWinPath: filepath.Join(root, "srt-win.exe")},
		runner: runner,
		verify: verifier,
	}
	_, err := st.run(context.Background(), []string{"status"}, "", nil)
	if err == nil {
		t.Fatal("expected trust failure")
	}
	if len(runner.Calls()) != 0 {
		t.Fatalf("runner called despite trust failure: %+v", runner.Calls())
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), root) {
		t.Fatalf("error leaked path: %q", err.Error())
	}
}
