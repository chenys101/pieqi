package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	if s == nil || s.Manager == nil || s.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	normalized, err := normalizeLeaseGrant(g)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Policy.ValidateGrant(normalized); err != nil {
		return 0, err
	}
	prevRev := s.Manager.CurrentRevision()
	rev, err := s.Manager.Grant(normalized)
	if err != nil {
		return 0, err
	}
	plan := s.Manager.Plan()
	if !leaseActiveInPlan(plan, normalized) {
		// Manager 幂等/拒绝复活（如已撤销 lease）：不物化 ACL，必须已有 applied == rev。
		if s.failClosed {
			return 0, &ACLError{Code: ACLCodeApplyFailed, Detail: "lease apply service is fail-closed after apply failure"}
		}
		if s.applied != rev {
			return 0, fmt.Errorf("%w: service applied=%d current=%d", ErrStaleRevision, s.applied, rev)
		}
		return rev, nil
	}
	if old, ok := s.materialized[normalized.LeaseID]; ok && !sameGrant(old, normalized) {
		return 0, fmt.Errorf("%w: lease %s bound differently in apply service", ErrLeaseConflict, normalized.LeaseID)
	}
	if _, already := s.materialized[normalized.LeaseID]; !already {
		if err := applyGrantACL(s.Backend, normalized); err != nil {
			// 回滚本次可能的部分 ACL，且若 revision 因此推进则撤销 manager 租约，保持 fail-closed。
			_ = revokeGrantACL(s.Backend, normalized)
			if rev != prevRev {
				_, _ = s.Manager.Revoke(normalized.LeaseID)
			}
			s.markFailedLocked()
			return 0, err
		}
	}
	if err := s.Manager.ValidateApplied(rev); err != nil {
		s.markFailedLocked()
		return 0, err
	}
	s.materialized[normalized.LeaseID] = normalized
	s.applied = rev
	s.failClosed = false
	return rev, nil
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
		delete(s.materialized, leaseID)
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
	if s == nil || s.Manager == nil || s.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "lease apply service requires manager and backend"}
	}
	taskID = strings.TrimSpace(taskID)
	if attempt <= 0 {
		attempt = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
	rev, err := s.Manager.RevokeTask(taskID, attempt)
	if err != nil {
		s.markFailedLocked()
		return 0, err
	}
	allOK := true
	var firstErr error
	for id, g := range candidates {
		if err := revokeGrantACL(s.Backend, g); err != nil {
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
		if err := s.Policy.ValidateGrant(g); err != nil {
			return nil, err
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

// ApplyPlan 把整份 LeasePlan 物化到 ACL 后端；成功返回 applied revision（= plan.Revision）。
func (s *LeaseApplyService) ApplyPlan(plan LeasePlan) (uint64, error) {
	if s == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "nil lease apply service"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	grants, err := s.normalizePlanForApplyLocked(plan)
	if err != nil {
		return 0, err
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
	// 记录 plan 中已物化但本次跳过的（此前已物化）已在 map；确保 plan 内全部可查。
	s.applied = plan.Revision
	s.failClosed = false
	return plan.Revision, nil
}

// CheckoutMaterializeRequest 空目录根先授权再 checkout 的顺序请求。
type CheckoutMaterializeRequest struct {
	Plan     LeasePlan
	RootDir  string
	Checkout func(root string) error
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
	s.applied = req.Plan.Revision
	s.failClosed = false
	return req.Plan.Revision, nil
}
