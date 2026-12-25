package agent

import (
	"context"
	"path/filepath"
	"strings"

	"pieqi/internal/codebuddy"
)

// M2-9a / M2-9d：ACP 沙箱模式的宿主代写入口。
//
// agent 包不能 import internal/sandbox（sandbox 的 permission 依赖 agent，会形成循环），
// 因此这里定义最小注入接口；core/main 用 sandbox.TaskFilesystem 适配器注入到 SessionConfig。
// 沙箱任务下 WriteTextFile 必须经该接口完成 ValidateWrite → 同句柄写入；接口为 nil 时
// fail-closed，绝不回退到 M0-5 的裸 os.WriteFile 或未校验 guard 写盘。

// SandboxFileSystem 沙箱任务宿主代写服务（同句柄校验与写入由注入实现保证）。
type SandboxFileSystem interface {
	WriteTextFile(ctx context.Context, path string, content []byte) (canonicalPath string, err error)
	// ReadTextFile performs CheckRead (scope/Attempt/SecretDeny) + no-follow same-handle read.
	ReadTextFile(ctx context.Context, path string) (canonicalPath string, content []byte, err error)
}

// SetSandboxFileSystem 替换会话的沙箱文件服务（测试注入 / 运行时替换）。
func (a *ACPAgent) SetSandboxFileSystem(fs SandboxFileSystem) {
	if a == nil {
		return
	}
	a.sandboxFS = fs
}

// sandboxEnvValue 从沙箱 env 精确取值（键大小写不敏感，兼容 Windows）。
func sandboxEnvValue(env []string, key string) string {
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		if strings.EqualFold(kv[:i], key) {
			return strings.TrimSpace(kv[i+1:])
		}
	}
	return ""
}

// sandboxAgentDirName 返回某 agent 在私有 HOME 下的自有目录名（沿用非沙箱映射）。
func sandboxAgentDirName(agentType string) string {
	switch agentType {
	case "codebuddy":
		return ".codebuddy"
	case "claude":
		return ".claude"
	case "qoder":
		return ".qoder"
	case "cursor":
		return ".cursor"
	case "dsh":
		return ".dsh"
	default:
		return ""
	}
}

// sandboxPrivateRoots 返回沙箱任务允许 agent 读取的自有根（M0-5/读路径兜底）。
//
// 仅取沙箱 env 里的任务私有 HOME 与 agent 自己的配置目录（M2-2 BuildTaskEnv 构造），
// 绝不回落宿主 os.UserHomeDir()（宿主家目录不在任务租约内，且可能含宿主私有凭据）。
func sandboxHomeDir(env []string) string {
	home := strings.TrimSpace(sandboxEnvValue(env, "HOME"))
	if home == "" {
		home = strings.TrimSpace(sandboxEnvValue(env, "USERPROFILE"))
	}
	return home
}

// codeBuddyHostState 返回 CodeBuddy 任务是否启用宿主配置直读（非复制）及精确宿主路径：
//   - configDir = 宿主 ~/.codebuddy（CODEBUDDY_CONFIG_DIR）；
//   - projectDir = 宿主 ~/.codebuddy/projects/<当前项目 slug>（宿主注入 env，缺失时按
//     CodeBuddy compressPath 规则从 workDir 推导，仅供兼容手工构造 env 的测试）；
//   - authFile = 宿主认证文件（宿主注入 env；经私有 home 的 auth 目录 junction 直读）。
func (a *ACPAgent) codeBuddyHostState() (enabled bool, configDir, projectDir, authFile string) {
	if a == nil || a.cfg.AgentType != "codebuddy" {
		return false, "", "", ""
	}
	env := a.sandboxEnv
	home := sandboxHomeDir(env)
	configDir = strings.TrimSpace(sandboxEnvValue(env, "CODEBUDDY_CONFIG_DIR"))
	projectDir = strings.TrimSpace(sandboxEnvValue(env, codebuddy.EnvHostProjectDir))
	authFile = strings.TrimSpace(sandboxEnvValue(env, codebuddy.EnvHostAuthFile))
	if projectDir == "" && configDir != "" && !pathHasPrefixFold(configDir, home) && strings.TrimSpace(a.workDir) != "" {
		if abs, err := filepath.Abs(filepath.Clean(a.workDir)); err == nil {
			if slug, serr := codebuddy.CompressProjectSlug(abs); serr == nil {
				projectDir = filepath.Join(configDir, "projects", slug)
			}
		}
	}
	enabled = projectDir != "" || authFile != "" || (configDir != "" && home != "" && !pathHasPrefixFold(configDir, home))
	return enabled, configDir, projectDir, authFile
}

func (a *ACPAgent) sandboxPrivateRoots() []string {
	env := a.sandboxEnv
	home := sandboxHomeDir(env)
	candidates := make([]string, 0, 5)
	if home != "" {
		candidates = append(candidates, home)
	}
	switch a.cfg.AgentType {
	case "codebuddy":
		hostMode, configDir, projectDir, authFile := a.codeBuddyHostState()
		if hostMode {
			// M2-2 + 2026-12-25：宿主配置直读只开放三文件与当前项目 slug（+私有 HOME 内 auth junction）；
			// 绝不整体放行宿主 ~/.codebuddy 目录或其他项目。
			if configDir != "" {
				candidates = append(candidates,
					filepath.Join(configDir, "models.json"),
					filepath.Join(configDir, "settings.json"))
			}
			if projectDir != "" {
				candidates = append(candidates, projectDir)
			}
			if authFile != "" {
				candidates = append(candidates, authFile)
			}
		} else if d := sandboxEnvValue(env, "CODEBUDDY_CONFIG_DIR"); d != "" {
			candidates = append(candidates, d)
		}
	case "claude":
		if d := sandboxEnvValue(env, "CLAUDE_CONFIG_DIR"); d != "" {
			candidates = append(candidates, d)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(candidates))
	for _, p := range candidates {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out
}

// sandboxAgentStateSubdirs 是 agent 私有配置目录下允许宿主体写入的状态子目录
// （M2-9d / ADR-0026 D9：只授状态子目录，绝不放开整个 .claude/.codebuddy）：
// 其中 CLAUDE.md / agents/ / commands/ 等是 agent 指令文件，写入等于持久化后门。
var sandboxAgentStateSubdirs = []string{
	"projects", "sessions", "jobs", "todos",
	"shell-snapshots", "backups", "statsig",
}

// sandboxStateWriteRoots 返回沙箱模式下 ACP 宿主代写（WriteTextFile）允许的 agent 私有状态根。
func (a *ACPAgent) sandboxStateWriteRoots() []string {
	env := a.sandboxEnv
	home := sandboxEnvValue(env, "HOME")
	if home == "" {
		home = sandboxEnvValue(env, "USERPROFILE")
	}
	if a.cfg.AgentType == "codebuddy" {
		hostMode, _, projectDir, _ := a.codeBuddyHostState()
		if hostMode {
			// 宿主状态只允许写当前项目 projects/<slug>（含 memory/）；models/settings/其它宿主路径拒绝。
			if strings.TrimSpace(projectDir) == "" {
				return nil
			}
			return []string{filepath.Clean(projectDir)}
		}
	}
	var bases []string
	seenBase := map[string]bool{}
	addBase := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if seenBase[key] {
			return
		}
		seenBase[key] = true
		bases = append(bases, clean)
	}
	if home != "" {
		if dirName := sandboxAgentDirName(a.cfg.AgentType); dirName != "" {
			addBase(filepath.Join(home, dirName))
		}
	}
	switch a.cfg.AgentType {
	case "codebuddy":
		addBase(sandboxEnvValue(env, "CODEBUDDY_CONFIG_DIR"))
	case "claude":
		addBase(sandboxEnvValue(env, "CLAUDE_CONFIG_DIR"))
	}
	var roots []string
	seenRoot := map[string]bool{}
	addRoot := func(p string) {
		p = filepath.Clean(p)
		key := strings.ToLower(p)
		if seenRoot[key] {
			return
		}
		seenRoot[key] = true
		roots = append(roots, p)
	}
	for _, base := range bases {
		for _, sub := range sandboxAgentStateSubdirs {
			addRoot(filepath.Join(base, sub))
		}
	}
	// 状态文件（如 ~/.claude.json / ~/.claude.json.backup）精确放行，不放开整目录。
	if home != "" {
		for _, name := range []string{".claude.json", ".claude.json.backup"} {
			addRoot(filepath.Join(home, name))
		}
	}
	return roots
}

// sandboxWriteAllowed 检查已解析的绝对目标是否允许沙箱 ACP 宿主代写。
//
// 允许范围：workDir（任务工作区）或 agent 私有配置的状态子目录/精确状态文件。
func (a *ACPAgent) sandboxWriteAllowed(resolved string) bool {
	resolved = strings.TrimSpace(resolved)
	if resolved == "" {
		return false
	}
	target := filepath.Clean(resolved)
	if strings.TrimSpace(a.workDir) != "" {
		work := filepath.Clean(a.workDir)
		if pathHasPrefixFold(target, work) {
			return true
		}
	}
	for _, root := range a.sandboxStateWriteRoots() {
		if pathHasPrefixFold(target, root) {
			return true
		}
	}
	return false
}

func pathHasPrefixFold(path, root string) bool {
	p := strings.ToLower(filepath.Clean(path))
	r := strings.ToLower(filepath.Clean(root))
	if p == r {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(r, sep) {
		r += sep
	}
	return strings.HasPrefix(p, r)
}
