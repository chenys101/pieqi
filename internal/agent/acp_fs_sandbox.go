package agent

import "context"

// M2-9a：ACP 沙箱模式的宿主代写入口。
//
// agent 包不能 import internal/sandbox（sandbox 的 permission 依赖 agent，会形成循环），
// 因此这里定义最小注入接口；core/main 用 sandbox.TaskFilesystem 适配器注入到 SessionConfig。
// 沙箱任务下 WriteTextFile 必须经该接口完成 ValidateWrite → 同句柄写入；接口为 nil 时
// fail-closed，绝不回退到 M0-5 的裸 os.WriteFile 或未校验 guard 写盘。

// SandboxFileSystem 沙箱任务宿主代写服务（同句柄校验与写入由注入实现保证）。
type SandboxFileSystem interface {
	WriteTextFile(ctx context.Context, path string, content []byte) (canonicalPath string, err error)
}

// SetSandboxFileSystem 替换会话的沙箱文件服务（测试注入 / 运行时替换）。
func (a *ACPAgent) SetSandboxFileSystem(fs SandboxFileSystem) {
	if a == nil {
		return
	}
	a.sandboxFS = fs
}
