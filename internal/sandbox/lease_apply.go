package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// M2-4：LeaseApplyService —— 从 M1-5 LeasePlan 物化 ACL 授权 + revision 对齐。
//
// 冻结口径（v5 / M0-0 §9.1 / spike S3）：
//   - Grant/Revoke 同步返回 applied revision；只有 applied == current 才放行；
//   - apply 失败 fail-closed（不推进 applied revision；service 进入 fail-closed，
//     直到下一次完整成功物化才恢复）；
//   - 与 LeaseManager revision 对齐：plan.Revision 必须等于 Manager.CurrentRevision，
//     且 plan 内每条 grant 必须是 Manager 当前活跃租约（防止伪造 plan 扩权）；
//   - 空目录根顺序（spike S3）：建/检查空目录 → 先授根目录写 ACE → 再 checkout 填充
//     → 最后授 gitdir/refs/logs 等其余授权；禁止对已填充 worktree 事后授权。

// AttemptPrincipal 返回 per-Attempt principal 字符串（与 LeaseSandbox 一致）。
func AttemptPrincipal(taskID string, attempt int) string {
	if attempt <= 0 {
		attempt = 1
	}
	return fmt.Sprintf("attempt:%s:%d", strings.TrimSpace(taskID), attempt)
}

func normalizeLeaseGrant(g LeaseGrant) (LeaseGrant, error) {
	g.LeaseID = strings.TrimSpace(g.LeaseID)
	g.LogicalTaskID = strings.TrimSpace(g.LogicalTaskID)
	g.TaskID = strings.TrimSpace(g.TaskID)
	g.Principal = strings.TrimSpace(g.Principal)
	g.Resource.Kind = strings.TrimSpace(g.Resource.Kind)
	g.Resource.Value = strings.TrimSpace(g.Resource.Value)
	g.Operation = Operation(strings.TrimSpace(string(g.Operation)))
	g.PolicyVersion = strings.TrimSpace(g.PolicyVersion)
	if g.Attempt <= 0 {
		g.Attempt = 1
	}
	if g.LogicalTaskID == "" {
		g.LogicalTaskID = g.TaskID
	}
	if g.Principal == "" && g.TaskID != "" {
		g.Principal = AttemptPrincipal(g.TaskID, g.Attempt)
	}
	if err := validateGrant(&g); err != nil {
		return g, &ACLError{
			Code: ACLCodeInvalidRequest, LeaseID: g.LeaseID, Principal: g.Principal, Path: g.Resource.Value,
			Detail: "invalid lease grant", Err: err,
		}
	}
	return g, nil
}

// LeaseApplyService 把 LeasePlan/LeaseGrant 物化到可注入 ACL 后端并维护 applied revision。
type LeaseApplyService struct {
	Manager LeaseManager
	Backend ACLBackend
	// Policy 可选：包含策略（Forbidden/活跃租约相交拒绝）。nil 表示本层不做额外包含检查。
	Policy *ContainmentPolicy
	// Secrets 可选：显式秘密 deny 管理器（M2-11）。nil 表示无显式秘密拒绝（非沙箱/旧行为不变）。
	Secrets *SecretDenyManager
	// Attempts 可选：Attempt 身份/根归属注册表（M4-2）。未设置时回退使用 Manager 上的注册表。
	Attempts *AttemptRegistry

	mu           sync.Mutex
	applied      uint64
	failClosed   bool
	materialized map[string]LeaseGrant // leaseID -> 已物化 grant
}

// NewLeaseApplyService 构造 LeaseApplyService。
func NewLeaseApplyService(manager LeaseManager, backend ACLBackend) *LeaseApplyService {
	return &LeaseApplyService{
		Manager:      manager,
		Backend:      backend,
		materialized: make(map[string]LeaseGrant),
	}
}

// attemptRegistry 返回本服务使用的 AttemptRegistry（显式字段优先，其次 Manager 实现）。
func (s *LeaseApplyService) attemptRegistry() *AttemptRegistry {
	if s == nil {
		return nil
	}
	if s.Attempts != nil {
		return s.Attempts
	}
	if m, ok := s.Manager.(interface{ AttemptRegistry() *AttemptRegistry }); ok {
		return m.AttemptRegistry()
	}
	return nil
}

func (s *LeaseApplyService) checkAttemptGrant(g LeaseGrant) error {
	reg := s.attemptRegistry()
	if reg == nil {
		return nil
	}
	id := AttemptIdentity{LogicalTaskID: logicalTaskIDOrTaskID(g), TaskID: g.TaskID, Attempt: g.Attempt}.Normalize()
	if err := reg.CheckActive(id); err != nil {
		return err
	}
	if isPathResource(g.Resource) {
		if _, err := claimGrantRoot(reg, id, g, claimRootResolveOptions(g.Resource.Value)); err != nil {
			return err
		}
	}
	return nil
}

// AppliedRevision 返回最近一次成功物化并认证的 revision。
func (s *LeaseApplyService) AppliedRevision() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applied
}

// ValidateApplied 仅当 applied == current 且 service 未 fail-closed 时放行。
func (s *LeaseApplyService) ValidateApplied(applied uint64) error {
	if s == nil || s.Manager == nil {
		return ErrStaleRevision
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failClosed {
		return &ACLError{Code: ACLCodeApplyFailed, Detail: "lease apply service is fail-closed after apply failure"}
	}
	if err := s.Manager.ValidateApplied(applied); err != nil {
		return err
	}
	if applied != s.applied {
		return fmt.Errorf("%w: service applied=%d want=%d", ErrStaleRevision, s.applied, applied)
	}
	return nil
}

func leaseActiveInPlan(plan LeasePlan, g LeaseGrant) bool {
	for _, p := range plan.Grants {
		if p.LeaseID == g.LeaseID && sameGrant(p, g) {
			return true
		}
	}
	return false
}

func samePathResource(g LeaseGrant, root string) bool {
	if !isPathResource(g.Resource) {
		return false
	}
	return sameCleanPath(strings.TrimSpace(g.Resource.Value), strings.TrimSpace(root))
}

func applyGrantACL(b ACLBackend, g LeaseGrant) error {
	if b == nil {
		return &ACLError{Code: ACLCodeInvalidRequest, LeaseID: g.LeaseID, Detail: "acl backend required"}
	}
	if !isPathResource(g.Resource) {
		return nil
	}
	path := strings.TrimSpace(g.Resource.Value)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, LeaseID: g.LeaseID, Principal: g.Principal, Detail: "path required"}
	}
	var op string
	var err error
	switch g.Operation {
	case OperationRead, OperationExec:
		op = ACLOpGrantRead
		err = b.GrantRead(g.Principal, path)
	case OperationWrite, OperationDelete, OperationMove:
		op = ACLOpGrantWrite
		err = b.GrantWrite(g.Principal, path)
	default:
		return &ACLError{
			Code: ACLCodeInvalidRequest, Op: string(g.Operation), LeaseID: g.LeaseID,
			Principal: g.Principal, Path: path, Detail: "unsupported lease operation for path ACL",
		}
	}
	if err != nil {
		return wrapACLBackendError(op, g, err)
	}
	return nil
}

func revokeGrantACL(b ACLBackend, g LeaseGrant) error {
	if b == nil {
		return &ACLError{Code: ACLCodeInvalidRequest, LeaseID: g.LeaseID, Detail: "acl backend required"}
	}
	if !isPathResource(g.Resource) {
		return nil
	}
	path := strings.TrimSpace(g.Resource.Value)
	var op string
	var err error
	switch g.Operation {
	case OperationRead, OperationExec:
		op = ACLOpRevokeRead
		err = b.RevokeRead(g.Principal, path)
	case OperationWrite, OperationDelete, OperationMove:
		op = ACLOpRevokeWrite
		err = b.RevokeWrite(g.Principal, path)
	default:
		return &ACLError{
			Code: ACLCodeInvalidRequest, Op: string(g.Operation), LeaseID: g.LeaseID,
			Principal: g.Principal, Path: path, Detail: "unsupported lease operation for path ACL",
		}
	}
	if err != nil {
		return wrapACLBackendError(op, g, err)
	}
	return nil
}

// ContextACLBackend 是 ACLBackend 的**可选**能力：把 srt-win 这类外部命令的执行
// 绑定到调用方 ctx（取消即 kill 子进程，不再无限期占着 apply/backend 的互斥锁）。
//
// 为什么是可选接口而不是改 ACLBackend：本仓大量测试用 FakeACLBackend（纯内存），
// 生产用 SrtWinACLBackend；只给真实 adapter 加 ctx 版本，接口与既有语义都不动。
// 用途：自重启交接的池 Lease 回收必须在有限时间内结束（见 core.CleanupLeaseArtifacts）。
type ContextACLBackend interface {
	RevokeReadContext(ctx context.Context, principal, path string) error
	RevokeWriteContext(ctx context.Context, principal, path string) error
	RevokePrincipalContext(ctx context.Context, principal string) error
}

// revokeGrantACLWithContext 在后端支持时把撤销调用绑到 ctx；否则沿用无 ctx 的老方法。
func revokeGrantACLWithContext(ctx context.Context, b ACLBackend, g LeaseGrant) error {
	cb, ok := b.(ContextACLBackend)
	if !ok {
		return revokeGrantACL(b, g)
	}
	if !isPathResource(g.Resource) {
		return nil
	}
	path := strings.TrimSpace(g.Resource.Value)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, LeaseID: g.LeaseID, Principal: g.Principal, Detail: "path required"}
	}
	var op string
	var err error
	switch g.Operation {
	case OperationRead, OperationExec:
		op = ACLOpRevokeRead
		err = cb.RevokeReadContext(ctx, g.Principal, path)
	case OperationWrite, OperationDelete, OperationMove:
		op = ACLOpRevokeWrite
		err = cb.RevokeWriteContext(ctx, g.Principal, path)
	default:
		return &ACLError{
			Code: ACLCodeInvalidRequest, Op: string(g.Operation), LeaseID: g.LeaseID,
			Principal: g.Principal, Path: path, Detail: "unsupported lease operation for path ACL",
		}
	}
	if err != nil {
		return wrapACLBackendError(op, g, err)
	}
	return nil
}

func revokePrincipalWithContext(ctx context.Context, b ACLBackend, p string) error {
	if cb, ok := b.(ContextACLBackend); ok {
		return cb.RevokePrincipalContext(ctx, p)
	}
	return b.RevokePrincipal(p)
}

func wrapACLBackendError(op string, g LeaseGrant, err error) error {
	var ae *ACLError
	if errors.As(err, &ae) {
		return err
	}
	return &ACLError{
		Code: ACLCodeApplyFailed, Op: op, LeaseID: g.LeaseID,
		Principal: g.Principal, Path: g.Resource.Value,
		Detail: "acl backend apply failed (fail-closed)", Err: err,
	}
}

func (s *LeaseApplyService) markFailedLocked() {
	s.failClosed = true
}

// Grant 申请租约并同步物化 ACL，成功返回 applied revision；失败 fail-closed。
func (s *LeaseApplyService) Grant(g LeaseGrant) (uint64, error) {
	return s.GrantWithSecrets(g)
}

// GrantWithSecrets 先应用显式秘密 deny（位于任务执行/读与任何 allow 授权之前），再物化租约 ACL。
// 顺序：1) 规范化/策略校验；2) 秘密 deny apply（0->1 时 stamp）；3) Manager.Grant；
// 4) allow ACL apply；5) ValidateApplied。任一步失败 fail-closed，不推进 applied revision。
func (s *LeaseApplyService) GrantWithSecrets(g LeaseGrant, specs ...DenySpec) (uint64, error) {
	if s == nil || s.Manager == nil || s.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	normalized, err := normalizeLeaseGrant(g)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkAttemptGrant(normalized); err != nil {
		return 0, err
	}
	if err := s.Policy.ValidateGrant(normalized); err != nil {
		return 0, err
	}
	if s.Secrets != nil {
		if err := s.Secrets.CheckGrant(normalized); err != nil {
			return 0, err
		}
	}
	secretHolder := SecretHolder(normalized.TaskID, normalized.Attempt)
	secretApplied := false
	hadSecretHolder := false
	if s.Secrets != nil && len(specs) > 0 {
		hadSecretHolder = s.Secrets.HasHolder(secretHolder)
		if _, serr := s.Secrets.AddHolder(secretHolder, specs...); serr != nil {
			s.markFailedLocked()
			return 0, serr
		}
		secretApplied = true
		if cerr := s.Secrets.CheckGrant(normalized); cerr != nil {
			if !hadSecretHolder {
				_, _ = s.Secrets.RemoveHolder(secretHolder)
			}
			return 0, cerr
		}
	}
	rollbackSecrets := func() {
		if secretApplied && !hadSecretHolder {
			_, _ = s.Secrets.RemoveHolder(secretHolder)
		}
	}
	prevRev := s.Manager.CurrentRevision()
	// 方案一：扩租约时借用会话 token 里已有的 capability SID（同任务既有写根的 SID），
	// 批准后给新目标目录加一条该 SID 的 ACE，运行中的沙箱进程无需重启 ACP 即可写入。
	borrowedSID := s.borrowedCapabilitySIDLocked(normalized)
	rev, err := s.Manager.Grant(normalized)
	if err != nil {
		rollbackSecrets()
		return 0, err
	}
	plan := s.Manager.Plan()
	if !leaseActiveInPlan(plan, normalized) {
		rollbackSecrets()
		if s.failClosed {
			return 0, &ACLError{Code: ACLCodeApplyFailed, Detail: "lease apply service is fail-closed after apply failure"}
		}
		if s.applied != rev {
			return 0, fmt.Errorf("%w: service applied=%d current=%d", ErrStaleRevision, s.applied, rev)
		}
		return rev, nil
	}
	if old, ok := s.materialized[normalized.LeaseID]; ok && !sameGrant(old, normalized) {
		rollbackSecrets()
		return 0, fmt.Errorf("%w: lease %s bound differently in apply service", ErrLeaseConflict, normalized.LeaseID)
	}
	if _, already := s.materialized[normalized.LeaseID]; !already {
		if err := applyGrantACL(s.Backend, normalized); err != nil {
			_ = revokeGrantACL(s.Backend, normalized)
			if rev != prevRev {
				_, _ = s.Manager.Revoke(normalized.LeaseID)
			}
			rollbackSecrets()
			s.markFailedLocked()
			return 0, err
		}
	}
	if err := s.Manager.ValidateApplied(rev); err != nil {
		rollbackSecrets()
		s.markFailedLocked()
		return 0, err
	}
	if borrowedSID != "" {
		if _, already := s.materialized[normalized.LeaseID]; !already {
			if err := AddCapabilityWriteACE(normalized.Resource.Value, borrowedSID); err != nil {
				// 借用 ACE 失败：回滚本次租约与 ACL（fail-closed，避免"批了也写不进去"）。
				_ = revokeGrantACL(s.Backend, normalized)
				_, _ = s.Manager.Revoke(normalized.LeaseID)
				rollbackSecrets()
				s.markFailedLocked()
				return 0, &ACLError{Code: ACLCodeApplyFailed, Detail: "add borrowed capability ACE failed", Err: err}
			}
		}
	}
	s.materialized[normalized.LeaseID] = normalized
	s.applied = rev
	s.failClosed = false
	return rev, nil
}

// borrowedCapabilitySIDLocked 取「当前会话 token 里已有」的 capability SID：
// 同任务/同 Attempt 既有 path 写租约根 ACL 中的 srt-win capability SID（S-1-0-…）。
// 仅用于运行期扩租约（GrantWithSecrets）；首次物化（MaterializePlanWithSecrets）不经过这里。
func (s *LeaseApplyService) borrowedCapabilitySIDLocked(g LeaseGrant) string {
	if s == nil || s.Manager == nil || !isPathResource(g.Resource) {
		return ""
	}
	switch g.Operation {
	case OperationWrite, OperationDelete, OperationMove:
	default:
		return ""
	}
	for _, other := range s.Manager.Plan().Grants {
		if other.LeaseID == g.LeaseID {
			continue
		}
		if strings.TrimSpace(other.TaskID) != strings.TrimSpace(g.TaskID) {
			continue
		}
		if normalizedAttempt(other.Attempt) != normalizedAttempt(g.Attempt) {
			continue
		}
		if !isPathResource(other.Resource) || other.Operation != OperationWrite {
			continue
		}
		if sids, err := CapabilitySIDsInDACL(other.Resource.Value); err == nil && len(sids) > 0 {
			return sids[0]
		}
	}
	return ""
}

// collectPathCapabilitySIDs 收集一批租约根 ACL 里的能力 SID（撤销前调用：forget 会删掉
// 根自身的能力 SID ACE）。
func collectPathCapabilitySIDs(grants []LeaseGrant) map[string]struct{} {
	out := map[string]struct{}{}
	for _, g := range grants {
		if !isPathResource(g.Resource) {
			continue
		}
		sids, err := CapabilitySIDsInDACL(g.Resource.Value)
		if err != nil {
			continue
		}
		for _, sid := range sids {
			out[sid] = struct{}{}
		}
	}
	return out
}

// removeCapabilitySIDsFromRoots 从 roots 移除 sidSet 中的能力 SID ACE（幂等；用于清理
// 扩租约时借用的 capability SID ACE——srt-win 的 acl forget 只管它自己的 SID）。
func removeCapabilitySIDsFromRoots(grants []LeaseGrant, sidSet map[string]struct{}) {
	if len(sidSet) == 0 {
		return
	}
	seenRoot := map[string]struct{}{}
	for _, g := range grants {
		if !isPathResource(g.Resource) {
			continue
		}
		root := strings.TrimSpace(g.Resource.Value)
		if root == "" {
			continue
		}
		key := strings.ToLower(root)
		if _, dup := seenRoot[key]; dup {
			continue
		}
		seenRoot[key] = struct{}{}
		for sid := range sidSet {
			_ = RemoveCapabilityWriteACE(root, sid)
		}
	}
}

// IsPlanMaterialized reports whether plan is already fully materialized in this apply
// service (all grants in s.materialized, applied revision aligned, not fail-closed).
// Used by sandbox idle-reuse fast path to avoid re-issuing ACL grants/secret denies.
func (s *LeaseApplyService) IsPlanMaterialized(plan LeasePlan) bool {
	if s == nil || s.Manager == nil || s.Backend == nil || len(plan.Grants) == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failClosed || plan.Revision == 0 || s.applied != plan.Revision {
		return false
	}
	if s.Manager.CurrentRevision() != plan.Revision {
		return false
	}
	for _, raw := range plan.Grants {
		g, err := normalizeLeaseGrant(raw)
		if err != nil {
			return false
		}
		old, ok := s.materialized[g.LeaseID]
		if !ok || !sameGrant(old, g) {
			return false
		}
	}
	return true
}

// RestampReadGrants 重新物化当前所有已物化的读/执行路径租约（幂等）。
// 用途：doctor 探针 cleanupGrant 调 `srt-win acl revoke --holder-pid` 按 holder 清空
// 会话级 read claim；若探针 holder 与运行时 holder 相同，会抹掉所有任务（含 idle 任务）
// 的读授权。调用方在每次 doctor 后调用本方法全局恢复，不只当前任务。
func (s *LeaseApplyService) RestampReadGrants() error {
	if s == nil || s.Manager == nil {
		return &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.materialized) == 0 {
		return nil
	}
	if s.Backend == nil {
		return &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	inspector, canInspect := s.Backend.(ReadGrantInspector)
	ids := make([]string, 0, len(s.materialized))
	for id := range s.materialized {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		g := s.materialized[id]
		if !isPathResource(g.Resource) {
			continue
		}
		switch g.Operation {
		case OperationRead, OperationExec:
		default:
			continue
		}
		path := strings.TrimSpace(g.Resource.Value)
		if path == "" {
			continue
		}
		// 路径已不存在（任务终态后私有根被清理，但清理链路曾失败——如仓库会话锁
		// 争用导致 revoke 超时——留下残留记录）：死租约永远无法重授，剔除记录而不是
		// 让全局 doctor 门对后续所有任务永久 fail-closed（N22 真实隔离补验实测：
		// 一个失败任务的残留读租约卡死整实例）。真实 ACL 失败仍走下方 fail-closed。
		if _, statErr := os.Stat(path); statErr != nil && os.IsNotExist(statErr) {
			delete(s.materialized, id)
			continue
		}
		// 仍存在则保留幂等快路径（不发 ACL 命令）；只有被外部 holder 级 revoke
		// 抹掉的读授权才重新 GrantRead。
		if canInspect && inspector.HasReadGrant(g.Principal, path) {
			continue
		}
		if err := s.Backend.GrantRead(g.Principal, path); err != nil {
			return wrapACLBackendError(ACLOpGrantRead, g, err)
		}
	}
	return nil
}

// Revoke 撤销租约并同步回收 ACL；返回 applied revision（幂等）。
func (s *LeaseApplyService) Revoke(leaseID string) (uint64, error) {
	if s == nil || s.Manager == nil || s.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	leaseID = strings.TrimSpace(leaseID)
	s.mu.Lock()
	defer s.mu.Unlock()
	var target LeaseGrant
	hasTarget := false
	if g, ok := s.materialized[leaseID]; ok {
		target, hasTarget = g, true
	} else {
		for _, g := range s.Manager.Plan().Grants {
			if g.LeaseID == leaseID {
				target, hasTarget = g, true
				break
			}
		}
	}
	// 扩租约借用 ACE 清理：撤销前收集（含 target 与同任务其他写根的）能力 SID；
	// forget 会先删掉根自身的能力 SID ACE，所以必须在 revoke 前读。
	borrowedSIDs := collectPathCapabilitySIDs(s.Manager.Plan().Grants)
	rev, err := s.Manager.Revoke(leaseID)
	if err != nil {
		s.markFailedLocked()
		return 0, err
	}
	if hasTarget {
		if err := revokeGrantACL(s.Backend, target); err != nil {
			s.markFailedLocked()
			return 0, err
		}
		// 清理扩租约时借用（同任务其他写根）的 capability SID ACE（srt-win forget 只管自己的 SID）。
		removeCapabilitySIDsFromRoots([]LeaseGrant{target}, borrowedSIDs)
		delete(s.materialized, leaseID)
		if s.Secrets != nil && !s.holderHasLeaseLocked(target.TaskID, target.Attempt, leaseID) {
			if _, serr := s.Secrets.ReleaseTask(target.TaskID, target.Attempt); serr != nil {
				s.markFailedLocked()
				return 0, serr
			}
		}
	}
	if err := s.Manager.ValidateApplied(rev); err != nil {
		s.markFailedLocked()
		return 0, err
	}
	if !hasTarget && s.applied != rev {
		return 0, fmt.Errorf("%w: service applied=%d current=%d", ErrStaleRevision, s.applied, rev)
	}
	s.applied = rev
	s.failClosed = false
	return rev, nil
}

// RevokeTask 按 (TaskID, Attempt) 撤销租约并回收 ACL（Attempt<=0 表示全部 Attempt）。
func (s *LeaseApplyService) RevokeTask(taskID string, attempt int) (uint64, error) {
	return s.RevokeTaskWithContext(context.Background(), taskID, attempt)
}

// RevokeTaskWithContext 是 RevokeTask 的可限时版本：把每条 ACL 撤销（srt-win
// acl forget / revoke / restore）绑到 ctx，并在慢调用之间检查取消。
//
// 背景：自重启交接的「池 + recycling 行」场景会把这一步放在 listener 让出之前；
// 一个卡住的 srt-win 子进程就能让整条重启链路（含 rollbackBinary 兜底）永不到达。
// ctx 到期时按既有 apply 失败语义 fail-closed 返回，池行保持 recycling 供重试，
// 不再把调用方无限期钉死在 s.mu 上。
func (s *LeaseApplyService) RevokeTaskWithContext(ctx context.Context, taskID string, attempt int) (uint64, error) {
	if s == nil || s.Manager == nil || s.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	taskID = strings.TrimSpace(taskID)
	if attempt <= 0 {
		attempt = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("revoke task: %w", err)
	}
	// 收集待回收 ACL：活跃 plan + 已物化表（覆盖部分失败后的重试）。
	candidates := map[string]LeaseGrant{}
	for _, g := range s.Manager.Plan().Grants {
		if strings.TrimSpace(g.TaskID) != taskID {
			continue
		}
		if attempt > 0 && normalizedAttempt(g.Attempt) != attempt {
			continue
		}
		candidates[g.LeaseID] = g
	}
	for id, g := range s.materialized {
		if strings.TrimSpace(g.TaskID) != taskID {
			continue
		}
		if attempt > 0 && normalizedAttempt(g.Attempt) != attempt {
			continue
		}
		candidates[id] = g
	}
	// 扩租约借用 ACE 清理：撤销前收集全部候选根的能力 SID（forget 会删掉根自己的）。
	borrowedSIDs := collectPathCapabilitySIDs(func() []LeaseGrant {
		out := make([]LeaseGrant, 0, len(candidates))
		for _, g := range candidates {
			out = append(out, g)
		}
		return out
	}())
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("revoke task: %w", err)
	}
	rev, err := s.Manager.RevokeTask(taskID, attempt)
	if err != nil {
		s.markFailedLocked()
		return 0, err
	}
	allOK := true
	var firstErr error
	for id, g := range candidates {
		if err := ctx.Err(); err != nil {
			allOK = false
			if firstErr == nil {
				firstErr = fmt.Errorf("revoke task: %w", err)
			}
			break
		}
		if err := revokeGrantACLWithContext(ctx, s.Backend, g); err != nil {
			allOK = false
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		delete(s.materialized, id)
	}
	if !allOK {
		s.markFailedLocked()
		return 0, firstErr
	}
	if err := ctx.Err(); err != nil {
		s.markFailedLocked()
		return 0, fmt.Errorf("revoke task: %w", err)
	}
	{
		list := make([]LeaseGrant, 0, len(candidates))
		for _, g := range candidates {
			list = append(list, g)
		}
		removeCapabilitySIDsFromRoots(list, borrowedSIDs)
	}
	// M4-2：按 (TaskID, Attempt) 回收后清除该 Attempt principal 的残余 ACL/SID 登记（幂等）。
	principals := map[string]struct{}{}
	for _, g := range candidates {
		if p := strings.TrimSpace(g.Principal); p != "" {
			principals[p] = struct{}{}
		}
	}
	if attempt > 0 {
		principals[AttemptPrincipal(taskID, attempt)] = struct{}{}
	}
	for p := range principals {
		if err := ctx.Err(); err != nil {
			s.markFailedLocked()
			return 0, fmt.Errorf("revoke task: %w", err)
		}
		if err := revokePrincipalWithContext(ctx, s.Backend, p); err != nil {
			s.markFailedLocked()
			return 0, wrapACLBackendError(ACLOpRevokeAll, LeaseGrant{Principal: p}, err)
		}
	}
	if s.Secrets != nil {
		if _, serr := s.Secrets.ReleaseTask(taskID, attempt); serr != nil {
			s.markFailedLocked()
			return 0, serr
		}
	}
	if reg := s.attemptRegistry(); reg != nil {
		reg.RetireByTask(taskID, attempt)
	}
	if err := s.Manager.ValidateApplied(rev); err != nil {
		s.markFailedLocked()
		return 0, err
	}
	if len(candidates) == 0 && s.applied != rev {
		return 0, fmt.Errorf("%w: service applied=%d current=%d", ErrStaleRevision, s.applied, rev)
	}
	s.applied = rev
	s.failClosed = false
	return rev, nil
}

// RetireAttempt 退休指定 Attempt：撤销其租约/ACL/秘密持有者并标记身份失效（M4-2；幂等）。
func (s *LeaseApplyService) RetireAttempt(id AttemptIdentity) (uint64, error) {
	if s == nil || s.Manager == nil || s.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	id = id.Normalize()
	if !id.Valid() {
		return 0, attemptReasonErr(ReasonAttemptMismatch, "", ErrAttemptMismatch, "task id required for attempt identity")
	}
	rev, err := s.RevokeTask(id.TaskID, id.Attempt)
	if err != nil {
		return rev, err
	}
	if reg := s.attemptRegistry(); reg != nil {
		reg.Retire(id)
	}
	return rev, nil
}

// normalizePlanForApply 校验 plan revision/活跃租约并规范化 grants。
func (s *LeaseApplyService) normalizePlanForApplyLocked(plan LeasePlan) ([]LeaseGrant, error) {
	if s.Manager == nil || s.Backend == nil {
		return nil, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	if plan.Revision != s.Manager.CurrentRevision() {
		return nil, fmt.Errorf("%w: plan revision=%d current=%d", ErrStaleRevision, plan.Revision, s.Manager.CurrentRevision())
	}
	active := s.Manager.Plan()
	seen := map[string]struct{}{}
	out := make([]LeaseGrant, 0, len(plan.Grants))
	for _, raw := range plan.Grants {
		g, err := normalizeLeaseGrant(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[g.LeaseID]; dup {
			return nil, &ACLError{Code: ACLCodeInvalidRequest, LeaseID: g.LeaseID, Detail: "duplicate lease in plan"}
		}
		seen[g.LeaseID] = struct{}{}
		if !leaseActiveInPlan(active, g) {
			return nil, &ACLError{Code: ACLCodeInvalidRequest, LeaseID: g.LeaseID, Detail: "plan grant is not an active manager lease"}
		}
		if err := s.checkAttemptGrant(g); err != nil {
			return nil, err
		}
		if err := s.Policy.ValidateGrant(g); err != nil {
			return nil, err
		}
		if s.Secrets != nil {
			if err := s.Secrets.CheckGrant(g); err != nil {
				return nil, err
			}
		}
		out = append(out, g)
	}
	return out, nil
}

func (s *LeaseApplyService) applyGrantsLocked(grants []LeaseGrant, skip map[string]bool) ([]LeaseGrant, error) {
	var newly []LeaseGrant
	rollback := func() {
		for i := len(newly) - 1; i >= 0; i-- {
			_ = revokeGrantACL(s.Backend, newly[i])
		}
	}
	for _, g := range grants {
		if skip != nil && skip[g.LeaseID] {
			continue
		}
		if old, ok := s.materialized[g.LeaseID]; ok {
			if !sameGrant(old, g) {
				return newly, fmt.Errorf("%w: lease %s bound differently in apply service", ErrLeaseConflict, g.LeaseID)
			}
			continue
		}
		if err := applyGrantACL(s.Backend, g); err != nil {
			rollback()
			return nil, err
		}
		newly = append(newly, g)
	}
	return newly, nil
}

func (s *LeaseApplyService) normalizeGeneratedGrantsLocked(grants []LeaseGrant) ([]LeaseGrant, error) {
	if s.Manager == nil || s.Backend == nil {
		return nil, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	if len(grants) == 0 {
		return nil, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease plan has no grants"}
	}
	seen := make(map[string]struct{}, len(grants))
	out := make([]LeaseGrant, 0, len(grants))
	for _, raw := range grants {
		g, err := normalizeLeaseGrant(raw)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[g.LeaseID]; dup {
			return nil, &ACLError{Code: ACLCodeInvalidRequest, LeaseID: g.LeaseID, Detail: "duplicate lease in plan"}
		}
		seen[g.LeaseID] = struct{}{}
		if err := s.checkAttemptGrant(g); err != nil {
			return nil, err
		}
		if err := s.Policy.ValidateGrant(g); err != nil {
			return nil, err
		}
		if s.Secrets != nil {
			if err := s.Secrets.CheckGrant(g); err != nil {
				return nil, err
			}
		}
		out = append(out, g)
	}
	return out, nil
}

// MaterializePlanWithSecrets 原子物化自动生成的 LeasePlan（M5-6 auto-lease）：
//  1. 校验/规范化全部 grant、活跃 Attempt、策略与既有 secret deny 冲突；
//  2. 先应用显式 secret deny-read/deny-write（含硬链接 fail-closed），失败不物化任何 allow；
//  3. 再应用 allow ACL；失败回滚已物化 ACL 与本次新增 secret holder；
//  4. 最后经 PlanGranter 在单 revision 内持久化/生效租约计划（持久化失败回滚内存快照）；
//  5. 校验 applied revision。
//
// 任一步失败 fail-closed：不推进 applied revision；manager 在持久化前失败时 revision 不变。
func (s *LeaseApplyService) MaterializePlanWithSecrets(plan LeasePlan, secrets map[string][]DenySpec) (uint64, error) {
	if s == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "nil lease apply service"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Manager == nil || s.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	grants, err := s.normalizeGeneratedGrantsLocked(plan.Grants)
	if err != nil {
		return 0, err
	}
	granter, ok := s.Manager.(PlanGranter)
	if !ok {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease manager does not support atomic plan materialization"}
	}
	addedSecrets, err := s.applySecretsLocked(secrets)
	if err != nil {
		s.markFailedLocked()
		return 0, err
	}
	committedSecrets := false
	defer func() {
		if !committedSecrets {
			s.rollbackAddedSecretsLocked(addedSecrets)
		}
	}()
	if s.Secrets != nil {
		for _, g := range grants {
			if cerr := s.Secrets.CheckGrant(g); cerr != nil {
				s.markFailedLocked()
				return 0, cerr
			}
		}
	}
	newly, err := s.applyGrantsLocked(grants, nil)
	if err != nil {
		s.markFailedLocked()
		return 0, err
	}
	rollbackACL := func() {
		for i := len(newly) - 1; i >= 0; i-- {
			_ = revokeGrantACL(s.Backend, newly[i])
		}
	}
	rev, err := granter.GrantPlan(grants)
	if err != nil {
		rollbackACL()
		s.markFailedLocked()
		return 0, err
	}
	if err := s.Manager.ValidateApplied(rev); err != nil {
		rollbackACL()
		s.markFailedLocked()
		return 0, err
	}
	for _, g := range grants {
		s.materialized[g.LeaseID] = g
	}
	committedSecrets = true
	s.applied = rev
	s.failClosed = false
	return rev, nil
}

// ApplyPlan 把整份 LeasePlan 物化到 ACL 后端；成功返回 applied revision（= plan.Revision）。
func (s *LeaseApplyService) ApplyPlan(plan LeasePlan) (uint64, error) {
	return s.ApplyPlanWithSecrets(plan, nil)
}

// ApplyPlanWithSecrets 先按 holder 应用显式秘密 deny（全部成功后才物化 allow ACL），
// 再物化 LeasePlan；deny apply 失败 fail-closed（不物化任何 allow，不推进 applied revision）。
func (s *LeaseApplyService) ApplyPlanWithSecrets(plan LeasePlan, secrets map[string][]DenySpec) (uint64, error) {
	if s == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "nil lease apply service"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	grants, err := s.normalizePlanForApplyLocked(plan)
	if err != nil {
		return 0, err
	}
	addedSecrets, err := s.applySecretsLocked(secrets)
	if err != nil {
		s.markFailedLocked()
		return 0, err
	}
	committedSecrets := false
	defer func() {
		if !committedSecrets {
			s.rollbackAddedSecretsLocked(addedSecrets)
		}
	}()
	if s.Secrets != nil {
		for _, g := range grants {
			if cerr := s.Secrets.CheckGrant(g); cerr != nil {
				return 0, cerr
			}
		}
	}
	newly, err := s.applyGrantsLocked(grants, nil)
	if err != nil {
		s.markFailedLocked()
		return 0, err
	}
	if err := s.Manager.ValidateApplied(plan.Revision); err != nil {
		for i := len(newly) - 1; i >= 0; i-- {
			_ = revokeGrantACL(s.Backend, newly[i])
		}
		s.markFailedLocked()
		return 0, err
	}
	for _, g := range newly {
		s.materialized[g.LeaseID] = g
	}
	committedSecrets = true
	s.applied = plan.Revision
	s.failClosed = false
	return plan.Revision, nil
}

func (s *LeaseApplyService) applySecretsLocked(secrets map[string][]DenySpec) ([]string, error) {
	if s.Secrets == nil || len(secrets) == 0 {
		return nil, nil
	}
	holders := make([]string, 0, len(secrets))
	for holder := range secrets {
		holders = append(holders, holder)
	}
	sort.Strings(holders)
	var added []string
	for _, holder := range holders {
		specs := secrets[holder]
		holder = strings.TrimSpace(holder)
		if holder == "" {
			s.rollbackAddedSecretsLocked(added)
			return nil, &ACLError{Code: ACLCodeInvalidRequest, Detail: "secret deny holder required"}
		}
		if s.Secrets.HasHolder(holder) {
			// Policy/spec changes must converge: prune stale targets/modes and add new ones.
			if !s.Secrets.HolderMatches(holder, specs...) {
				if _, err := s.Secrets.SyncHolder(holder, specs...); err != nil {
					s.rollbackAddedSecretsLocked(added)
					return nil, err
				}
			}
			continue
		}
		if len(specs) == 0 {
			continue
		}
		if _, err := s.Secrets.AddHolder(holder, specs...); err != nil {
			s.rollbackAddedSecretsLocked(added)
			return nil, err
		}
		added = append(added, holder)
	}
	return added, nil
}

func (s *LeaseApplyService) rollbackAddedSecretsLocked(added []string) {
	if s.Secrets == nil {
		return
	}
	for i := len(added) - 1; i >= 0; i-- {
		_, _ = s.Secrets.RemoveHolder(added[i])
	}
}

func (s *LeaseApplyService) holderHasLeaseLocked(taskID string, attempt int, excludeLeaseID string) bool {
	for _, g := range s.Manager.Plan().Grants {
		if g.LeaseID == excludeLeaseID {
			continue
		}
		if strings.TrimSpace(g.TaskID) == strings.TrimSpace(taskID) && normalizedAttempt(g.Attempt) == normalizedAttempt(attempt) {
			return true
		}
	}
	for id, g := range s.materialized {
		if id == excludeLeaseID {
			continue
		}
		if strings.TrimSpace(g.TaskID) == strings.TrimSpace(taskID) && normalizedAttempt(g.Attempt) == normalizedAttempt(attempt) {
			return true
		}
	}
	return false
}

// AppliedSecretRevision 返回显式秘密 deny 状态 revision（未配置时为 0）。
func (s *LeaseApplyService) AppliedSecretRevision() uint64 {
	if s == nil || s.Secrets == nil {
		return 0
	}
	return s.Secrets.Revision()
}

// CheckoutMaterializeRequest 空目录根先授权再 checkout 的顺序请求。
type CheckoutMaterializeRequest struct {
	Plan     LeasePlan
	RootDir  string
	Checkout func(root string) error
	// Secrets 可选：checkout/授权前必须先生效的显式秘密 deny（holder -> specs）。
	Secrets map[string][]DenySpec
}

func prepareEmptyRoot(root string) error {
	root = strings.TrimSpace(root)
	if root == "" {
		return &ACLError{Code: ACLCodeRootInvalid, Detail: "root dir required"}
	}
	abs := root
	if a, err := filepath.Abs(root); err == nil {
		abs = a
	}
	abs = filepath.Clean(abs)
	fi, err := os.Lstat(abs)
	if err != nil {
		if !os.IsNotExist(err) {
			return &ACLError{Code: ACLCodeRootInvalid, Path: abs, Detail: "stat root failed", Err: err}
		}
		if err := os.MkdirAll(abs, 0o700); err != nil {
			return &ACLError{Code: ACLCodeRootInvalid, Path: abs, Detail: "create empty root failed", Err: err}
		}
		fi, err = os.Lstat(abs)
		if err != nil {
			return &ACLError{Code: ACLCodeRootInvalid, Path: abs, Detail: "stat root after create failed", Err: err}
		}
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return &ACLError{Code: ACLCodeRootInvalid, Path: abs, Detail: "root must not be a symlink/reparse link"}
	}
	if !fi.IsDir() {
		return &ACLError{Code: ACLCodeRootInvalid, Path: abs, Detail: "root is not a directory"}
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return &ACLError{Code: ACLCodeRootInvalid, Path: abs, Detail: "read root failed", Err: err}
	}
	if len(entries) > 0 {
		return &ACLError{Code: ACLCodeRootNotEmpty, Path: abs, Detail: fmt.Sprintf("root must be empty before authorization (found %d entries)", len(entries))}
	}
	return nil
}

// ApplyPlanForCheckout 按 S3 顺序物化：空目录 check/建空 → 先授根目录写 ACE → checkout 填充
// → 再授其余 grants（gitdir/refs/logs 等）；失败 fail-closed。
func (s *LeaseApplyService) ApplyPlanForCheckout(req CheckoutMaterializeRequest) (uint64, error) {
	if s == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "nil lease apply service"}
	}
	root := strings.TrimSpace(req.RootDir)
	if root == "" {
		return 0, &ACLError{Code: ACLCodeRootInvalid, Detail: "root dir required"}
	}
	if req.Checkout == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "checkout func required"}
	}
	if a, err := filepath.Abs(root); err == nil {
		root = a
	}
	root = filepath.Clean(root)
	s.mu.Lock()
	defer s.mu.Unlock()
	grants, err := s.normalizePlanForApplyLocked(req.Plan)
	if err != nil {
		return 0, err
	}
	addedSecrets, err := s.applySecretsLocked(req.Secrets)
	if err != nil {
		s.markFailedLocked()
		return 0, err
	}
	committedSecrets := false
	defer func() {
		if !committedSecrets {
			s.rollbackAddedSecretsLocked(addedSecrets)
		}
	}()
	if s.Secrets != nil {
		for _, g := range grants {
			if cerr := s.Secrets.CheckGrant(g); cerr != nil {
				return 0, cerr
			}
		}
	}
	rootIdx := -1
	for i, g := range grants {
		if g.Operation == OperationWrite && samePathResource(g, root) {
			rootIdx = i
			break
		}
	}
	if rootIdx < 0 {
		return 0, &ACLError{
			Code: ACLCodeRootGrantMissing, Path: root,
			Detail: "plan must contain a write lease grant for the empty root directory before checkout",
		}
	}
	rootGrant := grants[rootIdx]
	if err := prepareEmptyRoot(root); err != nil {
		return 0, err
	}
	newly := make([]LeaseGrant, 0, len(grants))
	rollbackNewly := func() {
		for i := len(newly) - 1; i >= 0; i-- {
			_ = revokeGrantACL(s.Backend, newly[i])
		}
	}
	rootAlready := false
	if old, ok := s.materialized[rootGrant.LeaseID]; ok {
		if !sameGrant(old, rootGrant) {
			return 0, fmt.Errorf("%w: lease %s bound differently in apply service", ErrLeaseConflict, rootGrant.LeaseID)
		}
		rootAlready = true
	}
	if !rootAlready {
		if err := applyGrantACL(s.Backend, rootGrant); err != nil {
			s.markFailedLocked()
			return 0, err
		}
		newly = append(newly, rootGrant)
	}
	if err := req.Checkout(root); err != nil {
		rollbackNewly()
		s.markFailedLocked()
		return 0, &ACLError{Code: ACLCodeApplyFailed, Op: "checkout", Path: root, Detail: "checkout failed (fail-closed)", Err: err}
	}
	rest := make([]LeaseGrant, 0, len(grants)-1)
	for i, g := range grants {
		if i == rootIdx {
			continue
		}
		rest = append(rest, g)
	}
	restNewly, err := s.applyGrantsLocked(rest, nil)
	if err != nil {
		rollbackNewly()
		s.markFailedLocked()
		return 0, err
	}
	newly = append(newly, restNewly...)
	if err := s.Manager.ValidateApplied(req.Plan.Revision); err != nil {
		rollbackNewly()
		s.markFailedLocked()
		return 0, err
	}
	for _, g := range newly {
		s.materialized[g.LeaseID] = g
	}
	committedSecrets = true
	s.applied = req.Plan.Revision
	s.failClosed = false
	return req.Plan.Revision, nil
}
