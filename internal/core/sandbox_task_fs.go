package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// M2-9/M3-4：core 侧沙箱任务 Filesystem Service 提供者。
//
// 生产接线由 main/租约物化提供显式 LeasePlan + helper-backed TaskFilesystem；测试注入
// fs-helper 协议/bypass-free 替身或真实 helper 子进程。沙箱任务缺 provider、provider 返回
// 非 fs-helper-backed 实例、或 helper 启动/通信失败一律 fail-closed（绝不回退裸 os.WriteFile
// 或同进程 FilesystemService）。非沙箱任务不调用。

type sandboxFSProvider func(task *model.Task) *sandbox.TaskFilesystem

// SandboxInitCodeProviderUnavailable 沙箱任务启动初始化门：缺 provider 或 provider 不可用。
const SandboxInitCodeProviderUnavailable = "sandbox_provider_unavailable"

// SandboxInitError 沙箱初始化失败的结构化错误（G11：fail-closed，不静默退化）。
type SandboxInitError struct {
	Code   string
	Detail string
}

func (e *SandboxInitError) Error() string {
	if e == nil {
		return "sandbox initialization failed"
	}
	if e.Detail == "" {
		return "sandbox initialization failed [" + e.Code + "]"
	}
	return "sandbox initialization failed [" + e.Code + "]: " + e.Detail
}

// sandboxProviderConfiguredGate 只检查 provider 是否已注入（不启动 helper/不解析 LeasePlan），
// 用于 run/runACP 早期 fail-closed；真正的 provider/helper 启动在 LeasePlan 物化之后。
func (tr *TaskRunner) sandboxProviderConfiguredGate(task *model.Task) error {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	if tr == nil || tr.sandboxFS == nil {
		return &SandboxInitError{
			Code:   SandboxInitCodeProviderUnavailable,
			Detail: "filesystem service provider is not configured or unavailable (fs-helper required)",
		}
	}
	return nil
}

// sandboxInitGate 沙箱任务启动前要求已初始化的 fs-helper-backed provider（G11）。
// 缺 provider / provider 返回 nil 或非 helper-backed 时 fail-closed；非沙箱任务 no-op。
func (tr *TaskRunner) sandboxInitGate(task *model.Task) error {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	if tr.sandboxFilesystem(task) == nil {
		return &SandboxInitError{
			Code:   SandboxInitCodeProviderUnavailable,
			Detail: "filesystem service provider is not configured or unavailable (fs-helper required)",
		}
	}
	return nil
}

type sandboxFileSystemAdapter struct {
	fs *sandbox.TaskFilesystem
}

func (a sandboxFileSystemAdapter) WriteTextFile(ctx context.Context, path string, content []byte) (string, error) {
	if a.fs == nil {
		return "", errors.New("sandbox filesystem service is not configured")
	}
	return a.fs.WriteFile(ctx, path, content)
}

func (a sandboxFileSystemAdapter) ReadTextFile(ctx context.Context, path string) (string, []byte, error) {
	if a.fs == nil {
		return "", nil, errors.New("sandbox filesystem service is not configured")
	}
	return a.fs.ReadFile(ctx, path)
}

func sandboxTaskFilesystem(provider sandboxFSProvider, task *model.Task) *sandbox.TaskFilesystem {
	if task == nil || !task.IsSandbox() || provider == nil {
		return nil
	}
	tfs := provider(task)
	// M3-4（G7）：沙箱模式只接受 fs-helper 子进程支撑的 TaskFilesystem；
	// 同进程 FilesystemService / 未标注 helper-backed 的实例一律视为不可用（fail-closed）。
	if tfs == nil || !tfs.IsFsHelperBacked() {
		return nil
	}
	return tfs
}

func (tr *TaskRunner) sandboxFilesystem(task *model.Task) *sandbox.TaskFilesystem {
	if tr == nil {
		return nil
	}
	return sandboxTaskFilesystem(tr.sandboxFS, task)
}

// SetSandboxFilesystemProvider 注入沙箱任务 Filesystem Service 提供者（M2-9）。
// nil = 沙箱任务写入口 fail-closed；非沙箱行为不受影响。
// 提供者返回值必须为 fs-helper-backed（M3-4 G7）；推荐使用 SetSandboxFSProvider。
func (tr *TaskRunner) SetSandboxFilesystemProvider(fn func(task *model.Task) *sandbox.TaskFilesystem) {
	if tr == nil {
		return
	}
	if fn == nil {
		tr.sandboxFS = nil
		tr.sandboxFSCloser = nil
		return
	}
	tr.sandboxFS = sandboxFSProvider(fn)
	tr.sandboxFSCloser = nil
}

// SetSandboxFSProvider 注入 M3-4 fs-helper-backed provider 并接线任务终态/取消时的
// helper 进程回收（CloseTask）；nil = fail-closed。
func (tr *TaskRunner) SetSandboxFSProvider(p *SandboxFSProvider) {
	if tr == nil {
		return
	}
	if p == nil {
		tr.sandboxFS = nil
		tr.sandboxFSCloser = nil
		return
	}
	tr.sandboxFS = p.ForTask
	tr.sandboxFSCloser = p.CloseTask
}

// releaseSandboxFS 在任务终态/取消/失败时关闭该任务当前 Attempt 的 fs-helper 进程（幂等）。
func (tr *TaskRunner) releaseSandboxFS(taskID string) {
	if tr == nil || taskID == "" || tr.sandboxFSCloser == nil {
		return
	}
	tr.sandboxFSCloser(taskID)
}

// SetSandboxFilesystemProvider 为 RequirementStore 注入沙箱任务 Filesystem Service 提供者（M2-9f）。
// nil = 含沙箱任务的需求 worktree 管理面写 fail-closed；非沙箱需求不受影响。
func (s *RequirementStore) SetSandboxFilesystemProvider(fn func(task *model.Task) *sandbox.TaskFilesystem) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		s.sandboxFS = nil
		return
	}
	s.sandboxFS = sandboxFSProvider(fn)
}

// SetSandboxFSProvider 为 RequirementStore 注入 M3-4 fs-helper-backed provider。
func (s *RequirementStore) SetSandboxFSProvider(p *SandboxFSProvider) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p == nil {
		s.sandboxFS = nil
		return
	}
	s.sandboxFS = p.ForTask
}

// SandboxFSProviderConfig 构造 fs-helper-backed 沙箱 Filesystem provider 的配置。
//
// HelperExe/HelperArgs 指定 helper 子进程命令（生产：当前 pieqi 可执行文件 + "fs-helper"；
// 测试：测试二进制子进程或已构建的 pieqi.exe）。PlanFor 返回该任务/Attempt 的 LeasePlan
// （生产由 sandbox_leases 持久化物化，见 docs/notes/sandbox-m3-4-g7.md 剩余接线）。
// TokenFactory 为 nil 时默认创建 per-Attempt Windows 受限令牌（失败 fail-closed）。
type SandboxFSProviderConfig struct {
	HelperExe              string
	HelperArgs             []string
	HostEnv                []string
	Stderr                 io.Writer
	CallTimeout            time.Duration
	TokenFactory           func(taskID string, attempt int) (*sandbox.RestrictedAttemptToken, error)
	PlanFor                func(task *model.Task) (sandbox.LeasePlan, error)
	BaseDir                func(task *model.Task) string
	AuthorizedReparsePaths func(task *model.Task) []string
	Forbidden              func(task *model.Task) *sandbox.ForbiddenSet
	// SecretDenies 可选：显式秘密 deny 检查（M2-11/M5-6）；透传到 TaskFilesystem，
	// 宿主写/删/改名路径在发往 fs-helper 前拒绝命中显式 deny 的目标。
	SecretDenies sandbox.SecretDenyChecker
	// Attempts 可选：M4-2 Attempt 身份/根归属注册表；透传到 TaskFilesystem。
	Attempts *sandbox.AttemptRegistry
	// ReadRoots 可选：ACP ReadTextFile 允许读取的任务私有根（如沙箱私有 HOME/config）。
	ReadRoots func(task *model.Task) []string
}

type sandboxTaskProviderKey struct {
	taskID  string
	attempt int
}

type sandboxProviderEntry struct {
	fs      *sandbox.TaskFilesystem
	attempt int
}

// SandboxFSProvider 是 M3-4 可注入 provider：每个任务 Attempt 惰性启动一个
// pieqi fs-helper 子进程（复用同一 Attempt 的后续写请求），Terminal/取消时 CloseTask 回收。
type SandboxFSProvider struct {
	mu      sync.Mutex
	ctx     context.Context
	cfg     SandboxFSProviderConfig
	entries map[sandboxTaskProviderKey]*sandboxProviderEntry
	closed  bool
}

// NewSandboxFSProvider 创建 provider；ctx 控制 helper 子进程生命周期（取消时一并回收）。
func NewSandboxFSProvider(ctx context.Context, cfg SandboxFSProviderConfig) *SandboxFSProvider {
	if ctx == nil {
		ctx = context.Background()
	}
	return &SandboxFSProvider{
		ctx:     ctx,
		cfg:     cfg,
		entries: make(map[sandboxTaskProviderKey]*sandboxProviderEntry),
	}
}

// ValidateConfigured 校验 provider 是否已具备启动条件（不启动 helper、不解析 LeasePlan）：
// 用于任务启动物化前 fail-closed（缺 helper 可执行文件/缺 PlanFor/已关闭 -> 不推进 lease/revision）。
func (p *SandboxFSProvider) ValidateConfigured(task *model.Task) error {
	if p == nil {
		return errors.New("sandbox fs provider is nil")
	}
	if task == nil || !task.IsSandbox() {
		return errors.New("sandbox fs provider: task is not in sandbox mode")
	}
	if strings.TrimSpace(task.ID) == "" {
		return errors.New("sandbox fs provider: task id is required")
	}
	p.mu.Lock()
	closed := p.closed
	cfg := p.cfg
	p.mu.Unlock()
	if closed {
		return errors.New("sandbox fs provider is closed")
	}
	if strings.TrimSpace(cfg.HelperExe) == "" {
		return errors.New("sandbox fs provider: helper executable is required")
	}
	if err := sandbox.ValidateExecutable(cfg.HelperExe); err != nil {
		return fmt.Errorf("sandbox fs provider: helper executable unavailable: %w", err)
	}
	if cfg.PlanFor == nil {
		return errors.New("sandbox fs provider: LeasePlan resolver is required")
	}
	return nil
}

// Provider 返回适配既有 SetSandboxFilesystemProvider 签名的函数（也可直接用 ForTask）。
func (p *SandboxFSProvider) Provider() func(task *model.Task) *sandbox.TaskFilesystem {
	if p == nil {
		return func(*model.Task) *sandbox.TaskFilesystem { return nil }
	}
	return p.ForTask
}

// ForTask 返回任务当前 Attempt 的 helper-backed TaskFilesystem；失败返回 nil（fail-closed）。
func (p *SandboxFSProvider) ForTask(task *model.Task) *sandbox.TaskFilesystem {
	fs, err := p.TaskFilesystemFor(task)
	if err != nil {
		return nil
	}
	return fs
}

// TaskFilesystemFor 与 ForTask 相同但返回结构化错误；同一任务 Attempt 复用同一 helper 进程。
func (p *SandboxFSProvider) TaskFilesystemFor(task *model.Task) (*sandbox.TaskFilesystem, error) {
	if p == nil {
		return nil, errors.New("sandbox fs provider is nil")
	}
	if task == nil || !task.IsSandbox() {
		return nil, errors.New("sandbox fs provider: task is not in sandbox mode")
	}
	if strings.TrimSpace(task.ID) == "" {
		return nil, errors.New("sandbox fs provider: task id is required")
	}
	if strings.TrimSpace(p.cfg.HelperExe) == "" {
		return nil, errors.New("sandbox fs provider: helper executable is required")
	}
	if err := sandbox.ValidateExecutable(p.cfg.HelperExe); err != nil {
		return nil, fmt.Errorf("sandbox fs provider: helper executable unavailable: %w", err)
	}
	if p.cfg.PlanFor == nil {
		return nil, errors.New("sandbox fs provider: LeasePlan resolver is required")
	}
	attempt := task.EffectiveAttempt()
	key := sandboxTaskProviderKey{taskID: task.ID, attempt: attempt}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("sandbox fs provider is closed")
	}
	if e := p.entries[key]; e != nil && e.fs != nil && e.fs.IsFsHelperBacked() {
		return e.fs, nil
	}
	plan, err := p.cfg.PlanFor(task)
	if err != nil {
		return nil, fmt.Errorf("sandbox fs provider: resolve LeasePlan: %w", err)
	}
	var token *sandbox.RestrictedAttemptToken
	if p.cfg.TokenFactory != nil {
		token, err = p.cfg.TokenFactory(task.ID, attempt)
	} else {
		token, err = sandbox.NewRestrictedAttemptToken(task.ID, attempt)
	}
	if err != nil {
		return nil, fmt.Errorf("sandbox fs provider: restricted token: %w", err)
	}
	fsOpts := sandbox.TaskFilesystemOptions{
		Plan:          plan,
		LogicalTaskID: task.EffectiveLogicalTaskID(),
		TaskID:        task.ID,
		Attempt:       attempt,
		Attempts:      p.cfg.Attempts,
	}
	if p.cfg.BaseDir != nil {
		fsOpts.BaseDir = p.cfg.BaseDir(task)
	}
	if p.cfg.AuthorizedReparsePaths != nil {
		fsOpts.AuthorizedReparsePaths = p.cfg.AuthorizedReparsePaths(task)
	}
	if p.cfg.Forbidden != nil {
		fsOpts.Forbidden = p.cfg.Forbidden(task)
	}
	if p.cfg.SecretDenies != nil {
		fsOpts.SecretDenies = p.cfg.SecretDenies
	}
	if p.cfg.ReadRoots != nil {
		fsOpts.ReadRoots = append([]string(nil), p.cfg.ReadRoots(task)...)
	}
	fs, err := sandbox.StartFsHelperTaskFilesystem(p.ctx, sandbox.FsHelperTaskFilesystemOptions{
		TaskFilesystemOptions: fsOpts,
		Exe:                   p.cfg.HelperExe,
		Args:                  append([]string(nil), p.cfg.HelperArgs...),
		HostEnv:               p.cfg.HostEnv,
		Stderr:                p.cfg.Stderr,
		Token:                 token,
		CallTimeout:           p.cfg.CallTimeout,
	})
	if err != nil {
		if token != nil {
			_ = token.Close()
		}
		return nil, errors.New("sandbox fs provider: start fs-helper failed (helper unavailable)")
	}
	p.entries[key] = &sandboxProviderEntry{fs: fs, attempt: attempt}
	return fs, nil
}

// CloseTask 回收指定任务所有 Attempt 的 helper 子进程（幂等）。
func (p *SandboxFSProvider) CloseTask(taskID string) {
	if p == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	var closing []*sandbox.TaskFilesystem
	p.mu.Lock()
	for k, e := range p.entries {
		if k.taskID == taskID {
			closing = append(closing, e.fs)
			delete(p.entries, k)
		}
	}
	p.mu.Unlock()
	for _, fs := range closing {
		_ = fs.Close()
	}
}

// Close 关闭 provider 并回收全部 helper 子进程（幂等）。
func (p *SandboxFSProvider) Close() {
	if p == nil {
		return
	}
	var closing []*sandbox.TaskFilesystem
	p.mu.Lock()
	p.closed = true
	for k, e := range p.entries {
		closing = append(closing, e.fs)
		delete(p.entries, k)
	}
	p.mu.Unlock()
	for _, fs := range closing {
		_ = fs.Close()
	}
}
