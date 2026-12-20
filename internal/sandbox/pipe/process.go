package pipe

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"

	"pieqi/internal/exechide"
)

// agentProcess abstracts the spawned sandbox exec process for transport tests.
type agentProcess interface {
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Pid() int
	Wait() error
	KillTree() error
	CloseIO() error
}

type osAgentProcess struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr io.ReadCloser

	closeOnce sync.Once
	closeErr  error
}

func spawnOSProcess(ctx context.Context, path string, args []string, dir string, env []string) (agentProcess, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	exechide.Command(cmd)
	if dir != "" {
		cmd.Dir = dir
	}
	if env != nil {
		cmd.Env = env
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	return &osAgentProcess{cmd: cmd, stdout: stdout, stderr: stderr}, nil
}

func (p *osAgentProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *osAgentProcess) Stderr() io.ReadCloser { return p.stderr }
func (p *osAgentProcess) Pid() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *osAgentProcess) Wait() error {
	if p.cmd == nil {
		return nil
	}
	return p.cmd.Wait()
}

func (p *osAgentProcess) KillTree() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return killProcessTree(p.cmd.Process.Pid)
}

func (p *osAgentProcess) CloseIO() error {
	p.closeOnce.Do(func() {
		var errs []error
		if p.stdout != nil {
			if err := p.stdout.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				errs = append(errs, err)
			}
		}
		if p.stderr != nil {
			if err := p.stderr.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				errs = append(errs, err)
			}
		}
		p.closeErr = errors.Join(errs...)
	})
	return p.closeErr
}
