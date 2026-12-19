package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// M3 3.2 架构裁决（2026-12-19，方案 B：最小写面）：
// 保留每任务私有根本身不变，不把整个 TaskPrivateRoot 授写；仅把 CodeBuddy
// 必需的状态写入子目录作为该 Attempt 的附加写根加入 LeasePlan。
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
