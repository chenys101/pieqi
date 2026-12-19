package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
)

// ExecCommandRunner 是真实 OS 命令 runner 的定义（仅 M5-3 显式安装器可用）。
// 零值默认 AllowRealCommands=false：Run 直接返回 ErrApplyRequiresInstaller，
// 不创建进程、不执行任何真实命令；测试与默认路径绝不构造/执行本 runner。
type ExecCommandRunner struct {
	AllowRealCommands bool
}

// Run 仅在 AllowRealCommands=true 时执行 name/args（不经 shell）。
func (r ExecCommandRunner) Run(ctx context.Context, name string, args ...string) (CommandOutput, error) {
	if !r.AllowRealCommands {
		return CommandOutput{}, newAutostartError(AutostartCodeRunnerForbidden, "real command execution requires explicit allowance", ErrApplyRequiresInstaller)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CommandOutput{}, err
	}
	if name == "" {
		return CommandOutput{}, newAutostartError(AutostartCodeCommandFailed, "empty command", nil)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := CommandOutput{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		return out, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return out, ctxErr
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		out.ExitCode = exitErr.ExitCode()
		return out, nil
	}
	return out, newAutostartError(AutostartCodeCommandFailed, "command invocation failed", nil)
}
