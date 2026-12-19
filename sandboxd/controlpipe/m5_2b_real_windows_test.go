//go:build windows

package controlpipe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// TestRealWindowsControlPipeSandboxDenied_Gated is an explicit, opt-in real
// srt-win probe for M5-2b: a real sandbox process (cys\srt-sandbox) must be
// denied connecting to the control pipe by the pipe DACL, while the current
// user can connect and complete the hello handshake.
//
// Never run by the default suite; set PIEQI_M5_2B_RUN_REAL_PROBE=1.
// Real operations are restricted to <worktree>/.tmp-m5-fixes (or
// PIEQI_M5_2B_TEMP_ROOT, which must be named .tmp-m5-fixes); this process PID
// is the holder for grant -> exec -> revoke/restore/forget.
func TestRealWindowsControlPipeSandboxDenied_Gated(t *testing.T) {
	if os.Getenv("PIEQI_M5_2B_RUN_REAL_PROBE") != "1" {
		t.Skip("set PIEQI_M5_2B_RUN_REAL_PROBE=1 to run the real srt-win control-pipe probe")
	}
	root := strings.TrimSpace(os.Getenv("PIEQI_M5_2B_TEMP_ROOT"))
	if root == "" {
		root = filepath.Join("..", "..", ".tmp-m5-fixes")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(abs) != ".tmp-m5-fixes" {
		t.Fatalf("real probe temp root must be named .tmp-m5-fixes, got %s", abs)
	}
	if filepath.VolumeName(abs)+string(filepath.Separator) == abs {
		t.Fatalf("temp root must not be a drive root: %s", abs)
	}
	if _, err := os.Stat(abs); err == nil {
		t.Fatalf("refusing pre-existing temp root %s (remove it first)", abs)
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}

	srtWin := `C:\ProgramData\pqsrt\srt-win.exe`
	if _, err := os.Stat(srtWin); err != nil {
		t.Skipf("srt-win not present at %s: %v", srtWin, err)
	}

	statusRes, err := runProbeCmd(srtWin, []string{"status"}, "", "", 20*time.Second)
	if err != nil {
		t.Fatalf("host srt-win status: %v", err)
	}
	if statusRes.ExitCode != 0 {
		t.Fatalf("host srt-win status exit=%d output=%q", statusRes.ExitCode, probeSummary(statusRes.Output))
	}
	var st realSrtStatus
	if err := json.Unmarshal([]byte(statusRes.Output), &st); err != nil {
		t.Fatalf("parse host srt-win status: %v", err)
	}
	if !st.User.User.Exists {
		t.Fatal("srt-win sandbox user does not exist")
	}
	if !st.WFP.AllowLoopback {
		t.Fatal("wfp.allow_loopback is not true; sandbox exec would be inconclusive")
	}
	if st.User.PersistentGrants.State != "none" || st.User.ProfileGrant.State != "none" {
		t.Fatalf("pre-existing srt-win grant state not clean: persistent=%q profile=%q",
			st.User.PersistentGrants.State, st.User.ProfileGrant.State)
	}
	sid := strings.TrimSpace(st.User.MarkerUserSID)
	if sid == "" {
		sid = strings.TrimSpace(st.User.User.SID)
	}
	if sid == "" {
		t.Fatal("srt-win status missing sandbox user SID")
	}
	if err := ValidateSIDString(sid); err != nil {
		t.Fatalf("sandbox SID %q invalid: %v", sid, err)
	}
	holderPID := os.Getpid()
	t.Logf("real probe: temp_root=%s holder_pid=%d sandbox_sid=%s", abs, holderPID, sid)

	if err := os.MkdirAll(abs, 0o700); err != nil {
		t.Fatalf("create temp root: %v", err)
	}
	work := filepath.Join(abs, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatalf("create work dir: %v", err)
	}

	var srv *Server
	granted := false
	defer func() {
		if srv != nil {
			if err := srv.Stop(); err != nil {
				t.Errorf("server Stop: %v", err)
			}
		}
		if granted {
			cleanupRealGrant(t, srtWin, holderPID, sid, work)
		}
		// Post-run cleanup verification (read-only host status).
		postRes, err := runProbeCmd(srtWin, []string{"status"}, "", "", 20*time.Second)
		if err != nil {
			t.Errorf("post-run srt-win status: %v", err)
		} else if postRes.ExitCode != 0 {
			t.Errorf("post-run srt-win status exit=%d output=%q", postRes.ExitCode, probeSummary(postRes.Output))
		} else {
			var post realSrtStatus
			if err := json.Unmarshal([]byte(postRes.Output), &post); err != nil {
				t.Errorf("parse post-run srt-win status: %v", err)
			} else {
				if post.User.PersistentGrants.State != "none" || post.User.ProfileGrant.State != "none" {
					t.Errorf("post-run srt-win state not clean: persistent=%q profile=%q",
						post.User.PersistentGrants.State, post.User.ProfileGrant.State)
				}
				t.Logf("post-run status: persistent_grants=%s profile_grant=%s",
					post.User.PersistentGrants.State, post.User.ProfileGrant.State)
			}
		}
		if err := os.RemoveAll(abs); err != nil {
			t.Errorf("remove temp root: %v", err)
		} else if _, err := os.Stat(abs); !os.IsNotExist(err) {
			t.Errorf("temp root still exists: %s", abs)
		} else {
			t.Logf("cleaned temp root %s", abs)
		}
	}()

	// Minimal sandbox-side client: attempts to connect to the control pipe.
	// Exit 0 only if Connect succeeds; any exception is printed and exits 1.
	scriptPath := filepath.Join(work, "probe-client.ps1")
	if err := os.WriteFile(scriptPath, []byte(realProbeClientPS1), 0o600); err != nil {
		t.Fatalf("write sandbox client script: %v", err)
	}

	// Start the real control-plane server with the machine's sandbox SID in
	// the explicit deny ACE.
	ident, err := platformServerIdentity()
	if err != nil {
		t.Fatalf("platformServerIdentity: %v", err)
	}
	minIntegrity := ident.IntegrityRID
	if minIntegrity == 0 {
		minIntegrity = DefaultMinIntegrityRID
	}
	pipeName, err := GeneratePipeName(ident.UserSID, 1)
	if err != nil {
		t.Fatalf("GeneratePipeName: %v", err)
	}
	srv, err = NewServer(Config{
		PipeName: pipeName,
		Security: SecurityConfig{UserSID: ident.UserSID, SandboxSIDs: []string{sid}},
		ServerProfile: contract.ServerProfile{
			Versions: contract.VersionRange{Min: 1, Max: 2},
			Features: []contract.FeatureFlag{contract.FeatureLoopbackNamedPipe},
			Backend:  "controlpipe-real-probe",
		},
		MaxConnections:   4,
		MaxFrameBytes:    64 * 1024,
		HandshakeTimeout: 2 * time.Second,
		ReadTimeout:      2 * time.Second,
		WriteTimeout:     time.Second,
		MaxRequestIDs:    64,
		PeerPolicy: PeerPolicy{
			ExpectedUserSID: ident.UserSID,
			SandboxSIDs:     []string{sid},
			MinIntegrityRID: minIntegrity,
		},
	})
	if err != nil {
		srv = nil
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		srv = nil
		t.Fatalf("server Start: %v", err)
	}
	t.Logf("control pipe started: %s", srv.PipeName())

	// Host-side grant for the temporary work dir (same process as holder).
	grantPayload := struct {
		Read  []string `json:"read"`
		Write []string `json:"write"`
	}{Read: []string{work}, Write: []string{work}}
	grantJSON, _ := json.Marshal(grantPayload)
	grantRes, err := runProbeCmd(srtWin, []string{
		"acl", "grant", "--persistent",
		"--holder-pid", strconv.Itoa(holderPID),
		"--sandbox-user-sid", sid,
	}, string(grantJSON), "", 20*time.Second)
	if err != nil {
		t.Fatalf("host acl grant: %v", err)
	}
	if grantRes.ExitCode != 0 {
		t.Fatalf("host acl grant exit=%d output=%q", grantRes.ExitCode, probeSummary(grantRes.Output))
	}
	granted = true
	t.Logf("host acl grant write=[work] read=[work] exit=0")

	systemRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	cmdExe := filepath.Join(systemRoot, "System32", "cmd.exe")
	psExe := filepath.Join(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")

	// Positive control: the sandbox identity really runs.
	posRes, err := runProbeCmd(srtWin, sandboxExecArgs(work, holderPID, cmdExe, "/c", "echo M5_2B_EXEC_ALIVE"), "", work, 30*time.Second)
	if err != nil {
		t.Fatalf("sandbox positive control: %v", err)
	}
	t.Logf("sandbox positive control: exit=%d output=%q", posRes.ExitCode, probeSummary(posRes.Output))
	if posRes.ExitCode != 0 || !strings.Contains(posRes.Output, "M5_2B_EXEC_ALIVE") {
		t.Fatalf("sandbox positive control failed (exit=%d output=%q); probe inconclusive",
			posRes.ExitCode, probeSummary(posRes.Output))
	}

	// Positive control: current user can dial and complete the hello handshake.
	client := dialTest(t, srv.PipeName())
	resp := client.hello("h-real-positive", contract.FeatureLoopbackNamedPipe)
	if !resp.OK || resp.NegotiatedVersion != 1 || resp.Backend != "controlpipe-real-probe" {
		t.Fatalf("current-user hello failed: %+v", resp)
	}
	t.Logf("current-user hello ok: version=%d backend=%s", resp.NegotiatedVersion, resp.Backend)
	_ = client.st.Close()
	waitFor(t, 2*time.Second, func() bool { return srv.ActiveConnections() == 0 }, "positive client disconnect cleanup")

	// Negative probe: sandbox process must be denied connecting to the pipe.
	negRes, err := runProbeCmd(srtWin, sandboxExecArgs(work, holderPID,
		psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", scriptPath, srv.PipeName()), "", work, 30*time.Second)
	if err != nil {
		t.Fatalf("sandbox negative probe: %v", err)
	}
	t.Logf("sandbox negative probe: exit=%d output=%q", negRes.ExitCode, probeSummary(negRes.Output))
	if negRes.ExitCode == 0 || strings.Contains(negRes.Output, "M5_2B_CLIENT_CONNECTED") {
		t.Fatalf("sandbox unexpectedly connected to control pipe: exit=%d output=%q",
			negRes.ExitCode, probeSummary(negRes.Output))
	}
	if !isAccessDeniedOutput(negRes.Output) {
		t.Fatalf("sandbox connection failed but output is not access-denied: exit=%d output=%q",
			negRes.ExitCode, probeSummary(negRes.Output))
	}
	if got := srv.ActiveConnections(); got != 0 {
		t.Fatalf("server observed active connection after sandbox attempt: %d", got)
	}
	t.Logf("sandbox pipe connect denied by DACL (exit=%d, server_active_connections=0)", negRes.ExitCode)
}

const realProbeClientPS1 = `param([string]$PipeName)
$name = $PipeName
if ($name.StartsWith('\\.\pipe\')) { $name = $name.Substring(9) }
try {
    $client = New-Object System.IO.Pipes.NamedPipeClientStream('.', $name, [System.IO.Pipes.PipeDirection]::InOut, [System.IO.Pipes.PipeOptions]::None)
    $client.Connect(2000)
    Write-Output 'M5_2B_CLIENT_CONNECTED'
    $client.Dispose()
    exit 0
} catch {
    $e = $_.Exception
    $inner = $e
    while ($inner.InnerException -ne $null) { $inner = $inner.InnerException }
    $native = ''
    if ($inner -is [System.ComponentModel.Win32Exception]) { $native = [string]$inner.NativeErrorCode }
    Write-Output ('M5_2B_CLIENT_ERROR outer=' + $e.GetType().FullName + ' inner=' + $inner.GetType().FullName + ' hresult=' + $e.HResult + ' inner_hresult=' + $inner.HResult + ' native=' + $native)
    exit 1
}
`

type realSrtStatus struct {
	User struct {
		MarkerUserSID    string `json:"marker_user_sid"`
		PersistentGrants struct {
			State string `json:"state"`
		} `json:"persistent_grants"`
		ProfileGrant struct {
			State string `json:"state"`
		} `json:"profile_grant"`
		User struct {
			Exists bool   `json:"exists"`
			SID    string `json:"sid"`
		} `json:"user"`
	} `json:"user"`
	WFP struct {
		AllowLoopback bool `json:"allow_loopback"`
	} `json:"wfp"`
}

type probeCmdResult struct {
	ExitCode int
	Output   string
}

func runProbeCmd(name string, args []string, stdin, dir string, timeout time.Duration) (probeCmdResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	res := probeCmdResult{Output: buf.String()}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return res, nil
		}
		return res, err
	}
	return res, nil
}

func sandboxExecArgs(work string, holderPID int, target ...string) []string {
	args := []string{
		"exec", "--quiet", "--allow-loopback", "--write-restricted-token",
		"--held-by", strconv.Itoa(holderPID),
		"--write-root", work,
		"--",
	}
	return append(args, target...)
}

func cleanupRealGrant(t *testing.T, srtWin string, holderPID int, sid, work string) {
	t.Helper()
	pid := strconv.Itoa(holderPID)
	if res, err := runProbeCmd(srtWin, []string{
		"acl", "revoke", "--holder-pid", pid, "--sandbox-user-sid", sid, "--json",
	}, "", "", 20*time.Second); err != nil || res.ExitCode != 0 {
		if err != nil {
			t.Errorf("cleanup acl revoke error: %v", err)
		} else {
			t.Errorf("cleanup acl revoke exit=%d output=%q", res.ExitCode, probeSummary(res.Output))
		}
	} else {
		t.Logf("cleanup acl revoke exit=0")
	}
	if res, err := runProbeCmd(srtWin, []string{
		"acl", "restore", "--holder-pid", pid, "--sandbox-user-sid", sid, "--json",
	}, "", "", 20*time.Second); err != nil || res.ExitCode != 0 {
		if err != nil {
			t.Errorf("cleanup acl restore error: %v", err)
		} else {
			t.Errorf("cleanup acl restore exit=%d output=%q", res.ExitCode, probeSummary(res.Output))
		}
	} else {
		t.Logf("cleanup acl restore exit=0")
	}
	if res, err := runProbeCmd(srtWin, []string{
		"acl", "forget", "--json", work,
	}, "", "", 20*time.Second); err != nil || res.ExitCode != 0 {
		if err != nil {
			t.Errorf("cleanup acl forget error: %v", err)
		} else {
			t.Errorf("cleanup acl forget exit=%d output=%q", res.ExitCode, probeSummary(res.Output))
		}
	} else {
		t.Logf("cleanup acl forget exit=0")
	}
}

func isAccessDeniedOutput(s string) bool {
	l := strings.ToLower(s)
	for _, marker := range []string{
		"access is denied",
		"access to the path",
		"unauthorizedaccessexception",
		"拒绝访问",
		"0x80070005",
		"-2147024891",
		"native=5",
	} {
		if strings.Contains(l, marker) {
			return true
		}
	}
	return false
}

func probeSummary(s string) string {
	one := strings.Join(strings.Fields(s), " ")
	if len(one) > 400 {
		return one[:400] + "..."
	}
	return one
}
