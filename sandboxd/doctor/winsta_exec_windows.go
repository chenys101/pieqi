//go:build windows

package doctor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"

	"github.com/chenys101/pieqi/sandboxd/exechide"
	"github.com/chenys101/pieqi/sandboxd/winwinsta"
)

// runInPrivateWindowStation runs the srt-win executable through the current
// executable's winwinsta helper so srt-win creates its per-exec desktop
// (srt-sb-<pid>-<hex>) inside a private non-interactive window station rather
// than WinSta0. This avoids endpoint screen-watermark software spawning a
// never-reaped EndpointWaterMark.exe for every doctor probe session.
//
// handled=false means the caller should fall back to its own runner (non-test
// binary with helper subcommand unavailable, invalid SID, or test binary).
func runInPrivateWindowStation(ctx context.Context, name string, args []string, stdin string, env []string, sandboxSID string) (res CommandResult, err error, handled bool) {
	if !winwinsta.ValidSandboxSID(sandboxSID) {
		return CommandResult{}, nil, false
	}
	helperExe, exeErr := os.Executable()
	if exeErr != nil || winwinsta.IsTestExecutable(helperExe) {
		return CommandResult{}, nil, false
	}
	cmd := exec.CommandContext(ctx, helperExe, winwinsta.BuildHelperArgs(sandboxSID, name, args)...)
	exechide.Command(cmd)
	if dir := probeWorkingDir(); dir != "" {
		cmd.Dir = dir
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	runErr := cmd.Run()
	res = CommandResult{ExitCode: 0, Stdout: out.String(), Stderr: errb.String()}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if ctx != nil && ctx.Err() != nil {
		return res, ctx.Err(), true
	}
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return res, nil, true
		}
		return res, runErr, true
	}
	return res, nil, true
}
