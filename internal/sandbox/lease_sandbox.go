package sandbox

import (
	"fmt"
	"strings"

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
		if !resourceMatches(g.Resource, req) {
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

// LeaseSandbox 租约驱动的 Sandbox.Check 实现。
//
// Enabled=false 或 Manager=nil（默认/无沙箱）恒 InLease：编排层对有无沙箱无感知。
// Enabled=true 且任务为沙箱任务时按「是否越权」判定（产品口径 2026-12-22）：
//   - 读类 / shell（含未分类）/ 租约写根内的文件写删移 → InLease（直接放行，不弹卡）；
//   - 租约写根之外的写删移 / shell 写意图路径越界 → OutOfLease（强制人工卡）；
//   - 其余资源按精确租约匹配（命中 InLease，否则 OutOfLease）。
//
// 非沙箱任务（task.IsSandbox()==false）恒 InLease：保持非沙箱分级审批完全不变。
type LeaseSandbox struct {
	Manager LeaseManager
	Enabled bool
	// Applier 可选：OutOfLease 获批后扩租约的物化入口（生产为 *LeaseApplyService，
	// 会同步落 ACL）。nil 时退回 Manager.Grant（仅记录租约、不落 ACL）。
	Applier LeaseGrantApplier
}

// LeaseGrantApplier 扩租约的物化接口（*LeaseApplyService 满足）。
type LeaseGrantApplier interface {
	Grant(g LeaseGrant) (uint64, error)
}

// NewLeaseSandbox 构造启用的租约判定 backend。
func NewLeaseSandbox(m LeaseManager) *LeaseSandbox {
	return &LeaseSandbox{Manager: m, Enabled: true}
}

func (s *LeaseSandbox) leaseRequest(task *model.Task, resource Resource, op Operation) LeaseCheckRequest {
	attempt := task.EffectiveAttempt()
	return LeaseCheckRequest{
		TaskID:        task.ID,
		LogicalTaskID: task.EffectiveLogicalTaskID(),
		Attempt:       attempt,
		Principal:     fmt.Sprintf("attempt:%s:%d", task.ID, attempt),
		Resource:      resource,
		Operation:     op,
		Consume:       true,
	}
}

// pathCovered 判断路径是否落在本任务活跃写根租约内（按 op 精确匹配操作 + 路径包含）。
func (s *LeaseSandbox) pathCovered(task *model.Task, path string, op Operation) bool {
	req := s.leaseRequest(task, Resource{Kind: "path", Value: path}, op)
	req.PathPrefix = true
	return s.Manager.CheckLease(req).Allowed
}

func (s *LeaseSandbox) Check(task *model.Task, req agent.PermissionRequest) Verdict {
	if s == nil || !s.Enabled || s.Manager == nil {
		return InLease
	}
	if task == nil {
		return OutOfLease
	}
	if !task.IsSandbox() {
		// 非沙箱任务不参与租约判定：审批行为与非沙箱模式逐字节一致。
		return InLease
	}
	op := strings.TrimSpace(req.CanonicalOp)
	// 1) 只读类一律 in-lease（沙箱不限制读）。
	if isReadOnlyCanonicalOp(op) || strings.EqualFold(strings.TrimSpace(req.ToolKind), "read") {
		return InLease
	}
	// 2) shell（含未分类）：写意图路径预判；未越界 → in-lease（写由 ACL 兜底）。
	if isShellLikeOp(op) || req.Unclassified {
		roots := taskLeaseRoots(s.Manager, task)
		if len(shellOutsideWritePaths(task, req, roots)) > 0 {
			return OutOfLease
		}
		return InLease
	}
	// 3) 文件写/删/移：路径包含匹配（目标必须在对应操作的写根租约子树内）。
	if isFileWriteCanonicalOp(op) {
		operation := OperationFromCanonicalOp(op)
		paths := make([]string, 0, len(req.Resources))
		for _, raw := range req.Resources {
			if p := resolveTaskPath(task, raw); p != "" {
				paths = append(paths, p)
			}
		}
		if len(paths) == 0 {
			return OutOfLease
		}
		for _, p := range paths {
			if !s.pathCovered(task, p, operation) {
				return OutOfLease
			}
		}
		return InLease
	}
	// 4) 其余（fetch / MCP / tool call 等）：保持精确租约匹配。
	res := s.Manager.CheckLease(s.leaseRequest(task, ResourceFromRequest(req), OperationFromCanonicalOp(op)))
	if res.Allowed {
		return InLease
	}
	return OutOfLease
}

func (s *LeaseSandbox) Grant(task *model.Task, req agent.PermissionRequest, scope Scope) error {
	if s == nil || !s.Enabled || s.Manager == nil || task == nil {
		return nil
	}
	if !task.IsSandbox() {
		return nil
	}
	grants, err := s.grantTargets(task, req, scope)
	if err != nil {
		return err
	}
	for _, g := range grants {
		if s.Applier != nil {
			if _, err := s.Applier.Grant(g); err != nil {
				return err
			}
			continue
		}
		if _, err := s.Manager.Grant(g); err != nil {
			return err
		}
	}
	return nil
}

// grantTargets 构造一次 OutOfLease 扩租约的目标租约（Grant 与 PrecheckGrant 同源，
// 保证「卡上展示的将扩权目录」与「批准时实际校验/落 ACL 的目录」一致）。
func (s *LeaseSandbox) grantTargets(task *model.Task, req agent.PermissionRequest, scope Scope) ([]LeaseGrant, error) {
	attempt := task.EffectiveAttempt()
	base := LeaseGrant{
		TaskID:        task.ID,
		LogicalTaskID: task.EffectiveLogicalTaskID(),
		Attempt:       attempt,
		Principal:     fmt.Sprintf("attempt:%s:%d", task.ID, attempt),
		TTL:           scope.TTL,
		MaxUses:       scope.MaxUses,
		PolicyVersion: PolicyVersion,
	}
	op := strings.TrimSpace(req.CanonicalOp)
	var grants []LeaseGrant
	switch {
	case isShellLikeOp(op) || req.Unclassified:
		// 扩租约只针对「越界的写意图路径」：授其最近既有目录根的写权限。
		roots := taskLeaseRoots(s.Manager, task)
		for _, p := range shellOutsideWritePaths(task, req, roots) {
			root := existingGrantRoot(p)
			if root == "" {
				return nil, fmt.Errorf("sandbox: no grantable root for out-of-lease path")
			}
			g := base
			g.Resource = Resource{Kind: "path", Value: root}
			g.Operation = OperationWrite
			grants = append(grants, g)
		}
	case isFileWriteCanonicalOp(op):
		operation := OperationFromCanonicalOp(op)
		for _, raw := range req.Resources {
			p := resolveTaskPath(task, raw)
			if p == "" {
				continue
			}
			root := existingGrantRoot(p)
			if root == "" {
				return nil, fmt.Errorf("sandbox: no grantable root for out-of-lease path")
			}
			g := base
			g.Resource = Resource{Kind: "path", Value: root}
			g.Operation = operation
			grants = append(grants, g)
		}
	default:
		g := base
		g.Resource = ResourceFromRequest(req)
		g.Operation = OperationFromCanonicalOp(op)
		grants = append(grants, g)
	}
	return grants, nil
}

// PrecheckGrant 在弹审批卡**之前**干跑扩租约的结构性校验（只读，不登记根、不落 ACL）：
// 与 Grant 同一套 grantTargets，逐条过 AttemptRegistry.CheckRoot。
//
// 为什么需要：cross_attempt_root 是硬边界（目标根属于其他 Attempt，人工批准也授不了）。
// 不预检就会弹一张「永远批不成」的卡：用户批准 → Grant fail-closed deny → 对端取消整轮
// （prompt cancelled）→ 任务失败（2026-12-30 0d926059 事故）。预检命中即 policy_deny，
// 不浪费人工审批；runner 层对 prompt cancelled 自动续跑并告知原因。
// 返回 nil 仅表示结构性可授权，不保证物化一定成功（ACL/secret 等仍在 Grant 时校验）。
func (s *LeaseSandbox) PrecheckGrant(task *model.Task, req agent.PermissionRequest) error {
	if s == nil || !s.Enabled || s.Manager == nil || task == nil || !task.IsSandbox() {
		return nil
	}
	provider, ok := s.Manager.(interface{ AttemptRegistry() *AttemptRegistry })
	if !ok {
		return nil
	}
	reg := provider.AttemptRegistry()
	if reg == nil {
		return nil
	}
	grants, err := s.grantTargets(task, req, Scope{})
	if err != nil {
		return err
	}
	for _, g := range grants {
		if !isPathResource(g.Resource) {
			continue
		}
		id := AttemptIdentity{LogicalTaskID: logicalTaskIDOrTaskID(g), TaskID: g.TaskID, Attempt: g.Attempt}.Normalize()
		if err := reg.CheckRoot(id, g.Resource.Value, claimRootResolveOptions(g.Resource.Value)); err != nil {
			return err
		}
	}
	return nil
}

// LeaseCheck 是 Sandbox.Check 的租约判定占位入口：无沙箱/nil 恒 InLease。
func LeaseCheck(sb Sandbox, task *model.Task, req agent.PermissionRequest) Verdict {
	if sb == nil {
		return InLease
	}
	return sb.Check(task, req)
}
