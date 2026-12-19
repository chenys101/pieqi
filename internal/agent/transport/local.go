package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"

	"pieqi/internal/exechide"
)

// LocalStdioTransport is a Transport backed by a local child process whose
// stdin/stdout are connected through OS pipes.
//
// It mirrors the original ACPAgent spawn path: exec.CommandContext with the
// caller-provided lifetime context, exechide to suppress console windows on
// Windows, StdioPipe for stdin/stdout, and stderr routed to Spec.Stderr.
type LocalStdioTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser

	closeOnce  sync.Once
	closeErr   error
	stdinOnce  sync.Once
	stdinErr   error
	stdoutOnce sync.Once
	stdoutErr  error

	waitOnce sync.Once
	waitDone chan struct{}
	waitErr  error

	killOnce sync.Once
	killErr  error
}

var (
	_ Transport  = (*LocalStdioTransport)(nil)
	_ HalfCloser = (*LocalStdioTransport)(nil)
)

// StartLocal spawns a local process and returns its stdio transport.
func StartLocal(ctx context.Context, spec Spec) (Transport, error) {
	if spec.Command == "" {
		return nil, errors.New("empty command")
	}
	cmd := exec.CommandContext(ctx, spec.Command, spec.Args...)
	exechide.Command(cmd) // Windows：模型探测 / 标题 / 会话均不弹 cmd
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	if spec.Stderr != nil {
		cmd.Stderr = spec.Stderr
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		// Preserve exec.ErrNotFound unwrapped so callers can add install-path hints.
		if errors.Is(err, exec.ErrNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("start %s: %w", spec.Command, err)
	}
	return &LocalStdioTransport{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		waitDone: make(chan struct{}),
	}, nil
}

func (t *LocalStdioTransport) Read(p []byte) (int, error) {
	return t.stdout.Read(p)
}

func (t *LocalStdioTransport) Write(p []byte) (int, error) {
	return t.stdin.Write(p)
}

func ignoreClosed(err error) error {
	if errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}

// CloseWrite closes stdin only (child sees EOF), leaving stdout open.
func (t *LocalStdioTransport) CloseWrite() error {
	t.stdinOnce.Do(func() {
		t.stdinErr = ignoreClosed(t.stdin.Close())
	})
	return t.stdinErr
}

// Close closes I/O only (stdin + stdout); it does not kill the process.
func (t *LocalStdioTransport) Close() error {
	t.closeOnce.Do(func() {
		var errs []error
		t.stdinOnce.Do(func() {
			if err := ignoreClosed(t.stdin.Close()); err != nil {
				errs = append(errs, err)
			}
		})
		if t.stdinErr != nil {
			errs = append(errs, t.stdinErr)
		}
		t.stdoutOnce.Do(func() {
			t.stdoutErr = ignoreClosed(t.stdout.Close())
		})
		if t.stdoutErr != nil {
			errs = append(errs, t.stdoutErr)
		}
		t.closeErr = errors.Join(errs...)
	})
	return t.closeErr
}

// Wait blocks until the child exits and returns the cached wait result.
func (t *LocalStdioTransport) Wait() error {
	t.waitOnce.Do(func() {
		t.waitErr = t.cmd.Wait()
		close(t.waitDone)
	})
	<-t.waitDone
	return t.waitErr
}

// Kill terminates the child process and synchronously confirms exit via Wait.
//
// 并发 Close/Wait 与 Kill 竞争时，子进程可能已被 stdin EOF/正常退出先行结束；
// Windows 上对已终止进程 TerminateProcess 会返回 Access denied，属幂等成功。
func (t *LocalStdioTransport) Kill() error {
	t.killOnce.Do(func() {
		if t.cmd != nil && t.cmd.Process != nil {
			if err := t.cmd.Process.Kill(); err != nil && !benignKillError(err) {
				t.killErr = err
			}
		}
	})
	_ = t.Wait()
	return t.killErr
}
