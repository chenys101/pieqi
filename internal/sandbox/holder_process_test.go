package sandbox

import (
	"io"
	"os"
	"testing"
	"time"
)

// TestHelperProcessHolder 作为 StartHolderProcess 的子进程目标：阻塞读 stdin 直到 EOF。
func TestHelperProcessHolder(t *testing.T) {
	if os.Getenv("GO_WANT_HOLDER_HELPER_PROCESS") != "1" {
		return
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestHolderProcess_StartsAliveAndExitsOnClose(t *testing.T) {
	t.Setenv("GO_WANT_HOLDER_HELPER_PROCESS", "1")
	hp, err := StartHolderProcess(os.Args[0], "-test.run=TestHelperProcessHolder")
	if err != nil {
		t.Fatalf("StartHolderProcess: %v", err)
	}
	if hp.PID() <= 0 || hp.PID() == os.Getpid() {
		_ = hp.Close()
		t.Fatalf("holder pid=%d must be a distinct positive pid", hp.PID())
	}
	done := make(chan error, 1)
	go func() { done <- hp.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("holder Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("holder Close timed out")
	}
	if err := hp.Close(); err != nil {
		t.Fatalf("holder Close not idempotent: %v", err)
	}
}
