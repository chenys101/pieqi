package sandbox

import (
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"pieqi/internal/exechide"
)

// HolderProcess 是 doctor 探针专用独立 holder 进程（`pieqi sandbox-holder`）。
//
// 为什么要独立进程：srt-win 的 `acl revoke --holder-pid <PID>` 按 holder 全量释放
// 所有会话级读 claim。doctor 探针 cleanupGrant 若复用运行时 ACL holder（pieqi 主进程
// PID），每次 doctor 都会抹掉所有任务已物化的读授权（私有根 auth/models/settings 对
// srt-sandbox 不可读）。独立 holder 使 doctor 的 revoke 只作用于探针自己的临时路径。
//
// 生命周期：子进程阻塞读 stdin，宿主 Close()（或进程退出→管道关闭 EOF）即退出；
// 不会在宿主崩溃后残留。
type HolderProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	pid     int
	once    sync.Once
	waitErr error
}

// StartHolderProcess 启动独立 holder 进程（exe + args，通常 `pieqi sandbox-holder`）。
func StartHolderProcess(exe string, args ...string) (*HolderProcess, error) {
	exe = strings.TrimSpace(exe)
	if err := ValidateExecutable(exe); err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	exechide.Command(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	return &HolderProcess{cmd: cmd, stdin: stdin, pid: cmd.Process.Pid}, nil
}

// PID 返回 holder 进程 PID（>0）。
func (h *HolderProcess) PID() int {
	if h == nil {
		return 0
	}
	return h.pid
}

// Close 关闭 stdin 让 holder 退出并回收进程（幂等）。
func (h *HolderProcess) Close() error {
	if h == nil {
		return nil
	}
	h.once.Do(func() {
		if h.stdin != nil {
			_ = h.stdin.Close()
		}
		if h.cmd == nil || h.cmd.Process == nil {
			return
		}
		done := make(chan error, 1)
		go func() { done <- h.cmd.Wait() }()
		select {
		case err := <-done:
			h.waitErr = err
		case <-time.After(2 * time.Second):
			_ = h.cmd.Process.Kill()
			select {
			case err := <-done:
				h.waitErr = err
			case <-time.After(2 * time.Second):
				h.waitErr = errors.New("holder process did not exit after kill")
			}
		}
	})
	return h.waitErr
}
