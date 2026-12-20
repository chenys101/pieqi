//go:build windows

package pipe

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent/transport"
)

const pipeEchoHelperEnv = "PIEQI_PIPE_ECHO_HELPER"

func TestPipeEchoHelperProcess(t *testing.T) {
	if os.Getenv(pipeEchoHelperEnv) != "1" {
		t.Skip("pipe echo helper process")
	}
	sc := bufio.NewScanner(os.Stdin)
	if sc.Scan() {
		fmt.Fprintf(os.Stdout, "echo:%s\n", sc.Text())
	}
}

// TestRealSandboxPipeTransport_SrtWinEcho is a gated real probe: it launches
// the test binary inside real srt-win via SandboxPipeTransport, writes one line
// over the outbound Named Pipe, and verifies the sandboxed helper's stdout.
// Requires PIEQI_MVP_REAL_PIPE=1, PIEQI_MVP_SANDBOX_SID, and scratch dir
// PIEQI_MVP_PROBE_DIR (D:\pieqi\data\.mvp-probe\...).
func TestRealSandboxPipeTransport_SrtWinEcho(t *testing.T) {
	if os.Getenv("PIEQI_MVP_REAL_PIPE") != "1" {
		t.Skip("gated real srt-win pipe probe (set PIEQI_MVP_REAL_PIPE=1)")
	}
	sandboxSID := strings.TrimSpace(os.Getenv("PIEQI_MVP_SANDBOX_SID"))
	if sandboxSID == "" {
		t.Skip("PIEQI_MVP_SANDBOX_SID not set")
	}
	scratch := strings.TrimSpace(os.Getenv("PIEQI_MVP_PROBE_DIR"))
	if scratch == "" {
		t.Skip("PIEQI_MVP_PROBE_DIR not set")
	}
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatalf("mkdir scratch: %v", err)
	}
	dir, err := os.MkdirTemp(scratch, "pipe-transport-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(dir)

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	// 沙箱账户无法遍历用户 Profile 下的 go-build 临时目录；把 helper 复制到 scratch。
	helperExe := filepath.Join(dir, "pipe-helper.exe")
	exeBytes, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read test exe: %v", err)
	}
	if err := os.WriteFile(helperExe, exeBytes, 0o755); err != nil {
		t.Fatalf("copy helper exe: %v", err)
	}
	exe = helperExe
	srt := `C:\ProgramData\pqsrt\srt-win.exe`
	if v := strings.TrimSpace(os.Getenv("PIEQI_MVP_SRTWIN")); v != "" {
		srt = v
	}
	bs := string([]byte{92})
	cfg := SandboxConfig{
		SrtWinPath:     srt,
		HolderPID:      uint32(os.Getpid()),
		UserSID:        currentUserSID(t),
		SandboxSID:     sandboxSID,
		CmdExe:         `C:\Windows\System32\cmd.exe`,
		ConnectTimeout: 20 * time.Second,
	}
	spec := transport.Spec{
		Command: exe,
		Args:    []string{"-test.run=^TestPipeEchoHelperProcess$"},
		Dir:     dir,
		Stderr:  os.Stderr,
		Env: []string{
			pipeEchoHelperEnv + "=1",
			"SystemRoot=C:" + bs + "Windows",
			"COMSPEC=C:" + bs + "Windows" + bs + "System32" + bs + "cmd.exe",
			"PATH=C:" + bs + "Windows" + bs + "System32;C:" + bs + "Windows",
			"TEMP=" + dir,
			"TMP=" + dir,
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tr, err := StartSandboxTransport(ctx, cfg, spec)
	if err != nil {
		t.Fatalf("StartSandboxTransport: %v", err)
	}
	defer func() {
		_ = tr.Close()
		_ = tr.Kill()
	}()
	if _, err := tr.Write([]byte("ping\n")); err != nil {
		t.Fatalf("Write ping: %v", err)
	}
	// Read lines until echo:ping or timeout.
	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		br := bufio.NewReader(tr)
		for {
			line, err := br.ReadString('\n')
			if strings.TrimSpace(line) == "echo:ping" {
				ch <- res{line: line}
				return
			}
			if err != nil {
				ch <- res{err: err}
				return
			}
		}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("read stdout: %v", r.err)
		}
		t.Logf("sandboxed helper echoed %q", strings.TrimSpace(r.line))
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for sandboxed helper echo")
	}
	hc, ok := tr.(transport.HalfCloser)
	if !ok {
		t.Fatal("sandbox transport does not implement HalfCloser")
	}
	if err := hc.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- tr.Wait() }()
	select {
	case err := <-done:
		t.Logf("sandbox exec Wait err=%v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for sandboxed helper exit after CloseWrite")
	}
}

func TestRealSandboxPipeTransport_SrtWinKillTree(t *testing.T) {
	if os.Getenv("PIEQI_MVP_REAL_PIPE") != "1" {
		t.Skip("gated real srt-win pipe probe (set PIEQI_MVP_REAL_PIPE=1)")
	}
	sandboxSID := strings.TrimSpace(os.Getenv("PIEQI_MVP_SANDBOX_SID"))
	scratch := strings.TrimSpace(os.Getenv("PIEQI_MVP_PROBE_DIR"))
	if sandboxSID == "" || scratch == "" {
		t.Skip("PIEQI_MVP_SANDBOX_SID/PIEQI_MVP_PROBE_DIR not set")
	}
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatalf("mkdir scratch: %v", err)
	}
	dir, err := os.MkdirTemp(scratch, "pipe-kill-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	helperExe := filepath.Join(dir, "pipe-helper.exe")
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read exe: %v", err)
	}
	if err := os.WriteFile(helperExe, b, 0o755); err != nil {
		t.Fatalf("copy exe: %v", err)
	}
	bs := string([]byte{92})
	srt := `C:\ProgramData\pqsrt\srt-win.exe`
	if v := strings.TrimSpace(os.Getenv("PIEQI_MVP_SRTWIN")); v != "" {
		srt = v
	}
	cfg := SandboxConfig{
		SrtWinPath: srt, HolderPID: uint32(os.Getpid()),
		UserSID: currentUserSID(t), SandboxSID: sandboxSID,
		CmdExe: `C:\Windows\System32\cmd.exe`, ConnectTimeout: 20 * time.Second,
	}
	spec := transport.Spec{
		Command: helperExe,
		Args:    []string{"-test.run=^TestPipeEchoHelperProcess$"},
		Dir:     dir,
		Env: []string{
			pipeEchoHelperEnv + "=1",
			"SystemRoot=C:" + bs + "Windows",
			"COMSPEC=C:" + bs + "Windows" + bs + "System32" + bs + "cmd.exe",
			"PATH=C:" + bs + "Windows" + bs + "System32;C:" + bs + "Windows",
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tr, err := StartSandboxTransport(ctx, cfg, spec)
	if err != nil {
		t.Fatalf("StartSandboxTransport: %v", err)
	}
	defer tr.Close()
	start := time.Now()
	if err := tr.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Kill took %v, want prompt tree confirmation", d)
	}
	snap, err := NewProcessSnapshot()
	if err != nil {
		t.Fatalf("snapshot after Kill: %v", err)
	}
	ws, ok := snap.(*winProcessSnapshot)
	if !ok {
		t.Fatalf("unexpected snapshot type %T", snap)
	}
	for _, n := range ws.procs {
		if strings.EqualFold(n.Name, "pipe-helper.exe") {
			t.Fatalf("helper process still alive after Kill: pid=%d ppid=%d", n.PID, n.PPID)
		}
	}
}
