package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"pieqi/internal/store"
)

// Phase 2 组 A：预热租约池（Prepared Lease Pool）状态机与持久化。
//
// 第一性原理（见 docs/notes/sandbox-startup-1s-plan.md）：
//   - I3 生命周期绑定（池化重述）：任何写权限必须有唯一、明确、可回收的所有者；
//     池态所有者是池（OwnerKind=pool），认领 commit 后单向转为 Task（OwnerKind=task），
//     不回退。所有权转移只能发生一次（Pool → Task）。
//   - LeaseID 直接作为认领任务的 TaskID（lease_id=task_id），worktree/私有根/ACL
//     principal/ACP env 全部按 taskID 自洽，不引入隐藏 task。
//   - Generation 是 fencing token：每次状态迁移 +1，所有写库带 (state,generation) CAS；
//     CAS 失败即视为竞态/被对账改写，fail-closed 丢弃该 Lease，绝不复用状态不明会话。
//   - TTL 仅约束 ready 待命期；超时/过期不得被 Claim（须先 ExpireReady 转 recycling）。
//   - 本组（组 A）不接生产启动链；feature flag sandbox.pool_enabled 默认关闭。

const (
	PoolLeaseStateBuilding  = "building"
	PoolLeaseStateReady     = "ready"
	PoolLeaseStateClaiming  = "claiming"
	PoolLeaseStateClaimed   = "claimed"
	PoolLeaseStateActive    = "active"
	PoolLeaseStateRecycling = "recycling"
	PoolLeaseStateRecycled  = "recycled"

	PoolOwnerPool = "pool"
	PoolOwnerTask = "task"

	DefaultSandboxPoolTTL = 10 * time.Minute
)

var (
	ErrSandboxPoolInvalid  = errors.New("sandbox pool: invalid input")
	ErrSandboxPoolNotFound = errors.New("sandbox pool: lease not found")
	ErrSandboxPoolState    = errors.New("sandbox pool: invalid state transition")
	ErrSandboxPoolCAS      = errors.New("sandbox pool: compare-and-set conflict")
)

// SandboxPoolKey 是池匹配键：只有键完全一致（且指纹未变）的 ready Lease 才可被认领。
// 字段覆盖 30 机评审要求的完整维度（项目 canonical 路径、布局、agent、解析后 model、mode、
// base commit、安全策略/设置指纹），避免配置或基线变化后复用陈旧会话。
type SandboxPoolKey struct {
	ProjectPath       string `json:"project_path"`
	Layout            string `json:"layout"`
	Agent             string `json:"agent"`
	Model             string `json:"model"`
	Mode              string `json:"mode"`
	BaseCommit        string `json:"base_commit,omitempty"`
	PolicyFingerprint string `json:"policy_fingerprint,omitempty"`
	SettingsRevision  string `json:"settings_revision,omitempty"`
}

// Normalize 归一化键：路径 Clean、字符串两端去空白（大小写在 Windows 项目路径上忽略）。
func (k SandboxPoolKey) Normalize() SandboxPoolKey {
	k.ProjectPath = strings.TrimSpace(k.ProjectPath)
	if k.ProjectPath != "" {
		k.ProjectPath = filepath.Clean(k.ProjectPath)
	}
	k.Layout = strings.ToLower(strings.TrimSpace(k.Layout))
	k.Agent = strings.ToLower(strings.TrimSpace(k.Agent))
	k.Model = strings.TrimSpace(k.Model)
	k.Mode = strings.TrimSpace(k.Mode)
	k.BaseCommit = strings.TrimSpace(k.BaseCommit)
	k.PolicyFingerprint = strings.TrimSpace(k.PolicyFingerprint)
	k.SettingsRevision = strings.TrimSpace(k.SettingsRevision)
	return k
}

// Validate 校验键的必要维度；缺 ProjectPath/Agent 直接拒绝（fail-closed，不猜默认值）。
func (k SandboxPoolKey) Validate() error {
	n := k.Normalize()
	if n.ProjectPath == "" {
		return fmt.Errorf("%w: project_path is empty", ErrSandboxPoolInvalid)
	}
	if n.Agent == "" {
		return fmt.Errorf("%w: agent is empty", ErrSandboxPoolInvalid)
	}
	return nil
}

func (k SandboxPoolKey) equal(o SandboxPoolKey) bool {
	a, b := k.Normalize(), o.Normalize()
	return strings.EqualFold(a.ProjectPath, b.ProjectPath) &&
		a.Layout == b.Layout && a.Agent == b.Agent && a.Model == b.Model && a.Mode == b.Mode &&
		a.BaseCommit == b.BaseCommit && a.PolicyFingerprint == b.PolicyFingerprint &&
		a.SettingsRevision == b.SettingsRevision
}

// SandboxPoolLease 是一条预热 Lease（池态/已认领态统一表示）。
type SandboxPoolLease struct {
	LeaseID      string
	State        string
	Key          SandboxPoolKey
	OwnerKind    string
	OwnerID      string
	TaskID       string
	ProjectPath  string
	WorktreePath string
	PrivateRoot  string
	Generation   uint64
	Attempt      int
	Err          string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	ExpiresAt    time.Time
}

func (l SandboxPoolLease) clone() SandboxPoolLease { return l }

// PreparedLeasePool 管理池态 Lease 的生命周期。所有状态变更都在进程内互斥 + 存储层 CAS 下完成。
type PreparedLeasePool struct {
	mu     sync.Mutex
	repo   store.SandboxPoolRepo
	ttl    time.Duration
	now    func() time.Time
	leases map[string]*SandboxPoolLease
}

// NewPreparedLeasePool 从持久化仓库恢复池表（启动对账的 Owner 语义由后续 reconciler 处理）。
// repo 必填；ttl<=0 使用 DefaultSandboxPoolTTL；now==nil 用 time.Now。
func NewPreparedLeasePool(repo store.SandboxPoolRepo, ttl time.Duration, now func() time.Time) (*PreparedLeasePool, error) {
	if repo == nil {
		return nil, fmt.Errorf("%w: repo is nil", ErrSandboxPoolInvalid)
	}
	if ttl <= 0 {
		ttl = DefaultSandboxPoolTTL
	}
	if now == nil {
		now = time.Now
	}
	rows, err := repo.ListSandboxPoolLeases()
	if err != nil {
		return nil, fmt.Errorf("sandbox pool load: %w", err)
	}
	p := &PreparedLeasePool{
		repo:   repo,
		ttl:    ttl,
		now:    now,
		leases: make(map[string]*SandboxPoolLease, len(rows)),
	}
	for _, r := range rows {
		l, cerr := poolLeaseFromRow(r)
		if cerr != nil {
			return nil, fmt.Errorf("sandbox pool load %s: %w", r.LeaseID, cerr)
		}
		p.leases[l.LeaseID] = &l
	}
	return p, nil
}

// TTL 返回待命 Lease 保留期。
func (p *PreparedLeasePool) TTL() time.Duration {
	if p == nil {
		return 0
	}
	return p.ttl
}

// Get 返回 Lease 副本（不存在返回 false）。
func (p *PreparedLeasePool) Get(leaseID string) (SandboxPoolLease, bool) {
	if p == nil {
		return SandboxPoolLease{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.leases[strings.TrimSpace(leaseID)]
	if l == nil {
		return SandboxPoolLease{}, false
	}
	return l.clone(), true
}

// List 返回全部 Lease 副本（按 CreatedAt、LeaseID 排序）。
func (p *PreparedLeasePool) List() []SandboxPoolLease {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]SandboxPoolLease, 0, len(p.leases))
	for _, l := range p.leases {
		out = append(out, l.clone())
	}
	sortLeases(out)
	return out
}

func sortLeases(ls []SandboxPoolLease) {
	sort.Slice(ls, func(i, j int) bool {
		if !ls[i].CreatedAt.Equal(ls[j].CreatedAt) {
			return ls[i].CreatedAt.Before(ls[j].CreatedAt)
		}
		return ls[i].LeaseID < ls[j].LeaseID
	})
}

// Provisioning 登记一个 building 中的新 Lease（租约物化尚未完成）。
// 幂等：LeaseID 已存在返回 ErrSandboxPoolInvalid（不覆盖已有状态）。
func (p *PreparedLeasePool) Provisioning(leaseID string, key SandboxPoolKey, projectPath, worktreePath, privateRoot string, attempt int) (SandboxPoolLease, error) {
	if p == nil {
		return SandboxPoolLease{}, fmt.Errorf("%w: pool is nil", ErrSandboxPoolInvalid)
	}
	leaseID = strings.TrimSpace(leaseID)
	if leaseID == "" {
		return SandboxPoolLease{}, fmt.Errorf("%w: lease_id is empty", ErrSandboxPoolInvalid)
	}
	key = key.Normalize()
	if err := key.Validate(); err != nil {
		return SandboxPoolLease{}, err
	}
	if attempt <= 0 {
		attempt = 1
	}
	projectPath = strings.TrimSpace(projectPath)
	if projectPath != "" {
		projectPath = filepath.Clean(projectPath)
	}
	worktreePath = strings.TrimSpace(worktreePath)
	if worktreePath != "" {
		worktreePath = filepath.Clean(worktreePath)
	}
	privateRoot = strings.TrimSpace(privateRoot)
	now := p.now().UTC()

	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.leases[leaseID]; exists {
		return SandboxPoolLease{}, fmt.Errorf("%w: lease %s already exists", ErrSandboxPoolInvalid, leaseID)
	}
	l := SandboxPoolLease{
		LeaseID:      leaseID,
		State:        PoolLeaseStateBuilding,
		Key:          key,
		OwnerKind:    PoolOwnerPool,
		OwnerID:      PoolOwnerPool,
		ProjectPath:  projectPath,
		WorktreePath: worktreePath,
		PrivateRoot:  privateRoot,
		Generation:   1,
		Attempt:      attempt,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	row, err := poolLeaseToRow(l)
	if err != nil {
		return SandboxPoolLease{}, err
	}
	if err := p.repo.InsertSandboxPoolLease(row); err != nil {
		return SandboxPoolLease{}, err
	}
	p.leases[leaseID] = &l
	return l.clone(), nil
}

// MarkReady building → ready：物化完成后进入待命，设置过期时间（now+ttl）。
func (p *PreparedLeasePool) MarkReady(leaseID string) (SandboxPoolLease, error) {
	return p.transition(leaseID, 0, func(cur SandboxPoolLease) (SandboxPoolLease, error) {
		if cur.State != PoolLeaseStateBuilding {
			return cur, fmt.Errorf("%w: %s is %s, want building", ErrSandboxPoolState, leaseID, cur.State)
		}
		now := p.now().UTC()
		cur.State = PoolLeaseStateReady
		cur.Generation++
		cur.UpdatedAt = now
		cur.ExpiresAt = now.Add(p.ttl)
		return cur, nil
	})
}

// Claim 原子认领：在键完全一致且未过期的 ready Lease 中按 FIFO 选一个，
// CAS ready→claiming 并 generation+1（fencing）。返回 ok=false 表示无可用 Lease。
func (p *PreparedLeasePool) Claim(key SandboxPoolKey) (SandboxPoolLease, bool, error) {
	if p == nil {
		return SandboxPoolLease{}, false, fmt.Errorf("%w: pool is nil", ErrSandboxPoolInvalid)
	}
	if err := key.Validate(); err != nil {
		return SandboxPoolLease{}, false, err
	}
	key = key.Normalize()
	now := p.now().UTC()

	p.mu.Lock()
	defer p.mu.Unlock()
	var pick *SandboxPoolLease
	for _, l := range p.leases {
		if l.State != PoolLeaseStateReady || !l.Key.equal(key) {
			continue
		}
		if l.ExpiresAt.IsZero() || !l.ExpiresAt.After(now) {
			continue // 过期或缺少过期时间的 ready Lease 不可认领（fail-closed）
		}
		if pick == nil || l.CreatedAt.Before(pick.CreatedAt) ||
			(l.CreatedAt.Equal(pick.CreatedAt) && l.LeaseID < pick.LeaseID) {
			pick = l
		}
	}
	if pick == nil {
		return SandboxPoolLease{}, false, nil
	}
	next := pick.clone()
	next.State = PoolLeaseStateClaiming
	next.Generation++
	next.UpdatedAt = now
	updated, err := p.persistCASLocked(pick, next)
	if err != nil {
		return SandboxPoolLease{}, false, err
	}
	if !updated {
		return SandboxPoolLease{}, false, fmt.Errorf("%w: claim %s", ErrSandboxPoolCAS, pick.LeaseID)
	}
	return next.clone(), true, nil
}

// MarkClaimed claiming → claimed：认领 commit 完成，所有权 Pool → Task 单向转移，
// TaskID 固定等于 LeaseID（lease_id=task_id）。fencing 校验调用方持有的 generation。
func (p *PreparedLeasePool) MarkClaimed(leaseID string, generation uint64) (SandboxPoolLease, error) {
	return p.transition(leaseID, generation, func(cur SandboxPoolLease) (SandboxPoolLease, error) {
		if cur.State != PoolLeaseStateClaiming {
			return cur, fmt.Errorf("%w: %s is %s, want claiming", ErrSandboxPoolState, leaseID, cur.State)
		}
		now := p.now().UTC()
		cur.State = PoolLeaseStateClaimed
		cur.OwnerKind = PoolOwnerTask
		cur.OwnerID = cur.LeaseID
		cur.TaskID = cur.LeaseID
		cur.Generation++
		cur.UpdatedAt = now
		cur.ExpiresAt = time.Time{}
		return cur, nil
	})
}

// Activate claimed → active：任务开始执行（同仓锁/并发槽由调用方持有）。
func (p *PreparedLeasePool) Activate(leaseID string, generation uint64) (SandboxPoolLease, error) {
	return p.transition(leaseID, generation, func(cur SandboxPoolLease) (SandboxPoolLease, error) {
		if cur.State != PoolLeaseStateClaimed {
			return cur, fmt.Errorf("%w: %s is %s, want claimed", ErrSandboxPoolState, leaseID, cur.State)
		}
		cur.State = PoolLeaseStateActive
		cur.Generation++
		cur.UpdatedAt = p.now().UTC()
		return cur, nil
	})
}

// Recycle 任意非终态 → recycling（幂等：已在 recycling/recycled 时返回当前状态）。
// 同时 generation+1 使旧 generation 的 Claim 结果/回调全部失效。reason 仅在首次进入
// recycling 时记录。
func (p *PreparedLeasePool) Recycle(leaseID, reason string) (SandboxPoolLease, error) {
	leaseID = strings.TrimSpace(leaseID)
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.leases[leaseID]
	if cur == nil {
		return SandboxPoolLease{}, fmt.Errorf("%w: %s", ErrSandboxPoolNotFound, leaseID)
	}
	if cur.State == PoolLeaseStateRecycling || cur.State == PoolLeaseStateRecycled {
		return cur.clone(), nil
	}
	next := cur.clone()
	next.State = PoolLeaseStateRecycling
	next.Generation++
	next.Err = strings.TrimSpace(reason)
	next.UpdatedAt = p.now().UTC()
	updated, err := p.persistCASLocked(cur, next)
	if err != nil {
		return SandboxPoolLease{}, err
	}
	if !updated {
		return SandboxPoolLease{}, fmt.Errorf("%w: recycle %s", ErrSandboxPoolCAS, leaseID)
	}
	return next.clone(), nil
}

// MarkRecycled recycling → recycled（终态；物理资源已回收，行保留作审计）。
func (p *PreparedLeasePool) MarkRecycled(leaseID string, generation uint64) (SandboxPoolLease, error) {
	return p.transition(leaseID, generation, func(cur SandboxPoolLease) (SandboxPoolLease, error) {
		if cur.State != PoolLeaseStateRecycling {
			return cur, fmt.Errorf("%w: %s is %s, want recycling", ErrSandboxPoolState, leaseID, cur.State)
		}
		cur.State = PoolLeaseStateRecycled
		cur.Generation++
		cur.UpdatedAt = p.now().UTC()
		return cur, nil
	})
}

// ExpireReady 将已过期的 ready Lease 转为 recycling（reason=pool_ttl_expired），
// 返回本轮被回收的 LeaseID 列表（供 reconciler 执行实际资源回收）。
func (p *PreparedLeasePool) ExpireReady() ([]string, error) {
	if p == nil {
		return nil, nil
	}
	now := p.now().UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	var expired []*SandboxPoolLease
	for _, l := range p.leases {
		if l.State == PoolLeaseStateReady && !l.ExpiresAt.IsZero() && !l.ExpiresAt.After(now) {
			expired = append(expired, l)
		}
	}
	sort.Slice(expired, func(i, j int) bool {
		if !expired[i].ExpiresAt.Equal(expired[j].ExpiresAt) {
			return expired[i].ExpiresAt.Before(expired[j].ExpiresAt)
		}
		return expired[i].LeaseID < expired[j].LeaseID
	})
	ids := make([]string, 0, len(expired))
	for _, cur := range expired {
		next := cur.clone()
		next.State = PoolLeaseStateRecycling
		next.Generation++
		next.Err = "pool_ttl_expired"
		next.UpdatedAt = now
		updated, err := p.persistCASLocked(cur, next)
		if err != nil {
			return ids, err
		}
		if !updated {
			return ids, fmt.Errorf("%w: expire %s", ErrSandboxPoolCAS, cur.LeaseID)
		}
		ids = append(ids, cur.LeaseID)
	}
	return ids, nil
}

// Delete 删除已处于 recycling/recycled 的 Lease 行（物理资源回收完成后由 reconciler 调用）。
func (p *PreparedLeasePool) Delete(leaseID string) error {
	leaseID = strings.TrimSpace(leaseID)
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.leases[leaseID]
	if cur == nil {
		return fmt.Errorf("%w: %s", ErrSandboxPoolNotFound, leaseID)
	}
	if cur.State != PoolLeaseStateRecycling && cur.State != PoolLeaseStateRecycled {
		return fmt.Errorf("%w: delete %s in state %s", ErrSandboxPoolState, leaseID, cur.State)
	}
	if err := p.repo.DeleteSandboxPoolLease(leaseID); err != nil {
		return err
	}
	delete(p.leases, leaseID)
	return nil
}

// ReadyCount 返回某键当前可用（ready 且未过期）的 Lease 数。
func (p *PreparedLeasePool) ReadyCount(key SandboxPoolKey) int {
	if p == nil {
		return 0
	}
	now := p.now().UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, l := range p.leases {
		if l.State == PoolLeaseStateReady && l.Key.equal(key) && !l.ExpiresAt.IsZero() && l.ExpiresAt.After(now) {
			n++
		}
	}
	return n
}

// transition 通用状态迁移：mutex + generation fencing + 存储 CAS。generation=0 表示不校验调用方 generation。
func (p *PreparedLeasePool) transition(leaseID string, expectGeneration uint64, fn func(cur SandboxPoolLease) (SandboxPoolLease, error)) (SandboxPoolLease, error) {
	if p == nil {
		return SandboxPoolLease{}, fmt.Errorf("%w: pool is nil", ErrSandboxPoolInvalid)
	}
	leaseID = strings.TrimSpace(leaseID)
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.leases[leaseID]
	if cur == nil {
		return SandboxPoolLease{}, fmt.Errorf("%w: %s", ErrSandboxPoolNotFound, leaseID)
	}
	if cur.State == PoolLeaseStateRecycled {
		return SandboxPoolLease{}, fmt.Errorf("%w: %s already recycled", ErrSandboxPoolState, leaseID)
	}
	if expectGeneration != 0 && cur.Generation != expectGeneration {
		return SandboxPoolLease{}, fmt.Errorf("%w: %s generation=%d want %d", ErrSandboxPoolCAS, leaseID, cur.Generation, expectGeneration)
	}
	next, err := fn(cur.clone())
	if err != nil {
		return SandboxPoolLease{}, err
	}
	updated, err := p.persistCASLocked(cur, next)
	if err != nil {
		return SandboxPoolLease{}, err
	}
	if !updated {
		return SandboxPoolLease{}, fmt.Errorf("%w: transition %s from %s", ErrSandboxPoolCAS, leaseID, cur.State)
	}
	return next.clone(), nil
}

// persistCASLocked 期望持有 p.mu：把 next 以 (cur.State, cur.Generation) 为条件写库，
// 成功后更新内存缓存并返回 true。写库失败不改内存（fail-closed）。
func (p *PreparedLeasePool) persistCASLocked(cur *SandboxPoolLease, next SandboxPoolLease) (bool, error) {
	row, err := poolLeaseToRow(next)
	if err != nil {
		return false, err
	}
	ok, err := p.repo.UpdateSandboxPoolLeaseCAS(row, cur.State, cur.Generation)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	*cur = next
	return true, nil
}

func poolLeaseToRow(l SandboxPoolLease) (store.SandboxPoolLeaseRow, error) {
	keyRaw, err := json.Marshal(l.Key.Normalize())
	if err != nil {
		return store.SandboxPoolLeaseRow{}, fmt.Errorf("sandbox pool: encode key: %w", err)
	}
	return store.SandboxPoolLeaseRow{
		LeaseID:      l.LeaseID,
		State:        l.State,
		PoolKey:      string(keyRaw),
		OwnerKind:    l.OwnerKind,
		OwnerID:      l.OwnerID,
		TaskID:       l.TaskID,
		ProjectPath:  l.ProjectPath,
		WorktreePath: l.WorktreePath,
		PrivateRoot:  l.PrivateRoot,
		Generation:   l.Generation,
		Attempt:      l.Attempt,
		Err:          l.Err,
		CreatedAt:    formatPoolTime(l.CreatedAt),
		UpdatedAt:    formatPoolTime(l.UpdatedAt),
		ExpiresAt:    formatPoolTime(l.ExpiresAt),
	}, nil
}

func poolLeaseFromRow(r store.SandboxPoolLeaseRow) (SandboxPoolLease, error) {
	var key SandboxPoolKey
	if err := json.Unmarshal([]byte(r.PoolKey), &key); err != nil {
		return SandboxPoolLease{}, fmt.Errorf("decode pool key: %w", err)
	}
	created, err := parsePoolTime(r.CreatedAt)
	if err != nil {
		return SandboxPoolLease{}, fmt.Errorf("parse created_at: %w", err)
	}
	updated, err := parsePoolTime(r.UpdatedAt)
	if err != nil {
		return SandboxPoolLease{}, fmt.Errorf("parse updated_at: %w", err)
	}
	expires, err := parsePoolTime(r.ExpiresAt)
	if err != nil {
		return SandboxPoolLease{}, fmt.Errorf("parse expires_at: %w", err)
	}
	return SandboxPoolLease{
		LeaseID:      r.LeaseID,
		State:        r.State,
		Key:          key.Normalize(),
		OwnerKind:    r.OwnerKind,
		OwnerID:      r.OwnerID,
		TaskID:       r.TaskID,
		ProjectPath:  r.ProjectPath,
		WorktreePath: r.WorktreePath,
		PrivateRoot:  r.PrivateRoot,
		Generation:   r.Generation,
		Attempt:      r.Attempt,
		Err:          r.Err,
		CreatedAt:    created,
		UpdatedAt:    updated,
		ExpiresAt:    expires,
	}, nil
}

func formatPoolTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parsePoolTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, s)
}
