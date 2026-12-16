package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Windows 每用户登录自启适配器（M5-2a 骨架）：只构造任务定义/命令规格，
// 所有 OS 命令经 CommandRunner 注入；默认 gate 拒绝任何系统修改。
// 真实任务注册/注销仍由 M5-3 installer（显式 UAC）与 M5-6 真机演练执行。

// CommandOutput 是一次外部命令的结构化结果（非零退出码不是执行错误）。
type CommandOutput struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// CommandRunner 抽象所有外部命令执行；测试/默认路径只使用 FakeCommandRunner。
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) (CommandOutput, error)
}

// CommandCall 记录一次 fake runner 调用（用于命令序列与参数安全断言）。
type CommandCall struct {
	Name string
	Args []string
}

// FakeCommandRunner 仅记录命令并由测试注入 handler，不执行任何真实进程。
type FakeCommandRunner struct {
	mu      sync.Mutex
	calls   []CommandCall
	handler func(ctx context.Context, name string, args []string) (CommandOutput, error)
}

// NewFakeCommandRunner 创建 fake runner（默认成功 exit 0 且无输出）。
func NewFakeCommandRunner() *FakeCommandRunner {
	return &FakeCommandRunner{}
}

// SetHandler 注入测试用命令处理器。
func (f *FakeCommandRunner) SetHandler(handler func(ctx context.Context, name string, args []string) (CommandOutput, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = handler
}

// Run 记录调用并交给注入的 handler；绝不执行真实命令。
func (f *FakeCommandRunner) Run(ctx context.Context, name string, args ...string) (CommandOutput, error) {
	argCopy := append([]string(nil), args...)
	f.mu.Lock()
	f.calls = append(f.calls, CommandCall{Name: name, Args: argCopy})
	handler := f.handler
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return CommandOutput{}, err
	}
	if handler == nil {
		return CommandOutput{ExitCode: 0}, nil
	}
	return handler(ctx, name, argCopy)
}

// Calls 返回已记录调用的深拷贝。
func (f *FakeCommandRunner) Calls() []CommandCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]CommandCall, len(f.calls))
	for i, call := range f.calls {
		out[i] = CommandCall{Name: call.Name, Args: append([]string(nil), call.Args...)}
	}
	return out
}

// CallCount 返回已记录调用数。
func (f *FakeCommandRunner) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// Reset 清空已记录调用与 handler（测试用）。
func (f *FakeCommandRunner) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
	f.handler = nil
}

// 结构化脱敏错误码：Error() 不拼接用户名、路径、配置内容或命令输出。
const (
	AutostartCodeInvalidSpec       = "autostart_invalid_spec"
	AutostartCodeRequiresInstaller = "autostart_requires_installer"
	AutostartCodeRunnerUnavailable = "autostart_runner_unavailable"
	AutostartCodeRunnerForbidden   = "autostart_runner_forbidden"
	AutostartCodeCommandFailed     = "autostart_command_failed"
	AutostartCodeQueryFailed       = "autostart_query_failed"
	AutostartCodeStatusParseFailed = "autostart_status_parse_failed"
	AutostartCodeTimeout           = "autostart_timeout"
	AutostartCodeCanceled          = "autostart_canceled"
)

// AutostartError 是结构化脱敏自启错误；Unwrap 保留哨兵错误供 errors.Is 分类。
type AutostartError struct {
	Code    string
	Message string
	cause   error
}

func (e *AutostartError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message == "" {
		return "lifecycle: autostart: " + e.Code
	}
	return fmt.Sprintf("lifecycle: autostart: %s: %s", e.Code, e.Message)
}

func (e *AutostartError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// AutostartCodeOf 返回结构化错误码；非结构化错误返回空串。
func AutostartCodeOf(err error) string {
	var ae *AutostartError
	if errors.As(err, &ae) && ae != nil {
		return ae.Code
	}
	return ""
}

func newAutostartError(code, message string, cause error) *AutostartError {
	return &AutostartError{Code: code, Message: message, cause: cause}
}

func sanitizeAutostartSpecError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrSystemIdentityForbidden):
		return newAutostartError(AutostartCodeInvalidSpec, "identity is forbidden", ErrSystemIdentityForbidden)
	case errors.Is(err, ErrNonCurrentUser):
		return newAutostartError(AutostartCodeInvalidSpec, "identity is not the current user", ErrNonCurrentUser)
	case errors.Is(err, ErrInvalidIdentity):
		return newAutostartError(AutostartCodeInvalidSpec, "invalid user identity", ErrInvalidIdentity)
	default:
		return newAutostartError(AutostartCodeInvalidSpec, "invalid autostart spec", ErrInvalidAutostartSpec)
	}
}

const (
	// DefaultWindowsAutostartSession 是未显式提供 session 时的稳定标识。
	DefaultWindowsAutostartSession = "interactive"
	// DefaultAutostartCommandTimeout 是单条自启命令的默认超时。
	DefaultAutostartCommandTimeout = 15 * time.Second

	schtasksExecutable = "schtasks"
	windowsTaskPrefix  = `\Pieqi\Sandboxd-`
	windowsTaskDelay   = "PT30S"

	// FallbackAutostartMechanism 是显式非默认回退机制（Startup 文件夹快捷方式）。
	FallbackAutostartMechanism = MechanismStartupFolder
)

// WindowsScheduledTaskAutostart 实现每用户 ONLOGON 计划任务自启适配器。
// AllowSystemChanges 默认 false：任何注册/变更/删除都返回 ErrApplyRequiresInstaller，
// 不调用 runner；M5-3 installer/UAC 必须显式开启。
type WindowsScheduledTaskAutostart struct {
	CurrentUser        string
	SessionID          string
	Runner             CommandRunner
	Now                func() time.Time
	CommandTimeout     time.Duration
	AllowSystemChanges bool
}

// NewWindowsScheduledTaskAutostart 创建默认 fail-closed 的适配器（不开启系统修改）。
func NewWindowsScheduledTaskAutostart(currentUser string, runner CommandRunner) *WindowsScheduledTaskAutostart {
	return &WindowsScheduledTaskAutostart{
		CurrentUser: currentUser,
		SessionID:   DefaultWindowsAutostartSession,
		Runner:      runner,
	}
}

// Mechanism 返回 scheduled_task。
func (p *WindowsScheduledTaskAutostart) Mechanism() AutostartMechanism {
	return MechanismScheduledTask
}

func (p *WindowsScheduledTaskAutostart) normalizedSession() (string, error) {
	if p == nil {
		return "", newAutostartError(AutostartCodeInvalidSpec, "adapter is nil", ErrInvalidAutostartSpec)
	}
	return normalizeSessionID(p.SessionID)
}

func (p *WindowsScheduledTaskAutostart) canonicalUser() (string, error) {
	if p == nil {
		return "", newAutostartError(AutostartCodeInvalidSpec, "adapter is nil", ErrInvalidAutostartSpec)
	}
	cur := strings.TrimSpace(p.CurrentUser)
	if err := validateTaskPrincipal(cur, cur); err != nil {
		return "", sanitizeAutostartSpecError(err)
	}
	return cur, nil
}

func (p *WindowsScheduledTaskAutostart) taskNameForUser(user string) (string, string, error) {
	cur, err := p.canonicalUser()
	if err != nil {
		return "", "", err
	}
	sess, err := p.normalizedSession()
	if err != nil {
		return "", "", err
	}
	if err := validateTaskPrincipal(user, cur); err != nil {
		return "", "", sanitizeAutostartSpecError(err)
	}
	name, err := BuildWindowsTaskName(cur, sess)
	if err != nil {
		return "", "", newAutostartError(AutostartCodeInvalidSpec, "invalid task name", ErrInvalidAutostartSpec)
	}
	return name, cur, nil
}

func (p *WindowsScheduledTaskAutostart) requireMutationGate() error {
	if p == nil || !p.AllowSystemChanges {
		return newAutostartError(AutostartCodeRequiresInstaller, "system changes require explicit M5-3 installer/UAC allowance", ErrApplyRequiresInstaller)
	}
	return nil
}

func (p *WindowsScheduledTaskAutostart) requireRunner() error {
	if p == nil || p.Runner == nil {
		return newAutostartError(AutostartCodeRunnerUnavailable, "command runner is not configured", nil)
	}
	return nil
}

func checkContext(ctx context.Context) (context.Context, error) {
	if ctx == nil {
		return context.Background(), nil
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return ctx, newAutostartError(AutostartCodeTimeout, "command timed out", context.DeadlineExceeded)
		}
		return ctx, newAutostartError(AutostartCodeCanceled, "command canceled", context.Canceled)
	}
	return ctx, nil
}

func (p *WindowsScheduledTaskAutostart) runCommand(ctx context.Context, failureCode string, args []string) (CommandOutput, error) {
	ctx, err := checkContext(ctx)
	if err != nil {
		return CommandOutput{}, err
	}
	timeout := p.CommandTimeout
	if timeout <= 0 {
		timeout = DefaultAutostartCommandTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, runErr := p.Runner.Run(cctx, schtasksExecutable, args...)
	if runErr != nil {
		switch {
		case errors.Is(runErr, context.DeadlineExceeded) || (cctx.Err() == context.DeadlineExceeded && ctx.Err() == nil):
			return CommandOutput{}, newAutostartError(AutostartCodeTimeout, "command timed out", context.DeadlineExceeded)
		case errors.Is(runErr, context.Canceled) || ctx.Err() == context.Canceled:
			return CommandOutput{}, newAutostartError(AutostartCodeCanceled, "command canceled", context.Canceled)
		case errors.Is(runErr, ErrApplyRequiresInstaller):
			return CommandOutput{}, newAutostartError(AutostartCodeRequiresInstaller, "system changes require explicit installer allowance", ErrApplyRequiresInstaller)
		default:
			return CommandOutput{}, newAutostartError(failureCode, "command invocation failed", nil)
		}
	}
	return out, nil
}

func (p *WindowsScheduledTaskAutostart) runMutation(ctx context.Context, args []string) error {
	out, err := p.runCommand(ctx, AutostartCodeCommandFailed, args)
	if err != nil {
		return err
	}
	if out.ExitCode != 0 {
		return newAutostartError(AutostartCodeCommandFailed, fmt.Sprintf("command exited with code %d", out.ExitCode), nil)
	}
	return nil
}

func (p *WindowsScheduledTaskAutostart) taskExists(ctx context.Context, taskName string) (bool, error) {
	out, err := p.runCommand(ctx, AutostartCodeQueryFailed, windowsQueryArgs(taskName))
	if err != nil {
		return false, err
	}
	if out.ExitCode != 0 {
		if isTaskNotFoundOutput(out.Stderr) {
			return false, nil
		}
		return false, newAutostartError(AutostartCodeQueryFailed, fmt.Sprintf("query exited with code %d", out.ExitCode), nil)
	}
	return true, nil
}

// Enable/Apply 注册或更新每用户 ONLOGON 计划任务（先 Query，存在则 Change，否则 Create）。
// 默认 AllowSystemChanges=false 时返回 ErrApplyRequiresInstaller 且不调用 runner。
func (p *WindowsScheduledTaskAutostart) Enable(ctx context.Context, spec AutostartSpec) error {
	if _, err := checkContext(ctx); err != nil {
		return err
	}
	if err := p.requireMutationGate(); err != nil {
		return err
	}
	if err := p.requireRunner(); err != nil {
		return err
	}
	cur, err := p.canonicalUser()
	if err != nil {
		return err
	}
	def, err := BuildWindowsScheduledTaskDefinition(spec, cur, p.SessionID)
	if err != nil {
		return err
	}
	commands, err := BuildWindowsScheduledTaskCommands(def)
	if err != nil {
		return newAutostartError(AutostartCodeInvalidSpec, "invalid task commands", ErrInvalidAutostartSpec)
	}
	exists, err := p.taskExists(ctx, def.TaskName)
	if err != nil {
		return err
	}
	if exists {
		return p.runMutation(ctx, commands.Change)
	}
	return p.runMutation(ctx, commands.Create)
}

// Register 实现 AutostartProvider（委托 Enable）。
func (p *WindowsScheduledTaskAutostart) Register(ctx context.Context, spec AutostartSpec) error {
	return p.Enable(ctx, spec)
}

// Disable 禁用任务（幂等：任务不存在时直接成功，不调用 Delete）。
func (p *WindowsScheduledTaskAutostart) Disable(ctx context.Context, user string) error {
	if _, err := checkContext(ctx); err != nil {
		return err
	}
	if err := p.requireMutationGate(); err != nil {
		return err
	}
	if err := p.requireRunner(); err != nil {
		return err
	}
	taskName, _, err := p.taskNameForUser(user)
	if err != nil {
		return err
	}
	exists, err := p.taskExists(ctx, taskName)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	return p.runMutation(ctx, windowsDisableArgs(taskName))
}

// Remove 删除任务（幂等：任务不存在时直接成功）。
func (p *WindowsScheduledTaskAutostart) Remove(ctx context.Context, user string) error {
	if _, err := checkContext(ctx); err != nil {
		return err
	}
	if err := p.requireMutationGate(); err != nil {
		return err
	}
	if err := p.requireRunner(); err != nil {
		return err
	}
	taskName, _, err := p.taskNameForUser(user)
	if err != nil {
		return err
	}
	exists, err := p.taskExists(ctx, taskName)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	return p.runMutation(ctx, windowsDeleteArgs(taskName))
}

// Unregister 实现 AutostartProvider（委托 Remove，幂等）。
func (p *WindowsScheduledTaskAutostart) Unregister(ctx context.Context, user string) error {
	return p.Remove(ctx, user)
}

// Status 只读查询任务（可在 AllowSystemChanges=false 下运行；runner 仍受自身 gate 约束）。
func (p *WindowsScheduledTaskAutostart) Status(ctx context.Context, user string) (AutostartEntry, bool, error) {
	if _, err := checkContext(ctx); err != nil {
		return AutostartEntry{}, false, err
	}
	if err := p.requireRunner(); err != nil {
		return AutostartEntry{}, false, err
	}
	taskName, cur, err := p.taskNameForUser(user)
	if err != nil {
		return AutostartEntry{}, false, err
	}
	out, err := p.runCommand(ctx, AutostartCodeQueryFailed, windowsQueryArgs(taskName))
	if err != nil {
		return AutostartEntry{}, false, err
	}
	if out.ExitCode != 0 {
		if isTaskNotFoundOutput(out.Stderr) {
			return AutostartEntry{}, false, nil
		}
		return AutostartEntry{}, false, newAutostartError(AutostartCodeQueryFailed, fmt.Sprintf("query exited with code %d", out.ExitCode), nil)
	}
	entry, err := parseWindowsTaskStatusXML(out.Stdout)
	if err != nil {
		return AutostartEntry{}, false, newAutostartError(AutostartCodeStatusParseFailed, "task query output is invalid", nil)
	}
	entry.User = cur
	entry.Mechanism = MechanismScheduledTask
	return entry, true, nil
}

// WindowsScheduledTaskDefinition 是每用户 ONLOGON 任务定义（纯内存描述）。
type WindowsScheduledTaskDefinition struct {
	TaskName                   string `json:"task_name"`
	User                       string `json:"user"`
	SessionID                  string `json:"session_id"`
	ExecutablePath             string `json:"executable_path"`
	ConfigPath                 string `json:"config_path"`
	ActionArguments            string `json:"action_arguments"`
	ActionCommandLine          string `json:"action_command_line"`
	DelayedStart               bool   `json:"delayed_start"`
	AllowStartIfOnBatteries    bool   `json:"allow_start_if_on_batteries"`
	DontStopIfGoingOnBatteries bool   `json:"dont_stop_if_going_on_batteries"`
	StartWhenAvailable         bool   `json:"start_when_available"`
}

// WindowsScheduledTaskCommands 是计划任务的命令行规格（含壳-free 参数数组）。
type WindowsScheduledTaskCommands struct {
	Query   []string `json:"query"`
	Create  []string `json:"create"`
	Change  []string `json:"change"`
	Disable []string `json:"disable"`
	Delete  []string `json:"delete"`
}

var windowsBroadPrincipals = map[string]bool{
	"*":                                true,
	"everyone":                         true,
	`builtin\everyone`:                 true,
	"users":                            true,
	`builtin\users`:                    true,
	"authenticated users":              true,
	`nt authority\authenticated users`: true,
	"administrators":                   true,
	`builtin\administrators`:           true,
	"guests":                           true,
	`builtin\guests`:                   true,
	"anonymous":                        true,
	`nt authority\anonymous logon`:     true,
	"interactive":                      true,
	`nt authority\interactive`:         true,
	"service":                          true,
	"batch":                            true,
	"s-1-1-0":                          true,
	"s-1-5-4":                          true,
	"s-1-5-11":                         true,
	"s-1-5-32-544":                     true,
	"s-1-5-32-545":                     true,
	"s-1-5-32-546":                     true,
}

func validateTaskPrincipal(user, currentUser string) error {
	u := strings.TrimSpace(user)
	cu := strings.TrimSpace(currentUser)
	if u == "" || cu == "" {
		return ErrInvalidIdentity
	}
	if u != user || cu != currentUser {
		return ErrInvalidIdentity
	}
	for _, s := range []string{u, cu} {
		for _, r := range s {
			if r < 0x20 || r == 0x7f {
				return ErrInvalidIdentity
			}
		}
		if strings.ContainsAny(s, `*?"/[]:|<>+=;,`) {
			return ErrInvalidIdentity
		}
	}
	if windowsBroadPrincipals[strings.ToLower(u)] || windowsBroadPrincipals[strings.ToLower(cu)] {
		return ErrSystemIdentityForbidden
	}
	return ValidatePerUserIdentity(u, false, cu)
}

func normalizeSessionID(session string) (string, error) {
	s := strings.TrimSpace(session)
	if s == "" {
		s = DefaultWindowsAutostartSession
	}
	if len(s) > 64 {
		return "", newAutostartError(AutostartCodeInvalidSpec, "invalid session id", ErrInvalidAutostartSpec)
	}
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.'
		if !ok {
			return "", newAutostartError(AutostartCodeInvalidSpec, "invalid session id", ErrInvalidAutostartSpec)
		}
	}
	if s == "." || s == ".." {
		return "", newAutostartError(AutostartCodeInvalidSpec, "invalid session id", ErrInvalidAutostartSpec)
	}
	return s, nil
}

func sanitizeTaskSegment(s string) string {
	var b strings.Builder
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if ok {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		out = "user"
	}
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

// BuildWindowsTaskName 生成含用户/session/hash 的防碰撞任务名。
func BuildWindowsTaskName(user, session string) (string, error) {
	u := strings.TrimSpace(user)
	if u == "" {
		return "", newAutostartError(AutostartCodeInvalidSpec, "invalid task user", ErrInvalidAutostartSpec)
	}
	for _, r := range u {
		if r < 0x20 || r == 0x7f {
			return "", newAutostartError(AutostartCodeInvalidSpec, "invalid task user", ErrInvalidAutostartSpec)
		}
	}
	sess, err := normalizeSessionID(session)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(strings.ToLower(u) + "\x00" + sess + "\x00pieqi-sandboxd"))
	hash := hex.EncodeToString(sum[:])[:12]
	name := windowsTaskPrefix + sanitizeTaskSegment(u) + "-" + sanitizeTaskSegment(sess) + "-" + hash
	if err := ValidateWindowsTaskName(name); err != nil {
		return "", err
	}
	return name, nil
}

// ValidateWindowsTaskName 校验任务名（固定前缀、无控制字符/通配符/非法路径段）。
func ValidateWindowsTaskName(name string) error {
	if name == "" || len(name) > 238 {
		return newAutostartError(AutostartCodeInvalidSpec, "invalid task name", ErrInvalidAutostartSpec)
	}
	if !strings.HasPrefix(name, windowsTaskPrefix) {
		return newAutostartError(AutostartCodeInvalidSpec, "invalid task name", ErrInvalidAutostartSpec)
	}
	if strings.ContainsAny(name, "*?\"<>|:") {
		return newAutostartError(AutostartCodeInvalidSpec, "invalid task name", ErrInvalidAutostartSpec)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return newAutostartError(AutostartCodeInvalidSpec, "invalid task name", ErrInvalidAutostartSpec)
		}
	}
	rest := strings.TrimPrefix(name, windowsTaskPrefix)
	if rest == "" || strings.ContainsAny(rest, `\/`) || strings.Contains(rest, "..") {
		return newAutostartError(AutostartCodeInvalidSpec, "invalid task name", ErrInvalidAutostartSpec)
	}
	return nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsAbsPath(p string) bool {
	if len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	if strings.HasPrefix(p, `\\`) && len(p) > 2 {
		return true
	}
	return false
}

func validateWindowsPath(raw string) error {
	if raw == "" || raw != strings.TrimSpace(raw) {
		return newAutostartError(AutostartCodeInvalidSpec, "invalid path", ErrInvalidAutostartSpec)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return newAutostartError(AutostartCodeInvalidSpec, "invalid path", ErrInvalidAutostartSpec)
		}
	}
	// 拒绝通配符、引号与 shell/元字符，防止 /TR 或快捷方式命令行注入。
	if strings.ContainsAny(raw, "*?\"|&<>;%^!`") {
		return newAutostartError(AutostartCodeInvalidSpec, "invalid path", ErrInvalidAutostartSpec)
	}
	if !isWindowsAbsPath(raw) {
		return newAutostartError(AutostartCodeInvalidSpec, "invalid path", ErrInvalidAutostartSpec)
	}
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\\' || r == '/' }) {
		if seg == ".." {
			return newAutostartError(AutostartCodeInvalidSpec, "invalid path", ErrInvalidAutostartSpec)
		}
	}
	return nil
}

// BuildWindowsScheduledTaskDefinition 校验 spec 并构造 per-user ONLOGON 任务定义。
// 动作固定为 "<exe>" run --config "<config>"，不接受额外 Args。
func BuildWindowsScheduledTaskDefinition(spec AutostartSpec, currentUser, session string) (WindowsScheduledTaskDefinition, error) {
	cur := strings.TrimSpace(currentUser)
	if err := validateTaskPrincipal(cur, cur); err != nil {
		return WindowsScheduledTaskDefinition{}, sanitizeAutostartSpecError(err)
	}
	if spec.Mechanism != MechanismScheduledTask {
		return WindowsScheduledTaskDefinition{}, newAutostartError(AutostartCodeInvalidSpec, "mechanism must be scheduled_task", ErrInvalidAutostartSpec)
	}
	if err := validateTaskPrincipal(spec.User, cur); err != nil {
		return WindowsScheduledTaskDefinition{}, sanitizeAutostartSpecError(err)
	}
	if err := ValidateAutostartSpec(spec, cur); err != nil {
		return WindowsScheduledTaskDefinition{}, sanitizeAutostartSpecError(err)
	}
	if len(spec.Args) != 0 {
		return WindowsScheduledTaskDefinition{}, newAutostartError(AutostartCodeInvalidSpec, "scheduled task action only supports run --config", ErrInvalidAutostartSpec)
	}
	if err := validateWindowsPath(spec.ExecutablePath); err != nil {
		return WindowsScheduledTaskDefinition{}, err
	}
	if err := validateWindowsPath(spec.ConfigPath); err != nil {
		return WindowsScheduledTaskDefinition{}, err
	}
	sess, err := normalizeSessionID(session)
	if err != nil {
		return WindowsScheduledTaskDefinition{}, err
	}
	taskName, err := BuildWindowsTaskName(cur, sess)
	if err != nil {
		return WindowsScheduledTaskDefinition{}, err
	}
	actionArgs := "run --config " + windowsQuotedPath(spec.ConfigPath)
	actionCmd := windowsQuotedPath(spec.ExecutablePath) + " " + actionArgs
	return WindowsScheduledTaskDefinition{
		TaskName:                   taskName,
		User:                       cur,
		SessionID:                  sess,
		ExecutablePath:             spec.ExecutablePath,
		ConfigPath:                 spec.ConfigPath,
		ActionArguments:            actionArgs,
		ActionCommandLine:          actionCmd,
		DelayedStart:               spec.DelayedStart,
		AllowStartIfOnBatteries:    true,
		DontStopIfGoingOnBatteries: true,
		StartWhenAvailable:         true,
	}, nil
}

func windowsQueryArgs(taskName string) []string {
	return []string{"/Query", "/TN", taskName, "/XML"}
}

func windowsCreateArgs(def WindowsScheduledTaskDefinition) []string {
	return []string{"/Create", "/SC", "ONLOGON", "/RL", "LIMITED", "/RU", def.User, "/TN", def.TaskName, "/TR", def.ActionCommandLine, "/F"}
}

func windowsChangeArgs(def WindowsScheduledTaskDefinition) []string {
	return []string{"/Change", "/TN", def.TaskName, "/TR", def.ActionCommandLine, "/RU", def.User, "/RL", "LIMITED"}
}

func windowsDisableArgs(taskName string) []string {
	return []string{"/Change", "/TN", taskName, "/DISABLE"}
}

func windowsDeleteArgs(taskName string) []string {
	return []string{"/Delete", "/TN", taskName, "/F"}
}

// BuildWindowsScheduledTaskCommands 构造 Query/Create/Change/Disable/Delete 规格。
func BuildWindowsScheduledTaskCommands(def WindowsScheduledTaskDefinition) (WindowsScheduledTaskCommands, error) {
	if err := ValidateWindowsTaskName(def.TaskName); err != nil {
		return WindowsScheduledTaskCommands{}, err
	}
	if err := validateTaskPrincipal(def.User, def.User); err != nil {
		return WindowsScheduledTaskCommands{}, sanitizeAutostartSpecError(err)
	}
	if strings.TrimSpace(def.ActionCommandLine) == "" {
		return WindowsScheduledTaskCommands{}, newAutostartError(AutostartCodeInvalidSpec, "missing action command", ErrInvalidAutostartSpec)
	}
	return WindowsScheduledTaskCommands{
		Query:   windowsQueryArgs(def.TaskName),
		Create:  windowsCreateArgs(def),
		Change:  windowsChangeArgs(def),
		Disable: windowsDisableArgs(def.TaskName),
		Delete:  windowsDeleteArgs(def.TaskName),
	}, nil
}

// CreateXMLArgs 构造 XML 方式注册参数（仅描述；M5-3 负责把 XML 写入受保护位置）。
func (d WindowsScheduledTaskDefinition) CreateXMLArgs(xmlPath string) ([]string, error) {
	if err := ValidateWindowsTaskName(d.TaskName); err != nil {
		return nil, err
	}
	if err := validateWindowsPath(xmlPath); err != nil {
		return nil, err
	}
	return []string{"/Create", "/TN", d.TaskName, "/XML", xmlPath, "/F"}, nil
}

func windowsQuotedPath(p string) string {
	return `"` + p + `"`
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// BuildWindowsScheduledTaskXML 生成任务 XML 描述：交互令牌、LeastPrivilege、
// 电池/延迟启动设置（AllowStartIfOnBatteries/DontStopIfGoingOnBatteries 映射为
// DisallowStartIfOnBatteries=false / StopIfGoingOnBatteries=false）。
func BuildWindowsScheduledTaskXML(def WindowsScheduledTaskDefinition) (string, error) {
	if err := ValidateWindowsTaskName(def.TaskName); err != nil {
		return "", err
	}
	if err := validateTaskPrincipal(def.User, def.User); err != nil {
		return "", sanitizeAutostartSpecError(err)
	}
	if err := validateWindowsPath(def.ExecutablePath); err != nil {
		return "", err
	}
	if err := validateWindowsPath(def.ConfigPath); err != nil {
		return "", err
	}
	actionArgs := "run --config " + windowsQuotedPath(def.ConfigPath)
	delay := ""
	if def.DelayedStart {
		delay = "<Delay>" + windowsTaskDelay + "</Delay>"
	}
	allowStart := "false"
	if !def.AllowStartIfOnBatteries {
		allowStart = "true"
	}
	stopGoing := "true"
	if def.DontStopIfGoingOnBatteries {
		stopGoing = "false"
	}
	startWhenAvailable := "false"
	if def.StartWhenAvailable {
		startWhenAvailable = "true"
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">` + "\n")
	b.WriteString("  <RegistrationInfo>\n")
	b.WriteString("    <Description>Pieqi sandboxd per-user login autostart</Description>\n")
	b.WriteString("    <URI>" + xmlEscape(def.TaskName) + "</URI>\n")
	b.WriteString("  </RegistrationInfo>\n")
	b.WriteString("  <Triggers>\n")
	b.WriteString("    <LogonTrigger>\n")
	b.WriteString("      <Enabled>true</Enabled>\n")
	b.WriteString("      <UserId>" + xmlEscape(def.User) + "</UserId>\n")
	if delay != "" {
		b.WriteString("      " + delay + "\n")
	}
	b.WriteString("    </LogonTrigger>\n")
	b.WriteString("  </Triggers>\n")
	b.WriteString("  <Principals>\n")
	b.WriteString(`    <Principal id="Author">` + "\n")
	b.WriteString("      <UserId>" + xmlEscape(def.User) + "</UserId>\n")
	b.WriteString("      <LogonType>InteractiveToken</LogonType>\n")
	b.WriteString("      <RunLevel>LeastPrivilege</RunLevel>\n")
	b.WriteString("    </Principal>\n")
	b.WriteString("  </Principals>\n")
	b.WriteString("  <Settings>\n")
	b.WriteString("    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>\n")
	b.WriteString("    <DisallowStartIfOnBatteries>" + allowStart + "</DisallowStartIfOnBatteries>\n")
	b.WriteString("    <StopIfGoingOnBatteries>" + stopGoing + "</StopIfGoingOnBatteries>\n")
	b.WriteString("    <StartWhenAvailable>" + startWhenAvailable + "</StartWhenAvailable>\n")
	b.WriteString("    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>\n")
	b.WriteString("    <Enabled>true</Enabled>\n")
	b.WriteString("  </Settings>\n")
	b.WriteString(`  <Actions Context="Author">` + "\n")
	b.WriteString("    <Exec>\n")
	b.WriteString("      <Command>" + xmlEscape(def.ExecutablePath) + "</Command>\n")
	b.WriteString("      <Arguments>" + xmlEscape(actionArgs) + "</Arguments>\n")
	b.WriteString("    </Exec>\n")
	b.WriteString("  </Actions>\n")
	b.WriteString("</Task>\n")
	return b.String(), nil
}

type queriedWindowsTaskXML struct {
	XMLName  xml.Name `xml:"Task"`
	Triggers struct {
		LogonTrigger struct {
			UserID string `xml:"UserId"`
		} `xml:"LogonTrigger"`
	} `xml:"Triggers"`
	Principals struct {
		Principal struct {
			UserID    string `xml:"UserId"`
			LogonType string `xml:"LogonType"`
			RunLevel  string `xml:"RunLevel"`
		} `xml:"Principal"`
	} `xml:"Principals"`
	Actions struct {
		Exec struct {
			Command   string `xml:"Command"`
			Arguments string `xml:"Arguments"`
		} `xml:"Exec"`
	} `xml:"Actions"`
}

func parseWindowsTaskStatusXML(raw string) (AutostartEntry, error) {
	if strings.TrimSpace(raw) == "" {
		return AutostartEntry{}, errors.New("empty task XML")
	}
	var parsed queriedWindowsTaskXML
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		return AutostartEntry{}, err
	}
	if strings.TrimSpace(parsed.Actions.Exec.Command) == "" {
		return AutostartEntry{}, errors.New("missing task command")
	}
	user := strings.TrimSpace(parsed.Principals.Principal.UserID)
	if user == "" {
		user = strings.TrimSpace(parsed.Triggers.LogonTrigger.UserID)
	}
	var args []string
	if s := strings.TrimSpace(parsed.Actions.Exec.Arguments); s != "" {
		args = []string{s}
	}
	return AutostartEntry{
		User:           user,
		Mechanism:      MechanismScheduledTask,
		ExecutablePath: parsed.Actions.Exec.Command,
		Args:           args,
	}, nil
}

func isTaskNotFoundOutput(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, marker := range []string{"cannot find", "does not exist", "not exist", "not found", "no such", "找不到", "不存在"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// StartupFolderFallback 是显式非默认回退的 Startup 文件夹计划（只生成描述，不写文件）。
type StartupFolderFallback struct {
	Mechanism               AutostartMechanism `json:"mechanism"`
	User                    string             `json:"user"`
	SessionID               string             `json:"session_id"`
	AppDataDir              string             `json:"app_data_dir"`
	StartupDir              string             `json:"startup_dir"`
	ShortcutName            string             `json:"shortcut_name"`
	ShortcutPath            string             `json:"shortcut_path"`
	TargetPath              string             `json:"target_path"`
	ActionArguments         string             `json:"action_arguments"`
	CommandLine             string             `json:"command_line"`
	IsDefault               bool               `json:"is_default"`
	FallbackFor             AutostartMechanism `json:"fallback_for"`
	RequiresMaterialization bool               `json:"requires_materialization"`
	Notes                   []string           `json:"notes"`
}

// PlanStartupFolderFallback 生成显式 Startup 文件夹回退计划（路径校验，不写文件/不执行命令）。
// 拒绝 RunKey 机制，不生成注册表 Run 路径。
func PlanStartupFolderFallback(spec AutostartSpec, currentUser, appDataDir, session string) (StartupFolderFallback, error) {
	cur := strings.TrimSpace(currentUser)
	if err := validateTaskPrincipal(cur, cur); err != nil {
		return StartupFolderFallback{}, sanitizeAutostartSpecError(err)
	}
	if spec.Mechanism == MechanismRunKey {
		return StartupFolderFallback{}, newAutostartError(AutostartCodeInvalidSpec, "registry Run key is not a Startup folder fallback", ErrInvalidAutostartSpec)
	}
	local := spec
	if local.Mechanism == "" {
		local.Mechanism = MechanismStartupFolder
	}
	if local.Mechanism != MechanismStartupFolder {
		return StartupFolderFallback{}, newAutostartError(AutostartCodeInvalidSpec, "startup folder fallback requires startup_folder mechanism", ErrInvalidAutostartSpec)
	}
	if err := validateTaskPrincipal(local.User, cur); err != nil {
		return StartupFolderFallback{}, sanitizeAutostartSpecError(err)
	}
	if err := ValidateAutostartSpec(local, cur); err != nil {
		return StartupFolderFallback{}, sanitizeAutostartSpecError(err)
	}
	if len(local.Args) != 0 {
		return StartupFolderFallback{}, newAutostartError(AutostartCodeInvalidSpec, "fallback action only supports run --config", ErrInvalidAutostartSpec)
	}
	if err := validateWindowsPath(local.ExecutablePath); err != nil {
		return StartupFolderFallback{}, err
	}
	if err := validateWindowsPath(local.ConfigPath); err != nil {
		return StartupFolderFallback{}, err
	}
	if err := validateWindowsPath(appDataDir); err != nil {
		return StartupFolderFallback{}, err
	}
	sess, err := normalizeSessionID(session)
	if err != nil {
		return StartupFolderFallback{}, err
	}
	taskName, err := BuildWindowsTaskName(cur, sess)
	if err != nil {
		return StartupFolderFallback{}, err
	}
	tail := strings.TrimPrefix(taskName, windowsTaskPrefix)
	startupDir := strings.TrimRight(appDataDir, `\/`) + `\Microsoft\Windows\Start Menu\Programs\Startup`
	if err := validateWindowsPath(startupDir); err != nil {
		return StartupFolderFallback{}, err
	}
	shortcutName := "PieqiSandboxd-" + tail + ".lnk"
	if strings.ContainsAny(shortcutName, `\/:*?"<>|`) {
		return StartupFolderFallback{}, newAutostartError(AutostartCodeInvalidSpec, "invalid shortcut name", ErrInvalidAutostartSpec)
	}
	shortcutPath := startupDir + `\` + shortcutName
	if err := validateWindowsPath(shortcutPath); err != nil {
		return StartupFolderFallback{}, err
	}
	actionArgs := "run --config " + windowsQuotedPath(local.ConfigPath)
	cmdLine := windowsQuotedPath(local.ExecutablePath) + " " + actionArgs
	return StartupFolderFallback{
		Mechanism:               MechanismStartupFolder,
		User:                    cur,
		SessionID:               sess,
		AppDataDir:              appDataDir,
		StartupDir:              startupDir,
		ShortcutName:            shortcutName,
		ShortcutPath:            shortcutPath,
		TargetPath:              local.ExecutablePath,
		ActionArguments:         actionArgs,
		CommandLine:             cmdLine,
		IsDefault:               false,
		FallbackFor:             MechanismScheduledTask,
		RequiresMaterialization: true,
		Notes: []string{
			"explicit non-default Startup folder fallback; never the default mechanism",
			"requires user-visible .lnk materialization via IShellLink in M5-3",
			"per-user interactive login only; no system/service account",
		},
	}, nil
}
