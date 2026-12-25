package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// M2-11：显式 deny-read / deny-write 策略与宿主侧 ACL 生命周期（非任务级秘密隔离）。
//
// 冻结口径（M0-0 §14.3 / ADR-0026 修订 v4）：
//   - 只通过显式 deny 列表保护秘密路径；不依赖“未授权/未 grant”；
//   - 拒绝路径同时登记给定路径与解析后真实目标（junction/symlink 双路径），
//     硬链接按 FileIdentity 同一身份识别；
//   - 目录目标子树语义固定为 (OI)(CI)（srt-win stamp 对目录自动加 OI/CI）；
//   - denyRead / denyWrite 分别表达与分别引用计数；
//   - 同一沙箱 SID 共享：A 持有 deny 时 B 也读不到；B 的 allowRead 不能覆盖 A 的 deny；
//     只有所有持有者都释放才撤销 deny；
//   - 宿主协调 ACL 变更（任务侧没有改 ACL 接口）；apply/revoke 失败均 fail-closed。

// overlayDenyReason marks layout deny-overlay targets (task 2.1) that may sit
// inside an allowed write root.
const overlayDenyReason = "sandbox_overlay_deny"

const (
	// SecretDenyPrincipal 后端 ACL 主体标识（真实后端忽略该值，按 SandboxSID 落 ACE；
	// fake 用它证明同一 SID 的 deny 条目只物化一份、由宿主侧 holders 引用计数）。
	SecretDenyPrincipal = "srt-sandbox"
	// DenyInheritance 目录目标的继承语义（与 srt-win acl stamp 的帮助一致）。
	DenyInheritance = "(OI)(CI)"
	// ReasonSecretDenied 显式秘密拒绝的原因码（不伪装 OS 证据）。
	ReasonSecretDenied = "secret_denied"
)

// DenySpec 一条显式拒绝规格（denyRead / denyWrite 独立表达）。
type DenySpec struct {
	Path      string `json:"path"`
	DenyRead  bool   `json:"deny_read,omitempty"`
	DenyWrite bool   `json:"deny_write,omitempty"`
	Reason    string `json:"reason,omitempty"`
	// ExceptRead/ExceptWrite 是目录级 deny 的显式子路径 carve-out（必须严格位于 deny 路径内）：
	// 对应 allow ACE 由显式读租约/写根授予；SecretDenyManager 仅对同一 holder 放行这些子路径，
	// 其余（父目录本身、兄弟目录/其他项目、memory）仍拒绝。Windows 上显式子 ACE 优先于继承 deny。
	ExceptRead  []string `json:"except_read,omitempty"`
	ExceptWrite []string `json:"except_write,omitempty"`
}

func (d DenySpec) validate() error {
	if strings.TrimSpace(d.Path) == "" {
		return newReasonError(ReasonInvalidPath, d.Path, "deny path required", nil)
	}
	if !d.DenyRead && !d.DenyWrite {
		return newReasonError(ReasonInvalidPath, d.Path, "deny spec must set deny_read and/or deny_write", nil)
	}
	return nil
}

// ResolvedDenyTarget 策略解析后的拒绝目标（给定路径与真实目标各登记一条）。
type ResolvedDenyTarget struct {
	GivenPath     string       `json:"given_path"`
	Path          string       `json:"path"`
	CanonicalPath string       `json:"canonical_path"`
	FileIdentity  FileIdentity `json:"file_identity,omitempty"`
	DenyRead      bool         `json:"deny_read"`
	DenyWrite     bool         `json:"deny_write"`
	Reason        string       `json:"reason,omitempty"`
	Subtree       bool         `json:"subtree"`
	Inheritance   string       `json:"inheritance"`
	HardLinkCount int          `json:"hard_link_count,omitempty"`
	Exists        bool         `json:"exists"`
	ExceptRead    []string     `json:"except_read,omitempty"`
	ExceptWrite   []string     `json:"except_write,omitempty"`
}

// SecretPolicy 显式秘密拒绝策略（只声明显式 deny 列表，不依赖未授权）。
type SecretPolicy struct {
	Specs          []DenySpec     `json:"specs,omitempty"`
	ResolveOptions ResolveOptions `json:"-"`
}

// NewSecretPolicy 构造显式拒绝策略（浅拷贝 specs）。
func NewSecretPolicy(specs ...DenySpec) *SecretPolicy {
	return &SecretPolicy{Specs: append([]DenySpec(nil), specs...)}
}

// Add 追加拒绝规格。
func (p *SecretPolicy) Add(specs ...DenySpec) {
	if p == nil {
		return
	}
	p.Specs = append(p.Specs, specs...)
}

// ResolveTargets 解析所有规则：每条规则登记给定路径与解析后真实目标（双路径），
// 并记录 FileIdentity / 硬链接数 / (OI)(CI) 子树语义。
func (p *SecretPolicy) ResolveTargets() ([]ResolvedDenyTarget, error) {
	if p == nil {
		return nil, nil
	}
	var out []ResolvedDenyTarget
	for _, spec := range p.Specs {
		if err := spec.validate(); err != nil {
			return nil, err
		}
		res, err := resolveDenyPathFollow(spec.Path, p.ResolveOptions)
		if err != nil {
			return nil, err
		}
		givenAbs := res.AbsolutePath
		if givenAbs == "" {
			givenAbs, err = normalizeRequestedAbsolute(spec.Path, p.ResolveOptions.BaseDir)
			if err != nil {
				return nil, err
			}
		}
		canonical := res.CanonicalPath
		if canonical == "" {
			canonical = givenAbs
		}
		exceptRead, eerr := resolveDenyExceptionPaths(spec.ExceptRead, canonical, p.ResolveOptions)
		if eerr != nil {
			return nil, eerr
		}
		exceptWrite, werr := resolveDenyExceptionPaths(spec.ExceptWrite, canonical, p.ResolveOptions)
		if werr != nil {
			return nil, werr
		}
		hardLinks := 0
		if res.Exists {
			// M2-11 硬链接缺口修复：登记/规划阶段 fail-closed。
			// 多硬链接文件（srt-win acl stamp 整批拒绝）、目录子树内含硬链接、
			// 无法确认/枚举失败/平台不支持一律返回结构化 *HardLinkError，不物化 deny。
			//
			// 例外（2026-12-23）：布局 overlay 的 deny-write-only 目录（.git/hooks、
			// .git/worktrees、旧仓内 .worktrees 等）位于任务自己的写根内，不是宿主秘密；
			// 不做递归子树扫描——大目录（.worktrees 可达数万文件）会让每次沙箱任务
			// 阻塞数分钟，且工作树内合法的 node_modules junction 会触发 reparse
			// fail-closed。文件型 overlay 目标（.git/config、packed-refs 等）仍做
			// 单文件硬链接检查；目录的写入保护由 srt-win deny-write ACE 承担。
			skipDirScan := false
			if (spec.Reason == overlayDenyReason && !spec.DenyRead) || spec.Reason == hostCodeBuddyConfigDenyReason {
				if st, sterr := os.Stat(canonical); sterr == nil && st.IsDir() {
					skipDirScan = true
				}
			}
			if !skipDirScan {
				scan, serr := scanSecretPathHardLinks(canonical)
				if serr != nil {
					return nil, serr
				}
				hardLinks = scan.LinkCount
			}
		}
		paths := []string{givenAbs}
		if !sameResolvedPath(givenAbs, canonical) {
			paths = append(paths, canonical)
		}
		for _, path := range paths {
			out = append(out, ResolvedDenyTarget{
				GivenPath:     givenAbs,
				Path:          filepath.Clean(path),
				CanonicalPath: filepath.Clean(canonical),
				FileIdentity:  res.FileIdentity,
				DenyRead:      spec.DenyRead,
				DenyWrite:     spec.DenyWrite,
				Reason:        spec.Reason,
				Subtree:       true,
				Inheritance:   DenyInheritance,
				HardLinkCount: hardLinks,
				Exists:        res.Exists,
				ExceptRead:    exceptRead,
				ExceptWrite:   exceptWrite,
			})
		}
	}
	return dedupeResolvedDenyTargets(out), nil
}

func resolveDenyExceptionPaths(rawList []string, targetCanonical string, opts ResolveOptions) ([]string, error) {
	if len(rawList) == 0 {
		return nil, nil
	}
	targetKey := filepath.Clean(targetCanonical)
	out := make([]string, 0, len(rawList))
	seen := map[string]struct{}{}
	for _, raw := range rawList {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		res, err := resolveDenyPathFollow(raw, opts)
		if err != nil {
			return nil, err
		}
		abs := res.AbsolutePath
		if abs == "" {
			abs, err = normalizeRequestedAbsolute(raw, opts.BaseDir)
			if err != nil {
				return nil, err
			}
		}
		canon := res.CanonicalPath
		if canon == "" {
			canon = abs
		}
		canon = filepath.Clean(canon)
		if !pathWithin(canon, targetKey) || sameResolvedPath(canon, targetKey) {
			return nil, newReasonError(ReasonInvalidPath, raw, "deny exception must be a strict child of deny path", nil)
		}
		key := pathCompareKey(canon)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, canon)
	}
	return out, nil
}

func dedupeResolvedDenyTargets(in []ResolvedDenyTarget) []ResolvedDenyTarget {
	seen := make(map[string]int, len(in))
	out := make([]ResolvedDenyTarget, 0, len(in))
	for _, t := range in {
		key := pathCompareKey(t.Path)
		if idx, ok := seen[key]; ok {
			if t.DenyRead {
				out[idx].DenyRead = true
			}
			if t.DenyWrite {
				out[idx].DenyWrite = true
			}
			if out[idx].Reason == "" {
				out[idx].Reason = t.Reason
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, t)
	}
	return out
}

// resolveDenyPathFollow 解析显式配置的秘密路径并跟随 junction/symlink（策略路径由宿主显式声明）。
func resolveDenyPathFollow(requested string, opts ResolveOptions) (ResolveResult, error) {
	abs, err := normalizeRequestedAbsolute(requested, opts.BaseDir)
	if err != nil {
		return ResolveResult{}, err
	}
	auth := append([]string(nil), opts.AuthorizedReparsePaths...)
	root, comps, err := splitAbsComponents(abs)
	if err != nil {
		return ResolveResult{}, err
	}
	cur := root
	for _, comp := range comps {
		next := filepath.Join(cur, comp)
		isRep, rerr := pathIsReparsePoint(next)
		if rerr != nil {
			break
		}
		if isRep {
			auth = appendUniquePath(auth, next)
		}
		cur = next
	}
	o := opts
	o.AuthorizedReparsePaths = auth
	return ResolvePath(abs, o)
}

func appendUniquePath(list []string, p string) []string {
	for _, existing := range list {
		if sameResolvedPath(existing, p) {
			return list
		}
	}
	return append(list, p)
}

// SecretDenyState 宿主侧显式拒绝状态快照（路径/FileIdentity -> holders / effective / revision）。
type SecretDenyState struct {
	Path          string       `json:"path"`
	CanonicalPath string       `json:"canonical_path,omitempty"`
	FileIdentity  FileIdentity `json:"file_identity,omitempty"`
	Holders       []string     `json:"holders"`
	DenyRead      bool         `json:"deny_read"`
	DenyWrite     bool         `json:"deny_write"`
	Subtree       bool         `json:"subtree"`
	Inheritance   string       `json:"inheritance"`
	Revision      uint64       `json:"revision"`
}

type secretDenyTarget struct {
	path          string
	canonicalPath string
	identity      FileIdentity
	reason        string
	subtree       bool
	readHolders   map[string]struct{}
	writeHolders  map[string]struct{}
	// readExcept/writeExcept: holder -> carve-out path key set（仅同一 holder 生效）。
	readExcept  map[string]map[string]struct{}
	writeExcept map[string]map[string]struct{}
	revision    uint64
}

func canonicalPathKeySet(paths []string) map[string]struct{} {
	if len(paths) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out[pathCompareKey(filepath.Clean(p))] = struct{}{}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sameStringSet(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func (t *secretDenyTarget) setHolderExceptionMap(holder string, want map[string]struct{}, writeSide bool) bool {
	if t == nil {
		return false
	}
	targetMap := &t.readExcept
	if writeSide {
		targetMap = &t.writeExcept
	}
	var cur map[string]struct{}
	if *targetMap != nil {
		cur = (*targetMap)[holder]
	}
	if sameStringSet(cur, want) {
		return false
	}
	if len(want) == 0 {
		if *targetMap != nil {
			delete(*targetMap, holder)
		}
		return true
	}
	if *targetMap == nil {
		*targetMap = map[string]map[string]struct{}{}
	}
	cp := make(map[string]struct{}, len(want))
	for k := range want {
		cp[k] = struct{}{}
	}
	(*targetMap)[holder] = cp
	return true
}

func (t *secretDenyTarget) setHolderExceptions(holder string, readSet, writeSet map[string]struct{}) bool {
	if t == nil {
		return false
	}
	changed := false
	if t.setHolderExceptionMap(holder, readSet, false) {
		changed = true
	}
	if t.setHolderExceptionMap(holder, writeSet, true) {
		changed = true
	}
	return changed
}

func (t *secretDenyTarget) deleteHolderExceptions(holder string) {
	if t == nil {
		return
	}
	if t.readExcept != nil {
		delete(t.readExcept, holder)
	}
	if t.writeExcept != nil {
		delete(t.writeExcept, holder)
	}
}

func (t *secretDenyTarget) exceptionsFor(holder string, wantWrite bool) map[string]struct{} {
	if t == nil || holder == "" {
		// 未指定 holder 时保守不放行任何 carve-out（doctor 自检/fail-closed）。
		return nil
	}
	if wantWrite {
		if t.writeExcept == nil {
			return nil
		}
		return t.writeExcept[holder]
	}
	if t.readExcept == nil {
		return nil
	}
	return t.readExcept[holder]
}

// SecretDenyManager 显式拒绝 ACL 的宿主侧引用计数与生命周期管理。
type SecretDenyManager struct {
	Backend        ACLBackend
	Principal      string
	ResolveOptions ResolveOptions

	mu            sync.Mutex
	revision      uint64
	targets       map[string]*secretDenyTarget
	identityIndex map[string]map[string]struct{}
}

// NewSecretDenyManager 构造秘密拒绝管理器（Backend 必需；不执行真实 srt-win）。
func NewSecretDenyManager(backend ACLBackend) *SecretDenyManager {
	return &SecretDenyManager{
		Backend:       backend,
		targets:       make(map[string]*secretDenyTarget),
		identityIndex: make(map[string]map[string]struct{}),
	}
}

func (m *SecretDenyManager) backendPrincipal() string {
	if m == nil {
		return SecretDenyPrincipal
	}
	if p := strings.TrimSpace(m.Principal); p != "" {
		return p
	}
	return SecretDenyPrincipal
}

func secretHolderAttempt(attempt int) int {
	if attempt <= 0 {
		return 1
	}
	return attempt
}

// SecretHolder 返回任务/Attempt 的宿主侧 holder 标识：task:<taskID>:<attempt>。
func SecretHolder(taskID string, attempt int) string {
	return fmt.Sprintf("task:%s:%d", strings.TrimSpace(taskID), secretHolderAttempt(attempt))
}

func identityIndexKey(id FileIdentity) string {
	if !id.Valid {
		return ""
	}
	return fmt.Sprintf("%d:%d", id.VolumeSerial, id.FileID)
}

func (m *SecretDenyManager) indexAddLocked(key string, t *secretDenyTarget) {
	idk := identityIndexKey(t.identity)
	if idk == "" {
		return
	}
	if m.identityIndex[idk] == nil {
		m.identityIndex[idk] = make(map[string]struct{})
	}
	m.identityIndex[idk][key] = struct{}{}
}

func (m *SecretDenyManager) indexRemoveLocked(key string, t *secretDenyTarget) {
	idk := identityIndexKey(t.identity)
	if idk == "" {
		return
	}
	if set := m.identityIndex[idk]; set != nil {
		delete(set, key)
		if len(set) == 0 {
			delete(m.identityIndex, idk)
		}
	}
}

// Revision 返回秘密拒绝状态 revision（每次有效变更递增）。
func (m *SecretDenyManager) Revision() uint64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

// HasHolder 报告 holder 是否仍持有任一显式拒绝。
func (m *SecretDenyManager) HasHolder(holder string) bool {
	if m == nil {
		return false
	}
	holder = strings.TrimSpace(holder)
	if holder == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.targets {
		if _, ok := t.readHolders[holder]; ok {
			return true
		}
		if _, ok := t.writeHolders[holder]; ok {
			return true
		}
	}
	return false
}

type secretHolderSet map[string]struct{}

func holderSetFrom(m map[string]struct{}) secretHolderSet {
	out := make(secretHolderSet, len(m))
	for h := range m {
		out[h] = struct{}{}
	}
	return out
}

type denyApplyPlanItem struct {
	key        string
	path       string
	canonical  string
	identity   FileIdentity
	reason     string
	subtree    bool
	addRead    bool
	addWrite   bool
	grantRead  bool
	grantWrite bool
}

// AddHolder 为 holder 登记显式拒绝；backend 仅在该路径/模式的引用计数 0→1 时物化。
// 失败回滚本次已做的 backend 调用并保持状态不变（fail-closed）。
// grantDenyWrite 按 target reason 选择后端入口：布局 overlay（deny-write-only）走
// 可选 OverlayDenyWriteBackend（目录跳过递归硬链接/reparse 预检）；其余保持原语义。
// markDenyDirSkipScan 在授予目录级 deny（read）前，把与 ResolveTargets skipDirScan
// 同口径的目录目标登记到可选 DenyDirSkipScanBackend（overlay deny-write 目录、
// CodeBuddy 宿主配置目录）；否则 ACL 后端 stamp 前的递归硬链接预检会扫宿主大目录
// 并因用户合法 reparse point（rules/skills 等）误判 fail-closed。
func (m *SecretDenyManager) markDenyDirSkipScan(path, reason string) {
	if m == nil || m.Backend == nil {
		return
	}
	if reason != overlayDenyReason && reason != hostCodeBuddyConfigDenyReason {
		return
	}
	if sb, ok := m.Backend.(DenyDirSkipScanBackend); ok {
		sb.MarkDenyDirSkipScan(path)
	}
}

func (m *SecretDenyManager) grantDenyWrite(principal, path, reason string) error {
	if reason == overlayDenyReason || reason == hostCodeBuddyConfigDenyReason {
		if ob, ok := m.Backend.(OverlayDenyWriteBackend); ok {
			return ob.GrantOverlayDenyWrite(principal, path)
		}
	}
	return m.Backend.GrantDenyWrite(principal, path)
}

func (m *SecretDenyManager) AddHolder(holder string, specs ...DenySpec) (uint64, error) {
	if m == nil || m.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "secret deny manager requires acl backend"}
	}
	holder = strings.TrimSpace(holder)
	if holder == "" {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "secret deny holder required"}
	}
	if len(specs) == 0 {
		return m.Revision(), nil
	}
	policy := &SecretPolicy{Specs: append([]DenySpec(nil), specs...), ResolveOptions: m.ResolveOptions}
	resolved, err := policy.ResolveTargets()
	if err != nil {
		return 0, err
	}

	type accumulated struct {
		target      ResolvedDenyTarget
		addRead     bool
		addWrite    bool
		readExcept  map[string]struct{}
		writeExcept map[string]struct{}
	}
	acc := map[string]*accumulated{}
	mergeSet := func(dst *map[string]struct{}, add map[string]struct{}) {
		if len(add) == 0 {
			return
		}
		if *dst == nil {
			*dst = make(map[string]struct{}, len(add))
		}
		for k := range add {
			(*dst)[k] = struct{}{}
		}
	}
	for _, t := range resolved {
		key := pathCompareKey(t.Path)
		a := acc[key]
		if a == nil {
			a = &accumulated{target: t}
			acc[key] = a
		}
		if t.DenyRead {
			a.addRead = true
			a.target.DenyRead = true
		}
		if t.DenyWrite {
			a.addWrite = true
			a.target.DenyWrite = true
		}
		if a.target.Reason == "" {
			a.target.Reason = t.Reason
		}
		mergeSet(&a.readExcept, canonicalPathKeySet(t.ExceptRead))
		mergeSet(&a.writeExcept, canonicalPathKeySet(t.ExceptWrite))
	}
	keys := make([]string, 0, len(acc))
	for key := range acc {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	m.mu.Lock()
	defer m.mu.Unlock()
	principal := m.backendPrincipal()
	applyExceptions := func() bool {
		changed := false
		for _, key := range keys {
			a := acc[key]
			t := m.targets[key]
			if t == nil {
				continue
			}
			if t.setHolderExceptions(holder, a.readExcept, a.writeExcept) {
				changed = true
			}
		}
		return changed
	}
	var plans []denyApplyPlanItem
	for _, key := range keys {
		a := acc[key]
		plan := denyApplyPlanItem{
			key:       key,
			path:      a.target.Path,
			canonical: a.target.CanonicalPath,
			identity:  a.target.FileIdentity,
			reason:    a.target.Reason,
			subtree:   true,
			addRead:   a.addRead,
			addWrite:  a.addWrite,
		}
		if cur, ok := m.targets[key]; ok {
			_, rHeld := cur.readHolders[holder]
			_, wHeld := cur.writeHolders[holder]
			plan.addRead = a.addRead && !rHeld
			plan.addWrite = a.addWrite && !wHeld
			plan.grantRead = plan.addRead && len(cur.readHolders) == 0
			plan.grantWrite = plan.addWrite && len(cur.writeHolders) == 0
			if plan.canonical == "" {
				plan.canonical = cur.canonicalPath
			}
			if !plan.identity.Valid {
				plan.identity = cur.identity
			}
		} else {
			plan.grantRead = plan.addRead
			plan.grantWrite = plan.addWrite
		}
		if plan.addRead || plan.addWrite {
			plans = append(plans, plan)
		}
	}
	if len(plans) == 0 {
		if applyExceptions() {
			m.revision++
			rev := m.revision
			for _, key := range keys {
				if t := m.targets[key]; t != nil {
					t.revision = rev
				}
			}
			return rev, nil
		}
		return m.revision, nil
	}

	type appliedBackendOp struct {
		path string
		read bool
	}
	var applied []appliedBackendOp
	rollback := func() {
		for i := len(applied) - 1; i >= 0; i-- {
			op := applied[i]
			if op.read {
				_ = m.Backend.RevokeDenyRead(principal, op.path)
			} else {
				_ = m.Backend.RevokeDenyWrite(principal, op.path)
			}
		}
	}
	for _, plan := range plans {
		m.markDenyDirSkipScan(plan.path, plan.reason)
	}
	for _, plan := range plans {
		if plan.grantRead {
			if err := m.Backend.GrantDenyRead(principal, plan.path); err != nil {
				rollback()
				return 0, &ACLError{Code: ACLCodeApplyFailed, Op: ACLOpGrantDenyRead, Principal: principal, Path: plan.path, Detail: "deny-read apply failed (fail-closed)", Err: err}
			}
			applied = append(applied, appliedBackendOp{path: plan.path, read: true})
		}
		if plan.grantWrite {
			if err := m.grantDenyWrite(principal, plan.path, plan.reason); err != nil {
				rollback()
				return 0, &ACLError{Code: ACLCodeApplyFailed, Op: ACLOpGrantDenyWrite, Principal: principal, Path: plan.path, Detail: "deny-write apply failed (fail-closed)", Err: err}
			}
			applied = append(applied, appliedBackendOp{path: plan.path, read: false})
		}
	}

	m.revision++
	rev := m.revision
	for _, plan := range plans {
		t := m.targets[plan.key]
		if t == nil {
			t = &secretDenyTarget{
				path:          plan.path,
				canonicalPath: plan.canonical,
				identity:      plan.identity,
				reason:        plan.reason,
				subtree:       plan.subtree,
				readHolders:   make(map[string]struct{}),
				writeHolders:  make(map[string]struct{}),
			}
			m.targets[plan.key] = t
			m.indexAddLocked(plan.key, t)
		}
		if plan.addRead {
			t.readHolders[holder] = struct{}{}
		}
		if plan.addWrite {
			t.writeHolders[holder] = struct{}{}
		}
		t.revision = rev
	}
	applyExceptions()
	for _, key := range keys {
		if t := m.targets[key]; t != nil {
			t.revision = rev
		}
	}
	return rev, nil
}

type denyRevokePlanItem struct {
	key         string
	target      *secretDenyTarget
	revokeRead  bool
	revokeWrite bool
	remove      bool
	nextRead    secretHolderSet
	nextWrite   secretHolderSet
}

// SyncHolder reconciles holder's explicit secret deny specs to exactly specs:
// adds missing targets first (AddHolder), then revokes holder from targets/modes no
// longer desired (revoking backend deny when the last holder leaves). Empty specs
// releases all of holder's deny targets. Fail-closed; backend prune failure rolls
// back the backend revocations (newly added targets remain denied).
func (m *SecretDenyManager) SyncHolder(holder string, specs ...DenySpec) (uint64, error) {
	if m == nil || m.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "secret deny manager requires acl backend"}
	}
	holder = strings.TrimSpace(holder)
	if holder == "" {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "secret deny holder required"}
	}
	policy := &SecretPolicy{Specs: append([]DenySpec(nil), specs...), ResolveOptions: m.ResolveOptions}
	resolved, err := policy.ResolveTargets()
	if err != nil {
		return 0, err
	}
	if len(specs) > 0 {
		if _, aerr := m.AddHolder(holder, specs...); aerr != nil {
			return 0, aerr
		}
	}
	type desiredModes struct {
		read  bool
		write bool
	}
	desired := make(map[string]desiredModes, len(resolved))
	for _, t := range resolved {
		key := pathCompareKey(t.Path)
		w := desired[key]
		if t.DenyRead {
			w.read = true
		}
		if t.DenyWrite {
			w.write = true
		}
		desired[key] = w
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var plans []denyRevokePlanItem
	for key, t := range m.targets {
		w := desired[key]
		nextRead := holderSetFrom(t.readHolders)
		nextWrite := holderSetFrom(t.writeHolders)
		changed := false
		if _, held := nextRead[holder]; held && !w.read {
			delete(nextRead, holder)
			changed = true
		}
		if _, held := nextWrite[holder]; held && !w.write {
			delete(nextWrite, holder)
			changed = true
		}
		if !changed {
			continue
		}
		plans = append(plans, denyRevokePlanItem{
			key:         key,
			target:      t,
			revokeRead:  len(t.readHolders) > 0 && len(nextRead) == 0,
			revokeWrite: len(t.writeHolders) > 0 && len(nextWrite) == 0,
			remove:      len(nextRead) == 0 && len(nextWrite) == 0,
			nextRead:    nextRead,
			nextWrite:   nextWrite,
		})
	}
	if len(plans) == 0 {
		return m.revision, nil
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].key < plans[j].key })
	principal := m.backendPrincipal()
	type revokedOp struct {
		path   string
		read   bool
		reason string
	}
	var revoked []revokedOp
	rollback := func() {
		for i := len(revoked) - 1; i >= 0; i-- {
			op := revoked[i]
			if op.read {
				_ = m.Backend.GrantDenyRead(principal, op.path)
			} else {
				_ = m.grantDenyWrite(principal, op.path, op.reason)
			}
		}
	}
	for _, plan := range plans {
		if plan.revokeRead {
			if err := m.Backend.RevokeDenyRead(principal, plan.target.path); err != nil {
				rollback()
				return 0, &ACLError{Code: ACLCodeApplyFailed, Op: ACLOpRevokeDeny, Principal: principal, Path: plan.target.path, Detail: "deny-read revoke failed (fail-closed)", Err: err}
			}
			revoked = append(revoked, revokedOp{path: plan.target.path, read: true, reason: plan.target.reason})
		}
		if plan.revokeWrite {
			if err := m.Backend.RevokeDenyWrite(principal, plan.target.path); err != nil {
				rollback()
				return 0, &ACLError{Code: ACLCodeApplyFailed, Op: ACLOpRevokeDenyWrite, Principal: principal, Path: plan.target.path, Detail: "deny-write revoke failed (fail-closed)", Err: err}
			}
			revoked = append(revoked, revokedOp{path: plan.target.path, read: false, reason: plan.target.reason})
		}
	}
	m.revision++
	rev := m.revision
	for _, plan := range plans {
		if plan.remove {
			plan.target.deleteHolderExceptions(holder)
			m.indexRemoveLocked(plan.key, plan.target)
			delete(m.targets, plan.key)
			continue
		}
		plan.target.readHolders = map[string]struct{}(plan.nextRead)
		plan.target.writeHolders = map[string]struct{}(plan.nextWrite)
		if _, r := plan.nextRead[holder]; !r {
			if _, w := plan.nextWrite[holder]; !w {
				plan.target.deleteHolderExceptions(holder)
			}
		}
		plan.target.revision = rev
	}
	return rev, nil
}

// RemoveHolder 释放 holder 的全部显式拒绝；仅当某路径/模式最后一个 holder 释放时撤销 backend deny。
// 幂等；backend 失败回滚并保持状态不变（fail-closed）。
func (m *SecretDenyManager) RemoveHolder(holder string) (uint64, error) {
	if m == nil || m.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "secret deny manager requires acl backend"}
	}
	holder = strings.TrimSpace(holder)
	if holder == "" {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "secret deny holder required"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var plans []denyRevokePlanItem
	for key, t := range m.targets {
		nextRead := holderSetFrom(t.readHolders)
		nextWrite := holderSetFrom(t.writeHolders)
		changed := false
		if _, ok := nextRead[holder]; ok {
			delete(nextRead, holder)
			changed = true
		}
		if _, ok := nextWrite[holder]; ok {
			delete(nextWrite, holder)
			changed = true
		}
		if !changed {
			continue
		}
		plans = append(plans, denyRevokePlanItem{
			key:         key,
			target:      t,
			revokeRead:  len(t.readHolders) > 0 && len(nextRead) == 0,
			revokeWrite: len(t.writeHolders) > 0 && len(nextWrite) == 0,
			remove:      len(nextRead) == 0 && len(nextWrite) == 0,
			nextRead:    nextRead,
			nextWrite:   nextWrite,
		})
	}
	if len(plans) == 0 {
		return m.revision, nil
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].key < plans[j].key })
	principal := m.backendPrincipal()
	type revokedOp struct {
		path   string
		read   bool
		reason string
	}
	var revoked []revokedOp
	rollback := func() {
		for i := len(revoked) - 1; i >= 0; i-- {
			op := revoked[i]
			if op.read {
				_ = m.Backend.GrantDenyRead(principal, op.path)
			} else {
				_ = m.grantDenyWrite(principal, op.path, op.reason)
			}
		}
	}
	for _, plan := range plans {
		if plan.revokeRead {
			if err := m.Backend.RevokeDenyRead(principal, plan.target.path); err != nil {
				rollback()
				return 0, &ACLError{Code: ACLCodeApplyFailed, Op: ACLOpRevokeDeny, Principal: principal, Path: plan.target.path, Detail: "deny-read revoke failed (fail-closed)", Err: err}
			}
			revoked = append(revoked, revokedOp{path: plan.target.path, read: true, reason: plan.target.reason})
		}
		if plan.revokeWrite {
			if err := m.Backend.RevokeDenyWrite(principal, plan.target.path); err != nil {
				rollback()
				return 0, &ACLError{Code: ACLCodeApplyFailed, Op: ACLOpRevokeDenyWrite, Principal: principal, Path: plan.target.path, Detail: "deny-write revoke failed (fail-closed)", Err: err}
			}
			revoked = append(revoked, revokedOp{path: plan.target.path, read: false, reason: plan.target.reason})
		}
	}
	m.revision++
	rev := m.revision
	for _, plan := range plans {
		if plan.remove {
			plan.target.deleteHolderExceptions(holder)
			m.indexRemoveLocked(plan.key, plan.target)
			delete(m.targets, plan.key)
			continue
		}
		plan.target.readHolders = map[string]struct{}(plan.nextRead)
		plan.target.writeHolders = map[string]struct{}(plan.nextWrite)
		if _, r := plan.nextRead[holder]; !r {
			if _, w := plan.nextWrite[holder]; !w {
				plan.target.deleteHolderExceptions(holder)
			}
		}
		plan.target.revision = rev
	}
	return rev, nil
}

// ReleaseTask 按 (TaskID, Attempt) 精确释放 holder（attempt<=0 释放该任务全部 Attempt）。
// 前缀/attempt 边界严格：task:t1:1 不匹配 task:t10:1 或 task:t1:10。
func (m *SecretDenyManager) ReleaseTask(taskID string, attempt int) (uint64, error) {
	if m == nil {
		return 0, nil
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || strings.ContainsAny(taskID, ":*? \t\r\n") {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "valid task_id required for secret deny release"}
	}
	if attempt < 0 {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "attempt must be >= 0"}
	}
	holders := make(map[string]struct{})
	m.mu.Lock()
	for _, t := range m.targets {
		for h := range t.readHolders {
			if secretHolderMatchesTask(h, taskID, attempt) {
				holders[h] = struct{}{}
			}
		}
		for h := range t.writeHolders {
			if secretHolderMatchesTask(h, taskID, attempt) {
				holders[h] = struct{}{}
			}
		}
	}
	m.mu.Unlock()
	if len(holders) == 0 {
		return m.Revision(), nil
	}
	if m.Backend == nil {
		return 0, &ACLError{Code: ACLCodeInvalidRequest, Detail: "secret deny manager requires acl backend"}
	}
	list := make([]string, 0, len(holders))
	for h := range holders {
		list = append(list, h)
	}
	sort.Strings(list)
	rev := m.Revision()
	for _, h := range list {
		var err error
		rev, err = m.RemoveHolder(h)
		if err != nil {
			return 0, err
		}
	}
	return rev, nil
}

func secretHolderMatchesTask(holder, taskID string, attempt int) bool {
	prefix := "task:" + taskID + ":"
	if !strings.HasPrefix(holder, prefix) {
		return false
	}
	if attempt <= 0 {
		return true
	}
	return holder == fmt.Sprintf("%s%d", prefix, attempt)
}

// ReleaseInactive 供 Reaper/Reconcile 释放不再活跃的 task holder；返回被释放的 holder。
func (m *SecretDenyManager) ReleaseInactive(active []ActiveAttempt) ([]string, error) {
	if m == nil {
		return nil, nil
	}
	keep := make(map[string]struct{}, len(active))
	for _, a := range active {
		tid := validReapTaskID(a.TaskID)
		if tid == "" {
			continue
		}
		keep[SecretHolder(tid, a.Attempt)] = struct{}{}
	}
	holders := make(map[string]struct{})
	m.mu.Lock()
	for _, t := range m.targets {
		for h := range t.readHolders {
			if strings.HasPrefix(h, "task:") {
				if _, ok := keep[h]; !ok {
					holders[h] = struct{}{}
				}
			}
		}
		for h := range t.writeHolders {
			if strings.HasPrefix(h, "task:") {
				if _, ok := keep[h]; !ok {
					holders[h] = struct{}{}
				}
			}
		}
	}
	m.mu.Unlock()
	if len(holders) == 0 {
		return nil, nil
	}
	list := make([]string, 0, len(holders))
	for h := range holders {
		list = append(list, h)
	}
	sort.Strings(list)
	var released []string
	for _, h := range list {
		if _, err := m.RemoveHolder(h); err != nil {
			return released, err
		}
		released = append(released, h)
	}
	return released, nil
}

func resWithinExceptionSet(res ResolveResult, exceptions map[string]struct{}) bool {
	if len(exceptions) == 0 {
		return false
	}
	for _, p := range []string{res.CanonicalPath, res.AbsolutePath} {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		for exc := range exceptions {
			if exc != "" && pathWithin(p, exc) {
				return true
			}
		}
	}
	return false
}

// CheckResolvedForTask 与 CheckResolved 相同，但按 task/attempt holder 应用目录 deny 的
// 显式子路径 carve-out（允许本任务自己的只读三文件/项目 slug；其他任务/子路径仍拒绝）。
func (m *SecretDenyManager) CheckResolvedForTask(taskID string, attempt int, res ResolveResult, op Operation) error {
	if m == nil {
		return nil
	}
	holder := ""
	if strings.TrimSpace(taskID) != "" {
		holder = SecretHolder(taskID, attempt)
	}
	if holder == "" {
		return m.CheckResolved(res, op)
	}
	wantRead, wantWrite := denyModesForOperation(op)
	if !wantRead && !wantWrite {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.targets {
		if wantRead && len(t.readHolders) == 0 {
			continue
		}
		if wantWrite && len(t.writeHolders) == 0 {
			continue
		}
		if !resolvedDeniedByTarget(res, t) {
			continue
		}
		if resWithinExceptionSet(res, t.exceptionsFor(holder, wantWrite)) {
			continue
		}
		mode := "deny-read"
		if wantWrite {
			mode = "deny-write"
		}
		return newReasonError(ReasonSecretDenied, res.RequestedPath,
			fmt.Sprintf("%s explicit deny target %q (canonical %q)", mode, t.path, t.canonicalPath), nil)
	}
	return nil
}

// TaskSecretDenyChecker 可选扩展：TaskFilesystem 按 task/attempt 传入 holder 以应用 deny carve-out。
type TaskSecretDenyChecker interface {
	CheckResolvedForTask(taskID string, attempt int, res ResolveResult, op Operation) error
}

// CheckResolved 检查已解析目标在指定操作下是否被显式 deny 覆盖（目标本身或子树/同身份硬链接）。
// 未指定 holder 时不应用 carve-out（保守 fail-closed；doctor/自检用）。
func (m *SecretDenyManager) CheckResolved(res ResolveResult, op Operation) error {
	if m == nil {
		return nil
	}
	wantRead, wantWrite := denyModesForOperation(op)
	if !wantRead && !wantWrite {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.targets {
		if wantRead && len(t.readHolders) == 0 {
			continue
		}
		if wantWrite && len(t.writeHolders) == 0 {
			continue
		}
		if resolvedDeniedByTarget(res, t) {
			mode := "deny-read"
			if wantWrite {
				mode = "deny-write"
			}
			return newReasonError(ReasonSecretDenied, res.RequestedPath,
				fmt.Sprintf("%s explicit deny target %q (canonical %q)", mode, t.path, t.canonicalPath), nil)
		}
	}
	return nil
}

// CheckPath 解析路径并检查显式 deny（宿主侧/doctor 模拟检查入口）。
func (m *SecretDenyManager) CheckPath(path string, op Operation) error {
	if m == nil {
		return nil
	}
	res, err := resolveDenyPathFollow(path, m.ResolveOptions)
	if err != nil {
		return err
	}
	return m.CheckResolved(res, op)
}

// CheckGrant 拒绝与活动显式 deny 相交的 allow 授权（Task B allowRead 不能覆盖 Task A deny）。
func (m *SecretDenyManager) CheckGrant(g LeaseGrant) error {
	if m == nil || !isPathResource(g.Resource) {
		return nil
	}
	wantRead, wantWrite := denyModesForOperation(g.Operation)
	if !wantRead && !wantWrite {
		return nil
	}
	res, err := resolveDenyPathFollow(g.Resource.Value, m.ResolveOptions)
	if err != nil {
		return err
	}
	holder := ""
	if strings.TrimSpace(g.TaskID) != "" {
		holder = SecretHolder(g.TaskID, g.Attempt)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.targets {
		if wantRead && len(t.readHolders) == 0 {
			continue
		}
		if wantWrite && len(t.writeHolders) == 0 {
			continue
		}
		if resWithinExceptionSet(res, t.exceptionsFor(holder, wantWrite)) {
			continue
		}
		if t.reason == overlayDenyReason {
			// Layout deny overlay targets live inside an allowed write root
			// (e.g. .git/config inside the task worktree). A grant that is an
			// ancestor of the overlay path is allowed; a grant equal to or
			// inside the denied path is still rejected.
			grantPath := res.CanonicalPath
			if grantPath == "" {
				grantPath = res.AbsolutePath
			}
			denyPath := t.canonicalPath
			if denyPath == "" {
				denyPath = t.path
			}
			if grantPath != "" && denyPath != "" {
				if pathWithin(grantPath, denyPath) {
					return newReasonError(ReasonSecretDenied, g.Resource.Value,
						fmt.Sprintf("grant %q intersects deny-write overlay target %q", g.LeaseID, t.path), nil)
				}
			}
			continue
		}
		if resolvedIntersectsDenyTarget(res, t) {
			mode := "deny-read"
			if wantWrite {
				mode = "deny-write"
			}
			return newReasonError(ReasonSecretDenied, g.Resource.Value,
				fmt.Sprintf("grant %q intersects %s target %q (canonical %q)", g.LeaseID, mode, t.path, t.canonicalPath), nil)
		}
	}
	return nil
}

func denyModesForOperation(op Operation) (read, write bool) {
	switch op {
	case OperationRead, OperationExec:
		return true, false
	case OperationWrite, OperationDelete, OperationMove:
		return false, true
	default:
		return false, false
	}
}

func resolvedDeniedByTarget(res ResolveResult, t *secretDenyTarget) bool {
	if res.CanonicalPath != "" && t.canonicalPath != "" && pathWithin(res.CanonicalPath, t.canonicalPath) {
		return true
	}
	if res.CanonicalPath != "" && t.path != "" && pathWithin(res.CanonicalPath, t.path) {
		return true
	}
	if res.AbsolutePath != "" && t.path != "" && pathWithin(res.AbsolutePath, t.path) {
		return true
	}
	if res.FileIdentity.Same(t.identity) {
		return true
	}
	return false
}

func resolvedIntersectsDenyTarget(res ResolveResult, t *secretDenyTarget) bool {
	if resolvedDeniedByTarget(res, t) {
		return true
	}
	if res.CanonicalPath != "" && t.canonicalPath != "" && (pathWithin(t.canonicalPath, res.CanonicalPath) || pathWithin(t.path, res.CanonicalPath)) {
		return true
	}
	return false
}

// Snapshot 返回当前显式拒绝状态（按路径排序）。
func (m *SecretDenyManager) Snapshot() []SecretDenyState {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SecretDenyState, 0, len(m.targets))
	for _, t := range m.targets {
		holders := make(map[string]struct{})
		for h := range t.readHolders {
			holders[h] = struct{}{}
		}
		for h := range t.writeHolders {
			holders[h] = struct{}{}
		}
		hs := make([]string, 0, len(holders))
		for h := range holders {
			hs = append(hs, h)
		}
		sort.Strings(hs)
		out = append(out, SecretDenyState{
			Path:          t.path,
			CanonicalPath: t.canonicalPath,
			FileIdentity:  t.identity,
			Holders:       hs,
			DenyRead:      len(t.readHolders) > 0,
			DenyWrite:     len(t.writeHolders) > 0,
			Subtree:       t.subtree,
			Inheritance:   DenyInheritance,
			Revision:      t.revision,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// SecretDenyChecker 供 FilesystemService 等宿主写路径校验显式 deny。
type SecretDenyChecker interface {
	CheckResolved(res ResolveResult, op Operation) error
}

// DenyProbeMode 自检探针模式：simulated 仅查宿主状态；real 要求注入真实沙箱读/写探针。
type DenyProbeMode string

const (
	DenyProbeSimulated DenyProbeMode = "simulated"
	DenyProbeReal      DenyProbeMode = "real"
)

// SecretDenyProbe 真实负探针回调：应返回沙箱执行该操作是否被拒绝。
type SecretDenyProbe func(ctx context.Context, path string, op Operation) (denied bool, detail string, err error)

// SecretDenyVerifyCheck 一项待验检查。
type SecretDenyVerifyCheck struct {
	Path string    `json:"path"`
	Op   Operation `json:"op"`
}

// SecretDenyVerifyRequest 自检请求。
type SecretDenyVerifyRequest struct {
	Mode   DenyProbeMode           `json:"mode,omitempty"`
	Paths  []string                `json:"paths,omitempty"`
	Checks []SecretDenyVerifyCheck `json:"checks,omitempty"`
	Probe  SecretDenyProbe         `json:"-"`
}

// SecretDenyVerifyItem 单项结构化结果。
type SecretDenyVerifyItem struct {
	Path        string `json:"path"`
	Operation   string `json:"operation"`
	Mode        string `json:"mode"`
	Effective   bool   `json:"effective"`
	ProbeDenied bool   `json:"probe_denied"`
	OK          bool   `json:"ok"`
	Detail      string `json:"detail,omitempty"`
	Error       string `json:"error,omitempty"`
}

// SecretDenyVerifyReport 自检结构化报告。
type SecretDenyVerifyReport struct {
	OK       bool                   `json:"ok"`
	Mode     string                 `json:"mode"`
	Revision uint64                 `json:"revision"`
	Results  []SecretDenyVerifyItem `json:"results"`
	// HardLinkFindings 硬链接安全检查失败项（非空时 OK=false；fail-closed）。
	HardLinkFindings []SecretHardLinkFinding `json:"hard_link_findings,omitempty"`
}

// VerifySecretDeny 宿主自检入口：对秘密路径做 simulated（状态）或 real（注入探针）负探针。
func (m *SecretDenyManager) VerifySecretDeny(ctx context.Context, req SecretDenyVerifyRequest) SecretDenyVerifyReport {
	mode := req.Mode
	if mode == "" {
		mode = DenyProbeSimulated
	}
	report := SecretDenyVerifyReport{OK: true, Mode: string(mode), Revision: m.Revision()}
	if ctx == nil {
		ctx = context.Background()
	}
	checks := append([]SecretDenyVerifyCheck(nil), req.Checks...)
	if len(checks) == 0 {
		paths := append([]string(nil), req.Paths...)
		if len(paths) == 0 {
			for _, st := range m.Snapshot() {
				paths = append(paths, st.Path)
			}
		}
		for _, p := range paths {
			wantRead, wantWrite := m.effectiveModesForPath(p)
			if wantRead {
				checks = append(checks, SecretDenyVerifyCheck{Path: p, Op: OperationRead})
			}
			if wantWrite {
				checks = append(checks, SecretDenyVerifyCheck{Path: p, Op: OperationWrite})
			}
			if !wantRead && !wantWrite {
				checks = append(checks, SecretDenyVerifyCheck{Path: p, Op: OperationRead})
			}
		}
	}
	if len(checks) == 0 {
		report.OK = false
	}
	// M2-11 硬链接缺口修复：Doctor 对检查路径做同样的硬链接安全检查；
	// 发现硬链接/枚举失败时报告 not OK 并给出结构化 finding（fail-closed）。
	seenHL := make(map[string]struct{}, len(checks))
	for _, c := range checks {
		key := pathCompareKey(c.Path)
		if key == "" {
			continue
		}
		if _, ok := seenHL[key]; ok {
			continue
		}
		seenHL[key] = struct{}{}
		if herr := m.verifyPathHardLinks(c.Path); herr != nil {
			report.HardLinkFindings = append(report.HardLinkFindings, secretHardLinkFindingFromError(c.Path, herr))
			report.OK = false
		}
	}
	for _, c := range checks {
		item := SecretDenyVerifyItem{Path: c.Path, Operation: string(c.Op), Mode: string(mode)}
		err := m.CheckPath(c.Path, c.Op)
		item.Effective = err != nil && ReasonCode(err) == ReasonSecretDenied
		switch mode {
		case DenyProbeReal:
			if req.Probe == nil {
				item.OK = false
				item.Error = "real probe runner required"
			} else {
				denied, detail, perr := req.Probe(ctx, c.Path, c.Op)
				item.ProbeDenied = denied
				item.Detail = detail
				if perr != nil {
					item.OK = false
					item.Error = perr.Error()
				} else {
					item.OK = item.Effective && denied
				}
			}
		default:
			item.ProbeDenied = item.Effective
			item.OK = item.Effective
			if item.OK {
				item.Detail = "simulated: host deny state covers path"
			} else if err != nil {
				item.Error = err.Error()
			}
		}
		if !item.OK {
			report.OK = false
		}
		report.Results = append(report.Results, item)
	}
	return report
}

// Doctor 是 VerifySecretDeny 的别名（宿主自检入口）。
func (m *SecretDenyManager) Doctor(ctx context.Context, req SecretDenyVerifyRequest) SecretDenyVerifyReport {
	return m.VerifySecretDeny(ctx, req)
}

// verifyPathHardLinks 解析检查路径并对真实目标执行硬链接安全检查（不存在/解析失败不在此重复报错）。
func (m *SecretDenyManager) verifyPathHardLinks(p string) error {
	if m == nil || strings.TrimSpace(p) == "" {
		return nil
	}
	res, err := resolveDenyPathFollow(p, m.ResolveOptions)
	if err != nil {
		return nil
	}
	if !res.Exists {
		return nil
	}
	canonical := res.CanonicalPath
	if canonical == "" {
		canonical = res.AbsolutePath
	}
	_, herr := scanSecretPathHardLinks(canonical)
	return herr
}

func (m *SecretDenyManager) effectiveModesForPath(p string) (read, write bool) {
	res, err := resolveDenyPathFollow(p, m.ResolveOptions)
	if err != nil {
		return false, false
	}
	if m == nil {
		return false, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.targets {
		if resolvedDeniedByTarget(res, t) {
			if len(t.readHolders) > 0 {
				read = true
			}
			if len(t.writeHolders) > 0 {
				write = true
			}
		}
	}
	return read, write
}

var _ SecretDenyChecker = (*SecretDenyManager)(nil)
var _ TaskSecretDenyChecker = (*SecretDenyManager)(nil)

// HolderMatches reports whether holder already holds exactly the explicit secret deny
// specs (and no additional targets). Used by idle-reuse fast path without re-applying
// ACL/secret deny commands.
func (m *SecretDenyManager) HolderMatches(holder string, specs ...DenySpec) bool {
	if m == nil {
		return false
	}
	holder = strings.TrimSpace(holder)
	if holder == "" {
		return false
	}
	policy := &SecretPolicy{Specs: append([]DenySpec(nil), specs...), ResolveOptions: m.ResolveOptions}
	resolved, err := policy.ResolveTargets()
	if err != nil {
		return false
	}
	type need struct {
		read, write             bool
		readExcept, writeExcept map[string]struct{}
	}
	expected := make(map[string]need, len(resolved))
	mergeSet := func(dst *map[string]struct{}, add map[string]struct{}) {
		if len(add) == 0 {
			return
		}
		if *dst == nil {
			*dst = make(map[string]struct{}, len(add))
		}
		for k := range add {
			(*dst)[k] = struct{}{}
		}
	}
	for _, t := range resolved {
		key := pathCompareKey(t.Path)
		n := expected[key]
		if t.DenyRead {
			n.read = true
		}
		if t.DenyWrite {
			n.write = true
		}
		mergeSet(&n.readExcept, canonicalPathKeySet(t.ExceptRead))
		mergeSet(&n.writeExcept, canonicalPathKeySet(t.ExceptWrite))
		expected[key] = n
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, want := range expected {
		cur := m.targets[key]
		if cur == nil {
			return false
		}
		_, r := cur.readHolders[holder]
		_, w := cur.writeHolders[holder]
		if want.read && !r {
			return false
		}
		if want.write && !w {
			return false
		}
		if !sameStringSet(cur.exceptionsFor(holder, false), want.readExcept) {
			return false
		}
		if !sameStringSet(cur.exceptionsFor(holder, true), want.writeExcept) {
			return false
		}
	}
	for key, cur := range m.targets {
		_, r := cur.readHolders[holder]
		_, w := cur.writeHolders[holder]
		if !r && !w {
			continue
		}
		want, ok := expected[key]
		if !ok {
			return false
		}
		if r && !want.read {
			return false
		}
		if w && !want.write {
			return false
		}
	}
	return true
}
