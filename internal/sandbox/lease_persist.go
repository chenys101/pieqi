package sandbox

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/store"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// M5-6：sandbox_leases 持久化租约管理器 + 启动对账。
// 冻结口径：
//   - LeasePlan revision 是单一真相；Grant/Revoke 同步持久化，写失败 fail-closed（回滚内存、不推进 revision）；
//   - 行 schema 对齐 docs/notes/sandbox-m0-decisions.md §9.1；TTL 落库整秒，与 M5-1 wire ttl_seconds 一致；
//   - 启动时加载既有 lease/Attempt，与 Reaper/AttemptRegistry 对账；只做持久化/对账与契约计划转换。

const (
	LeaseStoreCodeUnavailable   = "lease_store_unavailable"
	LeaseStoreCodeLoadFailed    = "lease_store_load_failed"
	LeaseStoreCodeCorrupt       = "lease_store_corrupt"
	LeaseStoreCodePersistFailed = "lease_store_persist_failed"
)

// LeaseStoreError 租约持久化/对账结构化错误。
type LeaseStoreError struct {
	Code   string `json:"code"`
	Lease  string `json:"lease_id,omitempty"`
	Detail string `json:"detail,omitempty"`
	Err    error  `json:"-"`
}

func (e *LeaseStoreError) Error() string {
	if e == nil {
		return ""
	}
	msg := "sandbox lease store " + e.Code
	if e.Lease != "" {
		msg += " lease=" + e.Lease
	}
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *LeaseStoreError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// LeaseStoreErrorCode 提取结构化错误码。
func LeaseStoreErrorCode(err error) string {
	var le *LeaseStoreError
	if errors.As(err, &le) {
		return le.Code
	}
	return ""
}

// PersistentLeaseManager 是 SQLite 持久化的 LeaseManager（进程内单写者互斥）。
type PersistentLeaseManager struct {
	mu       sync.Mutex
	repo     store.SandboxLeaseRepo
	now      func() time.Time
	revision uint64
	leases   map[string]*leaseEntry
	order    []string
	attempts *AttemptRegistry
}

var _ LeaseManager = (*PersistentLeaseManager)(nil)

// OpenPersistentLeaseManager 从 repo 加载既有租约/revision；损坏行 fail-closed。
func OpenPersistentLeaseManager(repo store.SandboxLeaseRepo, nowFn func() time.Time) (*PersistentLeaseManager, error) {
	if repo == nil {
		return nil, &LeaseStoreError{Code: LeaseStoreCodeUnavailable, Detail: "lease repository is required"}
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	rows, revision, err := repo.ListSandboxLeases()
	if err != nil {
		return nil, &LeaseStoreError{Code: LeaseStoreCodeLoadFailed, Detail: "list persisted leases", Err: err}
	}
	m := &PersistentLeaseManager{repo: repo, now: nowFn, leases: make(map[string]*leaseEntry)}
	maxRev := revision
	for _, row := range rows {
		entry, err := leaseEntryFromRow(row)
		if err != nil {
			return nil, err
		}
		if _, dup := m.leases[row.LeaseID]; dup {
			return nil, &LeaseStoreError{Code: LeaseStoreCodeCorrupt, Lease: row.LeaseID, Detail: "duplicate lease row"}
		}
		m.leases[row.LeaseID] = entry
		m.order = append(m.order, row.LeaseID)
		if row.Revision > maxRev {
			maxRev = row.Revision
		}
		if row.AppliedRevision > maxRev {
			maxRev = row.AppliedRevision
		}
	}
	m.revision = maxRev
	return m, nil
}

func leaseEntryFromRow(row store.SandboxLeaseRow) (*leaseEntry, error) {
	state := LeaseState(strings.TrimSpace(row.State))
	switch state {
	case LeasePending, LeaseActive, LeaseRevoked, LeaseExpired, LeaseOrphan:
	default:
		return nil, &LeaseStoreError{Code: LeaseStoreCodeCorrupt, Lease: row.LeaseID, Detail: "invalid lease state " + row.State}
	}
	if strings.TrimSpace(row.LeaseID) == "" {
		return nil, &LeaseStoreError{Code: LeaseStoreCodeCorrupt, Detail: "lease_id required"}
	}
	g := LeaseGrant{
		LeaseID:       strings.TrimSpace(row.LeaseID),
		LogicalTaskID: strings.TrimSpace(row.LogicalTaskID),
		TaskID:        strings.TrimSpace(row.TaskID),
		Attempt:       row.Attempt,
		Principal:     strings.TrimSpace(row.Principal),
		Resource:      decodeLeaseResource(row.Resource),
		Operation:     Operation(strings.TrimSpace(row.Operation)),
		TTL:           time.Duration(row.TTLSeconds) * time.Second,
		MaxUses:       row.MaxUses,
		PolicyVersion: strings.TrimSpace(row.PolicyVersion),
		Shared:        row.Shared,
	}
	if g.PolicyVersion == "" {
		g.PolicyVersion = model.SandboxPolicyVersion
	}
	if err := validateGrant(&g); err != nil {
		return nil, &LeaseStoreError{Code: LeaseStoreCodeCorrupt, Lease: row.LeaseID, Detail: "invalid grant: " + err.Error(), Err: err}
	}
	createdAt, err := parseLeaseTime(row.CreatedAt)
	if err != nil {
		return nil, &LeaseStoreError{Code: LeaseStoreCodeCorrupt, Lease: row.LeaseID, Detail: "invalid created_at", Err: err}
	}
	updatedAt, err := parseLeaseTime(row.UpdatedAt)
	if err != nil {
		return nil, &LeaseStoreError{Code: LeaseStoreCodeCorrupt, Lease: row.LeaseID, Detail: "invalid updated_at", Err: err}
	}
	expiresAt, err := parseLeaseTime(row.ExpiresAt)
	if err != nil {
		return nil, &LeaseStoreError{Code: LeaseStoreCodeCorrupt, Lease: row.LeaseID, Detail: "invalid expires_at", Err: err}
	}
	if row.UsedCount < 0 || row.MaxUses < 0 {
		return nil, &LeaseStoreError{Code: LeaseStoreCodeCorrupt, Lease: row.LeaseID, Detail: "negative use count"}
	}
	return &leaseEntry{
		grant:           g,
		state:           state,
		revision:        row.Revision,
		appliedRevision: row.AppliedRevision,
		used:            row.UsedCount,
		expiresAt:       expiresAt,
		createdAt:       createdAt,
		updatedAt:       updatedAt,
	}, nil
}

func parseLeaseTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func formatLeaseTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

var leaseResourceKinds = map[string]struct{}{
	"path": {}, "file": {}, "dir": {}, "directory": {},
	"command": {}, "network": {}, "tool": {}, "resource": {},
}

func encodeLeaseResource(r Resource) string {
	kind := strings.TrimSpace(r.Kind)
	val := strings.TrimSpace(r.Value)
	if kind == "" {
		return val
	}
	return kind + ":" + val
}

func decodeLeaseResource(raw string) Resource {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexByte(raw, ':'); i > 0 {
		kind := strings.ToLower(strings.TrimSpace(raw[:i]))
		if _, ok := leaseResourceKinds[kind]; ok {
			return Resource{Kind: kind, Value: raw[i+1:]}
		}
	}
	return Resource{Value: raw}
}

func (m *PersistentLeaseManager) clock() time.Time {
	if m == nil || m.now == nil {
		return time.Now()
	}
	return m.now()
}

// SetAttemptRegistry 设置 Attempt 注册表（M4-2）。
func (m *PersistentLeaseManager) SetAttemptRegistry(reg *AttemptRegistry) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.attempts = reg
	m.mu.Unlock()
}

// AttemptRegistry 返回当前 Attempt 注册表（可能为 nil）。
func (m *PersistentLeaseManager) AttemptRegistry() *AttemptRegistry {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts
}

type leasePersistSnapshot struct {
	revision uint64
	order    []string
	leases   map[string]leaseEntry
}

func (m *PersistentLeaseManager) snapshotLocked() leasePersistSnapshot {
	snap := leasePersistSnapshot{
		revision: m.revision,
		order:    append([]string(nil), m.order...),
		leases:   make(map[string]leaseEntry, len(m.leases)),
	}
	for id, e := range m.leases {
		if e != nil {
			snap.leases[id] = *e
		}
	}
	return snap
}

func (m *PersistentLeaseManager) restoreLocked(snap leasePersistSnapshot) {
	m.revision = snap.revision
	m.order = snap.order
	m.leases = make(map[string]*leaseEntry, len(snap.leases))
	for id, e := range snap.leases {
		cp := e
		m.leases[id] = &cp
	}
}

func (m *PersistentLeaseManager) rowsLocked() []store.SandboxLeaseRow {
	rows := make([]store.SandboxLeaseRow, 0, len(m.leases))
	seen := make(map[string]bool, len(m.leases))
	appendRow := func(id string) {
		e := m.leases[id]
		if e == nil || seen[id] {
			return
		}
		seen[id] = true
		rev := e.revision
		if rev == 0 {
			rev = m.revision
		}
		rows = append(rows, store.SandboxLeaseRow{
			LeaseID:         e.grant.LeaseID,
			LogicalTaskID:   logicalTaskIDOrTaskID(e.grant),
			TaskID:          e.grant.TaskID,
			Attempt:         normalizedAttempt(e.grant.Attempt),
			Principal:       e.grant.Principal,
			Resource:        encodeLeaseResource(e.grant.Resource),
			Operation:       string(e.grant.Operation),
			PolicyVersion:   e.grant.PolicyVersion,
			TTLSeconds:      int64(e.grant.TTL / time.Second),
			MaxUses:         e.grant.MaxUses,
			UsedCount:       e.used,
			Revision:        rev,
			AppliedRevision: e.appliedRevision,
			State:           string(e.state),
			Backend:         string(model.SandboxBackendSrtWin),
			ContractVersion: strconv.Itoa(model.SandboxContractVersion),
			CreatedAt:       formatLeaseTime(e.createdAt),
			UpdatedAt:       formatLeaseTime(e.updatedAt),
			ExpiresAt:       formatLeaseTime(e.expiresAt),
			Shared:          e.grant.Shared,
		})
	}
	for _, id := range m.order {
		appendRow(id)
	}
	if len(seen) < len(m.leases) {
		rest := make([]string, 0, len(m.leases)-len(seen))
		for id := range m.leases {
			if !seen[id] {
				rest = append(rest, id)
			}
		}
		sort.Strings(rest)
		for _, id := range rest {
			appendRow(id)
		}
	}
	return rows
}

func (m *PersistentLeaseManager) persistLocked() error {
	rows := m.rowsLocked()
	if err := m.repo.SaveSandboxLeases(rows, m.revision); err != nil {
		return &LeaseStoreError{Code: LeaseStoreCodePersistFailed, Detail: "save sandbox leases", Err: err}
	}
	return nil
}

// Plan 返回当前活跃租约快照。
func (m *PersistentLeaseManager) Plan() LeasePlan {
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
func (m *PersistentLeaseManager) CurrentRevision() uint64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

// LeaseStatusOf 返回单条租约状态（诊断/测试）。
func (m *PersistentLeaseManager) LeaseStatusOf(leaseID string) (LeaseStatus, bool) {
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

func (m *PersistentLeaseManager) bumpLocked(now time.Time) uint64 {
	m.revision++
	for _, e := range m.leases {
		if e.state == LeaseActive {
			e.appliedRevision = m.revision
			e.revision = m.revision
			e.updatedAt = now
		}
	}
	return m.revision
}

// Grant 申请/确认一条租约并持久化；写失败回滚内存状态（fail-closed）。
func (m *PersistentLeaseManager) Grant(g LeaseGrant) (uint64, error) {
	if m == nil {
		return 0, ErrLeaseInvalid
	}
	if err := validateGrant(&g); err != nil {
		return m.CurrentRevision(), err
	}
	if g.TTL%time.Second != 0 {
		return m.CurrentRevision(), &LeaseStoreError{
			Code: LeaseStoreCodeCorrupt, Lease: g.LeaseID,
			Detail: fmt.Sprintf("ttl %s must be a whole number of seconds (M5-1 wire ttl_seconds)", g.TTL),
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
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
		return m.revision, nil
	}
	snap := m.snapshotLocked()
	rev := m.revision + 1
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
	m.revision = rev
	for _, other := range m.leases {
		if other.state == LeaseActive {
			other.appliedRevision = rev
			other.revision = rev
			other.updatedAt = now
		}
	}
	m.leases[g.LeaseID] = e
	m.order = append(m.order, g.LeaseID)
	if err := m.persistLocked(); err != nil {
		m.restoreLocked(snap)
		return snap.revision, err
	}
	return rev, nil
}

// GrantPlan 原子授予一组租约并单次持久化：全部校验通过后单 revision 生效；
// 持久化失败回滚内存快照（revision 不变、repo 不变）；任一校验/冲突失败不改状态。
func (m *PersistentLeaseManager) GrantPlan(grants []LeaseGrant) (uint64, error) {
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
		if g.TTL%time.Second != 0 {
			return m.CurrentRevision(), &LeaseStoreError{
				Code: LeaseStoreCodeCorrupt, Lease: g.LeaseID,
				Detail: fmt.Sprintf("ttl %s must be a whole number of seconds (M5-1 wire ttl_seconds)", g.TTL),
			}
		}
		normalized[i] = g
	}
	m.mu.Lock()
	defer m.mu.Unlock()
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
	snap := m.snapshotLocked()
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
			other.revision = rev
			other.updatedAt = now
		}
	}
	if err := m.persistLocked(); err != nil {
		m.restoreLocked(snap)
		return snap.revision, err
	}
	return rev, nil
}

var _ PlanGranter = (*PersistentLeaseManager)(nil)

// ActiveGrants 返回当前活跃租约快照（实现 ActiveLeaseSource，供包含策略检查）。
func (m *PersistentLeaseManager) ActiveGrants() []LeaseGrant {
	if m == nil {
		return nil
	}
	return m.Plan().Grants
}

// Revoke 撤销租约并持久化；不存在/已撤销幂等。
func (m *PersistentLeaseManager) Revoke(leaseID string) (uint64, error) {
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
	snap := m.snapshotLocked()
	now := m.clock()
	e.state = LeaseRevoked
	e.updatedAt = now
	rev := m.bumpLocked(now)
	e.revision = rev
	if err := m.persistLocked(); err != nil {
		m.restoreLocked(snap)
		return snap.revision, err
	}
	return rev, nil
}

// RevokeTask 按 TaskID(+Attempt) 撤销活跃租约并持久化。
func (m *PersistentLeaseManager) RevokeTask(taskID string, attempt int) (uint64, error) {
	if m == nil {
		return 0, nil
	}
	taskID = strings.TrimSpace(taskID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if taskID == "" {
		return m.revision, nil
	}
	snap := m.snapshotLocked()
	now := m.clock()
	changed := false
	for _, e := range m.leases {
		if e.state != LeaseActive || e.grant.TaskID != taskID {
			continue
		}
		if attempt > 0 && e.grant.Attempt != normalizedAttempt(attempt) {
			continue
		}
		e.state = LeaseRevoked
		e.updatedAt = now
		changed = true
	}
	if changed {
		rev := m.bumpLocked(now)
		for _, e := range m.leases {
			if e.grant.TaskID == taskID && (attempt <= 0 || e.grant.Attempt == normalizedAttempt(attempt)) {
				e.revision = rev
			}
		}
		if err := m.persistLocked(); err != nil {
			m.restoreLocked(snap)
			return snap.revision, err
		}
		if m.attempts != nil {
			m.attempts.RetireByTask(taskID, attempt)
		}
		return rev, nil
	}
	if m.attempts != nil {
		m.attempts.RetireByTask(taskID, attempt)
	}
	return m.revision, nil
}

// RetireAttempt 退休指定 Attempt 身份并撤销其全部租约（幂等）。
func (m *PersistentLeaseManager) RetireAttempt(id AttemptIdentity) (uint64, error) {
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

// ValidateApplied 仅 applied == current 放行。
func (m *PersistentLeaseManager) ValidateApplied(applied uint64) error {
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

// CheckLease 按 revision/身份/资源/操作/TTL/MaxUses 判定；Consume 写失败 fail-closed。
func (m *PersistentLeaseManager) CheckLease(req LeaseCheckRequest) LeaseCheckResult {
	if m == nil {
		return LeaseCheckResult{Verdict: OutOfLease, Reason: "no_manager"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := req.Now
	if now.IsZero() {
		now = m.clock()
	}
	attempt := req.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	res := LeaseCheckResult{Verdict: OutOfLease, CurrentRevision: m.revision}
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
		if e.appliedRevision != m.revision {
			res.Reason = "stale_revision"
			return res
		}
		if !e.expiresAt.IsZero() && !now.Before(e.expiresAt) {
			res.Reason = "lease_expired"
			return res
		}
		if g.MaxUses > 0 && e.used >= g.MaxUses {
			res.Reason = "max_uses_exhausted"
			return res
		}
		if req.Consume {
			snap := m.snapshotLocked()
			e.used++
			e.updatedAt = now
			if err := m.persistLocked(); err != nil {
				m.restoreLocked(snap)
				res.Allowed = false
				res.Verdict = OutOfLease
				res.Reason = "lease_persist_failed"
				return res
			}
		}
		res.Allowed = true
		res.Verdict = InLease
		return res
	}
	res.Reason = "no_matching_lease"
	return res
}

// PersistedAttempts 返回持久化行中出现过的全部 Attempt 身份（去重排序）。
func (m *PersistentLeaseManager) PersistedAttempts() []AttemptIdentity {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]AttemptIdentity{}
	for _, e := range m.leases {
		id := AttemptIdentity{
			LogicalTaskID: logicalTaskIDOrTaskID(e.grant),
			TaskID:        e.grant.TaskID,
			Attempt:       normalizedAttempt(e.grant.Attempt),
		}.Normalize()
		seen[id.key()] = id
	}
	out := make([]AttemptIdentity, 0, len(seen))
	for _, id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key() < out[j].key() })
	return out
}

// PersistedGrants 返回持久化租约表里全部行的 grant 副本（含 orphan/revoked/expired 等
// 非活跃状态）：启动对账重建 ACL 后端 claim 追踪、清理上次崩溃遗留的孤儿 ACL 时使用。
// 注意与 Plan() 区分：Plan() 只含 LeaseActive 租约。
func (m *PersistentLeaseManager) PersistedGrants() []LeaseGrant {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]LeaseGrant, 0, len(m.leases))
	for _, id := range m.order {
		e := m.leases[id]
		if e == nil {
			continue
		}
		out = append(out, e.grant)
	}
	return out
}

// PersistedActiveGrants 返回持久化租约表中仍处于 active 状态的 grant 副本。
// 供启动对账重建 ACL 后端 claim 追踪：已 revoked 的租约其 OS ACE 已回收，
// 再次采纳会导致每次启动重复回收同一 principal（假成功 / 不幂等）。
func (m *PersistentLeaseManager) PersistedActiveGrants() []LeaseGrant {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]LeaseGrant, 0, len(m.leases))
	for _, id := range m.order {
		e := m.leases[id]
		if e == nil || e.state != LeaseActive {
			continue
		}
		out = append(out, e.grant)
	}
	return out
}

// MarkOrphans 把不在 active 集合中的活跃租约标为 orphan 并持久化（revision 单调推进）。
func (m *PersistentLeaseManager) MarkOrphans(active []ActiveAttempt) (orphans []string, revision uint64, err error) {
	if m == nil {
		return nil, 0, &LeaseStoreError{Code: LeaseStoreCodeUnavailable, Detail: "nil lease manager"}
	}
	keep := activeAttemptSet(active)
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := m.snapshotLocked()
	now := m.clock()
	for _, id := range m.order {
		e := m.leases[id]
		if e == nil || e.state != LeaseActive {
			continue
		}
		key := activeAttemptKey(e.grant.TaskID, e.grant.Attempt)
		if _, ok := keep[key]; ok {
			continue
		}
		e.state = LeaseOrphan
		e.updatedAt = now
		orphans = append(orphans, id)
	}
	if len(orphans) == 0 {
		return nil, m.revision, nil
	}
	rev := m.bumpLocked(now)
	for _, id := range orphans {
		if e := m.leases[id]; e != nil {
			e.revision = rev
		}
	}
	if err := m.persistLocked(); err != nil {
		m.restoreLocked(snap)
		return nil, snap.revision, err
	}
	return orphans, rev, nil
}

func activeAttemptKey(taskID string, attempt int) string {
	return strings.TrimSpace(taskID) + "\x00" + strconv.Itoa(normalizedAttempt(attempt))
}

func activeAttemptSet(active []ActiveAttempt) map[string]struct{} {
	out := make(map[string]struct{}, len(active))
	for _, a := range active {
		tid := validReapTaskID(a.TaskID)
		if tid == "" {
			continue
		}
		out[activeAttemptKey(tid, a.Attempt)] = struct{}{}
	}
	return out
}

// ContractPlan 把当前活跃租约转为 M5-1/M5-2b wire LeasePlan（ttl_seconds 整秒，revision 对齐）。
func (m *PersistentLeaseManager) ContractPlan() (contract.LeasePlan, error) {
	if m == nil {
		return contract.LeasePlan{}, &LeaseStoreError{Code: LeaseStoreCodeUnavailable, Detail: "nil lease manager"}
	}
	plan := m.Plan()
	out := contract.LeasePlan{Revision: plan.Revision}
	for _, g := range plan.Grants {
		ttl, werr := contract.TTLSecondsFromDuration(g.TTL)
		if werr != nil {
			return contract.LeasePlan{}, &LeaseStoreError{
				Code: LeaseStoreCodeCorrupt, Lease: g.LeaseID,
				Detail: "contract plan TTL invalid: " + werr.Message,
			}
		}
		out.Grants = append(out.Grants, contract.LeaseGrant{
			LeaseID:       g.LeaseID,
			LogicalTaskID: logicalTaskIDOrTaskID(g),
			TaskID:        g.TaskID,
			Attempt:       normalizedAttempt(g.Attempt),
			Principal:     g.Principal,
			Resource: contract.Resource{
				Kind:  g.Resource.Kind,
				Value: g.Resource.Value,
			},
			Operation:     contract.Operation(g.Operation),
			TTLSeconds:    ttl,
			MaxUses:       g.MaxUses,
			PolicyVersion: g.PolicyVersion,
		})
	}
	if werr := contract.ValidateLeasePlan(out); werr != nil {
		return contract.LeasePlan{}, &LeaseStoreError{
			Code: LeaseStoreCodeCorrupt, Detail: "contract plan invalid: " + werr.Message,
		}
	}
	return out, nil
}
