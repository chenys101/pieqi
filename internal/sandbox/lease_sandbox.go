package sandbox

import (
	"fmt"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

func (m *MemoryLeaseManager) checkLeaseLocked(req LeaseCheckRequest) LeaseCheckResult {
	now := req.Now
	if now.IsZero() {
		now = m.clock()
	}
	attempt := req.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	res := LeaseCheckResult{Verdict: OutOfLease, CurrentRevision: m.revision}
	// M4-2：启用注册表时先校验请求身份是当前活跃 Attempt；退休/伪造旧 Attempt 一律拒绝
	// （即使请求仍携带旧 TaskID/Attempt 与旧 lease 匹配，也不能跨 Attempt 复用）。
	if m.attempts != nil {
		rid := AttemptIdentity{LogicalTaskID: req.LogicalTaskID, TaskID: req.TaskID, Attempt: req.Attempt}.Normalize()
		if err := m.attempts.CheckActive(rid); err != nil {
			res.Reason = ReasonCode(err)
			if res.Reason == "" {
				res.Reason = ReasonAttemptInactive
			}
			return res
		}
	}
	for _, id := range m.order {
		e, ok := m.leases[id]
		if !ok || e.state != LeaseActive {
			continue
		}
		g := e.grant
		if g.TaskID != req.TaskID || g.Attempt != attempt {
			continue
		}
		// M4-1：执行身份绑定 (LogicalTaskID, Attempt)；旧数据缺省回退 TaskID。
		if req.LogicalTaskID != "" && logicalTaskIDOrTaskID(g) != req.LogicalTaskID {
			continue
		}
		if req.Principal != "" && g.Principal != req.Principal {
			continue
		}
		if req.Resource.Kind != "" && g.Resource.Kind != req.Resource.Kind {
			continue
		}
		if g.Resource.Value != req.Resource.Value {
			continue
		}
		if g.Operation != req.Operation {
			continue
		}
		res.LeaseID = id
		res.AppliedRevision = e.appliedRevision
		// 仅 applied == current 放行。
		if e.appliedRevision != m.revision {
			res.Reason = "stale_revision"
			return res
		}
		// TTL 到期拒绝。
		if !e.expiresAt.IsZero() && !now.Before(e.expiresAt) {
			res.Reason = "lease_expired"
			return res
		}
		// MaxUses 到期拒绝。
		if g.MaxUses > 0 && e.used >= g.MaxUses {
			res.Reason = "max_uses_exhausted"
			return res
		}
		if req.Consume {
			e.used++
			e.updatedAt = now
		}
		res.Allowed = true
		res.Verdict = InLease
		return res
	}
	res.Reason = "no_matching_lease"
	return res
}

// CheckLease 按 revision/身份/资源/操作/TTL/MaxUses 判定。
func (m *MemoryLeaseManager) CheckLease(req LeaseCheckRequest) LeaseCheckResult {
	if m == nil {
		return LeaseCheckResult{Verdict: OutOfLease, Reason: "no_manager"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.checkLeaseLocked(req)
}

// LeaseStatusOf 返回单条租约状态（诊断/测试）。
func (m *MemoryLeaseManager) LeaseStatusOf(leaseID string) (LeaseStatus, bool) {
	if m == nil {
		return LeaseStatus{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.leases[leaseID]
	if !ok {
		return LeaseStatus{}, false
	}
	return LeaseStatus{
		LeaseID:         leaseID,
		State:           e.state,
		Used:            e.used,
		MaxUses:         e.grant.MaxUses,
		AppliedRevision: e.appliedRevision,
		CurrentRevision: m.revision,
		ExpiresAt:       e.expiresAt,
	}, true
}

// OperationFromCanonicalOp 把 Resolver 的 CanonicalOp 映射为租约操作。
func OperationFromCanonicalOp(op string) Operation {
	switch op {
	case OpFSRead, OpFSSearch, OpToolRead:
		return OperationRead
	case OpFSWrite:
		return OperationWrite
	case OpFSDelete:
		return OperationDelete
	case OpFSMove:
		return OperationMove
	case OpShellExec, OpGitExec:
		return OperationExec
	case OpNetFetch:
		return OperationNetwork
	case OpMCPCall, OpToolCall, OpModeSwitch:
		return OperationRead
	default:
		return Operation(string(op))
	}
}

// ResourceFromRequest 从已分类请求提取首资源（无资源时退到工具名）。
func ResourceFromRequest(req agent.PermissionRequest) Resource {
	kind := "resource"
	op := req.CanonicalOp
	switch {
	case op == OpShellExec || op == OpGitExec:
		kind = "command"
	case op == OpNetFetch:
		kind = "network"
	case op == OpMCPCall || op == OpToolCall || op == OpToolRead:
		kind = "tool"
	case len(op) >= 3 && op[:3] == "fs.":
		kind = "path"
	}
	val := ""
	if len(req.Resources) > 0 {
		val = req.Resources[0]
	}
	if val == "" {
		val = req.ToolTitle
	}
	return Resource{Kind: kind, Value: val}
}

// LeaseSandbox 租约驱动的 Sandbox.Check 占位实现（M1-5）。
//
// Enabled=false 或 Manager=nil（默认/无沙箱）恒 InLease：编排层对有无沙箱无感知。
// Enabled=true 时按 revision/身份/资源/操作/TTL/MaxUses 判定：命中放行 InLease，
// 否则 OutOfLease（强制人工卡，不直接 Forbidden）。
type LeaseSandbox struct {
	Manager LeaseManager
	Enabled bool
}

// NewLeaseSandbox 构造启用的租约判定 backend。
func NewLeaseSandbox(m LeaseManager) *LeaseSandbox {
	return &LeaseSandbox{Manager: m, Enabled: true}
}

func (s *LeaseSandbox) Check(task *model.Task, req agent.PermissionRequest) Verdict {
	if s == nil || !s.Enabled || s.Manager == nil {
		return InLease
	}
	if task == nil {
		return OutOfLease
	}
	attempt := task.EffectiveAttempt()
	res := s.Manager.CheckLease(LeaseCheckRequest{
		TaskID:        task.ID,
		LogicalTaskID: task.EffectiveLogicalTaskID(),
		Attempt:       attempt,
		Principal:     fmt.Sprintf("attempt:%s:%d", task.ID, attempt),
		Resource:      ResourceFromRequest(req),
		Operation:     OperationFromCanonicalOp(req.CanonicalOp),
		Consume:       true,
	})
	if res.Allowed {
		return InLease
	}
	return OutOfLease
}

func (s *LeaseSandbox) Grant(task *model.Task, req agent.PermissionRequest, scope Scope) error {
	if s == nil || !s.Enabled || s.Manager == nil || task == nil {
		return nil
	}
	attempt := task.EffectiveAttempt()
	_, err := s.Manager.Grant(LeaseGrant{
		TaskID:        task.ID,
		LogicalTaskID: task.EffectiveLogicalTaskID(),
		Attempt:       attempt,
		Principal:     fmt.Sprintf("attempt:%s:%d", task.ID, attempt),
		Resource:      ResourceFromRequest(req),
		Operation:     OperationFromCanonicalOp(req.CanonicalOp),
		TTL:           scope.TTL,
		MaxUses:       scope.MaxUses,
		PolicyVersion: PolicyVersion,
	})
	return err
}

// LeaseCheck 是 Sandbox.Check 的租约判定占位入口：无沙箱/nil 恒 InLease。
func LeaseCheck(sb Sandbox, task *model.Task, req agent.PermissionRequest) Verdict {
	if sb == nil {
		return InLease
	}
	return sb.Check(task, req)
}
