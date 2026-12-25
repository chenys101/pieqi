package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/agent"
	"pieqi/internal/codebuddy"
	"pieqi/internal/model"
)

// M3 3.2 架构裁决（2026-12-19，方案 B：最小写面）：
// 保留每任务私有根本身不变，不把整个 TaskPrivateRoot 授写；仅把 agent 必需的状态写入子目录
// 作为该 Attempt 的附加写根加入 LeasePlan。2026-12-25：CodeBuddy 状态写入改为宿主
// ~/.codebuddy/projects/<slug>（由 TaskStateWriteRootsForTask 分派），非 CodeBuddy 保持本文件规则。
//
// 允许写（每任务私有根内相对路径）：
//   - home/.codebuddy/projects：CodeBuddy ACP 会话 JSONL/项目状态目录（真机探针：
//     session/new 前需 mkdir，prompt 写 <projects>/<slug>/<session>.jsonl）。
//   - tmp：任务临时目录（BuildTaskEnv 的 TEMP/TMP/TMPDIR 合同）；仅任务内临时文件，
//     不含任何宿主凭据/配置。
//
// 保持只读（禁止出现在写根）：
//   - 宿主预置只读副本：home/AppData/Local/CodeBuddyExtension/Data/Public/auth/...、
//     home/.codebuddy/models.json、home/.codebuddy/settings.json；
//   - 隔离 git 配置 gitconfig/gitconfig-system；
//   - 私有根内其余目录（HOME、.claude、.config/.cache/.local、APPDATA 其他路径）。
var sandboxTaskStateWriteRelDirs = []string{
	filepath.Join("home", ".codebuddy", "projects"),
	"tmp",
}

// TaskStateWriteRoots 返回某任务 Attempt 的私有根状态写目录（宿主持有路径）；
// 调用时宿主先确保这些目录存在（srt-win exec 缺路径不会自建），供 LeasePlan
// 物化与 transport --write-root 使用。路径唯一属于本任务/Attempt，不与其他
// 任务或共享 git roots 相交。
func TaskStateWriteRoots(dataRoot, taskID string, attempt int) ([]string, error) {
	dataRoot = strings.TrimSpace(dataRoot)
	taskID = strings.TrimSpace(taskID)
	if dataRoot == "" {
		return nil, errors.New("sandbox state write roots: data root is required")
	}
	if taskID == "" {
		return nil, errors.New("sandbox state write roots: task id is required")
	}
	privateRoot := TaskPrivateRoot(dataRoot, taskID, attempt)
	if abs, err := filepath.Abs(privateRoot); err == nil {
		privateRoot = abs
	}
	privateRoot = filepath.Clean(privateRoot)
	out := make([]string, 0, len(sandboxTaskStateWriteRelDirs))
	for _, rel := range sandboxTaskStateWriteRelDirs {
		p := filepath.Join(privateRoot, rel)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, fmt.Errorf("sandbox state write roots: mkdir %s: %w", p, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// TaskStateWriteRootsForTask 按 agent 类型返回任务状态写根（宿主预建）：
//   - CodeBuddy：宿主 ~/.codebuddy/projects/<当前项目 slug>（含 memory/）+ 私有 tmp；
//     不再授写私有根内 home/.codebuddy/projects（配置已改为直读宿主，写面最小化）。
//   - qoder/dsh/cursor/claude：私有根内各自的 HOME 状态目录（home/.qoder、home/.dsh、
//     home/.cursor、home/.claude）+ 私有 tmp；认证/配置由 BuildTaskEnv 首次从宿主播种到
//     这些私有目录（不写宿主），会话/缓存也落在私有根内，任务间隔离。
//   - 其他未知 agent：保持原有私有根状态目录行为（home/.codebuddy/projects + tmp）。
func TaskStateWriteRootsForTask(dataRoot string, hostEnv []string, task *model.Task) ([]string, error) {
	if task == nil {
		return nil, errors.New("sandbox state write roots: task is nil")
	}
	agentName := strings.ToLower(strings.TrimSpace(task.Agent))
	if agentName == codebuddy.AgentType {
		if strings.TrimSpace(task.ID) == "" {
			return nil, errors.New("sandbox state write roots: task id is required")
		}
		paths, err := ResolveHostCodeBuddyPaths(hostEnv)
		if err != nil {
			return nil, err
		}
		workDir := TaskWorkDirForCodeBuddy(task.WorktreePath, task.ProjectPath)
		if workDir == "" {
			return nil, errors.New("sandbox state write roots: codebuddy task work dir is empty")
		}
		projectDir, err := EnsureHostCodeBuddyProjectDir(paths, workDir)
		if err != nil {
			return nil, err
		}
		privateRoot := TaskPrivateRoot(dataRoot, task.ID, task.EffectiveAttempt())
		if abs, aerr := filepath.Abs(privateRoot); aerr == nil {
			privateRoot = abs
		}
		tmpDir := filepath.Join(filepath.Clean(privateRoot), "tmp")
		if err := os.MkdirAll(tmpDir, 0o700); err != nil {
			return nil, fmt.Errorf("sandbox state write roots: mkdir %s: %w", tmpDir, err)
		}
		return []string{filepath.Clean(projectDir), tmpDir}, nil
	}
	if rel, ok := agentPrivateStateDir(agentName); ok {
		return taskPrivateAgentWriteRoots(dataRoot, task, rel)
	}
	return TaskStateWriteRoots(dataRoot, task.ID, task.EffectiveAttempt())
}

// agentPrivateStateDir 返回各 agent 在私有 HOME 下的状态目录名。
func agentPrivateStateDir(agentName string) (string, bool) {
	switch agentName {
	case agent.AgentQoder:
		return ".qoder", true
	case agent.AgentDsh:
		return ".dsh", true
	case agent.AgentCursor:
		return ".cursor", true
	case agent.AgentClaude:
		return ".claude", true
	}
	return "", false
}

func taskPrivateAgentWriteRoots(dataRoot string, task *model.Task, relDir string) ([]string, error) {
	if strings.TrimSpace(task.ID) == "" {
		return nil, errors.New("sandbox state write roots: task id is required")
	}
	privateRoot := TaskPrivateRoot(dataRoot, task.ID, task.EffectiveAttempt())
	if abs, aerr := filepath.Abs(privateRoot); aerr == nil {
		privateRoot = abs
	}
	privateRoot = filepath.Clean(privateRoot)
	relDirs := []string{filepath.Join("home", relDir)}
	if relDir == ".cursor" {
		// CursorExtra ACP 代理会在 APPDATA\Cursor 写 hook/日志/状态（私有副本，非宿主）。
		relDirs = append(relDirs, filepath.Join("home", "AppData", "Roaming", "Cursor"))
	}
	out := make([]string, 0, len(relDirs)+1)
	for _, rel := range relDirs {
		d := filepath.Join(privateRoot, rel)
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("sandbox state write roots: mkdir %s: %w", d, err)
		}
		out = append(out, d)
	}
	tmpDir := filepath.Join(privateRoot, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return nil, fmt.Errorf("sandbox state write roots: mkdir %s: %w", tmpDir, err)
	}
	out = append(out, tmpDir)
	return out, nil
}
