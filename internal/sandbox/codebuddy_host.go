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

// 宿主 CodeBuddy 配置/状态路径（2026-12-25 改造）：沙箱不复制三文件，直接读宿主
// auth/models.json/settings.json；CodeBuddy 会话等状态写到宿主 projects/<当前项目 slug>。
//
// 约束：
//   - 读面只有三份具体文件（ACL 读 ACE 精确授予）；父目录 ~/.codebuddy 显式 deny-read/deny-write
//     并带精确子路径 carve-out（Windows 上显式子 ACE 优先于继承 deny，2026-12-25 srt-win 真机探针验证）；
//   - 写面只有宿主 ~/.codebuddy/projects/<slug>（含其下 memory/）；projects 父目录与 memory 显式 deny；
//   - 认证文件的宿主路径仍按 CodeBuddy FilePathServiceImpl：<homedir>/AppData/Local/...，
//     沙箱里 homedir 是私有根，因此在私有根建 auth 目录 junction 指向宿主 auth 目录（不复制文件）；
//   - 其它 CodeBuddy 配置/目录不开放给沙箱。

const (
	codeBuddyAuthFileName = "Tencent-Cloud.coding-copilot.info"

	// hostCodeBuddyConfigDenyReason 标记宿主 ~/.codebuddy 目录级 deny（允许子树硬链接跳过：
	// 子树由继承 deny ACE 覆盖；子路径 carve-out 例外由显式 allow ACE 保证）。
	hostCodeBuddyConfigDenyReason = "codebuddy_host_config_deny"
	// hostCodeBuddyAuthDenyReason 标记宿主认证文件只读。认证文件是单文件 deny-write（仍做硬链接预检）。
	hostCodeBuddyAuthDenyReason = "codebuddy_host_auth_readonly"
)

// HostCodeBuddyPaths 宿主 CodeBuddy 相关路径（全部来自宿主 environment，不接受 agent 输入）。
type HostCodeBuddyPaths struct {
	HomeDir      string
	ConfigDir    string // 宿主 ~/.codebuddy（或宿主 CODEBUDDY_CONFIG_DIR）
	AuthDir      string // 宿主 auth 目录
	AuthFile     string // 宿主 auth 文件
	ModelsFile   string // 宿主 ~/.codebuddy/models.json
	SettingsFile string // 宿主 ~/.codebuddy/settings.json
}

func cleanHostAbsPath(raw, name string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fmt.Errorf("sandbox codebuddy host path: %s is empty", name)
	}
	if strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("sandbox codebuddy host path: %s contains NUL", name)
	}
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", fmt.Errorf("sandbox codebuddy host path: %s is not absolute", name)
	}
	abs = filepath.Clean(abs)
	if abs == "." || abs == string(filepath.Separator) || filepath.Dir(abs) == abs {
		return "", fmt.Errorf("sandbox codebuddy host path: %s is a filesystem root", name)
	}
	return abs, nil
}

// ResolveHostCodeBuddyPaths 从宿主 env 快照解析 CodeBuddy 路径。hostEnv=nil 时取 os.Environ()。
// 缺失宿主家目录/配置根/认证路径无法确定时 fail-closed（不静默回退私有根）。
func ResolveHostCodeBuddyPaths(hostEnv []string) (HostCodeBuddyPaths, error) {
	if hostEnv == nil {
		hostEnv = os.Environ()
	}
	home := ""
	for _, k := range []string{"USERPROFILE", "HOME"} {
		if v, ok := envLookup(hostEnv, k); ok && strings.TrimSpace(v) != "" {
			home = strings.TrimSpace(v)
			break
		}
	}
	if home == "" {
		return HostCodeBuddyPaths{}, errors.New("sandbox codebuddy host path: host home is unavailable (fail-closed)")
	}
	homeDir, err := cleanHostAbsPath(home, "home")
	if err != nil {
		return HostCodeBuddyPaths{}, err
	}

	configRaw := ""
	if v, ok := envLookup(hostEnv, "CODEBUDDY_CONFIG_DIR"); ok && strings.TrimSpace(v) != "" {
		configRaw = strings.TrimSpace(v)
	} else {
		configRaw = filepath.Join(homeDir, ".codebuddy")
	}
	configDir, err := cleanHostAbsPath(configRaw, "config dir")
	if err != nil {
		return HostCodeBuddyPaths{}, err
	}
	localRaw := ""
	if v, ok := envLookup(hostEnv, "LOCALAPPDATA"); ok && strings.TrimSpace(v) != "" {
		localRaw = strings.TrimSpace(v)
	} else {
		localRaw = filepath.Join(homeDir, "AppData", "Local")
	}
	localAppData, err := cleanHostAbsPath(localRaw, "local app data")
	if err != nil {
		return HostCodeBuddyPaths{}, err
	}
	authDir := filepath.Join(localAppData, "CodeBuddyExtension", "Data", "Public", "auth")
	return HostCodeBuddyPaths{
		HomeDir:      homeDir,
		ConfigDir:    configDir,
		AuthDir:      authDir,
		AuthFile:     filepath.Join(authDir, codeBuddyAuthFileName),
		ModelsFile:   filepath.Join(configDir, "models.json"),
		SettingsFile: filepath.Join(configDir, "settings.json"),
	}, nil
}

// CodeBuddyProjectSlug 计算 CodeBuddy CLI 在该 workDir 下使用的 projects 子目录名。
//
// 与 CodeBuddy `PathUtils.compressPath(canonicalizeStorePath(workDir))` 一致：
//   - 先 realpath：有 reparse/junction 时跟随真实目标（沙箱数据根可能是 junction，如 ~/.pieqi/workspace）；
//     无 reparse 的 Windows 路径保留输入大小写（Node fs.realpathSync 实测行为）；
//   - 再按 normalizeWorkspacePathBase / compressWorkspacePathName 规范化、超长截断+哈希。
func CodeBuddyProjectSlug(workDir string) (string, error) {
	raw := strings.TrimSpace(workDir)
	if raw == "" {
		return "", errors.New("sandbox codebuddy slug: work dir is required")
	}
	if strings.ContainsRune(raw, 0) {
		return "", errors.New("sandbox codebuddy slug: work dir contains NUL")
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", errors.New("sandbox codebuddy slug: work dir is not absolute")
	}
	abs = filepath.Clean(abs)
	canonical := abs
	hasReparse := false
	if rep, rerr := pathIsReparsePoint(abs); rerr == nil && rep {
		hasReparse = true
	}
	if !hasReparse && len(AuthorizedReparseAncestors(abs)) > 0 {
		hasReparse = true
	}
	if hasReparse || runtime.GOOS != "windows" {
		if real, rerr := ResolveHostRealPathAllowMissing(abs); rerr == nil && strings.TrimSpace(real) != "" {
			canonical = filepath.Clean(real)
		}
	}
	return codebuddy.CompressProjectSlug(canonical)
}

// HostCodeBuddyProjectDir 计算并返回宿主 ~/.codebuddy/projects/<slug>（cleaned 绝对路径）。
func HostCodeBuddyProjectDir(paths HostCodeBuddyPaths, workDir string) (string, error) {
	if strings.TrimSpace(paths.ConfigDir) == "" {
		return "", errors.New("sandbox codebuddy project dir: config dir is required")
	}
	slug, err := CodeBuddyProjectSlug(workDir)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(slug, `/\`) || slug == "." || slug == ".." {
		return "", errors.New("sandbox codebuddy project dir: invalid slug")
	}
	dir := filepath.Join(paths.ConfigDir, "projects", slug)
	abs, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return "", errors.New("sandbox codebuddy project dir: not absolute")
	}
	return filepath.Clean(abs), nil
}

// EnsureHostCodeBuddyProjectDir 计算并确保宿主 ~/.codebuddy/projects/<slug> 目录存在（宿主侧预建）。
func EnsureHostCodeBuddyProjectDir(paths HostCodeBuddyPaths, workDir string) (string, error) {
	dir, err := HostCodeBuddyProjectDir(paths, workDir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("sandbox codebuddy project dir: %w", err)
	}
	return dir, nil
}

// TaskWorkDirForCodeBuddy 取任务 cwd（与 ACP SessionConfig.Cwd/CodeBuddy process cwd 一致）：优先 WorktreePath。
func TaskWorkDirForCodeBuddy(worktreePath, projectPath string) string {
	if strings.TrimSpace(worktreePath) != "" {
		return strings.TrimSpace(worktreePath)
	}
	return strings.TrimSpace(projectPath)
}

// ExistingHostCodeBuddyReadFiles 返回宿主三文件中存在且为普通文件的路径（auth/models/settings）。
// 缺失的文件不授读 ACE（CodeBuddy 打开时得到与宿主一致的 ENOENT）。
func ExistingHostCodeBuddyReadFiles(paths HostCodeBuddyPaths) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, p := range []string{paths.AuthFile, paths.ModelsFile, paths.SettingsFile} {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(p))
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		st, err := os.Stat(p)
		if err == nil && st.Mode().IsRegular() {
			out = append(out, filepath.Clean(p))
		}
	}
	return out
}

// CodeBuddyHostDenySpecs 返回当前 CodeBuddy 任务的宿主配置 deny 规格：
//   - 宿主 ~/.codebuddy：deny-read + deny-write，读 carve-out 三文件(位于其中的 models/settings)+当前 slug，
//     写 carve-out 仅当前 slug（含 memory 子目录）；
//   - 宿主 ~/.codebuddy/projects：父目录显式 deny-read/deny-write，carve-out 仅当前 slug；
//   - 宿主 ~/.codebuddy/memory：全局 memory 不可读写；
//   - 宿主 auth 文件（存在时）：只读（deny-write）。
//
// carve-out 语义：显式子路径允许由对应 allow ACE 保证（读 ACE / persistent 写根能力 SID）；
// SecretDenyManager 对同一 holder/Attempt 按 carve-out 放行，其余一律拒（含父目录本身、其他项目）。
func CodeBuddyHostDenySpecs(paths HostCodeBuddyPaths, projectDir string) ([]DenySpec, error) {
	configDir, err := cleanHostAbsPath(paths.ConfigDir, "config dir")
	if err != nil {
		return nil, err
	}
	projectDir, err = cleanHostAbsPath(projectDir, "project dir")
	if err != nil {
		return nil, err
	}
	modelsFile := filepath.Join(configDir, "models.json")
	settingsFile := filepath.Join(configDir, "settings.json")
	projectsDir := filepath.Join(configDir, "projects")
	memoryDir := filepath.Join(configDir, "memory")
	readExceptions := dedupeHostPaths([]string{modelsFile, settingsFile, projectDir})
	specs := []DenySpec{
		{
			Path:        configDir,
			DenyRead:    true,
			DenyWrite:   true,
			Reason:      hostCodeBuddyConfigDenyReason,
			ExceptRead:  readExceptions,
			ExceptWrite: []string{projectDir},
		},
		{
			Path:        projectsDir,
			DenyRead:    true,
			DenyWrite:   true,
			Reason:      hostCodeBuddyConfigDenyReason,
			ExceptRead:  []string{projectDir},
			ExceptWrite: []string{projectDir},
		},
		{
			Path:      memoryDir,
			DenyRead:  true,
			DenyWrite: true,
			Reason:    hostCodeBuddyConfigDenyReason,
		},
	}
	if strings.TrimSpace(paths.AuthFile) != "" {
		if st, statErr := os.Stat(paths.AuthFile); statErr == nil && st.Mode().IsRegular() {
			specs = append(specs, DenySpec{
				Path:      filepath.Clean(paths.AuthFile),
				DenyWrite: true,
				Reason:    hostCodeBuddyAuthDenyReason,
			})
		}
	}
	return specs, nil
}

func dedupeHostPaths(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(s))
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, filepath.Clean(s))
	}
	return out
}

// TaskPrivateAuthViewDir 返回私有根内 CodeBuddy 认证目录的视图路径（junction 链接点）。
func TaskPrivateAuthViewDir(privateRoot string) string {
	return filepath.Join(privateRoot, "home", "AppData", "Local", "CodeBuddyExtension", "Data", "Public", "auth")
}

// TaskPrivateAuthViewFile 返回私有根内 CodeBuddy 认证文件的视图路径（通过 junction 直达宿主文件）。
func TaskPrivateAuthViewFile(privateRoot string) string {
	return filepath.Join(TaskPrivateAuthViewDir(privateRoot), codeBuddyAuthFileName)
}
