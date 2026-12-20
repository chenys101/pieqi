package transport

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const localHelperEnv = "PIEQI_TRANSPORT_LOCAL_HELPER"

// TestLocalHelperProcess is the child process used by LocalStdioTransport tests.
func TestLocalHelperProcess(t *testing.T) {
	if os.Getenv(localHelperEnv) != "1" {
		t.Skip("helper process for LocalStdioTransport tests")
	}
	if msg := os.Getenv("PIEQI_TRANSPORT_HELPER_MSG"); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
	}
	wd, _ := os.Getwd()
	fmt.Fprintln(os.Stdout, "CWD:"+wd)
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		fmt.Fprintln(os.Stdout, "echo:"+sc.Text())
	}
}

func startHelper(t *testing.T, dir string, stderr io.Writer, extraEnv ...string) Transport {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	env := append(os.Environ(), localHelperEnv+"=1")
	env = append(env, extraEnv...)
	tr, err := LocalFactory(context.Background(), Spec{
		Command: exe,
		Args:    []string{"-test.run=^TestLocalHelperProcess$"},
		Dir:     dir,
		Env:     env,
		Stderr:  stderr,
	})
	if err != nil {
		t.Fatalf("LocalFactory: %v", err)
	}
	return tr
}

func readLine(t *testing.T, r io.Reader) string {
	t.Helper()
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read line: %v", err)
	}
	return strings.TrimRight(line, "\r\n")
}

func TestLocalTransport_EchoDirStderrAndGracefulClose(t *testing.T) {
	dir := t.TempDir()
	var stderr bytes.Buffer
	tr := startHelper(t, dir, &stderr, "PIEQI_TRANSPORT_HELPER_MSG=hello-stderr")
	defer tr.Close()

	br := bufio.NewReader(tr)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read cwd: %v", err)
	}
	gotWD := strings.TrimPrefix(strings.TrimRight(line, "\r\n"), "CWD:")
	wantWD, _ := filepath.Abs(dir)
	if !strings.EqualFold(filepath.Clean(gotWD), filepath.Clean(wantWD)) {
		t.Fatalf("child cwd=%q want %q", gotWD, wantWD)
	}

	if _, err := tr.Write([]byte("ping\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	line, err = br.ReadString('\n')
	if err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if got := strings.TrimRight(line, "\r\n"); got != "echo:ping" {
		t.Fatalf("echo=%q want echo:ping", got)
	}

	hc, ok := tr.(HalfCloser)
	if !ok {
		t.Fatal("LocalStdioTransport must implement HalfCloser")
	}
	if err := hc.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- tr.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Wait after stdin EOF=%v want nil (graceful exit)", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("child did not exit after CloseWrite")
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close second call: %v", err)
	}
	if !strings.Contains(stderr.String(), "hello-stderr") {
		t.Fatalf("stderr=%q want to contain hello-stderr", stderr.String())
	}
}

func TestLocalTransport_CloseUnblocksReadAndIsIdempotent(t *testing.T) {
	tr := startHelper(t, "", io.Discard)
	br := bufio.NewReader(tr)
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatalf("read cwd: %v", err)
	}
	readErr := make(chan error, 1)
	go func() {
		for {
			if _, err := br.ReadString(10); err != nil {
				readErr <- err
				return
			}
		}
	}()
	if err := tr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-readErr:
		if err == nil {
			t.Fatal("blocked Read returned nil after Close, want error/EOF")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not unblock Read")
	}
	_ = tr.Wait()
}

func TestLocalTransport_KillConfirmsExitAndWaitIsCachedConcurrent(t *testing.T) {
	tr := startHelper(t, "", io.Discard)
	br := bufio.NewReader(tr)
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatalf("read cwd: %v", err)
	}
	start := time.Now()
	if err := tr.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Kill took %v, want prompt confirmation", d)
	}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = tr.Wait()
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != errs[0] {
			t.Fatalf("Wait result[%d]=%v differs from [0]=%v (must be cached)", i, err, errs[0])
		}
	}
	if errs[0] == nil {
		t.Fatal("Wait after Kill returned nil, want non-nil exit error")
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close after Kill: %v", err)
	}
}

func TestLocalTransport_StartNotFoundPreservesErrNotFound(t *testing.T) {
	_, err := LocalFactory(context.Background(), Spec{Command: "acp-transport-nonexistent-binary-xyz"})
	if err == nil {
		t.Fatal("want error for nonexistent command")
	}
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("err=%v, want errors.Is(exec.ErrNotFound)", err)
	}
}

func TestLocalTransport_CloseKillWaitConcurrentIdempotent(t *testing.T) {
	tr := startHelper(t, "", io.Discard)
	br := bufio.NewReader(tr)
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatalf("read cwd: %v", err)
	}
	const n = 4
	var wg sync.WaitGroup
	closeErrs := make([]error, n)
	killErrs := make([]error, n)
	waitErrs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(3)
		go func(i int) { defer wg.Done(); closeErrs[i] = tr.Close() }(i)
		go func(i int) { defer wg.Done(); killErrs[i] = tr.Kill() }(i)
		go func(i int) { defer wg.Done(); waitErrs[i] = tr.Wait() }(i)
	}
	wg.Wait()
	for i := range closeErrs {
		if closeErrs[i] != nil {
			t.Fatalf("Close[%d]=%v", i, closeErrs[i])
		}
	}
	for i := range killErrs {
		if killErrs[i] != nil {
			t.Fatalf("Kill[%d]=%v", i, killErrs[i])
		}
	}
	for i := range waitErrs {
		if waitErrs[i] != waitErrs[0] {
			t.Fatalf("Wait[%d]=%v want cached %v", i, waitErrs[i], waitErrs[0])
		}
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close repeat: %v", err)
	}
	if err := tr.Kill(); err != nil {
		t.Fatalf("Kill repeat: %v", err)
	}
	if err := tr.Wait(); err != waitErrs[0] {
		t.Fatalf("Wait repeat=%v want %v", err, waitErrs[0])
	}
}
