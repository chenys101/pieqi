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
// 约束（默认拒绝 + 精确授权）：
//   - 读面只有三份具体文件（LeasePlan 只对 auth/models.json/settings.json 授读 ACE）；
//     宿主 ~/.codebuddy 及其子目录/文件没有 srt-sandbox 的 DACL ACE，OS 层默认拒绝
//     读/列目录/写，因此不做整目录 deny（整目录 stamp 会带 (OI)(CI) 继承传播整棵
//     宿主配置树，实测单任务物化 2m36s 且 doctor 刷新超时）；
//   - 写面只有宿主 ~/.codebuddy/projects/<slug>（write root，含其下 memory/）；其余路径
//     同样因无 ACE/非写根被 OS 拒绝；
//   - 三份文件保留单文件 deny-write（只读保护，防止未来 ACL 放宽或误授写根）；
//   - 认证文件的宿主路径仍按 CodeBuddy FilePathServiceImpl：<homedir>/AppData/Local/...，
//     沙箱里 homedir 是私有根，因此在私有根建 auth 目录 junction 指向宿主 auth 目录（不复制文件）；
//   - 其它 CodeBuddy 配置/目录不开放给沙箱。

const (
	codeBuddyAuthFileName = "Tencent-Cloud.coding-copilot.info"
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

// 说明：不为宿主 CodeBuddy 配置生成任何 ACL deny 规格。
//   - 读面由 LeasePlan 的精确读 ACE（仅 auth/models.json/settings.json）授予；
//   - 写面仅由写根 projects/<slug> 授予；
//   - ~/.codebuddy 及其它子路径没有 srt-sandbox DACL ACE，OS 默认拒绝读写/列举；
//   - srt-win `acl stamp` 单个文件会在父目录 .codebuddy 上写 (OI)(CI)(DENY)(DC) 并
//     触发整棵子树继承传播（实测 3 个文件 deny 让单任务物化从 ~2.7s 涨到 ~5.6s），
//     且写拒绝已由「无写 ACE + write-restricted token + 写根白名单」保证，无需重复 stamp。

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
