package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"pieqi/internal/codebuddy"
)

// M2-2：沙箱进程 env / HOME / 私有配置隔离构造器。
//
// 冻结口径（v5 / M0-0 / ADR-0026 D9.1/R6/R14）：
//   - 沙箱 env 零继承宿主环境；只显式透传四类：代理 / 凭据白名单 / PATH / HOME；
//   - HOME/USERPROFILE/CLAUDE_CONFIG_DIR 等指向每任务私有目录；CodeBuddy 任务改为
//     CODEBUDDY_CONFIG_DIR 指向宿主 ~/.codebuddy 直读三文件（不复制），仅 auth 私有视图经
//     junction 直达宿主 auth 目录；
//   - GIT_CONFIG_GLOBAL / GIT_CONFIG_SYSTEM / GIT_CONFIG_COUNT 固定，safe.directory 精确到
//     该任务 worktree（绝不再写 *）；
//   - 高权限宿主凭据（host:admin 等）、PIEQI_HOOK_TOKEN、PIEQI_TUNNEL_CREDENTIAL 绝不进沙箱 env；
//   - 仅在沙箱模式开启时由传输层/核心构造并使用；关闭时保持原 os.Environ() 行为。

const (
	// SandboxGitConfigCount 固定为 1 条 GIT_CONFIG_KEY/VALUE（safe.directory 精确路径）。
	SandboxGitConfigCount = 1
)

var sandboxProxyEnvKeys = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "FTP_PROXY",
	"http_proxy", "https_proxy", "all_proxy", "no_proxy", "ftp_proxy",
}

// 显式透传的 agent 自有凭据白名单（短期/API key；宿主管理凭据不在此列）。
var sandboxCredentialEnvKeys = []string{
	"CURSOR_API_KEY", "CURSOR_AUTH_TOKEN",
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
	"CODEBUDDY_API_KEY", "DEEPSEEK_API_KEY",
	"QODER_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY",
}

// 运行 Windows 工具链需要的最小系统环境（非秘密、非用户路径）。
var sandboxSystemEnvKeys = []string{
	"SystemRoot", "windir", "COMSPEC", "PATHEXT", "OS",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE",
}

// TaskEnvOptions 构造一个任务沙箱 env 的输入。
//
// M2-9g 口径：BuildTaskEnv 的私有目录/gitconfig 创建属「宿主启动期初始化」（租约物化前、
// 租约外），不是 agent 写入口。生产调用方必须传 DataRoot，由宿主按 DataRoot+TaskID+Attempt
// 自行派生 PrivateRoot；PrivateRoot 仅保留给无 DataRoot 的既有/测试调用。
type TaskEnvOptions struct {
	TaskID  string
	Attempt int
	WorkDir string
	// DataRoot 宿主数据根；设置后 PrivateRoot 必须为空并由宿主派生（拒绝任务输入覆盖路径）。
	DataRoot string
	// PrivateRoot 显式宿主私有根（仅 DataRoot 为空时允许；不得由 agent 输入拼接）。
	PrivateRoot string
	// HostEnv 宿主环境快照；nil 时取 os.Environ()（测试可注入）。
	HostEnv []string
	// UseHostCodeBuddyConfig 为 true 时（CodeBuddy 任务）：沙箱直接读宿主三文件
	// （auth/models.json/settings.json），CODEBUDDY_CONFIG_DIR 指向宿主 config dir，
	// 私有根只建 auth 目录 junction，不复制任何宿主文件；会话写到宿主 projects/<slug>。
	UseHostCodeBuddyConfig bool
	// CopyHostCodeBuddyConfig 为旧字段名兼容别名；语义同上（不再复制文件）。
	CopyHostCodeBuddyConfig bool
	// Agent 任务所选 agent 名（manifest 业务名）；用于把该 agent 的最小认证/配置
	// 播种到私有根（qoder/dsh/cursor/claude）。空/未知保持旧行为。
	Agent string
}

// TaskEnv 构造结果（含路径与完整 env 切片）。
type TaskEnv struct {
	Env                []string
	PrivateRoot        string
	HomeDir            string
	ClaudeConfigDir    string
	CodebuddyConfigDir string
	TmpDir             string
	AppData            string
	LocalAppData       string
	AuthFile           string
	// HostCodeBuddy 表示本任务启用宿主 CodeBuddy 配置直读（非复制）。
	HostCodeBuddy  bool
	HostConfigDir  string
	HostProjectDir string
	HostAuthFile   string
	AuthViewFile   string
	ModelsFile     string
	SettingsFile   string
	// Deprecated: 保留字段兼容旧测试/调用方；宿主配置不再复制，恒为 false。
	AuthCopied      bool
	ModelsCopied    bool
	SettingsCopied  bool
	GitConfigGlobal string
	GitConfigSystem string
	SafeDirectory   string
}

// TaskPrivateRoot 返回某任务 Attempt 的私有根目录：<dataRoot>/sandbox/tasks/<task>/attempt-<n>。
func TaskPrivateRoot(dataRoot, taskID string, attempt int) string {
	if attempt <= 0 {
		attempt = 1
	}
	safe := sanitizeTaskPathSegment(taskID)
	if safe == "" {
		safe = "task"
	}
	return filepath.Join(dataRoot, "sandbox", "tasks", safe, fmt.Sprintf("attempt-%d", attempt))
}

func sanitizeTaskPathSegment(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), ".")
}

// IsSandboxSecretEnvKey 报告变量名是否属于绝不能进沙箱 env 的宿主秘密/凭据。
func IsSandboxSecretEnvKey(key string) bool {
	u := strings.ToUpper(strings.TrimSpace(key))
	if u == "" {
		return true
	}
	for _, bad := range []string{
		"PIEQI_HOOK_TOKEN",
		"PIEQI_TUNNEL_CREDENTIAL",
		"PIEQI_HOST_CREDENTIAL",
		"HOST_CREDENTIAL",
		"PIEQI_HOST",
		"PIEQI_MASTER",
		"X_PIEQI_HOST",
		"AWS_SECRET_ACCESS_KEY",
		"AWS_SESSION_TOKEN",
		"GITHUB_TOKEN",
		"GH_TOKEN",
		"SSH_AUTH_SOCK",
	} {
		if strings.Contains(u, bad) {
			return true
		}
	}
	return false
}

func envLookup(hostEnv []string, key string) (string, bool) {
	for _, kv := range hostEnv {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		k := kv[:i]
		if k == key || (runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
			return kv[i+1:], true
		}
	}
	return "", false
}

// ResolveHostGoModCache 按宿主环境快照解析 Go 模块缓存目录：
// GOMODCACHE → GOPATH/pkg/mod → USERPROFILE/HOME/go/pkg/mod。
// 返回空串表示宿主未配置且无法推导（由调用方决定回退/不授权）。
//
// BuildTaskEnv 与任务只读租约根共用本函数，保证同一 hostEnv 下两处解析结果一致；
// 只读租约根不得依赖 BuildTaskEnv 的返回值（调用时序上 ReadRoots 早于 BuildTaskEnv）。
func ResolveHostGoModCache(hostEnv []string) string {
	if v, ok := envLookup(hostEnv, "GOMODCACHE"); ok {
		if s := strings.TrimSpace(v); s != "" {
			return filepath.Clean(s)
		}
	}
	if gp, ok := envLookup(hostEnv, "GOPATH"); ok {
		if s := strings.TrimSpace(gp); s != "" {
			return filepath.Clean(filepath.Join(s, "pkg", "mod"))
		}
	}
	// 服务进程通常没显式设 GOMODCACHE/GOPATH（go env 按默认推导），按 Go 默认规则
	// 从宿主 USERPROFILE/HOME 推 %USERPROFILE%\go\pkg\mod。
	hostHome := ""
	if v, ok := envLookup(hostEnv, "USERPROFILE"); ok {
		hostHome = strings.TrimSpace(v)
	}
	if hostHome == "" {
		if v, ok := envLookup(hostEnv, "HOME"); ok {
			hostHome = strings.TrimSpace(v)
		}
	}
	if hostHome == "" {
		return ""
	}
	return filepath.Clean(filepath.Join(hostHome, "go", "pkg", "mod"))
}

// ResolveExistingHostGoModCache 返回宿主 GOMODCACHE，且仅当它存在并且是目录。
// 只读租约根走 fail-closed：解析不出 / 不存在 / 不是目录一律返回空串（不授予读）。
func ResolveExistingHostGoModCache(hostEnv []string) string {
	p := ResolveHostGoModCache(hostEnv)
	if p == "" {
		return ""
	}
	st, err := os.Stat(p)
	if err != nil || !st.IsDir() {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

// quoteGitConfigValue quotes a value for a git config file. Double-quoted
// values use git's config escape syntax, so Windows paths keep their
// backslashes and can be parsed back to the exact original path.
func quoteGitConfigValue(v string) string {
	var b strings.Builder
	b.Grow(len(v) + 2)
	b.WriteByte('"')
	for _, r := range v {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// BuildTaskEnv 构造零继承、白名单的沙箱任务 env，并创建每任务私有目录与隔离 gitconfig。
//
// M2-9g 处置：此处目录/gitconfig 写入是宿主启动期 bootstrap（发生在任务执行前、租约外），
// 不属 agent 写入口，不接 Filesystem Service。路径只来自宿主派生（DataRoot+清洗后的
// TaskID+Attempt，或测试显式 PrivateRoot），不接受 agent 提示/工具输入；同时传 DataRoot
// 与 PrivateRoot 直接拒绝；WorkDir 禁止控制字符以防 gitconfig 键值注入。
func BuildTaskEnv(opts TaskEnvOptions) (*TaskEnv, error) {
	taskID := strings.TrimSpace(opts.TaskID)
	if taskID == "" {
		return nil, errors.New("sandbox env: task id is required")
	}
	workDir := strings.TrimSpace(opts.WorkDir)
	if workDir == "" {
		return nil, errors.New("sandbox env: work dir is required")
	}
	if strings.ContainsAny(workDir, "\x00\r\n") {
		return nil, errors.New("sandbox env: work dir contains invalid control characters")
	}
	if abs, err := filepath.Abs(workDir); err == nil {
		workDir = abs
	}
	workDir = filepath.Clean(workDir)

	dataRoot := strings.TrimSpace(opts.DataRoot)
	privateRoot := strings.TrimSpace(opts.PrivateRoot)
	if dataRoot != "" {
		if privateRoot != "" {
			return nil, errors.New("sandbox env: private root must be derived from data root")
		}
		if strings.ContainsAny(dataRoot, "\x00") {
			return nil, errors.New("sandbox env: data root contains invalid control characters")
		}
		privateRoot = TaskPrivateRoot(dataRoot, taskID, opts.Attempt)
	} else if privateRoot == "" {
		return nil, errors.New("sandbox env: private root is required")
	}
	if strings.ContainsAny(privateRoot, "\x00") {
		return nil, errors.New("sandbox env: private root contains invalid control characters")
	}
	if abs, err := filepath.Abs(privateRoot); err == nil {
		privateRoot = abs
	}
	privateRoot = filepath.Clean(privateRoot)

	homeDir := filepath.Join(privateRoot, "home")
	claudeDir := filepath.Join(homeDir, ".claude")
	codebuddyDir := filepath.Join(homeDir, ".codebuddy")
	tmpDir := filepath.Join(privateRoot, "tmp")
	appData := filepath.Join(homeDir, "AppData", "Roaming")
	localAppData := filepath.Join(homeDir, "AppData", "Local")
	xdgConfig := filepath.Join(homeDir, ".config")
	xdgCache := filepath.Join(homeDir, ".cache")
	xdgData := filepath.Join(homeDir, ".local", "share")
	gitGlobal := filepath.Join(privateRoot, "gitconfig")
	gitSystem := filepath.Join(privateRoot, "gitconfig-system")

	for _, dir := range []string{
		privateRoot, homeDir, claudeDir, codebuddyDir, tmpDir,
		appData, localAppData, xdgConfig, xdgCache, xdgData,
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("sandbox env: mkdir %s: %w", dir, err)
		}
	}
	// 隔离 gitconfig：固定 global/system 文件；safe.directory 精确到该任务 worktree（绝不写 *）。
	globalBody := "[user]\n\tname = pieqi\n\temail = pieqi@localhost\n[init]\n\tdefaultBranch = main\n" +
		"[safe]\n\tdirectory = " + quoteGitConfigValue(workDir) + "\n"
	if err := os.WriteFile(gitGlobal, []byte(globalBody), 0o600); err != nil {
		return nil, fmt.Errorf("sandbox env: write gitconfig: %w", err)
	}
	if err := os.WriteFile(gitSystem, []byte(""), 0o600); err != nil {
		return nil, fmt.Errorf("sandbox env: write system gitconfig: %w", err)
	}

	hostEnv := opts.HostEnv
	if hostEnv == nil {
		hostEnv = os.Environ()
	}
	// 非 CodeBuddy agent：把宿主最小认证/配置播种到私有根（仅首次，不覆盖沙箱内刷新）。
	if err := seedAgentPrivateConfig(homeDir, hostEnv, opts.Agent); err != nil {
		return nil, err
	}

	useHostCodeBuddy := opts.UseHostCodeBuddyConfig || opts.CopyHostCodeBuddyConfig
	codebuddyConfigDir := codebuddyDir
	var hostPaths HostCodeBuddyPaths
	hostProjectDir := ""
	authViewFile := ""
	if useHostCodeBuddy {
		var herr error
		hostPaths, herr = ResolveHostCodeBuddyPaths(hostEnv)
		if herr != nil {
			return nil, fmt.Errorf("sandbox env: resolve host codebuddy paths: %w", herr)
		}
		hostProjectDir, herr = EnsureHostCodeBuddyProjectDir(hostPaths, workDir)
		if herr != nil {
			return nil, fmt.Errorf("sandbox env: resolve codebuddy project dir: %w", herr)
		}
		if st, serr := os.Stat(hostPaths.AuthDir); serr == nil {
			if !st.IsDir() {
				return nil, errors.New("sandbox env: host codebuddy auth dir is not a directory (fail-closed)")
			}
			if herr := ensureDirJunction(TaskPrivateAuthViewDir(privateRoot), hostPaths.AuthDir); herr != nil {
				return nil, fmt.Errorf("sandbox env: link host codebuddy auth dir: %w", herr)
			}
			authViewFile = TaskPrivateAuthViewFile(privateRoot)
		} else if !os.IsNotExist(serr) {
			return nil, fmt.Errorf("sandbox env: stat host codebuddy auth dir: %w", serr)
		}
		codebuddyConfigDir = hostPaths.ConfigDir
	}

	env := make([]string, 0, 64)
	seen := map[string]bool{}
	add := func(k, v string) {
		if k == "" || seen[k] || IsSandboxSecretEnvKey(k) {
			return
		}
		seen[k] = true
		env = append(env, k+"="+v)
	}
	passFromHost := func(k string) {
		if IsSandboxSecretEnvKey(k) {
			return
		}
		if v, ok := envLookup(hostEnv, k); ok && strings.TrimSpace(v) != "" {
			add(k, v)
		}
	}

	for _, k := range sandboxSystemEnvKeys {
		passFromHost(k)
	}
	// PATH：显式透传宿主 PATH（沙箱零继承下的必要运行环境）。
	if v, ok := envLookup(hostEnv, "PATH"); ok && strings.TrimSpace(v) != "" {
		add("PATH", v)
	} else if v, ok := envLookup(hostEnv, "Path"); ok && strings.TrimSpace(v) != "" {
		add("PATH", v)
	}
	for _, k := range sandboxProxyEnvKeys {
		passFromHost(k)
	}
	for _, k := range sandboxCredentialEnvKeys {
		passFromHost(k)
	}

	// 每任务私有 HOME / 配置目录 / 临时目录。
	add("HOME", homeDir)
	add("USERPROFILE", homeDir)
	add("CLAUDE_CONFIG_DIR", claudeDir)
	add("CODEBUDDY_CONFIG_DIR", codebuddyConfigDir)
	if useHostCodeBuddy {
		add(codebuddy.EnvHostProjectDir, hostProjectDir)
		add(codebuddy.EnvHostAuthFile, hostPaths.AuthFile)
	}
	add("APPDATA", appData)
	add("LOCALAPPDATA", localAppData)
	add("XDG_CONFIG_HOME", xdgConfig)
	add("XDG_CACHE_HOME", xdgCache)
	add("XDG_DATA_HOME", xdgData)
	add("TMP", tmpDir)
	add("TEMP", tmpDir)
	add("TMPDIR", tmpDir)
	// Go 工具链缓存：沙箱把 LOCALAPPDATA 隔离到只读私有根，默认 GOCACHE
	// （%LOCALAPPDATA%\go-build）与 GOMODCACHE（%USERPROFILE%\go\pkg\mod）都不可写，
	// `go test` 会在 build cache 初始化阶段直接失败。
	//   - GOCACHE 固定落到任务可写私有 tmp（写根含 tmp 整棵子树），任务间隔离、销毁即清；
	//   - GOMODCACHE 优先复用宿主既有模块缓存（只读命中即可，避免每任务重下依赖）；
	//     宿主无缓存时退到私有 tmp，允许按网络策略下载。
	goCacheDir := filepath.Join(tmpDir, "go-build")
	if err := os.MkdirAll(goCacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("sandbox env: mkdir go cache: %w", err)
	}
	add("GOCACHE", goCacheDir)
	goModCache := ResolveHostGoModCache(hostEnv)
	if goModCache == "" {
		goModCache = filepath.Join(tmpDir, "go-mod")
	} else if st, serr := os.Stat(goModCache); serr != nil || !st.IsDir() {
		goModCache = filepath.Join(tmpDir, "go-mod")
	}
	add("GOMODCACHE", goModCache)
	add("PIEQI_TASK_ID", taskID)
	// cursor 任务：CursorExtra ACP 代理通过 MYCURSOR_ACP_AGENT_HOME 定位宿主 cursor-agent
	// 安装目录（默认从 LOCALAPPDATA 推，但沙箱里 LOCALAPPDATA 已隔离到私有根）。
	if strings.EqualFold(strings.TrimSpace(opts.Agent), "cursor") {
		if local, ok := envLookup(hostEnv, "LOCALAPPDATA"); ok && strings.TrimSpace(local) != "" {
			agentHome := filepath.Join(strings.TrimSpace(local), "cursor-agent")
			if st, serr := os.Stat(agentHome); serr == nil && st.IsDir() {
				add("MYCURSOR_ACP_AGENT_HOME", agentHome)
			}
		}
	}

	// 固定 GIT_CONFIG_GLOBAL/SYSTEM/COUNT；safe.directory 精确到该任务 worktree。
	add("GIT_CONFIG_GLOBAL", gitGlobal)
	add("GIT_CONFIG_SYSTEM", gitSystem)
	add("GIT_CONFIG_COUNT", fmt.Sprintf("%d", SandboxGitConfigCount))
	add("GIT_CONFIG_KEY_0", "safe.directory")
	add("GIT_CONFIG_VALUE_0", workDir)
	add("GIT_AUTHOR_NAME", "pieqi")
	add("GIT_AUTHOR_EMAIL", "pieqi@localhost")
	add("GIT_COMMITTER_NAME", "pieqi")
	add("GIT_COMMITTER_EMAIL", "pieqi@localhost")

	authFile := filepath.Join(localAppData, "CodeBuddyExtension", "Data", "Public", "auth", codeBuddyAuthFileName)
	modelsFile := ""
	settingsFile := ""
	if useHostCodeBuddy {
		authFile = hostPaths.AuthFile
		modelsFile = hostPaths.ModelsFile
		settingsFile = hostPaths.SettingsFile
	}

	return &TaskEnv{
		Env:                env,
		PrivateRoot:        privateRoot,
		HomeDir:            homeDir,
		ClaudeConfigDir:    claudeDir,
		CodebuddyConfigDir: codebuddyConfigDir,
		TmpDir:             tmpDir,
		AppData:            appData,
		LocalAppData:       localAppData,
		AuthFile:           authFile,
		HostCodeBuddy:      useHostCodeBuddy,
		HostConfigDir:      hostPaths.ConfigDir,
		HostProjectDir:     hostProjectDir,
		HostAuthFile:       hostPaths.AuthFile,
		AuthViewFile:       authViewFile,
		ModelsFile:         modelsFile,
		SettingsFile:       settingsFile,
		GitConfigGlobal:    gitGlobal,
		GitConfigSystem:    gitSystem,
		SafeDirectory:      workDir,
	}, nil
}

// RemoveTaskPrivateRoot deletes the per-task private root (including the auth view
// junction and private HOME/config). Idempotent: a missing root returns nil.
func RemoveTaskPrivateRoot(dataRoot, taskID string, attempt int) error {
	if strings.TrimSpace(dataRoot) == "" || strings.TrimSpace(taskID) == "" {
		return errors.New("sandbox env: data root and task id are required")
	}
	root := TaskPrivateRoot(dataRoot, taskID, attempt)
	// 私有根内可能有 auth 目录 junction；先只删除链接本身（不跟随目标），
	// 避免 RemoveAll 误删宿主 auth 目录。普通目录/文件不存在时 no-op。
	viewDir := TaskPrivateAuthViewDir(root)
	if _, lerr := os.Lstat(viewDir); lerr == nil {
		if rep, rerr := pathIsReparsePoint(viewDir); rerr == nil && rep {
			if err := removeDirJunction(viewDir); err != nil {
				return fmt.Errorf("sandbox env: remove auth junction: %w", err)
			}
		}
	}
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("sandbox env: remove private root %s: %w", root, err)
	}
	return nil
}

// RemoveAuthCopy 兼容旧接口：只删除旧版拷贝到私有根内的 auth 普通文件（不触碰链接/宿主文件）。
func RemoveAuthCopy(privateRoot string) error {
	if rep, rerr := pathIsReparsePoint(TaskPrivateAuthViewDir(privateRoot)); rerr == nil && rep {
		return nil
	}
	auth := TaskPrivateAuthViewFile(privateRoot)
	st, err := os.Lstat(auth)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	if err := os.Remove(auth); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
