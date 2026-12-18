//go:build windows

package pipe

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func currentUserSID(t *testing.T) string {
	t.Helper()
	tok := windows.GetCurrentProcessToken()
	var n uint32
	_ = windows.GetTokenInformation(tok, windows.TokenUser, nil, 0, &n)
	if n == 0 {
		t.Fatal("GetTokenInformation returned zero size")
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, windows.TokenUser, &buf[0], n, &n); err != nil {
		t.Fatalf("GetTokenInformation: %v", err)
	}
	tu := (*windows.Tokenuser)(unsafe.Pointer(&buf[0]))
	if tu.User.Sid == nil {
		t.Fatal("token user SID is nil")
	}
	return tu.User.Sid.String()
}

func dialPipeRead(t *testing.T, name string) syscall.Handle {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
		if err == nil {
			return h
		}
		if errors.Is(err, syscall.Errno(231)) && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		t.Fatalf("CreateFile(%s): %v", name, err)
	}
}

func readPipeFull(t *testing.T, h syscall.Handle, want int) string {
	t.Helper()
	buf := make([]byte, want)
	got := 0
	for got < want {
		var n uint32
		if err := syscall.ReadFile(h, buf[got:], &n, nil); err != nil {
			t.Fatalf("ReadFile after %d bytes: %v", got, err)
		}
		if n == 0 {
			t.Fatalf("ReadFile returned 0 after %d/%d bytes", got, want)
		}
		got += int(n)
	}
	return string(buf)
}

type acceptResult struct {
	info ClientInfo
	err  error
}

func TestWindowsServer_OutboundConnectWriteAndReuse(t *testing.T) {
	srv, err := NewServer(Config{UserSID: currentUserSID(t), SandboxSID: "S-1-5-18"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	// 第一轮：客户端连接，服务器写入，客户端读出。
	ch := make(chan acceptResult, 1)
	go func() {
		info, err := srv.WaitForClient(context.Background(), nil)
		ch <- acceptResult{info, err}
	}()
	client1 := dialPipeRead(t, srv.Name())
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("WaitForClient #1: %v", r.err)
		}
		if r.info.PID != uint32(os.Getpid()) {
			t.Fatalf("client PID=%d want %d", r.info.PID, os.Getpid())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for first client")
	}
	if n, err := srv.Write([]byte("hello")); err != nil || n != 5 {
		t.Fatalf("Write hello=(%d,%v)", n, err)
	}
	if got := readPipeFull(t, client1, 5); got != "hello" {
		t.Fatalf("client read %q want hello", got)
	}
	_ = syscall.CloseHandle(client1)
	if err := srv.Disconnect(); err != nil {
		t.Fatalf("Disconnect #1: %v", err)
	}

	// 第二轮：同一管道句柄复用（DisconnectNamedPipe 后重新 ConnectNamedPipe）。
	go func() {
		info, err := srv.WaitForClient(context.Background(), nil)
		ch <- acceptResult{info, err}
	}()
	client2 := dialPipeRead(t, srv.Name())
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("WaitForClient #2: %v", r.err)
		}
		if r.info.PID != uint32(os.Getpid()) {
			t.Fatalf("client #2 PID=%d want %d", r.info.PID, os.Getpid())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for second client (pipe not reusable)")
	}
	if n, err := srv.Write([]byte("world")); err != nil || n != 5 {
		t.Fatalf("Write world=(%d,%v)", n, err)
	}
	if got := readPipeFull(t, client2, 5); got != "world" {
		t.Fatalf("client #2 read %q want world", got)
	}
	_ = syscall.CloseHandle(client2)
}

func TestWindowsServer_ConnectTimeoutCancellableAndReusable(t *testing.T) {
	srv, err := NewServer(Config{UserSID: currentUserSID(t), SandboxSID: "S-1-5-18"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = srv.WaitForClient(ctx, nil)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitForClient err=%v want context.DeadlineExceeded", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout cancel took %v, want prompt", elapsed)
	}

	// 超时取消后同一管道仍可接受新客户端。
	ch := make(chan acceptResult, 1)
	go func() {
		info, err := srv.WaitForClient(context.Background(), nil)
		ch <- acceptResult{info, err}
	}()
	client := dialPipeRead(t, srv.Name())
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("WaitForClient after timeout: %v", r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for client after canceled connect")
	}
	if n, err := srv.Write([]byte("after-timeout")); err != nil || n != len("after-timeout") {
		t.Fatalf("Write=(%d,%v)", n, err)
	}
	if got := readPipeFull(t, client, len("after-timeout")); got != "after-timeout" {
		t.Fatalf("read=%q", got)
	}
	_ = syscall.CloseHandle(client)
}

func TestWindowsServer_FirstInstanceTakeoverRejected(t *testing.T) {
	user := currentUserSID(t)
	srv, err := NewServer(Config{UserSID: user, SandboxSID: "S-1-5-18"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	_, err = NewServer(Config{UserSID: user, SandboxSID: "S-1-5-18", PipeName: srv.Name()})
	if err == nil {
		t.Fatal("second CreateNamedPipeW with same name succeeded; FIRST_PIPE_INSTANCE not enforced")
	}
	t.Logf("second instance create rejected: %v", err)
	if !errors.Is(err, syscall.Errno(5)) && !errors.Is(err, syscall.Errno(231)) {
		t.Logf("note: unexpected takeover error class: %v", err)
	}
}

func TestWindowsServer_SDDLIncludesSandboxReadOnlyACE(t *testing.T) {
	user := currentUserSID(t)
	sandbox := "S-1-5-18"
	sddl, err := BuildSDDL(user, sandbox)
	if err != nil {
		t.Fatalf("BuildSDDL: %v", err)
	}
	want := "D:P(A;;FA;;;BA)(A;;FA;;;" + user + ")(A;;GR;;;" + sandbox + ")"
	if sddl != want {
		t.Fatalf("sddl=%q want %q", sddl, want)
	}
}

func TestWindowsServer_ActualPipeDACL(t *testing.T) {
	user := currentUserSID(t)
	sandbox := "S-1-5-21-111111111-222222222-333333333-4242"
	srv, err := NewServer(Config{UserSID: user, SandboxSID: sandbox})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()
	wb, ok := srv.b.(*winBackend)
	if !ok {
		t.Fatalf("backend type=%T, want *winBackend", srv.b)
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(wb.handle), windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetSecurityInfo: %v", err)
	}
	sddl := sd.String()
	t.Logf("actual pipe SDDL: %s", sddl)
	for _, want := range []string{
		"(A;;FA;;;BA)",
		"(A;;FA;;;" + user + ")",
	} {
		if !strings.Contains(sddl, want) {
			t.Fatalf("actual pipe DACL %q missing ACE %q", sddl, want)
		}
	}
	// Windows 会把 ACE 中的 GENERIC_READ 归一为文件只读掩码 FR（等价 GR）；
	// 关键是沙箱 SID 存在且不是 FA/GA 全权。
	readACE := "(A;;FR;;;" + sandbox + ")"
	if !strings.Contains(sddl, readACE) && !strings.Contains(sddl, "(A;;GR;;;"+sandbox+")") {
		t.Fatalf("actual pipe DACL %q missing read-only ACE for sandbox SID %s", sddl, sandbox)
	}
	if strings.Contains(sddl, "(A;;FA;;;"+sandbox+")") || strings.Contains(sddl, "(A;;GA;;;"+sandbox+")") {
		t.Fatalf("actual pipe DACL %q grants sandbox SID full access", sddl)
	}
}
