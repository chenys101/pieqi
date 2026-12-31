package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/agent"
	"pieqi/internal/codebuddy"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// CodeBuddy 宿主状态面接线（2026-12-25，2026-12-25 二改去整目录 deny）：
//   - 读根：宿主 auth/models.json/settings.json（存在时，精确文件读租约；不复制）；
//   - 写根：宿主 ~/.codebuddy/projects/<当前项目 slug>（shared，含 memory/）；
//   - 宿主 ~/.codebuddy 及其 projects/memory/三文件均不做 ACL deny：无 ACE 即 OS 默认拒绝读写；
//     三文件仅授读 ACE（写拒绝由无写 ACE + write-restricted token + 写根白名单保证），
//     避免 srt-win stamp 的父目录 (OI)(CI)(DC) 继承传播（实测让物化多花 ~5.6s）；
//   - 宿主导入路径只来自宿主配置的 HostEnv，不接受 agent 输入。

func isCodeBuddySandboxTask(task *model.Task) bool {
	return task != nil && task.IsSandbox() &&
		strings.EqualFold(strings.TrimSpace(task.Agent), codebuddy.AgentType)
}

func (rt *SandboxRuntime) codeBuddyHostPaths() (sandbox.HostCodeBuddyPaths, error) {
	if rt == nil {
		return sandbox.HostCodeBuddyPaths{}, errors.New("sandbox runtime is nil")
	}
	return sandbox.ResolveHostCodeBuddyPaths(rt.hostEnv)
}

func codeBuddyTaskWorkDir(task *model.Task) string {
	if task == nil {
		return ""
	}
	return sandbox.TaskWorkDirForCodeBuddy(task.WorktreePath, task.ProjectPath)
}

func (rt *SandboxRuntime) codeBuddyHostProjectDir(paths sandbox.HostCodeBuddyPaths, task *model.Task) (string, error) {
	workDir := codeBuddyTaskWorkDir(task)
	if workDir == "" {
		return "", errors.New("sandbox codebuddy: task work dir is empty")
	}
	return sandbox.EnsureHostCodeBuddyProjectDir(paths, workDir)
}

// taskReadRoots 返回任务读租约根：本 Attempt 私有根 + CodeBuddy 宿主三文件（存在时）。
func (rt *SandboxRuntime) taskReadRoots(task *model.Task, createPrivate bool) ([]string, error) {
	if rt == nil || task == nil {
		return nil, errors.New("sandbox read roots: runtime/task is nil")
	}
	root := sandbox.TaskPrivateRoot(rt.dataRoot, task.ID, task.EffectiveAttempt())
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	if createPrivate {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return nil, err
		}
	}
	out := []string{root}
	// 宿主 Go 模块缓存只读租约根：与 BuildTaskEnv 共用 ResolveHostGoModCache 口径
	// （同一 hostEnv 快照），仅存在且为目录时加入；解析不出/不存在 fail-closed 不授予。
	out = append(out, rt.sharedReadRootsForLease(task)...)
	if isCodeBuddySandboxTask(task) {
		paths, err := rt.codeBuddyHostPaths()
		if err != nil {
			return nil, err
		}
		out = append(out, sandbox.ExistingHostCodeBuddyReadFiles(paths)...)
	}
	return out, nil
}

// sharedReadRootsForLease 返回跨任务/跨 Attempt 共享的宿主只读租约根：
//   - 宿主 Go 模块缓存（GOMODCACHE）：同机所有沙箱任务共用同一份只读模块缓存；
//   - cursor-agent 安装目录（仅 cursor 任务）。
//
// 这些目录属于 host 级只读资源，会进入多个并行沙箱任务（含池预置 Lease 与冷启动任务）
// 的 LeasePlan；必须在 SharedPaths 里标记 Shared=true，否则第二个 Attempt 在
// claimGrantRoot 时会拿同一个非共享读根去撞已持有 Attempt，被 cross_attempt_root
// fail-closed 拒绝（2026-12-31 18:04 edd526f7 冷启动 vs 池预置 db089877 并发即此因）。
func (rt *SandboxRuntime) sharedReadRootsForLease(task *model.Task) []string {
	if rt == nil || task == nil || !task.IsSandbox() {
		return nil
	}
	var out []string
	if dir := sandbox.ResolveExistingHostGoModCache(rt.hostEnv); dir != "" {
		out = append(out, dir)
	}
	if dir := rt.cursorAgentReadDir(task); dir != "" {
		out = append(out, dir)
	}
	return out
}

// cursorAgentReadDir 返回 cursor 任务需要只读访问的宿主 CLI 安装目录
// （C:\Users\<user>\AppData\Local\cursor-agent：agent.cmd / node.exe / index.js）。
// 该目录位于用户目录下，srt-sandbox 默认无读 ACE；只授读（不授写），执行由
// write-restricted token + 写根约束。找不到返回空（由冷启动/认领门禁 fail-closed）。
func (rt *SandboxRuntime) cursorAgentReadDir(task *model.Task) string {
	if rt == nil || task == nil || !task.IsSandbox() ||
		!strings.EqualFold(strings.TrimSpace(task.Agent), agent.AgentCursor) {
		return ""
	}
	local := ""
	for _, kv := range rt.hostEnv {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		if strings.EqualFold(kv[:i], "LOCALAPPDATA") {
			local = strings.TrimSpace(kv[i+1:])
			break
		}
	}
	if local == "" {
		return ""
	}
	dir := filepath.Join(local, "cursor-agent")
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	return filepath.Clean(dir)
}

func (rt *SandboxRuntime) codeBuddySharedPaths(task *model.Task) ([]string, error) {
	if !isCodeBuddySandboxTask(task) {
		return nil, nil
	}
	paths, err := rt.codeBuddyHostPaths()
	if err != nil {
		return nil, err
	}
	projectDir, err := rt.codeBuddyHostProjectDir(paths, task)
	if err != nil {
		return nil, err
	}
	out := []string{projectDir}
	out = append(out, sandbox.ExistingHostCodeBuddyReadFiles(paths)...)
	return out, nil
}

// codeBuddyAuthorizedReparsePaths 授权宿主 CodeBuddy 路径（及私有 auth junction）自身的 reparse 祖先链：
// 这些路径均由宿主配置派生，不是 agent 输入；工作区内部新建 junction 仍拒绝。
func (rt *SandboxRuntime) codeBuddyAuthorizedReparsePaths(task *model.Task) []string {
	if rt == nil || !isCodeBuddySandboxTask(task) {
		return nil
	}
	paths, err := rt.codeBuddyHostPaths()
	if err != nil {
		return nil
	}
	candidates := []string{
		paths.ConfigDir,
		paths.ModelsFile,
		paths.SettingsFile,
		paths.AuthFile,
	}
	if workDir := codeBuddyTaskWorkDir(task); workDir != "" {
		if projectDir, perr := rt.codeBuddyHostProjectDir(paths, task); perr == nil {
			candidates = append(candidates, projectDir)
		}
	}
	privateRoot := sandbox.TaskPrivateRoot(rt.dataRoot, task.ID, task.EffectiveAttempt())
	candidates = append(candidates, sandbox.TaskPrivateAuthViewDir(privateRoot))
	var out []string
	seen := map[string]struct{}{}
	for _, p := range candidates {
		for _, anc := range sandbox.AuthorizedReparseAncestors(p) {
			key := strings.ToLower(filepath.Clean(anc))
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, anc)
		}
	}
	return out
}
