//go:build windows

package doctor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRealWindowsProbes_Gated is an explicit, opt-in real srt-win probe.
// It is never run by the default suite; set PIEQI_M5_4_RUN_REAL_PROBE=1.
// Real operations are restricted to <worktree>/.tmp-m5-4 (or
// PIEQI_M5_4_TEMP_ROOT), use this process PID as holder and clean up all
// grants before removing the temp root.
func TestRealWindowsProbes_Gated(t *testing.T) {
	if os.Getenv("PIEQI_M5_4_RUN_REAL_PROBE") != "1" {
		t.Skip("set PIEQI_M5_4_RUN_REAL_PROBE=1 to run real srt-win probes")
	}
	root := strings.TrimSpace(os.Getenv("PIEQI_M5_4_TEMP_ROOT"))
	if root == "" {
		root = filepath.Join("..", "..", ".tmp-m5-4")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(abs) != ".tmp-m5-4" {
		t.Fatalf("real probe temp root must be named .tmp-m5-4, got %s", abs)
	}
	if _, err := os.Stat(abs); err == nil {
		t.Fatalf("refusing pre-existing temp root %s (remove it first)", abs)
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		t.Fatalf("create temp root: %v", err)
	}
	defer func() {
		if err := os.RemoveAll(abs); err != nil {
			t.Errorf("remove temp root: %v", err)
		} else {
			t.Logf("cleaned temp root %s", abs)
		}
	}()
	t.Logf("real probe temp root: %s holder_pid=%d", abs, os.Getpid())

	srtWin := `C:\ProgramData\pqsrt\srt-win.exe`
	if _, err := os.Stat(srtWin); err != nil {
		t.Skipf("srt-win not present at %s: %v", srtWin, err)
	}
	runner := ExecCommandRunner{}
	probes, err := RealWindowsProbes(RealProbeConfig{
		SrtWinPath: srtWin, TempRoot: abs, HolderPID: os.Getpid(), Runner: runner,
	})
	if err != nil {
		t.Fatalf("RealWindowsProbes: %v", err)
	}
	reg := NewRegistry()
	required := make([]string, 0, len(probes))
	for _, p := range probes {
		if err := reg.Register(p); err != nil {
			t.Fatalf("register %s: %v", p.Spec().Name, err)
		}
		if p.Spec().Required {
			required = append(required, p.Spec().Name)
		}
	}
	audit := NewMemoryAuditSink()
	d, err := New(Config{
		Registry: reg, RequiredChecks: required, AuditSink: audit,
		Backend: "srt-win", BackendVersion: "0.0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	rep, err := d.EnsureFreshForStartup(ctx)
	if err != nil {
		t.Fatalf("EnsureFreshForStartup: %v", err)
	}
	repJSON, _ := json.MarshalIndent(rep, "", "  ")
	t.Logf("doctor report: %s", repJSON)
	if rep.Health != HealthHealthy {
		t.Fatalf("real probe report unhealthy: %s", repJSON)
	}

	// Post-run cleanup verification (read-only host status).
	stRes, err := runner.Run(context.Background(), srtWin, []string{"status"}, "", nil)
	if err != nil || stRes.ExitCode != 0 {
		t.Fatalf("post-run srt-win status failed: exit=%d err=%v", stRes.ExitCode, err)
	}
	var st srtStatus
	if err := json.Unmarshal([]byte(stRes.Stdout), &st); err != nil {
		t.Fatalf("parse post-run status: %v", err)
	}
	if st.User.PersistentGrants.State != "none" || st.User.ProfileGrant.State != "none" {
		t.Fatalf("post-run srt-win state not clean: persistent=%q profile=%q",
			st.User.PersistentGrants.State, st.User.ProfileGrant.State)
	}
	t.Logf("post-run status: persistent_grants=%s profile_grant=%s",
		st.User.PersistentGrants.State, st.User.ProfileGrant.State)
	entries, err := os.ReadDir(abs)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("probe temp dirs left over: %v", entries)
	}
	t.Logf("probe subdirs cleaned inside %s", abs)
}
