package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"pieqi/internal/exechide"
	"strings"
	"sync"
	"time"
)

// M2-8：fs-helper 子进程客户端与最小 env 构造。
//
// 父进程只经 stdin/stdout 帧协议传递只读 LeasePlan/LeaseID/Operation/RequestedPath 等窄请求；
// 子进程显式最小 env（无 PIEQI_* 宿主秘密/凭据）、不额外继承宿主句柄，可选挂 per-Attempt 受限令牌。
// Close 关闭管道、回收进程并释放令牌。

// fsHelperEnvAllowlist 子进程最小系统 env 白名单（仅 Windows 系统必需项；不含 PATH/PIEQI_*）。
var fsHelperEnvAllowlist = []string{
	"SystemRoot", "WINDIR", "ComSpec", "PATHEXT", "OS", "SystemDrive",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE",
}

// FsHelperEnv 从 hostEnv（nil 取 os.Environ()）构造显式最小 env。
// 只保留系统白名单键，丢弃所有 PIEQI_* / 凭据 / 代理 / PATH / HOME 等宿主环境。
func FsHelperEnv(hostEnv []string) []string {
	if hostEnv == nil {
		hostEnv = os.Environ()
	}
	allowed := make(map[string]struct{}, len(fsHelperEnvAllowlist))
	for _, k := range fsHelperEnvAllowlist {
		allowed[strings.ToLower(k)] = struct{}{}
	}
	out := make([]string, 0, len(fsHelperEnvAllowlist))
	seen := make(map[string]struct{}, len(fsHelperEnvAllowlist))
	for _, kv := range hostEnv {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		key := kv[:i]
		lk := strings.ToLower(key)
		if _, ok := allowed[lk]; !ok {
			continue
		}
		if IsSandboxSecretEnvKey(key) {
			continue
		}
		if _, dup := seen[lk]; dup {
			continue
		}
		seen[lk] = struct{}{}
		out = append(out, kv)
	}
	return out
}

// FsHelperProcessOptions 启动 fs-helper 子进程的选项。
type FsHelperProcessOptions struct {
	// HostEnv 父进程环境快照；nil 取 os.Environ()，随后按 FsHelperEnv 白名单裁剪。
	HostEnv []string
	// Token 可选的 per-Attempt 受限令牌；提供时子进程以该令牌运行，Close 时释放。
	Token *RestrictedAttemptToken
	// Stderr 子进程 stderr 去向；nil = io.Discard（不继承宿主 stderr）。
	Stderr io.Writer
}

// FsHelperClient 帧协议客户端（支持内存流与子进程两种形态）。
type FsHelperClient struct {
	mu       sync.Mutex
	in       io.Writer
	out      io.Reader
	streamOK bool

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	done   chan error
	token  *RestrictedAttemptToken

	closeOnce sync.Once
	closeErr  error
	closed    bool
	nextID    uint64
}

// NewFsHelperStreamClient 在已有流上构造客户端（测试/嵌入口用；不拥有进程）。
func NewFsHelperStreamClient(r io.Reader, w io.Writer) *FsHelperClient {
	return &FsHelperClient{in: w, out: r, streamOK: true}
}

// StartFsHelperProcess 以最小 env/无继承句柄启动独立 fs-helper 子进程。
func StartFsHelperProcess(ctx context.Context, exe string, args []string, opts FsHelperProcessOptions) (*FsHelperClient, error) {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return nil, errors.New("fs-helper: executable path is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	// 先打无窗口标记（HideWindow+CREATE_NO_WINDOW），再挂受限令牌；applyFsHelperToken
	// 只写 SysProcAttr.Token/AdditionalInheritedHandles，不覆盖这两个字段。
	exechide.Command(cmd)
	cmd.Env = FsHelperEnv(opts.HostEnv)
	if opts.Stderr != nil {
		cmd.Stderr = opts.Stderr
	} else {
		cmd.Stderr = io.Discard
	}
	if err := applyFsHelperToken(cmd, opts.Token); err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("fs-helper: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("fs-helper: stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("fs-helper: start: %w", err)
	}
	c := &FsHelperClient{
		in:     stdin,
		out:    stdout,
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
		done:   make(chan error, 1),
		token:  opts.Token,
	}
	go func() { c.done <- cmd.Wait() }()
	return c, nil
}

// abortLocked 在持有 c.mu 时中止阻塞中的请求：标记失效并终止进程/关闭流，使读端解除阻塞。
func (c *FsHelperClient) abortLocked() {
	if c == nil || c.closed {
		return
	}
	c.closed = true
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	if c.streamOK {
		if rc, ok := c.out.(io.Closer); ok {
			_ = rc.Close()
		}
	}
}

// Call 发送一条窄请求并读取对应响应（ID 自动生成/校验）。
// 上下文取消/超时：中止当前请求（进程 Kill/关闭流）并 fail-closed，后续调用拒绝。
func (c *FsHelperClient) Call(ctx context.Context, req FsHelperRequest) (FsHelperResponse, error) {
	if c == nil {
		return FsHelperResponse{}, errors.New("fs-helper: nil client")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return FsHelperResponse{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return FsHelperResponse{}, errors.New("fs-helper: client is closed")
	}
	if c.out == nil || c.in == nil {
		return FsHelperResponse{}, errors.New("fs-helper: client has no streams")
	}
	if strings.TrimSpace(req.ID) == "" {
		c.nextID++
		req.ID = fmt.Sprintf("fs-%d", c.nextID)
	}
	if err := ctx.Err(); err != nil {
		return FsHelperResponse{}, err
	}
	if err := WriteFsHelperRequest(c.in, req); err != nil {
		c.abortLocked()
		return FsHelperResponse{}, err
	}
	type readResult struct {
		resp FsHelperResponse
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		resp, err := ReadFsHelperResponse(c.out)
		ch <- readResult{resp: resp, err: err}
	}()
	var rr readResult
	select {
	case rr = <-ch:
	case <-ctx.Done():
		c.abortLocked()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
		}
		return FsHelperResponse{}, ctx.Err()
	}
	if rr.err != nil {
		c.abortLocked()
		return FsHelperResponse{}, rr.err
	}
	resp := rr.resp
	if resp.ID != "" && resp.ID != req.ID {
		c.abortLocked()
		return FsHelperResponse{}, &FsHelperProtocolError{
			Code:   FsHelperCodeProtocolError,
			Detail: fmt.Sprintf("response id %q != request id %q", resp.ID, req.ID),
		}
	}
	if resp.ProtocolVersion == 0 {
		resp.ProtocolVersion = FsHelperProtocolVersion
	}
	if resp.ID == "" {
		resp.ID = req.ID
	}
	return resp, nil
}

// Close 关闭管道并回收子进程/令牌（幂等）；子进程未在宽限期内退出则 Kill。
func (c *FsHelperClient) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		if c.streamOK {
			if rc, ok := c.out.(io.Closer); ok {
				_ = rc.Close()
			}
			if wc, ok := c.in.(io.Closer); ok {
				_ = wc.Close()
			}
			c.mu.Unlock()
			return
		}
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		c.mu.Unlock()

		var errs []string
		if c.cmd != nil && c.cmd.Process != nil {
			select {
			case werr := <-c.done:
				if werr != nil {
					errs = append(errs, "wait: "+werr.Error())
				}
			case <-time.After(2 * time.Second):
				_ = c.cmd.Process.Kill()
				select {
				case werr := <-c.done:
					if werr != nil {
						errs = append(errs, "killed: "+werr.Error())
					}
				case <-time.After(2 * time.Second):
					errs = append(errs, "process wait timeout after kill")
				}
			}
		}
		if c.stdout != nil {
			_ = c.stdout.Close()
		}
		if c.token != nil {
			if terr := c.token.Close(); terr != nil {
				errs = append(errs, "token: "+terr.Error())
			}
		}
		if len(errs) > 0 {
			c.closeErr = errors.New(strings.Join(errs, "; "))
		}
	})
	return c.closeErr
}

// PID 返回子进程 PID（无进程时 0），供清理/诊断。
func (c *FsHelperClient) PID() int {
	if c == nil || c.cmd == nil || c.cmd.Process == nil {
		return 0
	}
	return c.cmd.Process.Pid
}
