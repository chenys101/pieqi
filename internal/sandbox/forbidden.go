package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"pieqi/internal/exechide"
	"strings"
)

// M2-5：Forbidden 集包含拒绝 + worktree .git 指针 deny-write + 宿主 git dir 校验。
//
// 冻结口径（v5 / W1 / G9）：
//   - 包含关系以解析后真实目标判断（junction 真实目标、硬链接同身份）；
//   - Grant/LeasePlan 目标子树与 Forbidden 集或其他任务活跃租约相交 ⇒ 直接拒绝
//     （不做自动 deny ACE，留 v2）；
//   - <worktree>/.git 指针文件显式 deny-write；
//   - 宿主每次使用前校验 git rev-parse --absolute-git-dir == <Repo>/.git/worktrees/<id>
//     （精确相等，不做字符串前缀判断），不一致返回明确错误供调用方冻结/拒绝。

// ForbiddenEntry 一条禁止路径（含子树；Reason 可指定原因码）。
type ForbiddenEntry struct {
	Path   string `json:"path"`
	Reason string `json:"reason,omitempty"`
}

// ForbiddenSet 禁止路径集合（写/授权包含检查用）。
type ForbiddenSet struct {
	entries []ForbiddenEntry
}

// NewForbiddenSet 构造禁止集合。
func NewForbiddenSet(entries ...ForbiddenEntry) *ForbiddenSet {
	s := &ForbiddenSet{}
	for _, e := range entries {
		s.Add(e.Path, e.Reason)
	}
	return s
}

// Add 追加一条禁止路径（目录/文件子树）。
func (s *ForbiddenSet) Add(path, reason string) {
	if s == nil {
		return
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if reason == "" {
		reason = ReasonForbiddenPath
	}
	s.entries = append(s.entries, ForbiddenEntry{Path: filepath.Clean(path), Reason: reason})
}

// Entries 返回禁止条目副本。
func (s *ForbiddenSet) Entries() []ForbiddenEntry {
	if s == nil {
		return nil
	}
	return append([]ForbiddenEntry(nil), s.entries...)
}

// GitPointerPath 返回 worktree 的 .git 指针文件路径。
func GitPointerPath(worktree string) string {
	return filepath.Join(strings.TrimSpace(worktree), ".git")
}

// AddWorktreeGitPointer 显式登记 <worktree>/.git 指针文件 deny-write（含其下子树）。
func (s *ForbiddenSet) AddWorktreeGitPointer(worktree string) {
	wt := strings.TrimSpace(worktree)
	if wt == "" {
		return
	}
	s.Add(GitPointerPath(wt), ReasonForbiddenGitPointer)
}

// NewWorktreeForbiddenSet 构造包含 <worktree>/.git 显式 deny-write 的禁止集合。
func NewWorktreeForbiddenSet(worktree string) *ForbiddenSet {
	s := &ForbiddenSet{}
	s.AddWorktreeGitPointer(worktree)
	return s
}

// CheckPath 解析 requested 并判断其真实目标是否与任意 Forbidden 条目相交；
// 相交返回带原因码的 *ReasonError（.git 指针为 forbidden_git_pointer）。
func (s *ForbiddenSet) CheckPath(requested string, opts ResolveOptions) (ResolveResult, error) {
	return s.checkPathResolved(requested, opts, nil)
}

func (s *ForbiddenSet) checkPathResolved(requested string, opts ResolveOptions, pre *ResolveResult) (ResolveResult, error) {
	var res ResolveResult
	if pre != nil {
		res = *pre
	} else {
		r, err := ResolvePath(requested, opts)
		if err != nil {
			return ResolveResult{}, err
		}
		res = r
	}
	if s == nil || len(s.entries) == 0 {
		return res, nil
	}
	for _, e := range s.entries {
		fr, err := ResolvePath(e.Path, opts)
		if err != nil {
			return res, newReasonError(ReasonForbiddenPath, requested,
				fmt.Sprintf("forbidden entry %q unresolvable", e.Path), err)
		}
		if resolvedIntersects(res, fr) {
			code := e.Reason
			if code == "" {
				code = ReasonForbiddenPath
			}
			detail := fmt.Sprintf("target %q intersects forbidden %q", res.CanonicalPath, fr.CanonicalPath)
			if res.FileIdentity.Same(fr.FileIdentity) && !sameResolvedPath(res.CanonicalPath, fr.CanonicalPath) {
				detail = fmt.Sprintf("target %q shares file identity with forbidden %q", res.CanonicalPath, fr.CanonicalPath)
			}
			return res, newReasonError(code, requested, detail, nil)
		}
	}
	return res, nil
}

// CheckWorktreeGitPointerWrite 便捷入口：写路径命中 <worktree>/.git 指针即拒绝。
func CheckWorktreeGitPointerWrite(worktree, requested string, opts ResolveOptions) error {
	_, err := NewWorktreeForbiddenSet(worktree).CheckPath(requested, opts)
	return err
}

// ContainmentPolicy 授权计划包含检查：Forbidden 集 + 其他任务活跃租约。
type ContainmentPolicy struct {
	Forbidden      *ForbiddenSet
	Leases         LeaseManager
	ResolveOptions ResolveOptions
	// Secrets 可选：显式秘密 deny 冲突检查（M2-11；只通过显式 deny 列表，不依赖未授权）。
	Secrets *SecretDenyManager
}

// ValidateGrant 校验单条 Grant 目标子树不与 Forbidden 集或其他任务活跃租约相交。
func (p *ContainmentPolicy) ValidateGrant(g LeaseGrant) error {
	if p == nil {
		return nil
	}
	var others []LeaseGrant
	if p.Leases != nil {
		if src, ok := p.Leases.(ActiveLeaseSource); ok {
			others = src.ActiveGrants()
		}
	}
	return p.validateGrantAgainst(g, others)
}

// ValidatePlan 校验整份 LeasePlan 内全部 Grant（互不相交且不与 Forbidden/活跃租约相交）。
func (p *ContainmentPolicy) ValidatePlan(plan LeasePlan) error {
	if p == nil {
		return nil
	}
	active := append([]LeaseGrant(nil), plan.Grants...)
	if p.Leases != nil {
		if src, ok := p.Leases.(ActiveLeaseSource); ok {
			active = append(active, src.ActiveGrants()...)
		}
	}
	for _, g := range plan.Grants {
		if err := p.validateGrantAgainst(g, active); err != nil {
			return err
		}
	}
	return nil
}

func (p *ContainmentPolicy) validateGrantAgainst(g LeaseGrant, others []LeaseGrant) error {
	if !isPathResource(g.Resource) {
		return nil
	}
	if p.Secrets != nil {
		if err := p.Secrets.CheckGrant(g); err != nil {
			return err
		}
	}
	reqPath := strings.TrimSpace(g.Resource.Value)
	if reqPath == "" {
		return newReasonError(ReasonInvalidPath, reqPath, "empty grant path", nil)
	}
	opts := p.ResolveOptions
	res, err := ResolvePath(reqPath, opts)
	if err != nil {
		return err
	}
	if p.Forbidden != nil {
		if _, ferr := p.Forbidden.checkPathResolved(reqPath, opts, &res); ferr != nil {
			return ferr
		}
	}
	for _, other := range others {
		if !isPathResource(other.Resource) {
			continue
		}
		if other.LeaseID == g.LeaseID {
			continue
		}
		if sameLeaseOwner(g, other) {
			continue
		}
		otherPath := strings.TrimSpace(other.Resource.Value)
		if otherPath == "" {
			continue
		}
		orr, oerr := ResolvePath(otherPath, opts)
		if oerr != nil {
			return newReasonError(ReasonLeaseIntersection, reqPath,
				fmt.Sprintf("active lease %q path unresolvable", other.LeaseID), oerr)
		}
		if g.Shared && other.Shared && sameResolvedPath(res.CanonicalPath, orr.CanonicalPath) {
			// 共享项目根：双方都声明为共享且 canonical 完全相同 → 允许共存
			// （project_root 布局的多条单任务/多条 IM 消息共享同一项目根）。
			continue
		}
		if resolvedIntersects(res, orr) {
			return newReasonError(ReasonLeaseIntersection, reqPath,
				fmt.Sprintf("target %q intersects active lease %q (%s) of task %s attempt %d",
					res.CanonicalPath, other.LeaseID, orr.CanonicalPath, other.TaskID, normalizedAttempt(other.Attempt)), nil)
		}
	}
	return nil
}

func isPathResource(r Resource) bool {
	switch strings.ToLower(strings.TrimSpace(r.Kind)) {
	case "path", "file", "dir", "directory":
		return true
	default:
		return false
	}
}

func normalizedAttempt(a int) int {
	if a <= 0 {
		return 1
	}
	return a
}

func sameLeaseOwner(a, b LeaseGrant) bool {
	return strings.TrimSpace(a.TaskID) != "" &&
		a.TaskID == b.TaskID &&
		normalizedAttempt(a.Attempt) == normalizedAttempt(b.Attempt)
}

// ErrGitDirMismatch 宿主 gitdir 校验不匹配哨兵。
var ErrGitDirMismatch = errors.New("sandbox: git dir mismatch")

// GitDirMismatchError 明确的 gitdir 不一致错误（供调用方冻结/拒绝）。
type GitDirMismatchError struct {
	WorktreeDir string
	Expected    string
	Actual      string
}

func (e *GitDirMismatchError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("sandbox: git dir mismatch: worktree=%q actual=%q expected=%q",
		e.WorktreeDir, e.Actual, e.Expected)
}

func (e *GitDirMismatchError) Unwrap() error { return ErrGitDirMismatch }

func (e *GitDirMismatchError) ReasonCode() string { return ReasonGitDirMismatch }

// WorktreeGitDirExpected 计算期望的 worktree gitdir：<Repo>/.git/worktrees/<id>。
func WorktreeGitDirExpected(repoDir, worktreeID string) (string, error) {
	repoDir = strings.TrimSpace(repoDir)
	worktreeID = strings.TrimSpace(worktreeID)
	if repoDir == "" || worktreeID == "" {
		return "", newReasonError(ReasonInvalidPath, "", "repo dir and worktree id required", nil)
	}
	if worktreeID == "." || worktreeID == ".." || strings.ContainsAny(worktreeID, "/:") || strings.Contains(worktreeID, string(rune(92))) || strings.ContainsRune(worktreeID, 0) {
		return "", newReasonError(ReasonInvalidPath, worktreeID, "invalid worktree id", nil)
	}
	if err := validateRawPathSyntax(repoDir); err != nil {
		return "", err
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return "", newReasonError(ReasonInvalidPath, repoDir, "abs repo dir failed", err)
	}
	return filepath.Clean(filepath.Join(absRepo, ".git", "worktrees", worktreeID)), nil
}

// ValidateWorktreeGitDir 运行 git rev-parse --absolute-git-dir 并要求精确等于
// 期望的 <Repo>/.git/worktrees/<id>；不一致返回 *GitDirMismatchError（errors.Is ErrGitDirMismatch）。
func ValidateWorktreeGitDir(ctx context.Context, worktreeDir, repoDir, worktreeID string) (string, error) {
	wt := strings.TrimSpace(worktreeDir)
	if wt == "" {
		return "", newReasonError(ReasonInvalidPath, worktreeDir, "worktree dir required", nil)
	}
	if err := validateRawPathSyntax(wt); err != nil {
		return "", err
	}
	absWT, err := filepath.Abs(wt)
	if err != nil {
		return "", newReasonError(ReasonInvalidPath, worktreeDir, "abs worktree dir failed", err)
	}
	expected, err := WorktreeGitDirExpected(repoDir, worktreeID)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "git",
		"-C", absWT,
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=",
		"rev-parse", "--absolute-git-dir")
	exechide.Command(cmd)
	out, cmdErr := cmd.Output()
	if cmdErr != nil {
		detail := ""
		if ee, ok := cmdErr.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			detail = strings.TrimSpace(string(ee.Stderr))
		}
		return "", newReasonError(ReasonResolveFailed, absWT,
			fmt.Sprintf("git rev-parse --absolute-git-dir failed: %s", detail), cmdErr)
	}
	actual := strings.TrimSpace(string(out))
	actual = strings.Trim(actual, "\r\n")
	if actual == "" {
		return "", newReasonError(ReasonResolveFailed, absWT, "git rev-parse returned empty git dir", nil)
	}
	actualPath, err := normalizeGitReportedPath(actual, absWT)
	if err != nil {
		return "", newReasonError(ReasonResolveFailed, absWT, "normalize git dir failed", err)
	}
	expectedCmp := canonicalForGitCompare(expected)
	actualCmp := canonicalForGitCompare(actualPath)
	if !sameResolvedPath(actualCmp, expectedCmp) {
		return "", &GitDirMismatchError{WorktreeDir: absWT, Expected: expectedCmp, Actual: actualCmp}
	}
	return actualCmp, nil
}

func normalizeGitReportedPath(actual, baseDir string) (string, error) {
	p := strings.ReplaceAll(actual, string(rune(92)), string(filepath.Separator))
	extPrefix := string(rune(92)) + string(rune(92)) + "?" + string(rune(92))
	if strings.HasPrefix(p, extPrefix) {
		p = strings.TrimPrefix(p, extPrefix)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

func canonicalForGitCompare(p string) string {
	p = filepath.Clean(p)
	if real, err := resolveExistingRealPath(p); err == nil && real != "" {
		return filepath.Clean(real)
	}
	return p
}
