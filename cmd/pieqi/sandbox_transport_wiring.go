package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"pieqi/internal/agent/transport"
	"pieqi/internal/core"
)

// sandboxTransportFactoryFor 返回生产 ACP 传输工厂分派器（3.2 前置接线）：
//   - sandboxRuntime == nil（sandbox.enabled=false）：返回 nil，ACP 走默认 LocalFactory；
//   - 非任务场景（TaskID 为空，如标题/模型探测）：LocalFactory；
//   - 非沙箱任务：LocalFactory；
//   - 沙箱任务：按 task/Attempt 注入 SandboxPipeTransport（写根/拒绝列表来自已物化
//     LeasePlan 与显式 deny 策略）；任务不存在/Attempt 不匹配/配置缺失一律 fail-closed，
//     绝不静默回退 LocalTransport。
func sandboxTransportFactoryFor(rt *core.SandboxRuntime, store *core.TaskStore) transport.Factory {
	if rt == nil {
		return nil
	}
	return func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		taskID := strings.TrimSpace(spec.TaskID)
		if taskID == "" {
			return transport.LocalFactory(ctx, spec)
		}
		if store == nil {
			return nil, errors.New("sandbox transport: task store unavailable (fail-closed)")
		}
		task, ok := store.Get(taskID)
		if (!ok || task == nil) && rt != nil {
			// 池预置阶段只有池行（leaseID=未来 taskID），尚无 Task 记录。
			if pt, pok := rt.PoolLeaseTaskForTransport(taskID); pok {
				task, ok = pt, true
			}
		}
		if !ok || task == nil {
			return nil, fmt.Errorf("sandbox transport: task %s not found (fail-closed)", taskID)
		}
		if !task.IsSandbox() {
			return transport.LocalFactory(ctx, spec)
		}
		if spec.Attempt != task.EffectiveAttempt() {
			return nil, fmt.Errorf("sandbox transport: attempt mismatch for task %s (fail-closed)", taskID)
		}
		factory, err := rt.SandboxTransportFactory(task)
		if err != nil {
			return nil, err
		}
		return factory(ctx, spec)
	}
}
