package core

import "pieqi/internal/model"

// SetPermissionWireDecorator 注入可选的 PermissionWire 创建后钩子（默认 nil = 行为不变）。
//
// 生产 main 不调用它：权限链路默认仍是 NoSandbox + 无独立审计 sink。
// 用途是给隔离测试装配（如 internal/a1e2e 的 M3-1 A1 真机 harness）按任务注入
// 测试 sandbox 引擎（LeaseSandbox + MemoryLeaseManager）与 MemoryAuditSink，
// 不通过配置/HTTP 暴露任何测试后门，也不改变生产默认行为。
func (tr *TaskRunner) SetPermissionWireDecorator(fn func(task *model.Task, pw *PermissionWire)) {
	if tr == nil {
		return
	}
	tr.permWireMu.Lock()
	tr.permWireDecorator = fn
	tr.permWireMu.Unlock()
}

// applyPermissionWireDecorator 在 wire 创建并完成默认接线后、登记到 runner.wires 前调用。
func (tr *TaskRunner) applyPermissionWireDecorator(task *model.Task, pw *PermissionWire) {
	if tr == nil || pw == nil {
		return
	}
	tr.permWireMu.RLock()
	fn := tr.permWireDecorator
	tr.permWireMu.RUnlock()
	if fn != nil {
		fn(task, pw)
	}
}
