package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/codebuddy"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// CodeBuddy 宿主状态面接线（2026-12-25，2026-12-25 二改去整目录 deny）：
//   - 读根：宿主 auth/models.json/settings.json（存在时，精确文件读租约；不复制）；
//   - 写根：宿主 ~/.codebuddy/projects/<当前项目 slug>（shared，含 memory/）；
//   - 宿主 ~/.codebuddy 及其 projects/memory 等其它路径不做目录级 deny：它们没有
//     srt-sandbox 的 DACL ACE，OS 默认拒绝；仅对三份既有文件做单文件 deny-write
//     （见 sandbox.CodeBuddyHostDenySpecs），避免整目录继承 stamp 传播整棵树；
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
	if isCodeBuddySandboxTask(task) {
		paths, err := rt.codeBuddyHostPaths()
		if err != nil {
			return nil, err
		}
		out = append(out, sandbox.ExistingHostCodeBuddyReadFiles(paths)...)
	}
	return out, nil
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

func (rt *SandboxRuntime) codeBuddyDenySpecs(task *model.Task) ([]sandbox.DenySpec, error) {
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
	return sandbox.CodeBuddyHostDenySpecs(paths, projectDir)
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
