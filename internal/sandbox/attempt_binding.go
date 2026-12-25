package sandbox

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// M4-2：跨 Attempt 不继承的身份注册表与根归属校验。
//
// 冻结口径（v5 / M4-1 / M4-2）：
//   - 执行身份 = (LogicalTaskID, TaskID, Attempt)，其中 TaskID 每 Attempt 唯一；
//   - 同一 LogicalTaskID 同时最多一个活跃 Attempt；Attempt+1 激活时旧 Attempt 进入 retired，
//     之后任何使用旧身份（包括伪造旧 TaskID/Attempt、旧 leaseID/旧凭据）的请求都拒绝；
//   - 每个 Attempt 的根目录归属独立登记：根路径按 Resolve 后的真实目标比较，任何跨 Attempt
//     的包含/别名/同文件身份（junction/硬链接）都拒绝，避免通过路径前缀或链接绕过；
//   - 注册表只做身份/根归属判定，不执行 I/O 与 ACL 物化；ACL/租约/秘密持有者回收由
//     LeaseApplyService/Reaper/SecretDenyManager 完成。

const (
	ReasonAttemptMismatch  = "attempt_mismatch"
	ReasonAttemptInactive  = "attempt_inactive"
	ReasonCrossAttemptRoot = "cross_attempt_root"
)

var (
	ErrAttemptMismatch  = errors.New("sandbox: attempt identity mismatch")
	ErrAttemptInactive  = errors.New("sandbox: attempt is inactive or superseded")
	ErrCrossAttemptRoot = errors.New("sandbox: cross-attempt root rejected")
)

// AttemptIdentity 一次执行尝试的完整身份 (LogicalTaskID, TaskID, Attempt)。
type AttemptIdentity struct {
	LogicalTaskID string `json:"logical_task_id,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	Attempt       int    `json:"attempt,omitempty"`
}

// NewAttemptIdentity 构造并规范化身份（Attempt<=0 归一为 1；LogicalTaskID 缺省回退 TaskID）。
func NewAttemptIdentity(logicalTaskID, taskID string, attempt int) AttemptIdentity {
	return AttemptIdentity{LogicalTaskID: logicalTaskID, TaskID: taskID, Attempt: attempt}.Normalize()
}

// Normalize 规范化身份字段。
func (id AttemptIdentity) Normalize() AttemptIdentity {
	id.LogicalTaskID = strings.TrimSpace(id.LogicalTaskID)
	id.TaskID = strings.TrimSpace(id.TaskID)
	id.Attempt = normalizedAttempt(id.Attempt)
	if id.LogicalTaskID == "" {
		id.LogicalTaskID = id.TaskID
	}
	return id
}

// Valid 报告身份是否至少具备 TaskID。
func (id AttemptIdentity) Valid() bool {
	id = id.Normalize()
	return id.TaskID != ""
}

// Principal 返回 per-Attempt principal（attempt:<TaskID>:<Attempt>）。
func (id AttemptIdentity) Principal() string {
	id = id.Normalize()
	return AttemptPrincipal(id.TaskID, id.Attempt)
}

func (id AttemptIdentity) key() string {
	id = id.Normalize()
	return id.LogicalTaskID + "\x00" + id.TaskID + "\x00" + strconv.Itoa(id.Attempt)
}

func (id AttemptIdentity) same(other AttemptIdentity) bool {
	return id.key() == other.key()
}

type attemptRootClaim struct {
	owner     AttemptIdentity
	path      string // Resolve 后的 canonical path
	given     string
	identity  FileIdentity
	reclaimed bool // 清理确认后可被不同 LogicalTaskID 的新任务接管（Attempt+1 不适用）
	shared    bool // 共享项目根：同一 canonical 路径允许多个 Attempt 共同持有
}

// AttemptRegistry 活跃 Attempt 注册表 + 根目录归属表（进程内；线程安全）。
type AttemptRegistry struct {
	mu      sync.Mutex
	active  map[string]AttemptIdentity
	known   map[string]AttemptIdentity
	retired map[string]AttemptIdentity
	roots   []attemptRootClaim
}

// NewAttemptRegistry 构造空的 Attempt 注册表。
func NewAttemptRegistry() *AttemptRegistry {
	return &AttemptRegistry{
		active:  make(map[string]AttemptIdentity),
		known:   make(map[string]AttemptIdentity),
		retired: make(map[string]AttemptIdentity),
	}
}

func attemptReasonErr(code, path string, sentinel error, format string, args ...any) error {
	return newReasonError(code, path, fmt.Sprintf(format, args...), sentinel)
}

// Activate 激活一个 Attempt。同一 LogicalTaskID 的旧 Attempt 自动退休（不可再激活/使用）；
// 重放旧 Attempt 或同 Attempt 不同 TaskID 一律拒绝。
func (r *AttemptRegistry) Activate(id AttemptIdentity) error {
	if r == nil {
		return attemptReasonErr(ReasonAttemptMismatch, "", ErrAttemptMismatch, "attempt registry is nil")
	}
	id = id.Normalize()
	if !id.Valid() {
		return attemptReasonErr(ReasonAttemptMismatch, "", ErrAttemptMismatch, "task id required for attempt identity")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.retired[id.key()]; ok {
		return attemptReasonErr(ReasonAttemptInactive, id.TaskID, ErrAttemptInactive,
			"attempt %s/%d (task %s) is retired and cannot be reactivated", id.LogicalTaskID, id.Attempt, id.TaskID)
	}
	if cur, ok := r.active[id.LogicalTaskID]; ok {
		if cur.same(id) {
			r.known[id.key()] = id
			return nil
		}
		if cur.Attempt > id.Attempt {
			return attemptReasonErr(ReasonAttemptInactive, id.TaskID, ErrAttemptInactive,
				"attempt %d is older than active attempt %d for logical task %s", id.Attempt, cur.Attempt, id.LogicalTaskID)
		}
		if cur.Attempt == id.Attempt && cur.TaskID != id.TaskID {
			return attemptReasonErr(ReasonAttemptMismatch, id.TaskID, ErrAttemptMismatch,
				"attempt %d for logical task %s already bound to task %s", id.Attempt, id.LogicalTaskID, cur.TaskID)
		}
		r.retired[cur.key()] = cur
	}
	for logical, cur := range r.active {
		if logical == id.LogicalTaskID {
			continue
		}
		if cur.TaskID == id.TaskID {
			return attemptReasonErr(ReasonAttemptMismatch, id.TaskID, ErrAttemptMismatch,
				"task %s already active under logical task %s", id.TaskID, logical)
		}
	}
	r.active[id.LogicalTaskID] = id
	r.known[id.key()] = id
	return nil
}

// Retire 退休指定 Attempt（幂等）。
func (r *AttemptRegistry) Retire(id AttemptIdentity) {
	if r == nil {
		return
	}
	id = id.Normalize()
	if !id.Valid() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.active[id.LogicalTaskID]; ok && cur.same(id) {
		delete(r.active, id.LogicalTaskID)
	}
	r.retired[id.key()] = id
	r.known[id.key()] = id
}

// RetireByTask 按 TaskID(+Attempt) 退休匹配的活跃/已知身份（Attempt<=0 表示该 TaskID 全部 Attempt）。
func (r *AttemptRegistry) RetireByTask(taskID string, attempt int) {
	if r == nil {
		return
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for logical, cur := range r.active {
		if cur.TaskID != taskID {
			continue
		}
		if attempt > 0 && cur.Attempt != normalizedAttempt(attempt) {
			continue
		}
		delete(r.active, logical)
		r.retired[cur.key()] = cur
	}
	for key, cur := range r.known {
		if cur.TaskID != taskID {
			continue
		}
		if attempt > 0 && cur.Attempt != normalizedAttempt(attempt) {
			continue
		}
		r.retired[key] = cur
	}
}

// IsRetired reports whether id has been retired (old/superseded/reconciled orphan
// Attempt; retired identities can never be re-activated or reused).
func (r *AttemptRegistry) IsRetired(id AttemptIdentity) bool {
	if r == nil {
		return false
	}
	id = id.Normalize()
	if !id.Valid() {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.retired[id.key()]
	return ok
}

// CheckActive 校验身份必须恰好是同一 LogicalTaskID 的当前活跃 Attempt；旧/伪造/未知身份拒绝。
func (r *AttemptRegistry) CheckActive(id AttemptIdentity) error {
	if r == nil {
		return attemptReasonErr(ReasonAttemptMismatch, "", ErrAttemptMismatch, "attempt registry is nil")
	}
	id = id.Normalize()
	if !id.Valid() {
		return attemptReasonErr(ReasonAttemptMismatch, "", ErrAttemptMismatch, "task id required for attempt identity")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.checkActiveLocked(id)
}

func (r *AttemptRegistry) checkActiveLocked(id AttemptIdentity) error {
	cur, ok := r.active[id.LogicalTaskID]
	if ok && cur.same(id) {
		return nil
	}
	if _, retired := r.retired[id.key()]; retired {
		return attemptReasonErr(ReasonAttemptInactive, id.TaskID, ErrAttemptInactive,
			"attempt %s/%d (task %s) is retired", id.LogicalTaskID, id.Attempt, id.TaskID)
	}
	if !ok {
		return attemptReasonErr(ReasonAttemptInactive, id.TaskID, ErrAttemptInactive,
			"no active attempt for logical task %s (task %s attempt %d)", id.LogicalTaskID, id.TaskID, id.Attempt)
	}
	if cur.Attempt > id.Attempt || (cur.TaskID != id.TaskID && cur.Attempt >= id.Attempt) {
		return attemptReasonErr(ReasonAttemptInactive, id.TaskID, ErrAttemptInactive,
			"attempt %s/%d (task %s) superseded by active attempt %d (task %s)",
			id.LogicalTaskID, id.Attempt, id.TaskID, cur.Attempt, cur.TaskID)
	}
	return attemptReasonErr(ReasonAttemptMismatch, id.TaskID, ErrAttemptMismatch,
		"attempt %s/%d task %s does not match active attempt %d task %s",
		id.LogicalTaskID, id.Attempt, id.TaskID, cur.Attempt, cur.TaskID)
}

// IsActive 报告身份是否为当前活跃 Attempt。
func (r *AttemptRegistry) IsActive(id AttemptIdentity) bool {
	return r.CheckActive(id) == nil
}

// ActiveFor 返回逻辑任务当前活跃 Attempt。
func (r *AttemptRegistry) ActiveFor(logicalTaskID string) (AttemptIdentity, bool) {
	if r == nil {
		return AttemptIdentity{}, false
	}
	logicalTaskID = strings.TrimSpace(logicalTaskID)
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.active[logicalTaskID]
	return id, ok
}

func resolveAttemptRoot(root string, opts ResolveOptions) (ResolveResult, string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return ResolveResult{}, "", attemptReasonErr(ReasonInvalidPath, root, ErrCrossAttemptRoot, "root path is required")
	}
	res, err := ResolvePath(root, opts)
	if err != nil {
		return ResolveResult{}, "", err
	}
	canonical := res.CanonicalPath
	if canonical == "" {
		canonical = res.AbsolutePath
	}
	if canonical == "" {
		return ResolveResult{}, "", attemptReasonErr(ReasonInvalidPath, root, ErrCrossAttemptRoot, "root path could not be resolved")
	}
	return res, canonical, nil
}

func attemptRootIntersects(canonical string, identity FileIdentity, claim attemptRootClaim) bool {
	if canonical != "" && claim.path != "" {
		if pathWithin(canonical, claim.path) || pathWithin(claim.path, canonical) {
			return true
		}
	}
	if identity.Valid && claim.identity.Valid && identity.Same(claim.identity) {
		return true
	}
	return false
}

// ClaimRoot 为活跃 Attempt 登记根目录；与其他任何 Attempt（含已退休旧 Attempt）的根目录
// 相交/别名/同文件身份时拒绝（ReasonCrossAttemptRoot）。
func (r *AttemptRegistry) ClaimRoot(id AttemptIdentity, root string, opts ResolveOptions) (string, error) {
	return r.claimRoot(id, root, opts, false)
}

// ClaimSharedRoot 登记「共享项目根」（project_root 布局的沙箱任务直接在工作区根里跑）：
// 与另一个 shared claim 指向**同一 canonical 路径**时允许共存（不同 LogicalTaskID 的
// 多条单任务/多条 IM 消息共享同一项目根）；包含/父子/别名/硬链接身份关系仍拒绝，
// 与独占 claim 的同路径也仍拒绝（fail-closed）。
func (r *AttemptRegistry) ClaimSharedRoot(id AttemptIdentity, root string, opts ResolveOptions) (string, error) {
	return r.claimRoot(id, root, opts, true)
}

// claimGrantRoot 按 LeaseGrant.Shared 选择独占/共享登记，统一全部租约调用点。
func claimGrantRoot(reg *AttemptRegistry, id AttemptIdentity, g LeaseGrant, opts ResolveOptions) (string, error) {
	if reg == nil {
		return "", attemptReasonErr(ReasonAttemptMismatch, g.Resource.Value, ErrAttemptMismatch, "attempt registry is nil")
	}
	if g.Shared {
		return reg.ClaimSharedRoot(id, g.Resource.Value, opts)
	}
	return reg.ClaimRoot(id, g.Resource.Value, opts)
}

func (r *AttemptRegistry) claimRoot(id AttemptIdentity, root string, opts ResolveOptions, shared bool) (string, error) {
	if r == nil {
		return "", attemptReasonErr(ReasonAttemptMismatch, root, ErrAttemptMismatch, "attempt registry is nil")
	}
	id = id.Normalize()
	if !id.Valid() {
		return "", attemptReasonErr(ReasonAttemptMismatch, root, ErrAttemptMismatch, "task id required for attempt identity")
	}
	res, canonical, err := resolveAttemptRoot(root, opts)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkActiveLocked(id); err != nil {
		return "", err
	}
	for i, claim := range r.roots {
		if claim.owner.same(id) {
			if sameResolvedPath(claim.path, canonical) {
				if shared && !claim.shared {
					r.roots[i].shared = true
				}
				return canonical, nil
			}
			continue
		}
		if r.rootClaimReclaimableLocked(id, claim) {
			continue
		}
		if shared && claim.shared && sameResolvedPath(claim.path, canonical) {
			// 共享项目根：双方都声明为共享且 canonical 完全相同 → 允许共同持有。
			continue
		}
		if attemptRootIntersects(canonical, res.FileIdentity, claim) {
			return "", attemptReasonErr(ReasonCrossAttemptRoot, root, ErrCrossAttemptRoot,
				"root %q conflicts with root %q owned by logical task %s attempt %d (task %s)",
				canonical, claim.path, claim.owner.LogicalTaskID, claim.owner.Attempt, claim.owner.TaskID)
		}
	}
	r.roots = append(r.roots, attemptRootClaim{
		owner:    id,
		path:     canonical,
		given:    root,
		identity: res.FileIdentity,
		shared:   shared,
	})
	return canonical, nil
}

// CheckRoot 校验请求目标/根路径不与任何其他 Attempt 的已登记根相交（含已退休旧 Attempt）。
func (r *AttemptRegistry) CheckRoot(id AttemptIdentity, root string, opts ResolveOptions) error {
	if r == nil {
		return attemptReasonErr(ReasonAttemptMismatch, root, ErrAttemptMismatch, "attempt registry is nil")
	}
	id = id.Normalize()
	if !id.Valid() {
		return attemptReasonErr(ReasonAttemptMismatch, root, ErrAttemptMismatch, "task id required for attempt identity")
	}
	res, canonical, err := resolveAttemptRoot(root, opts)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// 本身份持有的共享根：与另一 Attempt 的 shared claim 同路径时，目标落在共享根内
	// 属于本身份自己的租约范围，不按跨 Attempt 根拒绝。
	var ownShared []string
	for _, claim := range r.roots {
		if claim.owner.same(id) && claim.shared {
			ownShared = append(ownShared, claim.path)
		}
	}
	for _, claim := range r.roots {
		if claim.owner.same(id) {
			continue
		}
		if r.rootClaimReclaimableLocked(id, claim) {
			continue
		}
		if claim.shared && claimSharedBy(claim.path, ownShared) {
			continue
		}
		if attemptRootIntersects(canonical, res.FileIdentity, claim) {
			return attemptReasonErr(ReasonCrossAttemptRoot, root, ErrCrossAttemptRoot,
				"path %q intersects root %q owned by logical task %s attempt %d (task %s)",
				canonical, claim.path, claim.owner.LogicalTaskID, claim.owner.Attempt, claim.owner.TaskID)
		}
	}
	return nil
}

// claimSharedBy 报告 path 是否与 ownShared 中某条 canonical 路径相同。
func claimSharedBy(path string, ownShared []string) bool {
	for _, own := range ownShared {
		if sameResolvedPath(path, own) {
			return true
		}
	}
	return false
}

// RootOwner 返回与给定路径相交/包含的已登记根归属（优先最长匹配；无则 false）。
func (r *AttemptRegistry) RootOwner(root string, opts ResolveOptions) (AttemptIdentity, bool, error) {
	if r == nil {
		return AttemptIdentity{}, false, nil
	}
	res, canonical, err := resolveAttemptRoot(root, opts)
	if err != nil {
		return AttemptIdentity{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var best AttemptIdentity
	bestLen := -1
	for _, claim := range r.roots {
		if !attemptRootIntersects(canonical, res.FileIdentity, claim) {
			continue
		}
		if len(claim.path) > bestLen {
			bestLen = len(claim.path)
			best = claim.owner
		}
	}
	if bestLen < 0 {
		return AttemptIdentity{}, false, nil
	}
	return best, true, nil
}

// MarkRootsReclaimed 在该 Attempt 的租约/ACL/秘密 holder/fs-helper 全部确认回收且身份已退休后，
// 标记其根归属可被「不同 LogicalTaskID」的新任务接管。Attempt+1 继任者（同 LogicalTaskID）仍被拒绝。
// 身份仍活跃时 fail-closed 返回 false，不改动任何根归属。
func (r *AttemptRegistry) MarkRootsReclaimed(id AttemptIdentity) bool {
	if r == nil {
		return false
	}
	id = id.Normalize()
	if !id.Valid() {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.active[id.LogicalTaskID]; ok && cur.same(id) {
		return false
	}
	marked := false
	for i := range r.roots {
		if r.roots[i].owner.same(id) {
			r.roots[i].reclaimed = true
			marked = true
		}
	}
	return marked
}

// rootClaimReclaimableLocked 报告 claim 是否已被确认回收且请求方不是同一 LogicalTaskID 的
// Attempt+1 继任者。调用方必须持有 r.mu。
func (r *AttemptRegistry) rootClaimReclaimableLocked(id AttemptIdentity, claim attemptRootClaim) bool {
	if !claim.reclaimed || claim.owner.LogicalTaskID == id.LogicalTaskID {
		return false
	}
	if cur, ok := r.active[claim.owner.LogicalTaskID]; ok && cur.same(claim.owner) {
		return false
	}
	return true
}

// RootsOf 返回某身份已登记的根目录（canonical 路径副本）。
func (r *AttemptRegistry) RootsOf(id AttemptIdentity) []string {
	if r == nil {
		return nil
	}
	id = id.Normalize()
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, claim := range r.roots {
		if claim.owner.same(id) {
			out = append(out, claim.path)
		}
	}
	return out
}

// Known 报告身份是否曾被登记/退休（用于诊断与测试）。
func (r *AttemptRegistry) Known(id AttemptIdentity) bool {
	if r == nil {
		return false
	}
	id = id.Normalize()
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.known[id.key()]; ok {
		return true
	}
	_, ok := r.retired[id.key()]
	return ok
}
