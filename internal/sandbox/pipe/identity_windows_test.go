//go:build windows

package pipe

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const pipeClientHelperEnv = "PIEQI_PIPE_CLIENT_HELPER"

// TestPipeClientHelperProcess opens the task pipe read-only and reads 5 bytes.
func TestPipeClientHelperProcess(t *testing.T) {
	name := os.Getenv(pipeClientHelperEnv)
	if name == "" {
		t.Skip("pipe client helper process")
	}
	h := dialPipeRead(t, name)
	defer syscall.CloseHandle(h)
	buf := make([]byte, 5)
	var n uint32
	if err := syscall.ReadFile(h, buf, &n, nil); err != nil {
		t.Fatalf("helper ReadFile: %v", err)
	}
	if int(n) != 5 || string(buf) != "hello" {
		t.Fatalf("helper read (%d,%q) want (5,hello)", n, string(buf))
	}
}

func startPipeClientHelper(t *testing.T, pipeName string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestPipeClientHelperProcess$")
	cmd.Env = append(os.Environ(), pipeClientHelperEnv+"="+pipeName)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	return cmd
}

func currentProcessCreation(t *testing.T, pid uint32) time.Time {
	t.Helper()
	snap, err := NewProcessSnapshot()
	if err != nil {
		t.Fatalf("NewProcessSnapshot: %v", err)
	}
	n, ok := snap.Process(pid)
	if !ok || n.CreationTime.IsZero() {
		t.Fatalf("snapshot missing pid %d or creation time: %+v ok=%v", pid, n, ok)
	}
	return n.CreationTime
}

func TestWindowsIdentity_AttackerRejectedAndHolderAlive(t *testing.T) {
	user := currentUserSID(t)
	srv, err := NewServer(Config{UserSID: user, SandboxSID: "S-1-5-18"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 一个与任务无关的“共享 holder”进程：拒绝 attacker 期间必须保持存活。
	holder := exec.Command("cmd.exe", "/c", "ping", "-n", "10", "127.0.0.1")
	if err := holder.Start(); err != nil {
		t.Fatalf("start holder: %v", err)
	}
	defer func() { _ = holder.Process.Kill(); _, _ = holder.Process.Wait() }()

	// root PID 用 System(4)：本测试进程不是它的后代，应被拒。
	ourCreation := currentProcessCreation(t, uint32(os.Getpid()))
	verifier := &IdentityVerifier{
		Policy: IdentityPolicy{
			RootPIDs:    []uint32{4},
			BrokerStart: ourCreation,
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	done := make(chan acceptResult, 1)
	go func() {
		info, err := srv.WaitForClient(ctx, verifier.Verify)
		done <- acceptResult{info, err}
	}()
	// 本进程直接作为 attacker 连接；服务端校验失败后应 Disconnect 并继续等。
	attacker := dialPipeRead(t, srv.Name())
	defer syscall.CloseHandle(attacker)
	var r acceptResult
	select {
	case r = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for attacker rejection")
	}
	if !errors.Is(r.err, context.DeadlineExceeded) {
		t.Fatalf("attacker WaitForClient err=%v want deadline exceeded (rejected and kept waiting)", r.err)
	}
	// 共享 holder 不能被校验失败路径杀掉。
	if h, oerr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(holder.Process.Pid)); oerr != nil {
		t.Fatalf("shared holder was killed or missing: %v", oerr)
	} else {
		_ = windows.CloseHandle(h)
	}
}

func TestWindowsIdentity_LegitChildAccepted(t *testing.T) {
	user := currentUserSID(t)
	srv, err := NewServer(Config{UserSID: user, SandboxSID: "S-1-5-18"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	ourPID := uint32(os.Getpid())
	ourCreation := currentProcessCreation(t, ourPID)
	verifier := &IdentityVerifier{
		Policy: IdentityPolicy{
			RootPIDs:          []uint32{ourPID},
			RootCreationTimes: map[uint32]time.Time{ourPID: ourCreation},
			BrokerStart:       ourCreation,
		},
	}

	ch := make(chan acceptResult, 1)
	go func() {
		info, err := srv.WaitForClient(context.Background(), verifier.Verify)
		ch <- acceptResult{info, err}
	}()
	child := startPipeClientHelper(t, srv.Name())
	defer func() {
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_, _ = child.Process.Wait()
		}
	}()
	var r acceptResult
	select {
	case r = <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for legitimate child")
	}
	if r.err != nil {
		t.Fatalf("WaitForClient: %v", r.err)
	}
	if r.info.PID != uint32(child.Process.Pid) {
		t.Fatalf("accepted pid=%d want child %d", r.info.PID, child.Process.Pid)
	}
	if n, err := srv.Write([]byte("hello")); err != nil || n != 5 {
		t.Fatalf("Write=(%d,%v)", n, err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("helper child wait: %v", err)
	}
}
