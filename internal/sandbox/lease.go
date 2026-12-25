package sandbox

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// M1-5：LeasePlan / LeaseGrant 契约与 revision 语义。
//
// 冻结口径（v5 / M0-0 §9.1）：
//   - LeaseGrant 绑定 TaskID + Attempt + Principal + Resource + Operation + TTL/MaxUses/PolicyVersion；
//   - Grant/Revoke 同步返回 applied revision；仅 applied == current 放行；
//   - apply 失败 fail-closed；TTL/MaxUses 到期拒绝；重复 Grant/Revoke 幂等；
//   - 本批为内存实现（契约/状态机/单测）；sandbox_leases SQLite 持久化与重启对账留 M2-4/M5-6。

// Operation 租约操作类型。
type Operation string

const (
	OperationRead    Operation = "read"
	OperationWrite   Operation = "write"
	OperationDelete  Operation = "delete"
	OperationMove    Operation = "move"
	OperationExec    Operation = "exec"
	OperationNetwork Operation = "network"
	OperationConnect Operation = "connect"
)

// Resource 租约资源（路径/命令/网络/工具等）。
type Resource struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

func (r Resource) String() string {
	if r.Kind == "" {
		return r.Value
	}
	return r.Kind + ":" + r.Value
}

// LeaseGrant 一条租约授权（绑定逻辑身份与资源操作）。
type LeaseGrant struct {
	LeaseID       string        `json:"lease_id"`
	LogicalTaskID string        `json:"logical_task_id,omitempty"`
	TaskID        string        `json:"task_id"`
	Attempt       int           `json:"attempt"`
	Principal     string        `json:"principal"`
	Resource      Resource      `json:"resource"`
	Operation     Operation     `json:"operation"`
	TTL           time.Duration `json:"ttl"`
	MaxUses       int           `json:"max_uses"`
	PolicyVersion string        `json:"policy_version"`
	// Shared 标记该写根为「共享项目根」（project_root 布局的沙箱任务直接在工作区根跑）：
	// 同一 canonical 根允许被不同 LogicalTaskID 的 Attempt 共同持有（多个单任务/多条 IM
	// 消息共享同一项目根）；包含/别名关系仍拒绝，worktree 布局根仍独占。
	Shared bool `json:"shared,omitempty"`
}

// LeasePlan pieqi 持有的带 revision 的租约计划（单一真相）。
type LeasePlan struct {
	Revision uint64       `json:"revision"`
	Grants   []LeaseGrant `json:"grants,omitempty"`
}

// LeaseState 租约状态（对齐 M0-0 sandbox_leases.state 枚举）。
type LeaseState string

const (
	LeasePending LeaseState = "pending"
	LeaseActive  LeaseState = "active"
	LeaseRevoked LeaseState = "revoked"
	LeaseExpired LeaseState = "expired"
	LeaseOrphan  LeaseState = "orphan"
)

// LeaseStatus 单条租约的当前状态（只读查询/诊断）。
type LeaseStatus struct {
	LeaseID         string     `json:"lease_id"`
	State           LeaseState `json:"state"`
	Used            int        `json:"used"`
	MaxUses         int        `json:"max_uses"`
	AppliedRevision uint64     `json:"applied_revision"`
	CurrentRevision uint64     `json:"current_revision"`
	ExpiresAt       time.Time  `json:"expires_at,omitempty"`
}

// LeaseCheckRequest 一次租约校验输入。
type LeaseCheckRequest struct {
	TaskID        string
	LogicalTaskID string
	Attempt       int
	Principal     string
	Resource      Resource
	Operation     Operation
	Now           time.Time
	// Consume 为 true 时本次放行计入 MaxUses（到期后下次拒绝）。
	Consume bool
	// PathPrefix 为 true 且双方资源均为 path 类时，租约资源按"写根目录"做包含匹配
	// （请求路径落在租约根目录子树内即命中）；默认 false 保持精确相等匹配。
	// 用于审批链 InLease/OutOfLease 判定：租约资源是根目录（如 D:\repo），
	// 而 fs.write 等请求资源是具体文件路径（D:\repo\a.txt）。
	PathPrefix bool
}

// resourceMatches 判断一条租约资源是否覆盖本次请求资源。
func resourceMatches(g Resource, req LeaseCheckRequest) bool {
	if req.Resource.Kind != "" && g.Kind != req.Resource.Kind {
		return false
	}
	if req.PathPrefix && isPathResource(g) && isPathResource(req.Resource) {
		return pathWithin(req.Resource.Value, g.Value)
	}
	return g.Value == req.Resource.Value
}

// LeaseCheckResult 一次租约校验结果。
type LeaseCheckResult struct {
	Allowed         bool
	Verdict         Verdict
	LeaseID         string
	Reason          string
	AppliedRevision uint64
	CurrentRevision uint64
}

// 哨兵错误。
var (
	ErrStaleRevision = errors.New("sandbox: stale applied revision")
	ErrLeaseInvalid  = errors.New("sandbox: invalid lease grant")
	ErrLeaseConflict = errors.New("sandbox: lease conflict")
)

// PlanGranter 可选的原子整份计划授予接口（M5-6 自动物化使用）：
// 一次性校验全部 grant、在单个 revision 内持久化/生效，任一失败不改计划/revision。
// 不加入 LeaseManager 以保持既有接口/测试替身兼容。
type PlanGranter interface {
	GrantPlan(grants []LeaseGrant) (applied uint64, err error)
}

// LeaseManager 租约计划管理器（内存实现 + 后续持久化/对账替换点）。
type LeaseManager interface {
	Plan() LeasePlan
	CurrentRevision() uint64
	// Grant 申请租约：成功/幂等返回 applied revision；apply 失败返回 error 且不改计划（fail-closed）。
	Grant(g LeaseGrant) (applied uint64, err error)
	// Revoke 撤销租约：成功/幂等（不存在/已撤销）返回 applied revision。
	Revoke(leaseID string) (applied uint64, err error)
	// RevokeTask 按 (TaskID, Attempt) 撤销（Attempt<=0 表示该任务全部 Attempt）。
	RevokeTask(taskID string, attempt int) (applied uint64, err error)
	// ValidateApplied 仅 applied == current 放行；否则返回 ErrStaleRevision。
	ValidateApplied(applied uint64) error
	// CheckLease 按 revision/身份/资源/操作/TTL/MaxUses 判定是否在租约内。
	CheckLease(req LeaseCheckRequest) LeaseCheckResult
}

type leaseEntry struct {
	grant           LeaseGrant
	state           LeaseState
	revision        uint64
	appliedRevision uint64
	used            int
	expiresAt       time.Time
	createdAt       time.Time
	updatedAt       time.Time
}

// MemoryLeaseManager 内存租约实现（单进程）；now 可注入用于 TTL 单测。
type MemoryLeaseManager struct {
	mu       sync.Mutex
	now      func() time.Time
	revision uint64
	leases   map[string]*leaseEntry
	order    []string
	// M4-2：可选 Attempt 身份/根归属注册表；nil 时保持 M1-5 旧行为。
	attempts *AttemptRegistry
}

// NewMemoryLeaseManager 构造内存租约管理器；nowFn 为 nil 时用 time.Now。
func NewMemoryLeaseManager(nowFn func() time.Time) *MemoryLeaseManager {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &MemoryLeaseManager{
		now:    nowFn,
		leases: make(map[string]*leaseEntry),
	}
}

// NewMemoryLeaseManagerWithAttempts 构造带 AttemptRegistry 的租约管理器（M4-2）。
func NewMemoryLeaseManagerWithAttempts(nowFn func() time.Time, reg *AttemptRegistry) *MemoryLeaseManager {
	m := NewMemoryLeaseManager(nowFn)
	m.attempts = reg
	return m
}

// SetAttemptRegistry 设置 Attempt 注册表（构造后接线用；nil 清除）。
func (m *MemoryLeaseManager) SetAttemptRegistry(reg *AttemptRegistry) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.attempts = reg
	m.mu.Unlock()
}

// AttemptRegistry 返回当前 Attempt 注册表（可能为 nil）。
func (m *MemoryLeaseManager) AttemptRegistry() *AttemptRegistry {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts
}

func (m *MemoryLeaseManager) clock() time.Time {
	if m == nil || m.now == nil {
		return time.Now()
	}
	return m.now()
}

// Plan 返回当前计划快照（revision + 活跃租约副本）。
func (m *MemoryLeaseManager) Plan() LeasePlan {
	if m == nil {
		return LeasePlan{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	plan := LeasePlan{Revision: m.revision}
	for _, id := range m.order {
		e, ok := m.leases[id]
		if !ok || e.state != LeaseActive {
			continue
		}
		plan.Grants = append(plan.Grants, e.grant)
	}
	return plan
}

// CurrentRevision 返回当前计划 revision。
func (m *MemoryLeaseManager) CurrentRevision() uint64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

func leaseIDFor(g LeaseGrant) string {
	if strings.TrimSpace(g.LeaseID) != "" {
		return strings.TrimSpace(g.LeaseID)
	}
	return fmt.Sprintf("lease:%s:%d:%s:%s:%s", g.TaskID, g.Attempt, g.Principal, g.Resource.String(), g.Operation)
}

func validateGrant(g *LeaseGrant) error {
	if g == nil {
		return ErrLeaseInvalid
	}
	g.LogicalTaskID = strings.TrimSpace(g.LogicalTaskID)
	g.TaskID = strings.TrimSpace(g.TaskID)
	g.Principal = strings.TrimSpace(g.Principal)
	g.Resource.Value = strings.TrimSpace(g.Resource.Value)
	g.Operation = Operation(strings.TrimSpace(string(g.Operation)))
	g.PolicyVersion = strings.TrimSpace(g.PolicyVersion)
	if g.Attempt <= 0 {
		g.Attempt = 1
	}
	// M4-1：LogicalTaskID 为 (LogicalTaskID, Attempt) 执行身份的一部分；旧数据缺省回退 TaskID。
	if g.LogicalTaskID == "" {
		g.LogicalTaskID = g.TaskID
	}
	if g.TaskID == "" || g.Principal == "" || g.Resource.Value == "" || g.Operation == "" {
		return fmt.Errorf("%w: task_id/principal/resource/operation required", ErrLeaseInvalid)
	}
	if g.MaxUses < 0 {
		return fmt.Errorf("%w: max_uses must be >= 0", ErrLeaseInvalid)
	}
	if g.TTL < 0 {
		return fmt.Errorf("%w: ttl must be >= 0", ErrLeaseInvalid)
	}
	if g.LeaseID == "" {
		g.LeaseID = leaseIDFor(*g)
	}
	return nil
}

// logicalTaskIDOrTaskID 返回租约的逻辑任务 ID；旧数据缺省回退 TaskID（与 model.Task.EffectiveLogicalTaskID 一致）。
func logicalTaskIDOrTaskID(g LeaseGrant) string {
	if id := strings.TrimSpace(g.LogicalTaskID); id != "" {
		return id
	}
	return strings.TrimSpace(g.TaskID)
}

func sameGrant(a, b LeaseGrant) bool {
	return a.LeaseID == b.LeaseID &&
		logicalTaskIDOrTaskID(a) == logicalTaskIDOrTaskID(b) &&
		a.TaskID == b.TaskID &&
		a.Attempt == b.Attempt &&
		a.Principal == b.Principal &&
		a.Resource == b.Resource &&
		a.Operation == b.Operation &&
		a.TTL == b.TTL &&
		a.MaxUses == b.MaxUses &&
		a.PolicyVersion == b.PolicyVersion &&
		a.Shared == b.Shared
}

// bumpLocked 递增 revision 并把全部活跃租约的 appliedRevision 对齐到新 revision
// （模拟 sandboxd 成功物化整份 LeasePlan）。调用方持 m.mu。
func (m *MemoryLeaseManager) bumpLocked(now time.Time) uint64 {
	m.revision++
	for _, e := range m.leases {
		if e.state == LeaseActive {
			e.appliedRevision = m.revision
			e.updatedAt = now
		}
	}
	return m.revision
}

// Grant 申请/确认一条租约。重复相同 Grant 幂等（不递增 revision）。
func (m *MemoryLeaseManager) Grant(g LeaseGrant) (uint64, error) {
	if m == nil {
		return 0, ErrLeaseInvalid
	}
	if err := validateGrant(&g); err != nil {
		return m.CurrentRevision(), err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// M4-2：租约身份绑定活跃 Attempt + 根归属（跨 Attempt 根拒绝）。
	if m.attempts != nil {
		id := AttemptIdentity{LogicalTaskID: logicalTaskIDOrTaskID(g), TaskID: g.TaskID, Attempt: g.Attempt}.Normalize()
		if err := m.attempts.CheckActive(id); err != nil {
			return m.revision, err
		}
		if isPathResource(g.Resource) {
			if _, err := claimGrantRoot(m.attempts, id, g, claimRootResolveOptions(g.Resource.Value)); err != nil {
				return m.revision, err
			}
		}
	}
	now := m.clock()
	if e, ok := m.leases[g.LeaseID]; ok {
		if !sameGrant(e.grant, g) {
			return m.revision, fmt.Errorf("%w: lease %s already exists with different binding", ErrLeaseConflict, g.LeaseID)
		}
		// 幂等：相同 Grant 不递增 revision、不复活已撤销租约（fail-closed）。
		return m.revision, nil
	}
	rev := m.revision + 1
	expiresAt := time.Time{}
	if g.TTL > 0 {
		expiresAt = now.Add(g.TTL)
	}
	e := &leaseEntry{
		grant:           g,
		state:           LeaseActive,
		appliedRevision: rev,
		expiresAt:       expiresAt,
		createdAt:       now,
		updatedAt:       now,
	}
	m.revision = rev
	// 新 revision 物化整份 plan：活跃租约 appliedRevision 对齐。
	for _, other := range m.leases {
		if other.state == LeaseActive {
			other.appliedRevision = rev
			other.updatedAt = now
		}
	}
	m.leases[g.LeaseID] = e
	m.order = append(m.order, g.LeaseID)
	return rev, nil
}

// GrantPlan 原子授予一组租约（单个 revision；任一冲突/校验失败不改计划/revision）。
func (m *MemoryLeaseManager) GrantPlan(grants []LeaseGrant) (uint64, error) {
	if m == nil {
		return 0, ErrLeaseInvalid
	}
	if len(grants) == 0 {
		return m.CurrentRevision(), &LeasePlanError{Code: LeasePlanCodeTaskInvalid, Detail: "lease plan has no grants"}
	}
	normalized := make([]LeaseGrant, len(grants))
	for i := range grants {
		g := grants[i]
		if err := validateGrant(&g); err != nil {
			return m.CurrentRevision(), err
		}
		normalized[i] = g
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// 先做全部身份/根归属/冲突校验，再做状态变更（失败不留半份计划）。
	if m.attempts != nil {
		for _, g := range normalized {
			id := AttemptIdentity{LogicalTaskID: logicalTaskIDOrTaskID(g), TaskID: g.TaskID, Attempt: g.Attempt}.Normalize()
			if err := m.attempts.CheckActive(id); err != nil {
				return m.revision, err
			}
			if isPathResource(g.Resource) {
				if _, err := claimGrantRoot(m.attempts, id, g, claimRootResolveOptions(g.Resource.Value)); err != nil {
					return m.revision, err
				}
			}
		}
	}
	var toAdd []LeaseGrant
	seen := map[string]struct{}{}
	for _, g := range normalized {
		if _, dup := seen[g.LeaseID]; dup {
			return m.revision, fmt.Errorf("%w: duplicate lease %s in plan", ErrLeaseConflict, g.LeaseID)
		}
		seen[g.LeaseID] = struct{}{}
		if e, ok := m.leases[g.LeaseID]; ok {
			if !sameGrant(e.grant, g) {
				return m.revision, fmt.Errorf("%w: lease %s already exists with different binding", ErrLeaseConflict, g.LeaseID)
			}
			if e.state != LeaseActive {
				return m.revision, fmt.Errorf("%w: lease %s is not active", ErrLeaseConflict, g.LeaseID)
			}
			continue
		}
		toAdd = append(toAdd, g)
	}
	if len(toAdd) == 0 {
		return m.revision, nil
	}
	now := m.clock()
	rev := m.revision + 1
	for _, g := range toAdd {
		expiresAt := time.Time{}
		if g.TTL > 0 {
			expiresAt = now.Add(g.TTL)
		}
		e := &leaseEntry{
			grant:           g,
			state:           LeaseActive,
			revision:        rev,
			appliedRevision: rev,
			expiresAt:       expiresAt,
			createdAt:       now,
			updatedAt:       now,
		}
		m.leases[g.LeaseID] = e
		m.order = append(m.order, g.LeaseID)
	}
	m.revision = rev
	for _, other := range m.leases {
		if other.state == LeaseActive {
			other.appliedRevision = rev
			other.updatedAt = now
		}
	}
	return rev, nil
}

var _ PlanGranter = (*MemoryLeaseManager)(nil)

// Revoke 撤销租约；不存在/已撤销幂等返回当前 revision。
func (m *MemoryLeaseManager) Revoke(leaseID string) (uint64, error) {
	if m == nil {
		return 0, nil
	}
	leaseID = strings.TrimSpace(leaseID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if leaseID == "" {
		return m.revision, nil
	}
	e, ok := m.leases[leaseID]
	if !ok || e.state != LeaseActive {
		return m.revision, nil
	}
	now := m.clock()
	e.state = LeaseRevoked
	e.updatedAt = now
	return m.bumpLocked(now), nil
}

// RevokeTask 按 TaskID(+Attempt) 撤销活跃租约；无匹配时幂等返回当前 revision。
func (m *MemoryLeaseManager) RevokeTask(taskID string, attempt int) (uint64, error) {
	if m == nil {
		return 0, nil
	}
	taskID = strings.TrimSpace(taskID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if taskID == "" {
		return m.revision, nil
	}
	now := m.clock()
	changed := false
	for _, e := range m.leases {
		if e.state != LeaseActive || e.grant.TaskID != taskID {
			continue
		}
		if attempt > 0 && e.grant.Attempt != attempt {
			continue
		}
		e.state = LeaseRevoked
		e.updatedAt = now
		changed = true
	}
	// M4-2：按 TaskID(+Attempt) 回收时同步退休该 Attempt 身份（旧身份/旧 leaseID 不可再用）。
	if m.attempts != nil {
		m.attempts.RetireByTask(taskID, attempt)
	}
	if !changed {
		return m.revision, nil
	}
	return m.bumpLocked(now), nil
}

// RetireAttempt 退休指定 Attempt 身份并撤销其全部租约（M4-2；幂等）。
func (m *MemoryLeaseManager) RetireAttempt(id AttemptIdentity) (uint64, error) {
	if m == nil {
		return 0, nil
	}
	id = id.Normalize()
	if !id.Valid() {
		return m.CurrentRevision(), attemptReasonErr(ReasonAttemptMismatch, "", ErrAttemptMismatch, "task id required for attempt identity")
	}
	rev, err := m.RevokeTask(id.TaskID, id.Attempt)
	if err != nil {
		return rev, err
	}
	if m.attempts != nil {
		m.attempts.Retire(id)
	}
	return rev, nil
}

// ValidateApplied 仅 applied == current 放行；stale 一律拒绝（fail-closed）。
func (m *MemoryLeaseManager) ValidateApplied(applied uint64) error {
	if m == nil {
		return ErrStaleRevision
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if applied != m.revision {
		return fmt.Errorf("%w: applied=%d current=%d", ErrStaleRevision, applied, m.revision)
	}
	return nil
}
