package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"pieqi/internal/exechide"
	"pieqi/internal/model"
)

// M2-6b：W2（逻辑任务 ref 隔离）best_effort 快照/检测/冻结。
//
// 冻结声明（v5 / M0-0 G4）：
//   - enforcement=best_effort / detection=enabled / guarantee=not_provided；
//   - 不得把「同仓单沙箱任务 Git 写阶段」的串行调度或混合模式互斥当作 W2 证明；
//   - 每 Attempt 创建时记录所有 refs/heads/task/** 快照；执行期定期检查 +
//     merge 前检查；发现非本任务 ref（非 refs/heads/task/<TaskID>）新增/更新/删除
//     ⇒ 冻结该任务 Git 操作并返回结构化 *W2Error；
//   - 宿主独立审计记录走 AuditSink（不依赖 Git reflog；独立持久化留 M2-12）；
//   - 布局 C 共享 .git/objects 的残余风险：快照只覆盖 refs/heads/task/**，不覆盖
//     共享对象库篡改（替换/新增 loose object/pack）、也不覆盖「检查通过后到 merge
//     执行前」的 TOCTOU 窗口；周期检查不是持续监控。v2 目标布局 D。

const (
	W2EnforcementBestEffort = "best_effort"
	W2DetectionEnabled      = "enabled"
	W2GuaranteeNotProvided  = "not_provided"
	W2GitLayoutC            = "C"

	W2TaskRefPrefix = "refs/heads/task/"

	W2CodeForeignRefChanged = "w2_foreign_ref_changed"
	W2CodeFrozen            = "w2_frozen"
	W2CodeSnapshotFailed    = "w2_snapshot_failed"
	W2CodeCheckFailed       = "w2_check_failed"
	W2CodeAuditFailed       = "w2_audit_failed"
	W2CodeInvalidTask       = "w2_invalid_task"

	W2PhaseSnapshot = "snapshot"
	W2PhasePeriodic = "periodic"
	W2PhasePreMerge = "pre_merge"
	W2PhaseFrozen   = "frozen"
)

// W2Policy 固定的 W2 声明（best_effort / detection enabled / guarantee not provided）。
type W2Policy struct {
	Enforcement  string `json:"enforcement"`
	Detection    string `json:"detection"`
	Guarantee    string `json:"guarantee"`
	GitLayout    string `json:"git_layout"`
	ResidualRisk string `json:"residual_risk"`
}

// DefaultW2Policy 返回冻结的 W2 策略声明与布局 C 残余风险说明。
func DefaultW2Policy() W2Policy {
	return W2Policy{
		Enforcement: W2EnforcementBestEffort,
		Detection:   W2DetectionEnabled,
		Guarantee:   W2GuaranteeNotProvided,
		GitLayout:   W2GitLayoutC,
		ResidualRisk: "layout C shares .git/objects across tasks: ref snapshots only detect ref " +
			"changes at periodic/pre-merge checkpoints (not continuous); shared object store tampering " +
			"and check-to-merge TOCTOU are not covered; serial scheduling of the sandbox git write " +
			"phase is not a W2 proof; v2 target is layout D",
	}
}

// W2Violation 一条非本任务 ref 变化。
type W2Violation struct {
	Ref    string `json:"ref"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Change string `json:"change"` // created | updated | deleted
}

// W2Error 结构化 W2 拒绝/冻结错误。
type W2Error struct {
	Code          string        `json:"code"`
	TaskID        string        `json:"task_id,omitempty"`
	LogicalTaskID string        `json:"logical_task_id,omitempty"`
	Attempt       int           `json:"attempt,omitempty"`
	Phase         string        `json:"phase,omitempty"`
	Frozen        bool          `json:"frozen"`
	Policy        W2Policy      `json:"policy"`
	Violations    []W2Violation `json:"violations,omitempty"`
	Detail        string        `json:"detail,omitempty"`
	Err           error         `json:"-"`
}

func (e *W2Error) Error() string {
	if e == nil {
		return ""
	}
	msg := "sandbox: " + e.Code
	if e.TaskID != "" {
		msg += " task=" + e.TaskID
	}
	if e.Attempt > 0 {
		msg += fmt.Sprintf(" attempt=%d", e.Attempt)
	}
	if e.Phase != "" {
		msg += " phase=" + e.Phase
	}
	msg += fmt.Sprintf(" [%s/%s/%s]", e.Policy.Enforcement, e.Policy.Detection, e.Policy.Guarantee)
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if len(e.Violations) > 0 {
		parts := make([]string, 0, len(e.Violations))
		for _, v := range e.Violations {
			parts = append(parts, fmt.Sprintf("%s %s %s->%s", v.Change, v.Ref, v.Before, v.After))
		}
		msg += " [" + strings.Join(parts, "; ") + "]"
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *W2Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *W2Error) ReasonCode() string {
	if e == nil {
		return ""
	}
	if e.Code == W2CodeFrozen && e.Frozen {
		return W2CodeFrozen
	}
	return e.Code
}

func cloneW2Error(e *W2Error) *W2Error {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Violations = append([]W2Violation(nil), e.Violations...)
	return &cp
}

// RefSnapshot refname -> objectname（仅 refs/heads/task/**）。
type RefSnapshot map[string]string

// Clone 返回快照副本。
func (s RefSnapshot) Clone() RefSnapshot {
	out := make(RefSnapshot, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}

// RefLister task ref 枚举抽象（真实实现 GitRefLister；单测可注入 fake）。
type RefLister interface {
	ListTaskRefs(ctx context.Context, repoPath string) (RefSnapshot, error)
}

// GitRefLister 用宿主机 Git 枚举 refs/heads/task/**（带硬化 -c，不执行 hooks/filters）。
type GitRefLister struct{}

// ListTaskRefs 执行 git for-each-ref refs/heads/task/。
func (GitRefLister) ListTaskRefs(ctx context.Context, repoPath string) (RefSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	repoPath = strings.TrimSpace(repoPath)
	if repoPath == "" {
		return nil, errors.New("w2: repo path required")
	}
	// 非 git 工作区（如默认工作区 <dataRoot>/workspace）没有 refs/heads/task/** 可快照：
	// 返回空快照（不视为错误）。若沙箱内随后 git init 并新增 task refs，后续 Check 会
	// 把新出现的 ref 判为违规（快照为空 → 出现即 diff）。
	if !gitIsWorkTree(ctx, repoPath) {
		return RefSnapshot{}, nil
	}
	cmd := exec.CommandContext(ctx, "git",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=",
		"-C", repoPath,
		"for-each-ref", "--format=%(refname)%00%(objectname)", "refs/heads/task/",
	)
	exechide.Command(cmd)
	cmd.Env = append(cmd.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("w2: list task refs: %w: %s", err, strings.TrimSpace(string(out)))
	}
	snap := RefSnapshot{}
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\x00", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("w2: malformed for-each-ref line %q", line)
		}
		ref := strings.TrimSpace(parts[0])
		oid := strings.TrimSpace(parts[1])
		if !strings.HasPrefix(ref, W2TaskRefPrefix) || oid == "" {
			continue
		}
		snap[ref] = oid
	}
	return snap, nil
}

// SnapshotTaskRefs 用默认 GitRefLister 记录 task ref 快照。
func SnapshotTaskRefs(ctx context.Context, repoPath string) (RefSnapshot, error) {
	return (GitRefLister{}).ListTaskRefs(ctx, repoPath)
}

func validW2TaskID(taskID string) bool {
	id := strings.TrimSpace(taskID)
	if id == "" || id == "." || id == ".." || strings.HasPrefix(id, "-") || strings.Contains(id, "..") {
		return false
	}
	if strings.ContainsAny(id, "/\\:*? \t\r\n") {
		return false
	}
	return true
}

// W2GuardOptions 构造 W2Guard 的输入。
type W2GuardOptions struct {
	RepoPath      string
	TaskID        string
	LogicalTaskID string
	Attempt       int
	Lister        RefLister
	Sink          AuditSink
}

// W2Guard 单 Attempt 的 W2 快照/检测/冻结守卫。
type W2Guard struct {
	mu            sync.Mutex
	repoPath      string
	taskID        string
	logicalTaskID string
	attempt       int
	lister        RefLister
	sink          AuditSink
	ownSink       *MemoryAuditSink
	policy        W2Policy
	snapshot      RefSnapshot
	frozen        bool
	frozenErr     *W2Error
}

// NewW2Guard 在 Attempt 创建时记录 refs/heads/task/** 快照并写独立审计事件。
func NewW2Guard(ctx context.Context, opts W2GuardOptions) (*W2Guard, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	policy := DefaultW2Policy()
	repoPath := strings.TrimSpace(opts.RepoPath)
	taskID := strings.TrimSpace(opts.TaskID)
	attempt := opts.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	if repoPath == "" || !validW2TaskID(taskID) || opts.Attempt < 0 {
		return nil, &W2Error{
			Code: W2CodeInvalidTask, TaskID: taskID, Attempt: attempt, Policy: policy,
			Detail: "valid repo_path and task_id required",
		}
	}
	logical := strings.TrimSpace(opts.LogicalTaskID)
	if logical == "" {
		logical = taskID
	}
	lister := opts.Lister
	if lister == nil {
		lister = GitRefLister{}
	}
	sink := opts.Sink
	var own *MemoryAuditSink
	if sink == nil {
		own = NewMemoryAuditSink()
		sink = own
	}
	snap, err := lister.ListTaskRefs(ctx, repoPath)
	if err != nil {
		return nil, &W2Error{
			Code: W2CodeSnapshotFailed, TaskID: taskID, LogicalTaskID: logical, Attempt: attempt,
			Phase: W2PhaseSnapshot, Frozen: false, Policy: policy,
			Detail: "cannot snapshot refs/heads/task/** at attempt creation", Err: err,
		}
	}
	g := &W2Guard{
		repoPath:      repoPath,
		taskID:        taskID,
		logicalTaskID: logical,
		attempt:       attempt,
		lister:        lister,
		sink:          sink,
		ownSink:       own,
		policy:        policy,
		snapshot:      snap.Clone(),
	}
	if err := g.recordAudit("w2_snapshot", "observe", "snapshot_recorded", map[string]any{
		"refs":      map[string]string(snap),
		"ref_count": len(snap),
	}); err != nil {
		return nil, &W2Error{
			Code: W2CodeAuditFailed, TaskID: taskID, LogicalTaskID: logical, Attempt: attempt,
			Policy: policy, Detail: "failed to record w2 snapshot audit event", Err: err,
		}
	}
	return g, nil
}

func (g *W2Guard) recordAudit(eventType, verdict, reasonCode string, payload map[string]any) error {
	if g == nil || g.sink == nil {
		return nil
	}
	return g.sink.Record(AuditRecord{
		Timestamp:     time.Now().Format(time.RFC3339Nano),
		EventType:     eventType,
		Source:        model.DenialSourceToolBestEffort,
		LogicalTaskID: g.logicalTaskID,
		TaskID:        g.taskID,
		Attempt:       g.attempt,
		Principal:     AttemptPrincipal(g.taskID, g.attempt),
		Verdict:       verdict,
		ReasonCode:    reasonCode,
		PolicyVersion: PolicyVersion,
		Enforcement:   g.policy.Enforcement,
		Detection:     g.policy.Detection,
		Guarantee:     g.policy.Guarantee,
		Payload:       payload,
	})
}

// RepoPath 返回仓库路径。
func (g *W2Guard) RepoPath() string {
	if g == nil {
		return ""
	}
	return g.repoPath
}

// TaskID 返回任务 ID。
func (g *W2Guard) TaskID() string {
	if g == nil {
		return ""
	}
	return g.taskID
}

// Attempt 返回 Attempt。
func (g *W2Guard) Attempt() int {
	if g == nil {
		return 0
	}
	return g.attempt
}

// OwnRef 返回本任务分支 ref（refs/heads/task/<TaskID>）。
func (g *W2Guard) OwnRef() string {
	if g == nil {
		return ""
	}
	return W2TaskRefPrefix + g.taskID
}

// Snapshot 返回初始快照副本（覆盖所有 refs/heads/task/**，含本任务与其他任务）。
func (g *W2Guard) Snapshot() RefSnapshot {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapshot.Clone()
}

// Policy 返回固定的 W2 声明。
func (g *W2Guard) Policy() W2Policy {
	if g == nil {
		return DefaultW2Policy()
	}
	return g.policy
}

// AuditEvents 暴露默认内存审计表的事件（仅未注入 Sink 时非 nil）。
func (g *W2Guard) AuditEvents() []AuditRecord {
	if g == nil || g.ownSink == nil {
		return nil
	}
	return g.ownSink.Events()
}

// Frozen 返回是否已冻结与冻结原因码。
func (g *W2Guard) Frozen() (bool, string) {
	if g == nil {
		return true, W2CodeFrozen
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.frozen || g.frozenErr == nil {
		return g.frozen, ""
	}
	return true, g.frozenErr.Code
}

// Check 执行期定期检查：非本任务 ref 变化即冻结拒绝；冻结后重试仍拒绝。
func (g *W2Guard) Check(ctx context.Context) error {
	return g.check(ctx, W2PhasePeriodic)
}

// CheckBeforeMerge merge 前检查：同一判定，拒绝则冻结并拒绝合并。
func (g *W2Guard) CheckBeforeMerge(ctx context.Context) error {
	return g.check(ctx, W2PhasePreMerge)
}

func (g *W2Guard) check(ctx context.Context, phase string) error {
	if g == nil {
		return &W2Error{
			Code: W2CodeCheckFailed, Phase: phase, Frozen: true, Policy: DefaultW2Policy(),
			Detail: "nil w2 guard",
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.frozen {
		return cloneW2Error(g.frozenErr)
	}
	cur, err := g.lister.ListTaskRefs(ctx, g.repoPath)
	if err != nil {
		werr := &W2Error{
			Code: W2CodeCheckFailed, TaskID: g.taskID, LogicalTaskID: g.logicalTaskID,
			Attempt: g.attempt, Phase: phase, Frozen: true, Policy: g.policy,
			Detail: "task ref check failed (fail-closed freeze)", Err: err,
		}
		g.freezeLocked(werr)
		return cloneW2Error(werr)
	}
	violations := diffTaskRefSnapshots(g.snapshot, cur, g.OwnRef())
	if len(violations) == 0 {
		return nil
	}
	werr := &W2Error{
		Code: W2CodeForeignRefChanged, TaskID: g.taskID, LogicalTaskID: g.logicalTaskID,
		Attempt: g.attempt, Phase: phase, Frozen: true, Policy: g.policy,
		Violations: violations,
		Detail:     "non-own task ref changed; task git operations frozen (best_effort detection, no guarantee)",
	}
	g.freezeLocked(werr)
	return cloneW2Error(werr)
}

func (g *W2Guard) freezeLocked(werr *W2Error) {
	if g.frozen {
		return
	}
	g.frozen = true
	g.frozenErr = werr
	payload := map[string]any{
		"phase":         werr.Phase,
		"detail":        werr.Detail,
		"enforcement":   g.policy.Enforcement,
		"detection":     g.policy.Detection,
		"guarantee":     g.policy.Guarantee,
		"git_layout":    g.policy.GitLayout,
		"residual_risk": g.policy.ResidualRisk,
	}
	if len(werr.Violations) > 0 {
		vs := make([]map[string]any, 0, len(werr.Violations))
		for _, v := range werr.Violations {
			vs = append(vs, map[string]any{
				"ref": v.Ref, "before": v.Before, "after": v.After, "change": v.Change,
			})
		}
		payload["violations"] = vs
	}
	if err := g.recordAudit("w2_freeze", "deny", werr.Code, payload); err != nil {
		werr.Detail += "; audit record failed: " + err.Error()
	}
}

// diffTaskRefSnapshots 对比前后快照，跳过本任务 ref；返回全部非本任务 ref 变化。
func diffTaskRefSnapshots(before, after RefSnapshot, ownRef string) []W2Violation {
	keys := map[string]struct{}{}
	for k := range before {
		keys[k] = struct{}{}
	}
	for k := range after {
		keys[k] = struct{}{}
	}
	refs := make([]string, 0, len(keys))
	for k := range keys {
		refs = append(refs, k)
	}
	sort.Strings(refs)
	var out []W2Violation
	for _, ref := range refs {
		if ref == ownRef {
			continue
		}
		b, inB := before[ref]
		a, inA := after[ref]
		if inB && inA && b == a {
			continue
		}
		change := ""
		switch {
		case !inB && inA:
			change = "created"
		case inB && !inA:
			change = "deleted"
		default:
			change = "updated"
		}
		out = append(out, W2Violation{Ref: ref, Before: b, After: a, Change: change})
	}
	return out
}
