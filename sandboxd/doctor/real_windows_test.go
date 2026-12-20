//go:build windows

package doctor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/controlpipe"
)

// TestRealWindowsProbes_Gated is an explicit, opt-in real srt-win probe.
// It is never run by the default suite; set PIEQI_M5_4_RUN_REAL_PROBE=1.
// Real operations are restricted to <worktree>/.tmp-m5-4-real (or
// PIEQI_M5_4_TEMP_ROOT), use this process PID as holder and clean up all
// grants before removing the temp root.
func TestRealWindowsProbes_Gated(t *testing.T) {
	if os.Getenv("PIEQI_M5_4_RUN_REAL_PROBE") != "1" {
		t.Skip("set PIEQI_M5_4_RUN_REAL_PROBE=1 to run real srt-win probes")
	}
	tokenProbeExe := strings.TrimSpace(os.Getenv("PIEQI_M5_4_TOKEN_PROBE_EXE"))
	if tokenProbeExe == "" {
		t.Fatal("PIEQI_M5_4_TOKEN_PROBE_EXE must point at a pieqi executable supporting sandbox-token-probe")
	}
	root := strings.TrimSpace(os.Getenv("PIEQI_M5_4_TEMP_ROOT"))
	if root == "" {
		root = filepath.Join("..", "..", ".tmp-m5-4-real")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(abs) != ".tmp-m5-4-real" {
		t.Fatalf("real probe temp root must be named .tmp-m5-4-real, got %s", abs)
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
	preRes, err := runner.Run(context.Background(), srtWin, []string{"status"}, "", nil)
	if err != nil || preRes.ExitCode != 0 {
		t.Fatalf("pre-run srt-win status failed: exit=%d err=%v", preRes.ExitCode, err)
	}
	var preStatus srtStatus
	if err := json.Unmarshal([]byte(preRes.Stdout), &preStatus); err != nil {
		t.Fatalf("parse pre-run status: %v", err)
	}
	sid := strings.TrimSpace(preStatus.User.MarkerUserSID)
	if sid == "" {
		sid = strings.TrimSpace(preStatus.User.User.SID)
	}
	if sid == "" {
		t.Fatal("srt-win sandbox SID missing")
	}

	// Temporary in-process controlpipe server (unique pipe name, no service
	// install, never port 3000) so controlplane.reachable exercises the real
	// current-user dial path.
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	pipeName := `\\.\pipe\pieqi-sandboxd-m54-` + hex.EncodeToString(nonce[:])
	ctrlSrv, err := controlpipe.NewServer(controlpipe.Config{
		PipeName: pipeName,
		Security: controlpipe.SecurityConfig{SandboxSIDs: []string{sid}},
		ServerProfile: contract.ServerProfile{
			Versions: contract.VersionRange{Min: 1, Max: 2},
			Features: []contract.FeatureFlag{contract.FeatureLoopbackNamedPipe},
			Backend:  "doctor-real-probe",
		},
		MaxConnections:   4,
		MaxFrameBytes:    64 * 1024,
		HandshakeTimeout: 2 * time.Second,
		ReadTimeout:      2 * time.Second,
		WriteTimeout:     time.Second,
		MaxRequestIDs:    64,
	})
	if err != nil {
		t.Fatalf("controlpipe NewServer: %v", err)
	}
	if err := ctrlSrv.Start(); err != nil {
		t.Fatalf("controlpipe Start: %v", err)
	}
	ctrlStopped := false
	stopCtrl := func() {
		if ctrlStopped {
			return
		}
		ctrlStopped = true
		if err := ctrlSrv.Stop(); err != nil {
			t.Errorf("controlpipe Stop: %v", err)
		}
	}
	defer stopCtrl()

	// Local fs-helper protocol handshake harness: the test binary re-executes
	// itself as a child speaking the framed fs-helper handshake response.
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	probes, err := RealWindowsProbes(RealProbeConfig{
		SrtWinPath: srtWin, TempRoot: abs, HolderPID: os.Getpid(), Runner: runner,
		FSHelperExe:          selfExe,
		FSHelperArgs:         fsHelperHelperArgs("doctor-fs-helper-handshake"),
		TokenProbeExe:        tokenProbeExe,
		ControlPlanePipeName: pipeName,
		ControlPlaneTimeout:  time.Second,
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
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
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
