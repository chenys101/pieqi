package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// AutostartMechanism 是登录自启机制类型。
type AutostartMechanism string

const (
	MechanismStartupFolder AutostartMechanism = "startup_folder"
	MechanismRunKey        AutostartMechanism = "run_key"
	MechanismScheduledTask AutostartMechanism = "scheduled_task"
)

// RecommendedAutostartMechanism 是文档/默认计划推荐机制：
// 每用户登录计划任务（交互令牌、不存凭据、Limited、可延迟），
// 不满足时回退 Startup 文件夹；默认不用 HKCU Run 键（可见性与元数据较弱）。
const RecommendedAutostartMechanism = MechanismScheduledTask

// Valid 报告机制是否在冻结集合内。
func (m AutostartMechanism) Valid() bool {
	switch m {
	case MechanismStartupFolder, MechanismRunKey, MechanismScheduledTask:
		return true
	default:
		return false
	}
}

// AutostartSpec 是登录自启注册规格（只描述，不执行真实系统写）。
type AutostartSpec struct {
	User           string             `json:"user"`
	Mechanism      AutostartMechanism `json:"mechanism"`
	ExecutablePath string             `json:"executable_path"`
	ConfigPath     string             `json:"config_path,omitempty"`
	Args           []string           `json:"args,omitempty"`
	DelayedStart   bool               `json:"delayed_start,omitempty"`
}

// AutostartEntry 是已注册的自启记录。
type AutostartEntry struct {
	User           string             `json:"user"`
	Mechanism      AutostartMechanism `json:"mechanism"`
	ExecutablePath string             `json:"executable_path"`
	ConfigPath     string             `json:"config_path,omitempty"`
	Args           []string           `json:"args,omitempty"`
	DelayedStart   bool               `json:"delayed_start,omitempty"`
	RegisteredAt   time.Time          `json:"registered_at,omitempty"`
}

// ValidateAutostartSpec 校验自启规格：仅当前用户、非系统账户、机制合法、绝对可执行路径。
func ValidateAutostartSpec(spec AutostartSpec, currentUser string) error {
	if err := ValidatePerUserIdentity(spec.User, false, currentUser); err != nil {
		return err
	}
	if !spec.Mechanism.Valid() {
		return fmt.Errorf("%w: mechanism %q", ErrInvalidAutostartSpec, spec.Mechanism)
	}
	if strings.TrimSpace(spec.ExecutablePath) == "" || !filepath.IsAbs(spec.ExecutablePath) {
		return fmt.Errorf("%w: executable path %q must be absolute", ErrInvalidAutostartSpec, spec.ExecutablePath)
	}
	return nil
}

// AutostartProvider 是登录自启 provider 接口（真实 Windows 实现留 M5-3/M5-6；
// 本票仅内存/临时文件 fake 与禁用占位）。
type AutostartProvider interface {
	Mechanism() AutostartMechanism
	Register(ctx context.Context, spec AutostartSpec) error
	Unregister(ctx context.Context, user string) error
	Status(ctx context.Context, user string) (AutostartEntry, bool, error)
}

// MemoryAutostartProvider 是内存 fake provider（并发安全、幂等）。
type MemoryAutostartProvider struct {
	mu          sync.Mutex
	mechanism   AutostartMechanism
	currentUser string
	now         func() time.Time
	entries     map[string]AutostartEntry
	registers   int
	unregisters int
}

// NewMemoryAutostartProvider 创建内存 fake provider。
func NewMemoryAutostartProvider(mechanism AutostartMechanism, currentUser string, now func() time.Time) *MemoryAutostartProvider {
	if !mechanism.Valid() {
		mechanism = RecommendedAutostartMechanism
	}
	if now == nil {
		now = time.Now
	}
	return &MemoryAutostartProvider{
		mechanism:   mechanism,
		currentUser: currentUser,
		now:         now,
		entries:     make(map[string]AutostartEntry),
	}
}

func (p *MemoryAutostartProvider) Mechanism() AutostartMechanism { return p.mechanism }

func (p *MemoryAutostartProvider) Register(ctx context.Context, spec AutostartSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateAutostartSpec(spec, p.currentUser); err != nil {
		return err
	}
	if spec.Mechanism != p.mechanism {
		return fmt.Errorf("%w: provider mechanism %q != spec %q", ErrInvalidAutostartSpec, p.mechanism, spec.Mechanism)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.entries[strings.ToLower(strings.TrimSpace(spec.User))] = AutostartEntry{
		User:           spec.User,
		Mechanism:      spec.Mechanism,
		ExecutablePath: spec.ExecutablePath,
		ConfigPath:     spec.ConfigPath,
		Args:           append([]string(nil), spec.Args...),
		DelayedStart:   spec.DelayedStart,
		RegisteredAt:   p.now().UTC(),
	}
	p.registers++
	return nil
}

func (p *MemoryAutostartProvider) Unregister(ctx context.Context, user string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.entries, strings.ToLower(strings.TrimSpace(user)))
	p.unregisters++
	return nil
}

func (p *MemoryAutostartProvider) Status(ctx context.Context, user string) (AutostartEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return AutostartEntry{}, false, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.entries[strings.ToLower(strings.TrimSpace(user))]
	return e, ok, nil
}

// RegisterCount 返回成功注册次数（测试用）。
func (p *MemoryAutostartProvider) RegisterCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.registers
}

// UnregisterCount 返回注销次数（测试用）。
func (p *MemoryAutostartProvider) UnregisterCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unregisters
}

// FileAutostartProvider 是临时文件 fake provider（验证跨实例持久化/清理；不写真实系统）。
type FileAutostartProvider struct {
	mu          sync.Mutex
	path        string
	mechanism   AutostartMechanism
	currentUser string
	now         func() time.Time
}

// NewFileAutostartProvider 在 dir 下创建 autostart.json 持久化 fake。
func NewFileAutostartProvider(dir string, mechanism AutostartMechanism, currentUser string, now func() time.Time) (*FileAutostartProvider, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if !mechanism.Valid() {
		mechanism = RecommendedAutostartMechanism
	}
	if now == nil {
		now = time.Now
	}
	return &FileAutostartProvider{
		path:        filepath.Join(dir, "autostart.json"),
		mechanism:   mechanism,
		currentUser: currentUser,
		now:         now,
	}, nil
}

func (p *FileAutostartProvider) Mechanism() AutostartMechanism { return p.mechanism }

func (p *FileAutostartProvider) loadLocked() (map[string]AutostartEntry, error) {
	data, err := os.ReadFile(p.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return make(map[string]AutostartEntry), nil
		}
		return nil, err
	}
	entries := make(map[string]AutostartEntry)
	if len(data) == 0 {
		return entries, nil
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("%w: autostart store corrupt: %v", ErrStateCorrupt, err)
	}
	return entries, nil
}

func (p *FileAutostartProvider) saveLocked(entries map[string]AutostartEntry) error {
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(p.path, data, 0o600)
}

func (p *FileAutostartProvider) Register(ctx context.Context, spec AutostartSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateAutostartSpec(spec, p.currentUser); err != nil {
		return err
	}
	if spec.Mechanism != p.mechanism {
		return fmt.Errorf("%w: provider mechanism %q != spec %q", ErrInvalidAutostartSpec, p.mechanism, spec.Mechanism)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entries, err := p.loadLocked()
	if err != nil {
		return err
	}
	entries[strings.ToLower(strings.TrimSpace(spec.User))] = AutostartEntry{
		User:           spec.User,
		Mechanism:      spec.Mechanism,
		ExecutablePath: spec.ExecutablePath,
		ConfigPath:     spec.ConfigPath,
		Args:           append([]string(nil), spec.Args...),
		DelayedStart:   spec.DelayedStart,
		RegisteredAt:   p.now().UTC(),
	}
	return p.saveLocked(entries)
}

func (p *FileAutostartProvider) Unregister(ctx context.Context, user string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entries, err := p.loadLocked()
	if err != nil {
		return err
	}
	delete(entries, strings.ToLower(strings.TrimSpace(user)))
	return p.saveLocked(entries)
}

func (p *FileAutostartProvider) Status(ctx context.Context, user string) (AutostartEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return AutostartEntry{}, false, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entries, err := p.loadLocked()
	if err != nil {
		return AutostartEntry{}, false, err
	}
	e, ok := entries[strings.ToLower(strings.TrimSpace(user))]
	return e, ok, nil
}

// AllEntries 返回当前 fake 存储中的全部条目（测试用，按用户排序）。
func (p *FileAutostartProvider) AllEntries() ([]AutostartEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entries, err := p.loadLocked()
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]AutostartEntry, 0, len(keys))
	for _, k := range keys {
		out = append(out, entries[k])
	}
	return out, nil
}

// WindowsAutostartProvider 是真实系统自启入口的禁用占位：所有方法返回
// ErrSystemMutationDisabled，绝不调用注册表/计划任务/文件系统自启目录。
type WindowsAutostartProvider struct {
	MechanismName AutostartMechanism
}

func (p WindowsAutostartProvider) Mechanism() AutostartMechanism {
	if p.MechanismName.Valid() {
		return p.MechanismName
	}
	return RecommendedAutostartMechanism
}

func (p WindowsAutostartProvider) Register(ctx context.Context, spec AutostartSpec) error {
	return ErrSystemMutationDisabled
}

func (p WindowsAutostartProvider) Unregister(ctx context.Context, user string) error {
	return ErrSystemMutationDisabled
}

func (p WindowsAutostartProvider) Status(ctx context.Context, user string) (AutostartEntry, bool, error) {
	return AutostartEntry{}, false, ErrSystemMutationDisabled
}

// WindowsAutostartPlan 是对 Windows 自启操作的计划描述（仅字符串，不执行）。
type WindowsAutostartPlan struct {
	Mechanism AutostartMechanism `json:"mechanism"`
	User      string             `json:"user"`
	Target    string             `json:"target"`
	Command   string             `json:"command"`
	Notes     []string           `json:"notes,omitempty"`
}

// PlanWindowsAutostart 生成不可执行的 Windows 自启计划（用于文档/后续 M5-3 installer 对接）。
// 它绝不执行任何命令，并拒绝非当前用户/系统账户。
func PlanWindowsAutostart(spec AutostartSpec, currentUser string) (WindowsAutostartPlan, error) {
	if err := ValidateAutostartSpec(spec, currentUser); err != nil {
		return WindowsAutostartPlan{}, err
	}
	cmdLine := quoteWindowsArg(spec.ExecutablePath)
	for _, a := range spec.Args {
		cmdLine += " " + quoteWindowsArg(a)
	}
	plan := WindowsAutostartPlan{
		Mechanism: spec.Mechanism,
		User:      spec.User,
		Command:   cmdLine,
	}
	switch spec.Mechanism {
	case MechanismRunKey:
		plan.Target = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\PieqiSandboxd`
		plan.Notes = append(plan.Notes, "per-user HKCU Run only; no HKLM/LocalSystem; visible in Task Manager startup")
	case MechanismStartupFolder:
		plan.Target = `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\PieqiSandboxd.lnk`
		plan.Notes = append(plan.Notes, "per-user Startup folder shortcut; requires IShellLink to materialize in M5-3")
	case MechanismScheduledTask:
		plan.Target = `\Pieqi\Sandboxd-` + sanitizeTaskUser(spec.User)
		plan.Command = fmt.Sprintf("schtasks /Create /TN %q /SC ONLOGON /RU %q /RL LIMITED /TR %q",
			plan.Target, spec.User, cmdLine)
		if spec.DelayedStart {
			plan.Notes = append(plan.Notes, "delayed start requires Task Scheduler COM/XML (M5-3); no stored password, interactive token only")
		} else {
			plan.Notes = append(plan.Notes, "per-user ONLOGON task, limited run level, no stored credentials")
		}
	}
	return plan, nil
}

func quoteWindowsArg(s string) string {
	if s == "" {
		return `""`
	}
	needs := strings.ContainsAny(s, " \t\"")
	if !needs {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func sanitizeTaskUser(user string) string {
	r := strings.NewReplacer(`\`, "-", "/", "-", ":", "-", " ", "-")
	return r.Replace(user)
}
