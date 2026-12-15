package core

import (
	"context"
	"errors"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// M2-9：core 侧沙箱任务 Filesystem Service 提供者。
//
// 生产接线由 main/租约物化提供显式 LeasePlan + TaskFilesystem；测试注入 fake/显式计划。
// 沙箱任务缺 provider 时必须 fail-closed（绝不回退裸 os.WriteFile）。非沙箱任务不调用。

type sandboxFSProvider func(task *model.Task) *sandbox.TaskFilesystem

type sandboxFileSystemAdapter struct {
	fs *sandbox.TaskFilesystem
}

func (a sandboxFileSystemAdapter) WriteTextFile(ctx context.Context, path string, content []byte) (string, error) {
	if a.fs == nil {
		return "", errors.New("sandbox filesystem service is not configured")
	}
	return a.fs.WriteFile(ctx, path, content)
}

func sandboxTaskFilesystem(provider sandboxFSProvider, task *model.Task) *sandbox.TaskFilesystem {
	if task == nil || !task.IsSandbox() || provider == nil {
		return nil
	}
	return provider(task)
}

func (tr *TaskRunner) sandboxFilesystem(task *model.Task) *sandbox.TaskFilesystem {
	if tr == nil {
		return nil
	}
	return sandboxTaskFilesystem(tr.sandboxFS, task)
}

// SetSandboxFilesystemProvider 注入沙箱任务 Filesystem Service 提供者（M2-9）。
// nil = 沙箱任务写入口 fail-closed；非沙箱行为不受影响。
func (tr *TaskRunner) SetSandboxFilesystemProvider(fn func(task *model.Task) *sandbox.TaskFilesystem) {
	if tr == nil {
		return
	}
	if fn == nil {
		tr.sandboxFS = nil
		return
	}
	tr.sandboxFS = sandboxFSProvider(fn)
}
